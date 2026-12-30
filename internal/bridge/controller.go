package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/modules/ble"
	"xiaomi-remote/modules/macos"
)

// Options overrides default timeouts and intervals for Controller (primarily useful in tests).
type Options struct {
	ConnectTimeout           time.Duration
	InitTimeout              time.Duration
	ScanWindow               time.Duration
	BatteryPollInterval      time.Duration
	PermissionPollInterval   time.Duration
	VoiceTickInterval        time.Duration
	FnTapStartDelay          time.Duration
	FnTapDuration            time.Duration
	FnTapDrainMaxWaitMs      int
	CancelledOpenSuppression time.Duration
	ImplicitStartGrace       time.Duration
	VoiceWarningSec          float64
	VoiceCriticalSec         float64
	Now                      func() time.Time
	GestureScheduler         atvv.Scheduler
}

func defaultOptions() Options {
	return Options{
		ConnectTimeout:           8 * time.Second,
		InitTimeout:              8 * time.Second,
		ScanWindow:               20 * time.Second,
		BatteryPollInterval:      5 * time.Minute,
		PermissionPollInterval:   2 * time.Second,
		VoiceTickInterval:        200 * time.Millisecond,
		FnTapStartDelay:          150 * time.Millisecond,
		FnTapDuration:            120 * time.Millisecond,
		FnTapDrainMaxWaitMs:      750,
		CancelledOpenSuppression: 2 * time.Second,
		ImplicitStartGrace:       300 * time.Millisecond,
		VoiceWarningSec:          53.0,
		VoiceCriticalSec:         57.0,
		Now:                      time.Now,
	}
}

func mergeOptions(override []Options) Options {
	o := defaultOptions()
	if len(override) == 0 {
		return o
	}
	in := override[0]
	if in.ConnectTimeout > 0 {
		o.ConnectTimeout = in.ConnectTimeout
	}
	if in.InitTimeout > 0 {
		o.InitTimeout = in.InitTimeout
	}
	if in.ScanWindow > 0 {
		o.ScanWindow = in.ScanWindow
	}
	if in.BatteryPollInterval > 0 {
		o.BatteryPollInterval = in.BatteryPollInterval
	}
	if in.PermissionPollInterval != 0 {
		o.PermissionPollInterval = in.PermissionPollInterval
	}
	if in.VoiceTickInterval > 0 {
		o.VoiceTickInterval = in.VoiceTickInterval
	}
	if in.FnTapStartDelay > 0 {
		o.FnTapStartDelay = in.FnTapStartDelay
	}
	if in.FnTapDuration > 0 {
		o.FnTapDuration = in.FnTapDuration
	}
	if in.FnTapDrainMaxWaitMs > 0 {
		o.FnTapDrainMaxWaitMs = in.FnTapDrainMaxWaitMs
	}
	if in.CancelledOpenSuppression > 0 {
		o.CancelledOpenSuppression = in.CancelledOpenSuppression
	}
	if in.ImplicitStartGrace > 0 {
		o.ImplicitStartGrace = in.ImplicitStartGrace
	}
	if in.VoiceWarningSec > 0 {
		o.VoiceWarningSec = in.VoiceWarningSec
	}
	if in.VoiceCriticalSec > 0 {
		o.VoiceCriticalSec = in.VoiceCriticalSec
	}
	if in.Now != nil {
		o.Now = in.Now
	}
	if in.GestureScheduler != nil {
		o.GestureScheduler = in.GestureScheduler
	}
	return o
}

type syncReset struct {
	predictor int
	stepIndex int
}

const maxFnTapPreRollSamples = 80000 // 5.0 seconds at 16 kHz

// audioBroadcastInterval throttles high-frequency voice waveform/RMS snapshots (~20 Hz)
// while keeping the first frame of every voice session immediate and PCM audio writes unthrottled.
const audioBroadcastInterval = 50 * time.Millisecond

type fnTapState struct {
	ctx        context.Context
	cancel     context.CancelFunc
	openDone   chan struct{}
	mode       string
	opening    bool
	startedTap bool
	preRoll    []int16
}

type activeDeviceState struct {
	dev               ble.Device
	cancel            context.CancelFunc
	connStateCloser   io.Closer
	transmitWithResp  bool
	hasBatteryLevel   bool
	hasBatteryStatus  bool
	hasModelNumber    bool
	batteryPollNeeded bool
	usedCachedTarget  bool
}

type subscriberEntry struct {
	id uint64
	fn func(Snapshot)
}

const voiceSilenceDB float32 = -120.0

// waveformMeter accumulates 16 kHz PCM samples into exact WaveformBinSamples (480) bins
// with zero heap allocations, computing perceptual smoothed waveform bars.
type waveformMeter struct {
	bin      [WaveformBinSamples]int16
	binLen   int
	envLevel float32
}

func (m *waveformMeter) Reset() {
	m.binLen = 0
	m.envLevel = 0
}

func (m *waveformMeter) PushSamples(samples []int16, emit func(bar float32, stats atvv.PCMStats, levelDB float32)) {
	for len(samples) > 0 {
		if m.binLen == 0 && len(samples) >= WaveformBinSamples {
			chunk := samples[:WaveformBinSamples]
			samples = samples[WaveformBinSamples:]
			m.emitBin(chunk, emit)
			continue
		}
		n := copy(m.bin[m.binLen:WaveformBinSamples], samples)
		m.binLen += n
		samples = samples[n:]
		if m.binLen == WaveformBinSamples {
			m.binLen = 0
			m.emitBin(m.bin[:], emit)
		}
	}
}

func (m *waveformMeter) emitBin(bin []int16, emit func(bar float32, stats atvv.PCMStats, levelDB float32)) {
	stats := atvv.ComputePCMStats(bin)
	levelDB := atvv.VoiceLevelDB(stats.RMS, stats.Peak)
	raw := atvv.NormalizeVoiceLevel(stats.RMS, stats.Peak)
	bar := atvv.SmoothVoiceLevel(m.envLevel, raw)
	m.envLevel = bar
	if emit != nil {
		emit(bar, stats, levelDB)
	}
}

// Controller orchestrates BLE ATVV voice streaming, battery/DIS telemetry,
// CoreAudio output, HID gesture actions, and persistent storage.
type Controller struct {
	bleMgr ble.Manager
	host   macos.Host
	store  *store.Store
	opts   Options

	mu          sync.Mutex
	hidMu       sync.Mutex
	waveMu      sync.Mutex // leaf mutex protecting waveState for zero-alloc 60fps UI reads
	waveState   WaveformTelemetry
	rootCtx     context.Context
	rootCancel  context.CancelFunc
	wg          sync.WaitGroup
	started     bool
	closed      bool
	generation  uint64
	recovery    *RecoveryBudget
	rejectedIDs map[string]bool

	// Active handles (released outside c.mu).
	stateSubCloser io.Closer
	hidMonitor     macos.HIDMonitor
	scanHandle     ble.ScanHandle
	scanTimer      *time.Timer
	initTimer      *time.Timer
	reconnectTimer *time.Timer
	activeDev      *activeDeviceState
	playbackCancel context.CancelFunc

	// Audio & ATVV session state (protected by c.mu).
	audioConfiguredUID   string
	decoder              *atvv.IMAADPCMDecoder
	accumulator          *atvv.FrameAccumulator
	meter                waveformMeter
	pendingSync          *syncReset
	voiceSessionID       byte
	voiceStartedAt       time.Time
	lastAudioBroadcastAt time.Time
	voiceTickCancel      context.CancelFunc
	cancelledOpenAt      time.Time
	lastStopAt           time.Time
	recordingSamples     []int16
	fnTap                *fnTapState
	heldSoftwareKey      string

	// Permission watcher wake signal (buffered 1, non-blocking).
	permWatchWake chan struct{}

	// HID gesture recognizer, held-action tracker & stateful App Switcher session.
	gestures          *atvv.GestureRecognizer
	appSwitcher       *appSwitcherSession
	activeHeldActions map[atvv.RemoteButton]store.ActionPreset
	activeHeldGen     map[atvv.RemoteButton]uint64
	nextHeldGen       uint64

	// Snapshot backing state (protected by c.mu).
	snap          Snapshot
	discoveredMap map[string]DiscoveredDevice
	nextSubID     uint64
	subscribers   []subscriberEntry
}

// NewController creates a Controller wiring together BLE, macOS host services, and persistent store.
func NewController(mgr ble.Manager, host macos.Host, st *store.Store, opts ...Options) *Controller {
	o := mergeOptions(opts)
	c := &Controller{
		bleMgr:        mgr,
		host:          host,
		store:         st,
		opts:          o,
		recovery:      NewRecoveryBudget(o.Now),
		rejectedIDs:   make(map[string]bool),
		decoder:       atvv.NewIMAADPCMDecoder(false),
		accumulator:   atvv.NewFrameAccumulator(atvv.DefaultFrameSize),
		discoveredMap:     make(map[string]DiscoveredDevice),
		permWatchWake:     make(chan struct{}, 1),
		activeHeldActions: make(map[atvv.RemoteButton]store.ActionPreset),
		activeHeldGen:     make(map[atvv.RemoteButton]uint64),
		waveState: WaveformTelemetry{
			LevelDB: voiceSilenceDB,
		},
		snap: Snapshot{
			AdapterState:  ble.AdapterUnknown,
			Phase:         PhaseStopped,
			StatusMessage: "Stopped",
			VoiceDB:       voiceSilenceDB,
			Waveform:      make([]float32, WaveformBars),
			ActiveButtons: make(map[atvv.RemoteButton]bool),
			Settings:      store.DefaultSettings(),
			Stats:         store.DefaultStats(),
			Recordings:    []store.RecordingManifest{},
			Logs:          []LogEntry{},
		},
	}

	if st != nil {
		c.snap.Settings = st.Settings()
		c.snap.Stats = st.StatsAt(o.Now())
		if recs, err := st.Recordings().List(); err == nil {
			c.snap.Recordings = recs
		}
	}

	c.gestures = atvv.NewGestureRecognizer(c.buildGestureConfigLocked(), o.GestureScheduler, c.handleGestureEvent)
	c.appSwitcher = newAppSwitcherSession(host, o.GestureScheduler, func(btn atvv.RemoteButton) {
		c.recordButtonPressStat(btn, "app_switcher")
	}, c.onAppSwitcherHostError)
	return c
}

// WaveformTelemetry returns a fixed-size value snapshot of the live or frozen voice waveform.
// It locks only the dedicated leaf mutex (never contending with c.mu) and performs zero heap allocations.
func (c *Controller) WaveformTelemetry() WaveformTelemetry {
	c.waveMu.Lock()
	wt := c.waveState
	c.waveMu.Unlock()
	return wt
}

// Snapshot returns a thread-safe deep copy of the current bridge state.
func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

// Subscribe registers fn to receive Snapshot updates and returns an unsubscribe function.
func (c *Controller) Subscribe(fn func(Snapshot)) func() {
	if fn == nil {
		return func() {}
	}
	c.mu.Lock()
	c.nextSubID++
	id := c.nextSubID
	c.subscribers = append(c.subscribers, subscriberEntry{id: id, fn: fn})
	c.mu.Unlock()

	return func() {
		c.mu.Lock()
		for i, sub := range c.subscribers {
			if sub.id == id {
				c.subscribers = append(c.subscribers[:i], c.subscribers[i+1:]...)
				break
			}
		}
		c.mu.Unlock()
	}
}

// Start initializes BLE state monitoring, audio output devices, permissions, HID monitoring,
// and begins 3-stage remote discovery if Bluetooth is powered on.
func (c *Controller) Start() {
	c.mu.Lock()
	if c.started || c.closed {
		c.mu.Unlock()
		return
	}
	c.started = true
	rootCtx, rootCancel := context.WithCancel(context.Background())
	c.rootCtx, c.rootCancel = rootCtx, rootCancel
	c.appendLogLocked("info", "system", "Bridge controller starting")
	c.mu.Unlock()

	// Query initial permissions and audio output devices before starting HID.
	c.updatePermissionsFromHost()
	c.RefreshOutputDevices()

	// Apply kernel-level Voice key mapping BEFORE opening the HID monitor (fail-closed:
	// ordinary keys are NOT neutralized until HID is active and Accessibility is granted),
	// then start HID monitor; if HID starts, re-sync immediately to activate effectiveCustom.
	c.syncVoiceKeyMapping()
	c.startHIDMonitor()

	if c.host != nil && c.opts.PermissionPollInterval > 0 {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.runPermissionWatcher(rootCtx)
		}()
	}

	// Wire BLE adapter state changes.
	if c.bleMgr == nil {
		c.mu.Lock()
		c.snap.AdapterState = ble.AdapterUnsupported
		c.snap.Phase = PhaseBluetoothUnavailable
		c.snap.StatusMessage = "Bluetooth manager unavailable"
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return
	}

	subCloser := c.bleMgr.OnStateChange(c.onAdapterStateChange)
	initialState := c.bleMgr.State()

	c.mu.Lock()
	c.stateSubCloser = subCloser
	c.mu.Unlock()

	c.onAdapterStateChange(initialState)
}

// Close shuts down BLE connections, scans, HID monitoring, audio playback, and waits for goroutines.
func (c *Controller) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.generation++
	cancel := c.rootCancel
	stateCloser := c.stateSubCloser
	c.stateSubCloser = nil
	hidMon := c.hidMonitor
	c.hidMonitor = nil
	scanH := c.stopScanLocked()
	stopGoTimer(&c.initTimer)
	stopGoTimer(&c.reconnectTimer)
	if c.voiceTickCancel != nil {
		c.voiceTickCancel()
		c.voiceTickCancel = nil
	}
	if c.playbackCancel != nil {
		c.playbackCancel()
		c.playbackCancel = nil
	}
	devState := c.detachDeviceLocked()
	c.snap.Phase = PhaseStopped
	c.snap.StatusMessage = "Stopped"
	c.snap.VoiceStreaming = false
	c.snap.VoiceWarning = ""
	c.snap.HIDActive = false
	c.snap.PlayingRecordingID = ""
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if hidMon != nil {
		_ = hidMon.Close()
	}
	c.resetGesturesAndReleaseHeldInputs()
	c.cancelAppSwitcher()
	if scanH != nil {
		_ = scanH.Close()
	}
	if devState != nil {
		devState.closeHandles()
	}
	if stateCloser != nil {
		_ = stateCloser.Close()
	}
	if c.host != nil {
		c.host.StopAudio()
	}
	c.wg.Wait()
	if c.host != nil {
		_ = c.host.ClearVoiceKeyMapping(atvv.XiaomiVendorID, atvv.XiaomiProductID)
	}
}

// StartScan initiates manual 3-stage peripheral discovery (cached, system-connected, and 20s active BLE scan)
// without forcing automatic connection, populating Snapshot.Discovered with admission decisions.
func (c *Controller) StartScan() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.bleMgr == nil || c.snap.AdapterState != ble.AdapterPoweredOn {
		c.snap.LastError = "Bluetooth is not powered on"
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return
	}
	stopGoTimer(&c.reconnectTimer)
	oldScan := c.stopScanLocked()
	c.generation++
	gen := c.generation
	if c.activeDev == nil {
		c.snap.Phase = PhaseScanning
		c.snap.StatusMessage = "Scanning for Xiaomi remotes..."
	}
	c.snap.LastError = ""
	c.appendLogLocked("info", "ble", "Manual BLE scan started")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if oldScan != nil {
		_ = oldScan.Close()
	}
	broadcast(snap, subs)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.runDiscovery(gen, false)
	}()
}

// StopScan halts any active BLE scan.
func (c *Controller) StopScan() {
	c.mu.Lock()
	scanH := c.stopScanLocked()
	if c.snap.Phase == PhaseScanning {
		c.snap.Phase = PhaseStopped
		c.snap.StatusMessage = "Scan stopped"
	}
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if scanH != nil {
		_ = scanH.Close()
	}
	broadcast(snap, subs)
}

// Connect initiates a direct connection to the given BLE peripheral ID.
func (c *Controller) Connect(deviceID string) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.bleMgr == nil || c.snap.AdapterState != ble.AdapterPoweredOn {
		c.snap.LastError = "Bluetooth is not powered on"
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return
	}
	if c.rejectedIDs[deviceID] {
		c.snap.LastError = "Device rejected as unsupported foreign ATVV product"
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return
	}
	stopGoTimer(&c.reconnectTimer)
	stopGoTimer(&c.initTimer)
	oldScan := c.stopScanLocked()
	oldDev := c.detachDeviceLocked()
	c.generation++
	gen := c.generation
	c.snap.Phase = PhaseConnecting
	c.snap.StatusMessage = "Connecting to remote..."
	c.snap.LastError = ""
	c.appendLogLocked("info", "ble", "Connecting to selected remote")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if oldScan != nil {
		_ = oldScan.Close()
	}
	if oldDev != nil {
		oldDev.closeHandles()
		c.resetGesturesAndReleaseHeldInputs()
		c.cancelAppSwitcher()
	}
	broadcast(snap, subs)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.connectPeripheral(gen, deviceID, false)
	}()
}

// Disconnect closes the active remote connection and cancels pending automatic reconnects.
func (c *Controller) Disconnect() {
	c.mu.Lock()
	c.generation++
	stopGoTimer(&c.reconnectTimer)
	stopGoTimer(&c.initTimer)
	oldScan := c.stopScanLocked()
	oldDev := c.detachDeviceLocked()
	c.snap.Phase = PhaseStopped
	c.snap.StatusMessage = "Disconnected"
	c.snap.LastError = ""
	c.appendLogLocked("info", "ble", "Disconnected by user")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if oldScan != nil {
		_ = oldScan.Close()
	}
	if oldDev != nil {
		oldDev.closeHandles()
	}
	c.resetGesturesAndReleaseHeldInputs()
	c.cancelAppSwitcher()
	broadcast(snap, subs)
}

// ReconnectNow resets manual recovery counters and triggers immediate 3-stage auto-discovery & connect.
func (c *Controller) ReconnectNow() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.bleMgr == nil || c.snap.AdapterState != ble.AdapterPoweredOn {
		c.snap.Phase = PhaseBluetoothUnavailable
		c.snap.StatusMessage = "Bluetooth is unavailable"
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return
	}
	c.recovery.ResetManual()
	stopGoTimer(&c.reconnectTimer)
	stopGoTimer(&c.initTimer)
	oldScan := c.stopScanLocked()
	oldDev := c.detachDeviceLocked()
	c.generation++
	gen := c.generation
	c.snap.Phase = PhaseScanning
	c.snap.StatusMessage = "Searching for Xiaomi remote..."
	c.snap.LastError = ""
	c.appendLogLocked("info", "ble", "Manual reconnect triggered")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if oldScan != nil {
		_ = oldScan.Close()
	}
	if oldDev != nil {
		oldDev.closeHandles()
		c.resetGesturesAndReleaseHeldInputs()
		c.cancelAppSwitcher()
	}
	broadcast(snap, subs)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.runDiscovery(gen, true)
	}()
}

// RequestMicOpen writes ATVV MIC_OPEN to the connected ready remote.
func (c *Controller) RequestMicOpen() error {
	c.mu.Lock()
	if c.activeDev == nil || c.snap.Phase != PhaseReady || c.snap.ConnectedDevice == nil {
		c.mu.Unlock()
		return errors.New("bridge: remote not ready")
	}
	dev := c.activeDev.dev
	withResp := c.activeDev.transmitWithResp
	caps := c.snap.ConnectedDevice.Capabilities
	c.mu.Unlock()

	pkt := atvv.BuildMicOpen(caps.Version, caps.SelectedCodec)
	ctx, cancel := context.WithTimeout(c.effectiveRootCtx(), 2*time.Second)
	defer cancel()
	if err := dev.WriteCharacteristic(ctx, atvv.ServiceATVV, atvv.CharTransmit, pkt, withResp); err != nil {
		c.logError("atvv", fmt.Sprintf("MIC_OPEN write failed: %v", err))
		return err
	}
	c.logInfo("atvv", "Sent MIC_OPEN")
	return nil
}

// RequestMicClose writes ATVV MIC_CLOSE to the connected remote and stops any active voice session.
func (c *Controller) RequestMicClose() error {
	c.mu.Lock()
	if c.activeDev == nil || c.snap.ConnectedDevice == nil {
		c.mu.Unlock()
		return errors.New("bridge: no connected remote")
	}
	dev := c.activeDev.dev
	withResp := c.activeDev.transmitWithResp
	caps := c.snap.ConnectedDevice.Capabilities
	sessionID := c.voiceSessionID
	wasStreaming := c.snap.VoiceStreaming
	if !wasStreaming {
		c.cancelledOpenAt = c.opts.Now()
	}
	c.mu.Unlock()

	if wasStreaming {
		c.stopVoiceStreaming("host_close")
	}

	pkt := atvv.BuildMicClose(caps.Version, sessionID)
	ctx, cancel := context.WithTimeout(c.effectiveRootCtx(), 2*time.Second)
	defer cancel()
	if err := dev.WriteCharacteristic(ctx, atvv.ServiceATVV, atvv.CharTransmit, pkt, withResp); err != nil {
		c.logError("atvv", fmt.Sprintf("MIC_CLOSE write failed: %v", err))
		return err
	}
	c.logInfo("atvv", "Sent MIC_CLOSE")
	return nil
}

// SelectOutputDevice selects and configures the CoreAudio output device UID ("" disables output).
func (c *Controller) SelectOutputDevice(uid string) error {
	uid = strings.TrimSpace(uid)
	if c.store != nil {
		if cfg, err := c.store.UpdateSettings(func(s *store.Settings) {
			s.OutputDeviceUID = uid
		}); err == nil {
			c.mu.Lock()
			c.snap.Settings = cfg
			c.mu.Unlock()
		}
	} else {
		c.mu.Lock()
		c.snap.Settings.OutputDeviceUID = uid
		c.mu.Unlock()
	}

	if c.host == nil {
		c.broadcastNow()
		return nil
	}

	if uid == "" {
		c.host.StopAudio()
		c.mu.Lock()
		c.audioConfiguredUID = ""
		c.snap.AudioStats = c.host.AudioStats()
		c.appendLogLocked("info", "audio", "Audio output disabled")
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return nil
	}

	c.mu.Lock()
	vol := c.snap.Settings.OutputVolumePercent
	c.mu.Unlock()

	if err := c.host.ConfigureAudioOutput(uid, atvv.SampleRate16k); err != nil {
		c.mu.Lock()
		c.snap.LastError = fmt.Sprintf("Audio output configuration failed: %v", err)
		c.appendLogLocked("error", "audio", c.snap.LastError)
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return err
	}
	c.host.SetOutputVolumePercent(vol)

	c.mu.Lock()
	c.audioConfiguredUID = uid
	c.snap.AudioStats = c.host.AudioStats()
	c.snap.LastError = ""
	c.appendLogLocked("info", "audio", fmt.Sprintf("Configured audio output device (%s)", uid))
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
	return nil
}

// SetOutputVolume sets the software output gain percentage (clamped 0..1000).
func (c *Controller) SetOutputVolume(percent int) {
	if percent < 0 {
		percent = 0
	} else if percent > 1000 {
		percent = 1000
	}

	if c.store != nil {
		if cfg, err := c.store.UpdateSettings(func(s *store.Settings) {
			s.OutputVolumePercent = percent
		}); err == nil {
			c.mu.Lock()
			c.snap.Settings = cfg
			c.mu.Unlock()
		}
	} else {
		c.mu.Lock()
		c.snap.Settings.OutputVolumePercent = percent
		c.mu.Unlock()
	}

	if c.host != nil {
		c.host.SetOutputVolumePercent(percent)
		c.mu.Lock()
		c.snap.AudioStats = c.host.AudioStats()
		c.mu.Unlock()
	}
	c.broadcastNow()
}

// RefreshOutputDevices re-queries macOS CoreAudio output devices and auto-binds the selected or virtual mic device.
func (c *Controller) RefreshOutputDevices() {
	if c.host == nil {
		return
	}
	devices := c.host.ListOutputDevices()
	hasVirtual := false
	firstVirtualUID := ""
	selectedExists := false

	c.mu.Lock()
	selectedUID := c.snap.Settings.OutputDeviceUID
	c.mu.Unlock()

	for _, d := range devices {
		if d.IsVirtualMic {
			hasVirtual = true
			if firstVirtualUID == "" {
				firstVirtualUID = d.UID
			}
		}
		if selectedUID != "" && d.UID == selectedUID {
			selectedExists = true
		}
	}

	c.mu.Lock()
	c.snap.OutputDevices = devices
	c.snap.HasVirtualMic = hasVirtual
	c.snap.AudioStats = c.host.AudioStats()
	configured := c.audioConfiguredUID
	c.mu.Unlock()

	if selectedUID == "" && firstVirtualUID != "" {
		_ = c.SelectOutputDevice(firstVirtualUID)
		return
	}
	if selectedExists && configured != selectedUID {
		_ = c.SelectOutputDevice(selectedUID)
		return
	}
	c.broadcastNow()
}

// PlayTestTone plays a 1.0s 440 Hz sine wave on the selected audio output device when idle.
func (c *Controller) PlayTestTone() error {
	if c.host == nil {
		return errors.New("bridge: host audio unavailable")
	}
	c.mu.Lock()
	if c.snap.VoiceStreaming {
		c.mu.Unlock()
		return errors.New("bridge: cannot play test tone during active voice stream")
	}
	uid := c.snap.Settings.OutputDeviceUID
	configured := c.audioConfiguredUID
	vol := c.snap.Settings.OutputVolumePercent
	c.mu.Unlock()

	if uid == "" {
		return errors.New("bridge: no audio output device selected")
	}
	if configured != uid {
		if err := c.host.ConfigureAudioOutput(uid, atvv.SampleRate16k); err != nil {
			return err
		}
		c.host.SetOutputVolumePercent(vol)
		c.mu.Lock()
		c.audioConfiguredUID = uid
		c.mu.Unlock()
	}

	tone := atvv.GenerateTestTone440Hz()
	if err := c.host.WritePCM16(atvv.Int16ToLEBytes(tone)); err != nil {
		return err
	}

	c.mu.Lock()
	c.snap.AudioStats = c.host.AudioStats()
	c.appendLogLocked("info", "audio", "Played 440 Hz test tone")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
	return nil
}

// RefreshPermissions queries macOS Bluetooth, Input Monitoring, and Accessibility permissions,
// retries HID monitoring if needed, and re-syncs HID key mappings whenever permission state changes.
func (c *Controller) RefreshPermissions() {
	c.refreshPermissions(true)
}

func (c *Controller) refreshPermissions(forceHIDRetry bool) {
	perms, ok := c.queryPermissions()
	if !ok {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	prev := c.snap.Permissions
	changed := perms != prev
	c.snap.Permissions = perms
	var snap Snapshot
	var subs []func(Snapshot)
	if forceHIDRetry || changed {
		snap, subs = c.prepareBroadcastLocked()
	}
	c.mu.Unlock()

	if forceHIDRetry || changed {
		broadcast(snap, subs)
	}
	if !isPermissionGranted(perms.Accessibility) {
		c.resetGesturesAndReleaseHeldInputs()
		c.cancelAppSwitcher()
	}

	hidStarted := c.ensureHIDMonitor(forceHIDRetry)
	if !hidStarted && changed {
		c.syncVoiceKeyMapping()
	}
	c.wakePermissionWatcher()
}

func (c *Controller) updatePermissionsFromHost() bool {
	perms, ok := c.queryPermissions()
	if !ok {
		return false
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	changed := perms != c.snap.Permissions
	c.snap.Permissions = perms
	var snap Snapshot
	var subs []func(Snapshot)
	if changed {
		snap, subs = c.prepareBroadcastLocked()
	}
	c.mu.Unlock()
	if changed {
		broadcast(snap, subs)
	}
	if !isPermissionGranted(perms.Accessibility) {
		c.resetGesturesAndReleaseHeldInputs()
		c.cancelAppSwitcher()
	}
	c.wakePermissionWatcher()
	return changed
}

func (c *Controller) wakePermissionWatcher() {
	if c.permWatchWake == nil {
		return
	}
	select {
	case c.permWatchWake <- struct{}{}:
	default:
	}
}

func (c *Controller) shouldPollPermissions() (shouldPoll, closed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false, true
	}
	return c.snap.Settings.CustomMappingEnabled &&
		(!c.snap.HIDActive || !isPermissionGranted(c.snap.Permissions.Accessibility)), false
}

func (c *Controller) runPermissionWatcher(ctx context.Context) {
	for {
		shouldPoll, closed := c.shouldPollPermissions()
		if closed {
			return
		}
		if !shouldPoll {
			// Park with zero timer wakeups when all required permissions are granted
			// and HID is active (or custom mapping is disabled).
			select {
			case <-ctx.Done():
				return
			case <-c.permWatchWake:
				continue
			}
		}

		timer := time.NewTimer(c.opts.PermissionPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-c.permWatchWake:
			timer.Stop()
			continue
		case <-timer.C:
		}

		shouldPoll, closed = c.shouldPollPermissions()
		if closed {
			return
		}
		if shouldPoll {
			c.refreshPermissions(false)
		}
	}
}

func isPermissionGranted(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "granted")
}

func (c *Controller) queryPermissions() (macos.PermissionStatus, bool) {
	if c.host == nil {
		return macos.PermissionStatus{}, false
	}
	return c.host.CheckPermissions(), true
}

// OpenSystemSettings opens the requested macOS System Settings privacy pane.
func (c *Controller) OpenSystemSettings(pane string) error {
	if c.host == nil {
		return errors.New("bridge: macos host unavailable")
	}
	return c.host.OpenSystemSettings(pane)
}

// UpdateSettings updates persistent settings, refreshes gesture timings and volume, and broadcasts Snapshot.
func (c *Controller) UpdateSettings(fn func(*store.Settings)) {
	var updated store.Settings
	if c.store != nil {
		var err error
		updated, err = c.store.UpdateSettings(fn)
		if err != nil {
			c.logError("system", fmt.Sprintf("Failed to persist settings: %v", err))
			return
		}
	} else {
		c.mu.Lock()
		next := c.snap.Settings.Clone()
		if fn != nil {
			fn(&next)
		}
		next.Sanitize()
		updated = next
		c.mu.Unlock()
	}

	c.mu.Lock()
	prev := c.snap.Settings
	c.snap.Settings = updated
	gCfg := c.buildGestureConfigLocked()
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	mappingResetNeeded := !updated.CustomMappingEnabled ||
		!maps.Equal(prev.ButtonMappings, updated.ButtonMappings) ||
		prev.DoubleClickMs != updated.DoubleClickMs ||
		prev.LongPressMs != updated.LongPressMs
	if mappingResetNeeded {
		c.resetGesturesAndReleaseHeldInputs()
		c.cancelAppSwitcher()
	}
	c.gestures.UpdateConfig(gCfg)
	if c.host != nil && updated.OutputVolumePercent != prev.OutputVolumePercent {
		c.host.SetOutputVolumePercent(updated.OutputVolumePercent)
	}
	broadcast(snap, subs)
	hidStarted := false
	if !prev.CustomMappingEnabled && updated.CustomMappingEnabled {
		c.updatePermissionsFromHost()
		hidStarted = c.ensureHIDMonitor(false)
		c.wakePermissionWatcher()
	}
	if !hidStarted && voiceKeyMappingChanged(prev, updated) {
		c.syncVoiceKeyMapping()
	}
}

// RestoreDefaultMappings resets all remote button mappings and gesture speeds to factory defaults.
func (c *Controller) RestoreDefaultMappings() {
	var updated store.Settings
	if c.store != nil {
		var err error
		updated, err = c.store.RestoreDefaultMappings()
		if err != nil {
			c.logError("system", fmt.Sprintf("Failed to restore defaults: %v", err))
			return
		}
	} else {
		c.mu.Lock()
		next := c.snap.Settings.Clone()
		next.ButtonMappings = store.DefaultButtonMappings()
		next.DoubleClickMs = 300
		next.LongPressMs = 550
		updated = next
		c.mu.Unlock()
	}

	c.mu.Lock()
	c.snap.Settings = updated
	gCfg := c.buildGestureConfigLocked()
	c.appendLogLocked("info", "hid", "Restored default button mappings")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	c.resetGesturesAndReleaseHeldInputs()
	c.gestures.UpdateConfig(gCfg)
	c.cancelAppSwitcher()
	broadcast(snap, subs)
}

// ExportConfig returns the current settings serialized as a versioned JSON backup.
func (c *Controller) ExportConfig() ([]byte, error) {
	if c.store != nil {
		return c.store.ExportSettingsJSON()
	}
	c.mu.Lock()
	cur := c.snap.Settings.Clone()
	c.mu.Unlock()
	return store.ExportSettingsJSON(cur)
}

// ImportConfig validates and applies settings from a JSON backup, returning an ImportReport.
func (c *Controller) ImportConfig(raw []byte) (store.ImportReport, error) {
	var (
		updated store.Settings
		rep     store.ImportReport
		err     error
	)
	if c.store != nil {
		rep, err = c.store.ImportSettingsJSON(raw)
		if err != nil {
			return store.ImportReport{}, err
		}
		updated = c.store.Settings()
	} else {
		c.mu.Lock()
		cur := c.snap.Settings.Clone()
		c.mu.Unlock()
		updated, rep, err = store.ImportSettingsJSON(cur, raw)
		if err != nil {
			return store.ImportReport{}, err
		}
	}

	c.mu.Lock()
	prev := c.snap.Settings
	c.snap.Settings = updated
	gCfg := c.buildGestureConfigLocked()
	c.appendLogLocked("info", "system", fmt.Sprintf("Imported configuration (%d fields, %d rejected)", len(rep.ImportedFields), len(rep.Rejected)))
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	c.resetGesturesAndReleaseHeldInputs()
	c.gestures.UpdateConfig(gCfg)
	c.cancelAppSwitcher()
	if c.host != nil {
		c.host.SetOutputVolumePercent(updated.OutputVolumePercent)
	}
	broadcast(snap, subs)
	hidStarted := false
	if !prev.CustomMappingEnabled && updated.CustomMappingEnabled {
		c.updatePermissionsFromHost()
		hidStarted = c.ensureHIDMonitor(false)
		c.wakePermissionWatcher()
	}
	if !hidStarted && voiceKeyMappingChanged(prev, updated) {
		c.syncVoiceKeyMapping()
	}
	return rep, nil
}

// PlayRecording streams a saved WAV recording to the configured macOS audio output device.
func (c *Controller) PlayRecording(id string) error {
	if c.store == nil {
		return errors.New("bridge: recording store unavailable")
	}
	if c.host == nil {
		return errors.New("bridge: host audio unavailable")
	}

	pcm, _, err := c.store.Recordings().ReadPCM(id)
	if err != nil {
		return err
	}

	c.StopRecordingPlayback()

	c.mu.Lock()
	if c.snap.VoiceStreaming {
		c.mu.Unlock()
		return errors.New("bridge: cannot play recording while voice streaming")
	}
	uid := c.snap.Settings.OutputDeviceUID
	configured := c.audioConfiguredUID
	vol := c.snap.Settings.OutputVolumePercent
	c.mu.Unlock()

	if uid == "" {
		return errors.New("bridge: no audio output device selected")
	}
	if configured != uid {
		if err := c.host.ConfigureAudioOutput(uid, atvv.SampleRate16k); err != nil {
			return err
		}
		c.host.SetOutputVolumePercent(vol)
		c.mu.Lock()
		c.audioConfiguredUID = uid
		c.mu.Unlock()
	}

	playCtx, playCancel := context.WithCancel(c.effectiveRootCtx())
	c.mu.Lock()
	c.playbackCancel = playCancel
	c.snap.PlayingRecordingID = id
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			playCancel()
			c.mu.Lock()
			if c.snap.PlayingRecordingID == id {
				c.snap.PlayingRecordingID = ""
				c.playbackCancel = nil
				if c.host != nil {
					c.snap.AudioStats = c.host.AudioStats()
				}
				s, subs := c.prepareBroadcastLocked()
				c.mu.Unlock()
				broadcast(s, subs)
			} else {
				c.mu.Unlock()
			}
		}()

		const chunkSamples = 1600 // 100ms chunks at 16 kHz
		for offset := 0; offset < len(pcm); offset += chunkSamples {
			if playCtx.Err() != nil {
				return
			}
			end := offset + chunkSamples
			if end > len(pcm) {
				end = len(pcm)
			}
			if err := c.host.WritePCM16(atvv.Int16ToLEBytes(pcm[offset:end])); err != nil {
				return
			}
		}
		_ = c.host.DrainAudio(playCtx, 2000)
	}()

	return nil
}

// StopRecordingPlayback cancels any in-progress WAV recording playback.
func (c *Controller) StopRecordingPlayback() {
	c.mu.Lock()
	cancel := c.playbackCancel
	c.playbackCancel = nil
	changed := c.snap.PlayingRecordingID != ""
	c.snap.PlayingRecordingID = ""
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if changed {
		broadcast(snap, subs)
	}
}

// DeleteRecording deletes a saved WAV recording from disk and refreshes Snapshot.Recordings.
func (c *Controller) DeleteRecording(id string) error {
	if c.store == nil {
		return errors.New("bridge: recording store unavailable")
	}
	c.mu.Lock()
	playingThis := c.snap.PlayingRecordingID == id
	c.mu.Unlock()
	if playingThis {
		c.StopRecordingPlayback()
	}

	if err := c.store.Recordings().Delete(id); err != nil {
		return err
	}
	recs, _ := c.store.Recordings().List()

	c.mu.Lock()
	c.snap.Recordings = recs
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
	return nil
}

// ClearLogs empties the bounded in-memory log ring buffer.
func (c *Controller) ClearLogs() {
	c.mu.Lock()
	c.snap.Logs = []LogEntry{}
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

// ---------------------------------------------------------------------------
// Internal BLE Lifecycle, Discovery, ATVV Handshake, and Telemetry
// ---------------------------------------------------------------------------

func (c *Controller) onAdapterStateChange(state ble.AdapterState) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	perms, hasPerms := c.queryPermissions()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if hasPerms {
		c.snap.Permissions = perms
	}
	prev := c.snap.AdapterState
	c.snap.AdapterState = state

	if state != ble.AdapterPoweredOn {
		c.generation++
		stopGoTimer(&c.reconnectTimer)
		stopGoTimer(&c.initTimer)
		oldScan := c.stopScanLocked()
		oldDev := c.detachDeviceLocked()
		c.snap.Phase = PhaseBluetoothUnavailable
		c.snap.StatusMessage = fmt.Sprintf("Bluetooth %s", state)
		c.appendLogLocked("warn", "ble", fmt.Sprintf("Adapter state changed: %s", state))
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()

		if oldScan != nil {
			_ = oldScan.Close()
		}
		if oldDev != nil {
			oldDev.closeHandles()
		}
		c.resetGesturesAndReleaseHeldInputs()
		c.cancelAppSwitcher()
		broadcast(snap, subs)
		return
	}

	if prev != ble.AdapterPoweredOn && c.activeDev == nil {
		c.generation++
		gen := c.generation
		c.snap.Phase = PhaseScanning
		c.snap.StatusMessage = "Bluetooth ready, searching for remote..."
		c.appendLogLocked("info", "ble", "Bluetooth powered on; starting 3-stage discovery")
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()

		broadcast(snap, subs)
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.runDiscovery(gen, true)
		}()
		return
	}

	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) runDiscovery(gen uint64, autoConnect bool) {
	if !c.isGenActive(gen) || c.bleMgr == nil {
		return
	}

	c.mu.Lock()
	targetID := strings.TrimSpace(c.snap.Settings.TargetRemoteID)
	knownIDs := c.knownIDSetLocked()
	bypassCached := c.recovery.BypassCachedTarget()
	c.mu.Unlock()

	// Stage 1: Retrieve cached target peripheral.
	if targetID != "" && !bypassCached {
		cached := c.bleMgr.RetrievePeripherals([]string{targetID})
		for _, d := range cached {
			if !c.isGenActive(gen) {
				return
			}
			adm := c.recordDiscovered(d.ID, d.Name, "", 0, nil, true, "cached", targetID, knownIDs)
			if autoConnect && adm.Accepted {
				c.logInfo("ble", "Found cached target peripheral (Stage 1)")
				c.connectPeripheral(gen, d.ID, true)
				return
			}
		}
	}

	// Stage 2: Retrieve system-connected peripherals advertising ServiceATVV.
	connected := c.bleMgr.RetrieveConnected([]string{atvv.ServiceATVV})
	for _, d := range connected {
		if !c.isGenActive(gen) {
			return
		}
		if c.isRejected(d.ID) {
			continue
		}
		adm := c.recordDiscovered(d.ID, d.Name, "", 0, []string{atvv.ServiceATVV}, true, "connected", targetID, knownIDs)
		if autoConnect && adm.Accepted {
			c.logInfo("ble", "Found system-connected ATVV peripheral (Stage 2)")
			c.connectPeripheral(gen, d.ID, false)
			return
		}
	}

	// Stage 3: Active BLE scan (20s window).
	if !c.isGenActive(gen) {
		return
	}

	var matchedOnce sync.Once
	handle, err := c.bleMgr.StartScan(func(adv ble.Advertisement) {
		if !c.isGenActive(gen) {
			return
		}
		c.mu.Lock()
		tID := strings.TrimSpace(c.snap.Settings.TargetRemoteID)
		kIDs := c.knownIDSetLocked()
		c.mu.Unlock()

		in := atvv.AdmissionInput{
			DeviceID:       adv.ID,
			AdvertisedName: adv.LocalName,
			PeripheralName: adv.Name,
			TargetID:       tID,
			KnownIDs:       kIDs,
			ServiceUUIDs:   adv.ServiceUUIDs,
		}
		if !atvv.ShouldInspectScanAdvertisement(in) {
			return
		}
		adm := c.recordDiscovered(adv.ID, adv.Name, adv.LocalName, adv.RSSI, adv.ServiceUUIDs, adv.Connectable, "scan", tID, kIDs)
		if autoConnect && adm.Accepted {
			matchedOnce.Do(func() {
				c.wg.Add(1)
				go func() {
					defer c.wg.Done()
					c.connectPeripheral(gen, adv.ID, false)
				}()
			})
		}
	})
	if err != nil {
		c.mu.Lock()
		if c.generation == gen && !c.closed {
			c.snap.Scanning = false
			c.snap.LastError = fmt.Sprintf("BLE scan failed: %v", err)
			c.appendLogLocked("error", "ble", c.snap.LastError)
			snap, subs := c.prepareBroadcastLocked()
			c.mu.Unlock()
			broadcast(snap, subs)
			if autoConnect {
				c.scheduleRecovery(gen, false)
			}
			return
		}
		c.mu.Unlock()
		return
	}

	c.mu.Lock()
	if c.generation != gen || c.closed {
		c.mu.Unlock()
		_ = handle.Close()
		return
	}
	c.scanHandle = handle
	c.snap.Scanning = true
	if c.activeDev == nil {
		c.snap.Phase = PhaseScanning
		c.snap.StatusMessage = "Scanning for Xiaomi remotes..."
	}
	c.scanTimer = time.AfterFunc(c.opts.ScanWindow, func() {
		c.onScanTimeout(gen, autoConnect)
	})
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) onScanTimeout(gen uint64, autoConnect bool) {
	c.mu.Lock()
	if c.closed || c.generation != gen {
		c.mu.Unlock()
		return
	}
	scanH := c.stopScanLocked()
	if c.activeDev == nil && c.snap.Phase == PhaseScanning {
		if autoConnect {
			c.snap.StatusMessage = "Scan window elapsed without finding remote"
		} else {
			c.snap.Phase = PhaseStopped
			c.snap.StatusMessage = "Scan complete"
		}
	}
	c.appendLogLocked("info", "ble", "BLE scan window ended")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if scanH != nil {
		_ = scanH.Close()
	}
	broadcast(snap, subs)

	if autoConnect {
		c.scheduleRecovery(gen, false)
	}
}

func (c *Controller) recordDiscovered(
	id, name, localName string,
	rssi int,
	serviceUUIDs []string,
	connectable bool,
	source string,
	targetID string,
	knownIDs map[string]bool,
) atvv.AdmissionResult {
	adm := atvv.AdmissionDecide(atvv.AdmissionInput{
		DeviceID:       id,
		AdvertisedName: localName,
		PeripheralName: name,
		TargetID:       targetID,
		KnownIDs:       knownIDs,
		ServiceUUIDs:   serviceUUIDs,
	})

	c.mu.Lock()
	if adm.ForeignProduct {
		c.rejectedIDs[id] = true
	}
	displayName := strings.TrimSpace(localName)
	if displayName == "" {
		displayName = strings.TrimSpace(name)
	}
	c.discoveredMap[id] = DiscoveredDevice{
		ID:           id,
		Name:         displayName,
		LocalName:    localName,
		RSSI:         rssi,
		ServiceUUIDs: append([]string(nil), serviceUUIDs...),
		Connectable:  connectable,
		Admission:    adm,
		Source:       source,
		LastSeen:     c.opts.Now(),
	}
	c.rebuildDiscoveredLocked()
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	broadcast(snap, subs)
	return adm
}

func (c *Controller) connectPeripheral(gen uint64, deviceID string, usedCachedTarget bool) {
	c.mu.Lock()
	if c.closed || c.generation != gen {
		c.mu.Unlock()
		return
	}
	scanH := c.stopScanLocked()
	c.snap.Phase = PhaseConnecting
	c.snap.StatusMessage = "Connecting to Xiaomi remote..."
	c.snap.LastError = ""
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if scanH != nil {
		_ = scanH.Close()
	}
	broadcast(snap, subs)

	connCtx, connCancel := context.WithTimeout(c.effectiveRootCtx(), c.opts.ConnectTimeout)
	defer connCancel()

	dev, err := c.bleMgr.Connect(connCtx, deviceID)
	if err != nil {
		c.mu.Lock()
		if c.closed || c.generation != gen {
			c.mu.Unlock()
			return
		}
		c.snap.LastError = fmt.Sprintf("Connect failed: %v", err)
		c.appendLogLocked("warn", "ble", c.snap.LastError)
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		c.scheduleRecovery(gen, usedCachedTarget)
		return
	}

	// Post-connect foreign product double-check (ref-spec §2.2).
	if atvv.IsForeignATVVProduct(dev.Name()) {
		_ = dev.Close()
		c.mu.Lock()
		c.rejectedIDs[dev.ID()] = true
		if c.generation == gen && !c.closed {
			c.snap.LastError = "Rejected foreign ATVV remote after connect"
			c.appendLogLocked("warn", "ble", c.snap.LastError)
			snap, subs := c.prepareBroadcastLocked()
			c.mu.Unlock()
			broadcast(snap, subs)
			c.scheduleRecovery(gen, usedCachedTarget)
			return
		}
		c.mu.Unlock()
		return
	}

	c.initializeDevice(gen, dev, usedCachedTarget)
}

func (c *Controller) initializeDevice(gen uint64, dev ble.Device, usedCachedTarget bool) {
	if !c.isGenActive(gen) {
		_ = dev.Close()
		return
	}
	perms, hasPerms := c.queryPermissions()

	c.mu.Lock()
	if c.closed || c.generation != gen {
		c.mu.Unlock()
		_ = dev.Close()
		return
	}
	if hasPerms {
		c.snap.Permissions = perms
	}
	devCtx, devCancel := context.WithCancel(c.effectiveRootCtxLocked())
	state := &activeDeviceState{
		dev:              dev,
		cancel:           devCancel,
		usedCachedTarget: usedCachedTarget,
	}
	c.activeDev = state
	c.snap.Phase = PhaseDiscovering
	c.snap.StatusMessage = "Discovering ATVV services..."
	c.snap.ConnectedDevice = &ConnectedRemoteInfo{
		ID:           dev.ID(),
		Name:         dev.Name(),
		Model:        atvv.ModelUnknown,
		BatteryLevel: -1,
		PowerState:   atvv.PowerUnknown,
		ConnectedAt:  c.opts.Now(),
	}
	c.decoder = atvv.NewIMAADPCMDecoder(false)
	c.accumulator = atvv.NewFrameAccumulator(atvv.DefaultFrameSize)
	c.pendingSync = nil
	c.initTimer = time.AfterFunc(c.opts.InitTimeout, func() {
		c.onInitTimeout(gen, usedCachedTarget)
	})
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)

	// Watch connection state drops.
	connCloser := dev.OnConnectionState(func(st ble.ConnectionState) {
		if st == ble.ConnectionDisconnected {
			c.onDeviceDisconnected(gen, usedCachedTarget)
		}
	})
	c.mu.Lock()
	if c.activeDev == state {
		state.connStateCloser = connCloser
	} else {
		c.mu.Unlock()
		_ = connCloser.Close()
		return
	}
	c.mu.Unlock()

	// Inspect GATT services & characteristics.
	services := dev.Services()
	var (
		hasTransmit      bool
		hasAudio         bool
		hasControl       bool
		transmitWithResp = true
		batLevelNotify   bool
		batStatusNotify  bool
	)

	for _, svc := range services {
		switch {
		case atvv.EqualUUID(svc.UUID, atvv.ServiceATVV):
			for _, ch := range svc.Characteristics {
				switch {
				case atvv.EqualUUID(ch.UUID, atvv.CharTransmit):
					hasTransmit = true
					if hasProperty(ch.Properties, "write_without_response", "writeWithoutResponse") {
						transmitWithResp = false
					}
				case atvv.EqualUUID(ch.UUID, atvv.CharAudio):
					hasAudio = true
				case atvv.EqualUUID(ch.UUID, atvv.CharControl):
					hasControl = true
				}
			}
		case atvv.EqualUUID(svc.UUID, atvv.ServiceBattery):
			for _, ch := range svc.Characteristics {
				switch {
				case atvv.EqualUUID(ch.UUID, atvv.CharBatteryLevel):
					state.hasBatteryLevel = true
					batLevelNotify = hasProperty(ch.Properties, "notify", "indicate")
				case atvv.EqualUUID(ch.UUID, atvv.CharBatteryLevelStatus):
					state.hasBatteryStatus = true
					batStatusNotify = hasProperty(ch.Properties, "notify", "indicate")
				}
			}
		case atvv.EqualUUID(svc.UUID, atvv.ServiceDeviceInfo):
			for _, ch := range svc.Characteristics {
				if atvv.EqualUUID(ch.UUID, atvv.CharModelNumber) {
					state.hasModelNumber = true
				}
			}
		}
	}

	if !hasTransmit || !hasAudio || !hasControl {
		c.failDeviceInit(gen, "ATVV service or required characteristics missing", usedCachedTarget)
		return
	}

	c.mu.Lock()
	if c.activeDev != state || c.generation != gen {
		c.mu.Unlock()
		return
	}
	state.transmitWithResp = transmitWithResp
	c.mu.Unlock()

	// Start consuming dev.Notifications(devCtx) BEFORE enabling notify / sending GET_CAPS
	// so no early CAPS_RESP or battery notification is ever lost.
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.consumeNotifications(gen, devCtx, dev)
	}()

	// Enable notifications on Audio (AB5E0003) and Control (AB5E0004).
	if err := dev.SetNotify(devCtx, atvv.ServiceATVV, atvv.CharAudio, true); err != nil {
		c.failDeviceInit(gen, fmt.Sprintf("Failed to subscribe Audio notify: %v", err), usedCachedTarget)
		return
	}
	if err := dev.SetNotify(devCtx, atvv.ServiceATVV, atvv.CharControl, true); err != nil {
		c.failDeviceInit(gen, fmt.Sprintf("Failed to subscribe Control notify: %v", err), usedCachedTarget)
		return
	}

	// Read optional DIS Model Number (2A24) to detect RC001 / RC003 / ARN9.
	if state.hasModelNumber {
		if data, err := dev.ReadCharacteristic(devCtx, atvv.ServiceDeviceInfo, atvv.CharModelNumber); err == nil {
			c.applyModelNumber(gen, string(data))
		}
	}

	// Read & subscribe optional Battery characteristics (2A19 / 2BED) with 5-minute poll fallback.
	pollNeeded := false
	if state.hasBatteryLevel {
		if data, err := dev.ReadCharacteristic(devCtx, atvv.ServiceBattery, atvv.CharBatteryLevel); err == nil {
			c.applyBatteryLevel(gen, data)
		}
		if batLevelNotify {
			if err := dev.SetNotify(devCtx, atvv.ServiceBattery, atvv.CharBatteryLevel, true); err != nil {
				pollNeeded = true
			}
		} else {
			pollNeeded = true
		}
	}
	if state.hasBatteryStatus {
		if data, err := dev.ReadCharacteristic(devCtx, atvv.ServiceBattery, atvv.CharBatteryLevelStatus); err == nil {
			c.applyBatteryStatus(gen, data)
		}
		if batStatusNotify {
			if err := dev.SetNotify(devCtx, atvv.ServiceBattery, atvv.CharBatteryLevelStatus, true); err != nil {
				pollNeeded = true
			}
		} else {
			pollNeeded = true
		}
	}
	if pollNeeded {
		state.batteryPollNeeded = true
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.pollBatteryLoop(gen, devCtx, dev, state.hasBatteryLevel, state.hasBatteryStatus)
		}()
	}

	// Transition to AwaitingCaps and send GET_CAPS.
	c.mu.Lock()
	if c.activeDev != state || c.generation != gen || c.closed {
		c.mu.Unlock()
		return
	}
	c.snap.Phase = PhaseAwaitingCaps
	c.snap.StatusMessage = "Negotiating ATVV capabilities..."
	c.appendLogLocked("info", "atvv", "Sent GET_CAPS")
	snap, subs = c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)

	if err := dev.WriteCharacteristic(devCtx, atvv.ServiceATVV, atvv.CharTransmit, atvv.BuildGetCaps(), transmitWithResp); err != nil {
		c.failDeviceInit(gen, fmt.Sprintf("Failed to send GET_CAPS: %v", err), usedCachedTarget)
		return
	}
}

func (c *Controller) consumeNotifications(gen uint64, ctx context.Context, dev ble.Device) {
	for pkt, err := range dev.Notifications(ctx) {
		if err != nil {
			if ctx.Err() == nil {
				c.logWarn("ble", fmt.Sprintf("Notification stream ended: %v", err))
			}
			return
		}
		if !c.isGenActive(gen) {
			return
		}
		switch {
		case atvv.EqualUUID(pkt.CharUUID, atvv.CharControl):
			c.handleControlNotification(gen, pkt.Data)
		case atvv.EqualUUID(pkt.CharUUID, atvv.CharAudio):
			c.handleAudioNotification(gen, pkt.Data)
		case atvv.EqualUUID(pkt.CharUUID, atvv.CharBatteryLevel):
			c.applyBatteryLevel(gen, pkt.Data)
		case atvv.EqualUUID(pkt.CharUUID, atvv.CharBatteryLevelStatus):
			c.applyBatteryStatus(gen, pkt.Data)
		}
	}
}

func (c *Controller) handleControlNotification(gen uint64, data []byte) {
	ev, err := atvv.ParseControlPacket(data)
	if err != nil {
		c.logWarn("atvv", fmt.Sprintf("Ignored control packet: %v", err))
		return
	}

	switch ev.Kind {
	case atvv.ControlCapsResp:
		c.handleCapsResp(gen, *ev.Capabilities)

	case atvv.ControlMicOpenReq:
		c.logInfo("atvv", "Remote requested microphone open (0x08)")
		if err := c.RequestMicOpen(); err != nil {
			c.logWarn("atvv", fmt.Sprintf("Auto MIC_OPEN failed: %v", err))
		}

	case atvv.ControlAudioStart:
		if ev.HasCodec && ev.Codec != atvv.CodecADPCM16k {
			c.logWarn("atvv", fmt.Sprintf("Rejected unsupported audio codec 0x%02X (requires 16 kHz)", ev.Codec))
			_ = c.RequestMicClose()
			return
		}
		c.mu.Lock()
		suppressed := !c.cancelledOpenAt.IsZero() && c.opts.Now().Sub(c.cancelledOpenAt) < c.opts.CancelledOpenSuppression
		c.mu.Unlock()
		if suppressed {
			c.logInfo("atvv", "Suppressed late AUDIO_START within cancelled-open window")
			_ = c.RequestMicClose()
			return
		}
		c.startVoiceStreaming(ev.SessionID, false)

	case atvv.ControlAudioSync:
		c.mu.Lock()
		if c.generation == gen {
			c.pendingSync = &syncReset{predictor: ev.Predictor, stepIndex: ev.StepIndex}
			c.accumulator.Reset()
		}
		c.mu.Unlock()

	case atvv.ControlAudioStop:
		reason := "remote_release"
		if ev.RemoteTimeout {
			reason = "remote_timeout"
		}
		c.stopVoiceStreaming(reason)
	}
}

func (c *Controller) handleCapsResp(gen uint64, caps atvv.Capabilities) {
	if !caps.Is16kHz() {
		c.failDeviceInit(gen, fmt.Sprintf("Remote negotiated unsupported %d Hz codec (16 kHz required)", caps.SampleRate), true)
		return
	}

	c.mu.Lock()
	if c.closed || c.generation != gen || c.snap.ConnectedDevice == nil {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	perms, hasPerms := c.queryPermissions()
	if hasPerms {
		c.mu.Lock()
		if c.closed || c.generation != gen || c.snap.ConnectedDevice == nil {
			c.mu.Unlock()
			return
		}
		c.snap.Permissions = perms
		c.mu.Unlock()
	}
	hidStarted := c.ensureHIDMonitor(false)
	if !hidStarted {
		c.syncVoiceKeyMapping()
	}

	c.mu.Lock()
	if c.closed || c.generation != gen || c.snap.ConnectedDevice == nil {
		c.mu.Unlock()
		return
	}
	stopGoTimer(&c.initTimer)
	c.snap.ConnectedDevice.Capabilities = caps
	c.accumulator.SetFrameSize(caps.FrameSize)
	c.snap.Phase = PhaseReady
	c.snap.StatusMessage = "Ready"
	c.snap.LastError = ""
	c.recovery.RecordReady()

	remoteRecord := store.SavedRemote{
		ID:              c.snap.ConnectedDevice.ID,
		Name:            c.snap.ConnectedDevice.Name,
		Model:           c.snap.ConnectedDevice.Model,
		LastConnectedAt: c.opts.Now(),
	}
	c.appendLogLocked("info", "atvv", fmt.Sprintf("ATVV ready (v0x%04X, 16 kHz, frame=%dB)", caps.Version, caps.FrameSize))
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if c.store != nil {
		if cfg, err := c.store.UpsertKnownRemote(remoteRecord); err == nil {
			c.mu.Lock()
			c.snap.Settings = cfg
			snap, subs = c.prepareBroadcastLocked()
			c.mu.Unlock()
		}
	}
	broadcast(snap, subs)
}

func (c *Controller) handleAudioNotification(gen uint64, data []byte) {
	if len(data) == 0 {
		return
	}

	c.mu.Lock()
	if c.closed || c.generation != gen || c.snap.Phase != PhaseReady {
		c.mu.Unlock()
		return
	}
	streaming := c.snap.VoiceStreaming
	now := c.opts.Now()
	suppressed := !c.cancelledOpenAt.IsZero() && now.Sub(c.cancelledOpenAt) < c.opts.CancelledOpenSuppression
	canImplicitStart := !streaming && !suppressed && (c.lastStopAt.IsZero() || now.Sub(c.lastStopAt) >= c.opts.ImplicitStartGrace)
	c.mu.Unlock()

	if !streaming {
		if !canImplicitStart {
			return
		}
		c.startVoiceStreaming(0, true)
	}

	c.mu.Lock()
	if c.closed || c.generation != gen || !c.snap.VoiceStreaming {
		c.mu.Unlock()
		return
	}
	frames := c.accumulator.Append(data)
	if len(frames) == 0 {
		c.mu.Unlock()
		return
	}

	var decodedBatch []int16
	var lastStats atvv.PCMStats
	lastDB := voiceSilenceDB
	emittedBars := 0
	for _, frame := range frames {
		if c.pendingSync != nil {
			c.decoder.Reset(c.pendingSync.predictor, c.pendingSync.stepIndex)
			c.pendingSync = nil
		}
		raw := c.decoder.DecodeFrame(frame)
		pcm := atvv.PostprocessPCM(raw, 0.0)
		decodedBatch = append(decodedBatch, pcm...)
		if len(pcm) > 0 {
			lastStats = atvv.ComputePCMStats(pcm)
			lastDB = atvv.VoiceLevelDB(lastStats.RMS, lastStats.Peak)
		}
		c.meter.PushSamples(pcm, func(bar float32, stats atvv.PCMStats, levelDB float32) {
			c.pushWaveformBarLocked(bar)
			lastStats = stats
			lastDB = levelDB
			emittedBars++
		})
	}
	c.snap.VoiceRMS = lastStats.RMS
	c.snap.VoicePeak = lastStats.Peak
	c.snap.VoiceDB = lastDB

	now = c.opts.Now()
	dur := now.Sub(c.voiceStartedAt).Seconds()
	if dur < 0 {
		dur = 0
	}
	c.waveMu.Lock()
	if emittedBars > 0 {
		copy(c.waveState.Bars[:], c.snap.Waveform)
		c.waveState.Seq = c.snap.WaveformSeq
		if c.waveState.Seq >= WaveformBars {
			c.waveState.BarCount = WaveformBars
		} else {
			c.waveState.BarCount = int(c.waveState.Seq)
		}
		c.waveState.LastBarAt = now
	}
	c.waveState.RMS = lastStats.RMS
	c.waveState.Peak = lastStats.Peak
	c.waveState.LevelDB = lastDB
	c.waveState.DurationSec = dur
	c.waveMu.Unlock()

	if c.snap.Settings.SaveRecordings && len(decodedBatch) > 0 {
		c.recordingSamples = append(c.recordingSamples, decodedBatch...)
	}

	// Route through Fn-tap pre-roll gate if opening, else write directly.
	var directWrite []byte
	if c.fnTap != nil && c.fnTap.opening {
		c.fnTap.preRoll = append(c.fnTap.preRoll, decodedBatch...)
		if len(c.fnTap.preRoll) > maxFnTapPreRollSamples {
			excess := len(c.fnTap.preRoll) - maxFnTapPreRollSamples
			c.fnTap.preRoll = append([]int16(nil), c.fnTap.preRoll[excess:]...)
		}
	} else if len(decodedBatch) > 0 && c.audioConfiguredUID != "" && c.host != nil {
		directWrite = atvv.Int16ToLEBytes(decodedBatch)
	}

	shouldBroadcast := c.lastAudioBroadcastAt.IsZero() || now.Sub(c.lastAudioBroadcastAt) >= audioBroadcastInterval
	if shouldBroadcast {
		c.lastAudioBroadcastAt = now
	}
	var snap Snapshot
	var subs []func(Snapshot)
	if shouldBroadcast && len(directWrite) == 0 {
		snap, subs = c.prepareBroadcastLocked()
	}
	c.mu.Unlock()

	if len(directWrite) > 0 {
		_ = c.host.WritePCM16(directWrite)
		if shouldBroadcast {
			stats := c.host.AudioStats()
			c.mu.Lock()
			c.snap.AudioStats = stats
			snap, subs = c.prepareBroadcastLocked()
			c.mu.Unlock()
		}
	}

	if shouldBroadcast {
		broadcast(snap, subs)
	}
}

func (c *Controller) startVoiceStreaming(sessionID byte, implicit bool) {
	c.StopRecordingPlayback()
	c.resetGesturesAndReleaseHeldInputs()
	c.cancelAppSwitcher()

	c.mu.Lock()
	if c.closed || c.snap.Phase != PhaseReady || c.snap.VoiceStreaming {
		c.mu.Unlock()
		return
	}
	c.accumulator.Reset()
	c.meter.Reset()
	c.pendingSync = nil
	c.decoder.Reset(0, 0)
	now := c.opts.Now()
	c.voiceSessionID = sessionID
	c.voiceStartedAt = now
	c.lastAudioBroadcastAt = time.Time{}
	c.recordingSamples = nil
	c.snap.VoiceStreaming = true
	c.snap.VoiceStartedAt = now
	c.snap.VoiceDurationSec = 0
	c.snap.VoiceWarning = ""
	c.snap.VoiceRMS = 0
	c.snap.VoicePeak = 0
	c.snap.VoiceDB = voiceSilenceDB
	if len(c.snap.Waveform) != WaveformBars {
		c.snap.Waveform = make([]float32, WaveformBars)
	} else {
		clear(c.snap.Waveform)
	}
	c.snap.WaveformSeq = 0
	c.snap.StatusMessage = "Voice streaming..."

	c.waveMu.Lock()
	c.waveState = WaveformTelemetry{
		Streaming: true,
		StartedAt: now,
		LevelDB:   voiceSilenceDB,
	}
	c.waveMu.Unlock()

	simulateFnTap := c.snap.Settings.SimulateFnTap
	voiceKeyMode := c.snap.Settings.VoiceKeyMode
	if voiceKeyMode == "" {
		voiceKeyMode = "fn"
	}

	var fnTap *fnTapState
	var holdKeyDown string
	if simulateFnTap && c.host != nil {
		fCtx, fCancel := context.WithCancel(c.effectiveRootCtxLocked())
		fnTap = &fnTapState{
			ctx:      fCtx,
			cancel:   fCancel,
			openDone: make(chan struct{}),
			mode:     voiceKeyMode,
			opening:  true,
		}
		c.fnTap = fnTap
		c.heldSoftwareKey = ""
	} else if !simulateFnTap && voiceKeyMode != "fn" && c.host != nil {
		c.heldSoftwareKey = voiceKeyMode
		holdKeyDown = voiceKeyMode
	} else {
		c.heldSoftwareKey = ""
	}

	tickCtx, tickCancel := context.WithCancel(c.effectiveRootCtxLocked())
	c.voiceTickCancel = tickCancel

	if implicit {
		c.appendLogLocked("info", "atvv", "Voice stream started implicitly")
	} else {
		c.appendLogLocked("info", "atvv", fmt.Sprintf("Voice stream started (session=%d)", sessionID))
	}
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	broadcast(snap, subs)

	if holdKeyDown != "" && c.host != nil {
		_ = c.host.SendVoiceKey(holdKeyDown, true)
	}

	if fnTap != nil {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.runFnTapOpen(fnTap)
		}()
	}

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.runVoiceTicker(tickCtx)
	}()
}

func (c *Controller) runFnTapOpen(ft *fnTapState) {
	defer close(ft.openDone)

	// Wait pre-roll start delay (default 150ms) unless voice already stopped.
	timer := time.NewTimer(c.opts.FnTapStartDelay)
	select {
	case <-ft.ctx.Done():
		timer.Stop()
		return
	case <-timer.C:
	}

	// Send opening synthetic Fn/voice key tap (default 120ms).
	if c.host != nil {
		_ = c.host.SendVoiceKey(ft.mode, true)
		tapTimer := time.NewTimer(c.opts.FnTapDuration)
		<-tapTimer.C
		_ = c.host.SendVoiceKey(ft.mode, false)
	}

	// Mark open complete and flush buffered pre-roll PCM.
	c.mu.Lock()
	ft.startedTap = true
	ft.opening = false
	var flushBytes []byte
	if len(ft.preRoll) > 0 && c.audioConfiguredUID != "" && c.host != nil {
		flushBytes = atvv.Int16ToLEBytes(ft.preRoll)
	}
	ft.preRoll = nil
	c.mu.Unlock()

	if len(flushBytes) > 0 && c.host != nil {
		_ = c.host.WritePCM16(flushBytes)
	}
}

func (c *Controller) runVoiceTicker(ctx context.Context) {
	ticker := time.NewTicker(c.opts.VoiceTickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.mu.Lock()
			if !c.snap.VoiceStreaming || c.closed {
				c.mu.Unlock()
				return
			}
			dur := c.opts.Now().Sub(c.voiceStartedAt).Seconds()
			if dur < 0 {
				dur = 0
			}
			c.snap.VoiceDurationSec = dur
			switch {
			case dur >= c.opts.VoiceCriticalSec:
				c.snap.VoiceWarning = "critical"
			case dur >= c.opts.VoiceWarningSec:
				c.snap.VoiceWarning = "warning"
			default:
				c.snap.VoiceWarning = ""
			}
			c.waveMu.Lock()
			c.waveState.DurationSec = dur
			c.waveState.Warning = c.snap.VoiceWarning
			c.waveMu.Unlock()
			snap, subs := c.prepareBroadcastLocked()
			c.mu.Unlock()
			broadcast(snap, subs)
		}
	}
}

func (c *Controller) stopVoiceStreaming(reason string) {
	var finalAudioStats macos.AudioStats
	hasAudioStats := false
	if c.host != nil {
		finalAudioStats = c.host.AudioStats()
		hasAudioStats = true
	}

	c.mu.Lock()
	if !c.snap.VoiceStreaming {
		c.mu.Unlock()
		return
	}
	if hasAudioStats {
		c.snap.AudioStats = finalAudioStats
	}
	now := c.opts.Now()
	startedAt := c.voiceStartedAt
	dur := now.Sub(startedAt).Seconds()
	if dur < 0 {
		dur = 0
	}

	c.snap.VoiceStreaming = false
	c.snap.VoiceDurationSec = dur
	c.snap.VoiceWarning = ""
	c.snap.VoiceRMS = 0
	c.snap.VoicePeak = 0
	c.snap.VoiceDB = voiceSilenceDB
	c.snap.LastStopReason = reason
	if c.snap.Phase == PhaseReady {
		c.snap.StatusMessage = "Ready"
	}
	c.lastStopAt = now
	c.lastAudioBroadcastAt = time.Time{}
	c.accumulator.Reset()
	c.meter.Reset()
	c.pendingSync = nil

	c.waveMu.Lock()
	c.waveState.Streaming = false
	c.waveState.DurationSec = dur
	c.waveState.Warning = ""
	c.waveState.RMS = 0
	c.waveState.Peak = 0
	c.waveState.LevelDB = voiceSilenceDB
	c.waveMu.Unlock()

	if c.voiceTickCancel != nil {
		c.voiceTickCancel()
		c.voiceTickCancel = nil
	}

	fnTap := c.fnTap
	c.fnTap = nil
	heldKey := c.heldSoftwareKey
	c.heldSoftwareKey = ""

	saveRec := c.snap.Settings.SaveRecordings && len(c.recordingSamples) > 0 && c.store != nil
	recSamples := c.recordingSamples
	c.recordingSamples = nil

	remoteName := ""
	remoteModel := atvv.ModelUnknown
	if c.snap.ConnectedDevice != nil {
		remoteName = c.snap.ConnectedDevice.Name
		remoteModel = c.snap.ConnectedDevice.Model
	}

	c.appendLogLocked("info", "atvv", fmt.Sprintf("Voice stream stopped (%s, %.1fs)", reason, dur))
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	broadcast(snap, subs)

	// Persist voice session stats.
	if c.store != nil && dur > 0 {
		if stats, err := c.store.RecordVoiceSession(store.VoiceSessionRecord{
			ID:          fmt.Sprintf("voice-%d", startedAt.UnixNano()),
			StartedAt:   startedAt,
			DurationSec: dur,
			RemoteName:  remoteName,
			StopReason:  reason,
		}); err == nil {
			c.mu.Lock()
			c.snap.Stats = stats
			s, subList := c.prepareBroadcastLocked()
			c.mu.Unlock()
			broadcast(s, subList)
		}
	}

	// Save WAV recording if enabled.
	if saveRec {
		if _, err := c.store.Recordings().Save(store.RecordingMeta{
			StartedAt:   startedAt,
			EndedAt:     now,
			RemoteName:  remoteName,
			RemoteModel: remoteModel,
			StopReason:  reason,
		}, recSamples); err != nil {
			c.logError("audio", fmt.Sprintf("Failed to save WAV recording: %v", err))
		} else if recs, err := c.store.Recordings().List(); err == nil {
			c.mu.Lock()
			c.snap.Recordings = recs
			s, subList := c.prepareBroadcastLocked()
			c.mu.Unlock()
			broadcast(s, subList)
		}
	}

	// Complete Fn-tap drain + closing tap, or release software hold voice key after draining.
	if fnTap != nil {
		fnTap.cancel()
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			<-fnTap.openDone
			c.mu.Lock()
			startedTap := fnTap.startedTap
			c.mu.Unlock()
			if !startedTap || c.host == nil {
				return
			}
			drainCtx, cancel := context.WithTimeout(c.effectiveRootCtx(), time.Duration(c.opts.FnTapDrainMaxWaitMs+500)*time.Millisecond)
			defer cancel()
			_ = c.host.DrainAudio(drainCtx, c.opts.FnTapDrainMaxWaitMs)
			_ = c.host.SendVoiceKey(fnTap.mode, true)
			tapTimer := time.NewTimer(c.opts.FnTapDuration)
			<-tapTimer.C
			_ = c.host.SendVoiceKey(fnTap.mode, false)
		}()
	} else if heldKey != "" && c.host != nil {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			drainCtx, cancel := context.WithTimeout(c.effectiveRootCtx(), time.Duration(c.opts.FnTapDrainMaxWaitMs+500)*time.Millisecond)
			defer cancel()
			_ = c.host.DrainAudio(drainCtx, c.opts.FnTapDrainMaxWaitMs)
			_ = c.host.SendVoiceKey(heldKey, false)
		}()
	}
}

func (c *Controller) applyModelNumber(gen uint64, modelStr string) {
	model, lowNibble := atvv.IdentifyModel(modelStr)
	c.mu.Lock()
	if c.closed || c.generation != gen || c.snap.ConnectedDevice == nil {
		c.mu.Unlock()
		return
	}
	c.snap.ConnectedDevice.Model = model
	c.snap.ConnectedDevice.LowNibbleFirst = lowNibble
	c.decoder.LowNibbleFirst = lowNibble
	c.appendLogLocked("info", "ble", fmt.Sprintf("Identified remote model=%s (lowNibble=%v)", model, lowNibble))
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) applyBatteryLevel(gen uint64, data []byte) {
	level, ok := atvv.ParseBatteryLevel(data)
	if !ok {
		return
	}
	c.mu.Lock()
	if c.closed || c.generation != gen || c.snap.ConnectedDevice == nil {
		c.mu.Unlock()
		return
	}
	c.snap.ConnectedDevice.BatteryLevel = level
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) applyBatteryStatus(gen uint64, data []byte) {
	ps := atvv.ParseBatteryLevelStatus(data)
	c.mu.Lock()
	if c.closed || c.generation != gen || c.snap.ConnectedDevice == nil {
		c.mu.Unlock()
		return
	}
	c.snap.ConnectedDevice.PowerState = ps
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) pollBatteryLoop(gen uint64, ctx context.Context, dev ble.Device, hasLevel, hasStatus bool) {
	ticker := time.NewTicker(c.opts.BatteryPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !c.isGenActive(gen) {
				return
			}
			if hasLevel {
				if data, err := dev.ReadCharacteristic(ctx, atvv.ServiceBattery, atvv.CharBatteryLevel); err == nil {
					c.applyBatteryLevel(gen, data)
				}
			}
			if hasStatus {
				if data, err := dev.ReadCharacteristic(ctx, atvv.ServiceBattery, atvv.CharBatteryLevelStatus); err == nil {
					c.applyBatteryStatus(gen, data)
				}
			}
		}
	}
}

func (c *Controller) onInitTimeout(gen uint64, usedCachedTarget bool) {
	c.failDeviceInit(gen, "ATVV initialization timed out", usedCachedTarget)
}

func (c *Controller) failDeviceInit(gen uint64, reason string, bypassCachedTarget bool) {
	c.mu.Lock()
	if c.closed || c.generation != gen {
		c.mu.Unlock()
		return
	}
	stopGoTimer(&c.initTimer)
	oldDev := c.detachDeviceLocked()
	c.snap.LastError = reason
	c.appendLogLocked("warn", "atvv", reason)
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if oldDev != nil {
		oldDev.closeHandles()
	}
	broadcast(snap, subs)
	c.scheduleRecovery(gen, bypassCachedTarget)
}

func (c *Controller) onDeviceDisconnected(gen uint64, usedCachedTarget bool) {
	c.mu.Lock()
	if c.closed || c.generation != gen {
		c.mu.Unlock()
		return
	}
	wasStreaming := c.snap.VoiceStreaming
	c.mu.Unlock()

	if wasStreaming {
		c.stopVoiceStreaming("disconnected")
	}
	c.resetGesturesAndReleaseHeldInputs()
	c.cancelAppSwitcher()

	c.mu.Lock()
	if c.closed || c.generation != gen {
		c.mu.Unlock()
		return
	}
	stopGoTimer(&c.initTimer)
	oldDev := c.detachDeviceLocked()
	c.appendLogLocked("warn", "ble", "Remote peripheral disconnected")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	if oldDev != nil {
		oldDev.closeHandles()
	}
	broadcast(snap, subs)
	c.scheduleRecovery(gen, usedCachedTarget)
}

func (c *Controller) scheduleRecovery(gen uint64, bypassCachedTarget bool) {
	c.mu.Lock()
	if c.closed || c.generation != gen || c.snap.AdapterState != ble.AdapterPoweredOn {
		c.mu.Unlock()
		return
	}
	c.recovery.RecordFailure(bypassCachedTarget)
	delay, ok := c.recovery.NextDelay()
	if !ok {
		c.snap.Phase = PhaseStopped
		c.snap.StatusMessage = "Auto-reconnect paused (recovery budget exhausted)"
		c.appendLogLocked("warn", "ble", "Automatic recovery paused after exhausting retry budget")
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return
	}
	c.recovery.RecordAttempt()
	c.snap.Phase = PhaseWaitingReconnect
	c.snap.StatusMessage = fmt.Sprintf("Reconnecting in %s...", delay.Round(100*time.Millisecond))
	stopGoTimer(&c.reconnectTimer)
	c.reconnectTimer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		if c.closed || c.generation != gen || c.snap.AdapterState != ble.AdapterPoweredOn {
			c.mu.Unlock()
			return
		}
		c.generation++
		nextGen := c.generation
		c.mu.Unlock()
		c.runDiscovery(nextGen, true)
	})
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

// ---------------------------------------------------------------------------
// Internal HID Monitoring & Gesture Execution
// ---------------------------------------------------------------------------

func (c *Controller) startHIDMonitor() bool {
	return c.ensureHIDMonitor(true)
}

func (c *Controller) ensureHIDMonitor(force bool) bool {
	if c.host == nil {
		return false
	}

	c.hidMu.Lock()
	c.mu.Lock()
	if c.closed || c.hidMonitor != nil {
		c.mu.Unlock()
		c.hidMu.Unlock()
		return false
	}
	granted := isPermissionGranted(c.snap.Permissions.InputMonitoring)
	c.mu.Unlock()

	if !force && !granted {
		c.hidMu.Unlock()
		return false
	}

	started := c.startHIDMonitorLocked()
	c.hidMu.Unlock()

	if started {
		c.syncVoiceKeyMapping()
	}
	return started
}

func (c *Controller) startHIDMonitorLocked() bool {
	mon, err := c.host.StartHIDMonitor(atvv.XiaomiVendorID, atvv.XiaomiProductID, c.handleHIDReport)
	c.mu.Lock()
	if c.closed || c.hidMonitor != nil {
		c.mu.Unlock()
		if mon != nil {
			_ = mon.Close()
		}
		return false
	}
	if err != nil {
		prevErr := c.snap.HIDError
		c.snap.HIDActive = false
		c.snap.HIDError = err.Error()
		if prevErr != c.snap.HIDError {
			c.appendLogLocked("warn", "hid", fmt.Sprintf("HID monitor unavailable: %v", err))
		}
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
		return false
	}
	c.hidMonitor = mon
	c.snap.HIDActive = true
	c.snap.HIDError = ""
	c.appendLogLocked("info", "hid", "HID monitor active (0x2717:0x32B8)")
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
	return true
}

func voiceKeyMappingChanged(prev, next store.Settings) bool {
	return prev.VoiceKeyMode != next.VoiceKeyMode ||
		prev.SimulateFnTap != next.SimulateFnTap ||
		prev.CustomMappingEnabled != next.CustomMappingEnabled
}

func (c *Controller) syncVoiceKeyMapping() {
	if c.host == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	settings := c.snap.Settings
	hidActive := c.snap.HIDActive
	perms := c.snap.Permissions
	c.mu.Unlock()

	mode := settings.VoiceKeyMode
	if mode == "" {
		mode = "fn"
	}
	effectiveCustom := settings.CustomMappingEnabled && hidActive && isPermissionGranted(perms.Accessibility)
	count, err := c.host.ApplyVoiceKeyMapping(
		atvv.XiaomiVendorID,
		atvv.XiaomiProductID,
		mode,
		settings.SimulateFnTap,
		effectiveCustom,
	)
	if err != nil {
		c.logWarn("hid", fmt.Sprintf("Failed to apply HID key mapping: %v", err))
		return
	}
	c.logInfo("hid", fmt.Sprintf("Applied HID key mapping (mode=%s, fnTap=%v, custom=%v, effectiveCustom=%v, services=%d)", mode, settings.SimulateFnTap, settings.CustomMappingEnabled, effectiveCustom, count))
}

func (c *Controller) handleHIDReport(rep macos.HIDReport) {
	buttons, ok := atvv.ParseHIDReport(rep.ReportID, rep.Data)
	if !ok {
		return
	}

	active := make(map[atvv.RemoteButton]bool, len(buttons))
	ordinary := make([]atvv.RemoteButton, 0, len(buttons))
	voicePressed := false
	for _, b := range buttons {
		active[b] = true
		if b == atvv.ButtonVoice {
			voicePressed = true
		} else {
			ordinary = append(ordinary, b)
		}
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.snap.ActiveButtons = active
	mappingEnabled := c.snap.Settings.CustomMappingEnabled
	var mappings map[atvv.RemoteButton]store.ButtonMapping
	if mappingEnabled {
		mappings = make(map[atvv.RemoteButton]store.ButtonMapping, len(c.snap.Settings.ButtonMappings))
		maps.Copy(mappings, c.snap.Settings.ButtonMappings)
	}
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()

	broadcast(snap, subs)

	if !mappingEnabled {
		c.cancelAppSwitcher()
		if c.appSwitcher != nil {
			c.appSwitcher.clearTracking()
		}
		return
	}

	forwarded, forward, resetGestures := c.appSwitcher.handleHID(ordinary, voicePressed, mappings)
	if resetGestures {
		c.resetGesturesAndReleaseHeldInputs()
	}
	if forward {
		c.gestures.HandleButtons(forwarded)
	}
}

func (c *Controller) releaseAllHeldInputs() {
	c.mu.Lock()
	clear(c.activeHeldActions)
	clear(c.activeHeldGen)
	c.mu.Unlock()
	if c.host != nil {
		c.host.ReleaseAllHeldInputs()
	}
}

func (c *Controller) resetGesturesAndReleaseHeldInputs() {
	if c.gestures != nil {
		c.gestures.Reset()
	}
	c.releaseAllHeldInputs()
}

func (c *Controller) handleHostActionError(presetID string, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, macos.ErrPermissionDenied) {
		c.logWarn("hid", fmt.Sprintf("Action %s blocked: Accessibility permission denied (%v)", presetID, err))
		c.RefreshPermissions()
		return
	}
	c.logWarn("hid", fmt.Sprintf("Action %s failed: %v", presetID, err))
}

func (c *Controller) releaseHeldPreset(preset store.ActionPreset) {
	if c.host == nil {
		return
	}
	switch preset.Kind {
	case store.ActionKeyStroke:
		if preset.KeyStroke != nil {
			if err := c.host.SendKeyEvent(*preset.KeyStroke, false); err != nil {
				c.handleHostActionError(preset.ID, err)
			}
		}
	case store.ActionMouseClick:
		if err := c.host.SetMouseButtonHeld(false); err != nil {
			c.handleHostActionError(preset.ID, err)
		}
	case store.ActionAppSwitcher:
		// Keep selecting: user confirms with OK, cancels with Back/Power, or safety timer cancels.
	}
}

func (c *Controller) handleGestureEvent(ev atvv.GestureEvent) {
	if ev.Kind == atvv.GestureHoldEnd {
		c.mu.Lock()
		preset, ok := c.activeHeldActions[ev.Button]
		if ok {
			delete(c.activeHeldActions, ev.Button)
			delete(c.activeHeldGen, ev.Button)
		}
		c.mu.Unlock()
		if ok {
			c.releaseHeldPreset(preset)
		}
		return
	}

	c.mu.Lock()
	if c.closed || !c.snap.Settings.CustomMappingEnabled {
		c.mu.Unlock()
		return
	}
	mapping := c.snap.Settings.ButtonMappings[ev.Button]
	c.mu.Unlock()

	if ev.Kind == atvv.GestureHoldStart {
		presetID := mapping.EffectiveHoldKeepAction()
		if presetID == "" || presetID == "none" {
			return
		}
		preset, ok := store.FindActionPreset(presetID)
		if !ok || preset.Kind == store.ActionNone || !preset.SupportsHoldKeep() {
			return
		}
		if preset.Kind == store.ActionKeyStroke && preset.KeyStroke == nil {
			return
		}

		c.mu.Lock()
		if c.closed || !c.snap.Settings.CustomMappingEnabled {
			c.mu.Unlock()
			return
		}
		prev, hadPrev := c.activeHeldActions[ev.Button]
		c.nextHeldGen++
		gen := c.nextHeldGen
		c.activeHeldActions[ev.Button] = preset
		c.activeHeldGen[ev.Button] = gen
		c.mu.Unlock()

		if hadPrev {
			c.releaseHeldPreset(prev)
		}

		switch preset.Kind {
		case store.ActionAppSwitcher:
			resetGestures, errAction, err := c.appSwitcher.openFromGesture(ev.Button, atvv.GestureHoldStart)
			if err != nil {
				c.mu.Lock()
				if c.activeHeldGen[ev.Button] == gen {
					delete(c.activeHeldActions, ev.Button)
					delete(c.activeHeldGen, ev.Button)
				}
				c.mu.Unlock()
				c.onAppSwitcherHostError(errAction, err)
				return
			}
			if resetGestures && c.gestures != nil {
				c.gestures.Reset()
			}
			c.recordButtonPressStat(ev.Button, preset.ID)
			return

		case store.ActionKeyStroke:
			if c.host != nil {
				if err := c.host.SendKeyEvent(*preset.KeyStroke, true); err != nil {
					c.mu.Lock()
					if c.activeHeldGen[ev.Button] == gen {
						delete(c.activeHeldActions, ev.Button)
						delete(c.activeHeldGen, ev.Button)
					}
					c.mu.Unlock()
					c.handleHostActionError(preset.ID, err)
					return
				}
				c.mu.Lock()
				stillActive := c.activeHeldGen[ev.Button] == gen
				c.mu.Unlock()
				if !stillActive {
					_ = c.host.SendKeyEvent(*preset.KeyStroke, false)
					return
				}
			}
			c.recordButtonPressStat(ev.Button, preset.ID)
			return

		case store.ActionMouseClick:
			if c.host != nil {
				if err := c.host.SetMouseButtonHeld(true); err != nil {
					c.mu.Lock()
					if c.activeHeldGen[ev.Button] == gen {
						delete(c.activeHeldActions, ev.Button)
						delete(c.activeHeldGen, ev.Button)
					}
					c.mu.Unlock()
					c.handleHostActionError(preset.ID, err)
					return
				}
				c.mu.Lock()
				stillActive := c.activeHeldGen[ev.Button] == gen
				c.mu.Unlock()
				if !stillActive {
					_ = c.host.SetMouseButtonHeld(false)
					return
				}
			}
			c.recordButtonPressStat(ev.Button, preset.ID)
			return
		}
		return
	}

	var presetID string
	switch ev.Kind {
	case atvv.GestureSingleClick:
		presetID = mapping.SingleClick
	case atvv.GestureDoubleClick:
		presetID = mapping.DoubleClick
	case atvv.GestureHoldTrigger:
		presetID = mapping.Hold.Action
	}

	if presetID == "" || presetID == "none" {
		return
	}
	preset, ok := store.FindActionPreset(presetID)
	if !ok || preset.Kind == store.ActionNone {
		return
	}

	if preset.Kind == store.ActionAppSwitcher {
		resetGestures, errAction, err := c.appSwitcher.openFromGesture(ev.Button, ev.Kind)
		if err != nil {
			c.onAppSwitcherHostError(errAction, err)
			return
		}
		if resetGestures && c.gestures != nil {
			c.gestures.Reset()
		}
		c.recordButtonPressStat(ev.Button, preset.ID)
		return
	}

	if err := c.executeAction(preset); err != nil {
		c.handleHostActionError(preset.ID, err)
		return
	}

	c.recordButtonPressStat(ev.Button, preset.ID)
}

func (c *Controller) executeAction(preset store.ActionPreset) error {
	if c.host == nil {
		return nil
	}
	switch preset.Kind {
	case store.ActionKeyStroke:
		if preset.KeyStroke != nil {
			return c.host.SendKeyStroke(*preset.KeyStroke)
		}
	case store.ActionAppSwitcher:
		return c.host.AppSwitcherAction("open")
	case store.ActionMediaKey:
		return c.host.SendMediaKey(preset.MediaKey)
	case store.ActionMouseMove:
		if preset.MouseDelta != nil {
			return c.host.MoveMouse(preset.MouseDelta.DX, preset.MouseDelta.DY)
		}
	case store.ActionMouseClick:
		return c.host.ClickMouse()
	case store.ActionScroll:
		if preset.ScrollDelta != nil {
			return c.host.ScrollWheel(preset.ScrollDelta.DY)
		}
	}
	return nil
}

func (c *Controller) buildGestureConfigLocked() atvv.GestureConfig {
	s := c.snap.Settings
	mappings := make(map[atvv.RemoteButton]store.ButtonMapping, len(s.ButtonMappings))
	for k, v := range s.ButtonMappings {
		mappings[k] = v
	}
	return atvv.GestureConfig{
		DoubleClickDelay: time.Duration(s.DoubleClickMs) * time.Millisecond,
		LongPressDelay:   time.Duration(s.LongPressMs) * time.Millisecond,
		RepeatInterval:   100 * time.Millisecond,
		HoldKindFor: func(b atvv.RemoteButton) atvv.HoldKind {
			if m, ok := mappings[b]; ok && atvv.IsValidHoldKind(m.Hold.Kind) {
				return m.Hold.Kind
			}
			return atvv.HoldNone
		},
		HoldRepeatFor: func(b atvv.RemoteButton) bool {
			m, ok := mappings[b]
			return ok && m.Hold.Kind == atvv.HoldTrigger && m.Hold.Repeat
		},
		HoldKeepImmediateFor: func(b atvv.RemoteButton) bool {
			m, ok := mappings[b]
			return ok && m.IsImmediateHoldKeep()
		},
		HasDoubleClick: func(b atvv.RemoteButton) bool {
			m, ok := mappings[b]
			return ok && m.DoubleClick != "" && m.DoubleClick != "none"
		},
	}
}

// ---------------------------------------------------------------------------
// Internal Helpers
// ---------------------------------------------------------------------------

func (c *Controller) effectiveRootCtxLocked() context.Context {
	if c.rootCtx != nil {
		return c.rootCtx
	}
	return context.Background()
}

func (c *Controller) effectiveRootCtx() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.effectiveRootCtxLocked()
}

func (c *Controller) isGenActive(gen uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && c.generation == gen
}

func (c *Controller) isRejected(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rejectedIDs[id]
}

func (c *Controller) knownIDSetLocked() map[string]bool {
	out := make(map[string]bool, len(c.snap.Settings.KnownRemotes))
	for _, r := range c.snap.Settings.KnownRemotes {
		if r.ID != "" {
			out[r.ID] = true
		}
	}
	return out
}

func (c *Controller) stopScanLocked() ble.ScanHandle {
	stopGoTimer(&c.scanTimer)
	h := c.scanHandle
	c.scanHandle = nil
	c.snap.Scanning = false
	return h
}

func (c *Controller) detachDeviceLocked() *activeDeviceState {
	dev := c.activeDev
	c.activeDev = nil
	c.snap.ConnectedDevice = nil
	c.snap.VoiceStreaming = false
	c.snap.VoiceWarning = ""
	c.snap.VoiceRMS = 0
	c.snap.VoicePeak = 0
	c.snap.VoiceDB = voiceSilenceDB
	if c.voiceTickCancel != nil {
		c.voiceTickCancel()
		c.voiceTickCancel = nil
	}
	if c.fnTap != nil {
		c.fnTap.cancel()
		c.fnTap = nil
	}
	c.heldSoftwareKey = ""
	c.lastAudioBroadcastAt = time.Time{}
	c.accumulator.Reset()
	c.meter.Reset()
	c.pendingSync = nil

	c.waveMu.Lock()
	c.waveState.Streaming = false
	c.waveState.Warning = ""
	c.waveState.RMS = 0
	c.waveState.Peak = 0
	c.waveState.LevelDB = voiceSilenceDB
	c.waveMu.Unlock()
	return dev
}

func (d *activeDeviceState) closeHandles() {
	if d.cancel != nil {
		d.cancel()
	}
	if d.connStateCloser != nil {
		_ = d.connStateCloser.Close()
	}
	if d.dev != nil {
		_ = d.dev.Close()
	}
}

func (c *Controller) rebuildDiscoveredLocked() {
	list := make([]DiscoveredDevice, 0, len(c.discoveredMap))
	for _, d := range c.discoveredMap {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Admission.Accepted != list[j].Admission.Accepted {
			return list[i].Admission.Accepted
		}
		if list[i].RSSI != list[j].RSSI {
			return list[i].RSSI > list[j].RSSI
		}
		return list[i].ID < list[j].ID
	})
	c.snap.Discovered = list
}

func (c *Controller) pushWaveformBarLocked(bar float32) {
	if len(c.snap.Waveform) != WaveformBars {
		c.snap.Waveform = make([]float32, WaveformBars)
	}
	copy(c.snap.Waveform[:WaveformBars-1], c.snap.Waveform[1:])
	if bar > 1.0 {
		bar = 1.0
	} else if bar < 0 {
		bar = 0
	}
	c.snap.Waveform[WaveformBars-1] = bar
	c.snap.WaveformSeq++
}

func (c *Controller) appendLogLocked(level, category, msg string) {
	c.snap.Logs = append(c.snap.Logs, LogEntry{
		Timestamp: c.opts.Now(),
		Level:     level,
		Category:  category,
		Message:   msg,
	})
	if len(c.snap.Logs) > MaxLogEntries {
		c.snap.Logs = append([]LogEntry(nil), c.snap.Logs[len(c.snap.Logs)-MaxLogEntries:]...)
	}
}

func (c *Controller) logInfo(category, msg string) {
	c.mu.Lock()
	c.appendLogLocked("info", category, msg)
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) logWarn(category, msg string) {
	c.mu.Lock()
	c.appendLogLocked("warn", category, msg)
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) logError(category, msg string) {
	c.mu.Lock()
	c.appendLogLocked("error", category, msg)
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func (c *Controller) snapshotLocked() Snapshot {
	return c.snap.Clone()
}

func (c *Controller) prepareBroadcastLocked() (Snapshot, []func(Snapshot)) {
	if len(c.subscribers) == 0 {
		return Snapshot{}, nil
	}
	snap := c.snap.Clone()
	subs := make([]func(Snapshot), len(c.subscribers))
	for i, s := range c.subscribers {
		subs[i] = s.fn
	}
	return snap, subs
}

func (c *Controller) broadcastNow() {
	c.mu.Lock()
	snap, subs := c.prepareBroadcastLocked()
	c.mu.Unlock()
	broadcast(snap, subs)
}

func broadcast(snap Snapshot, subs []func(Snapshot)) {
	for i, fn := range subs {
		if i == 0 {
			fn(snap)
		} else {
			fn(snap.Clone())
		}
	}
}

func hasProperty(props []string, wants ...string) bool {
	for _, p := range props {
		for _, w := range wants {
			if strings.EqualFold(p, w) {
				return true
			}
		}
	}
	return false
}

func stopGoTimer(t **time.Timer) {
	if *t != nil {
		(*t).Stop()
		*t = nil
	}
}
