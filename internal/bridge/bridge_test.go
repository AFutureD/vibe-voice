package bridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"iter"
	"sync"
	"testing"
	"time"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/modules/ble"
	"xiaomi-remote/modules/macos"
)

// ---------------------------------------------------------------------------
// Thread-safe Fake BLE Manager & Device
// ---------------------------------------------------------------------------

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

type writeRecord struct {
	serviceUUID  string
	charUUID     string
	data         []byte
	withResponse bool
}

type fakeBLEDevice struct {
	mu           sync.Mutex
	id           string
	name         string
	services     []ble.ServiceInfo
	readValues   map[string][]byte
	notifyCh     chan ble.Packet
	notifySet    map[string]bool
	writes       []writeRecord
	connCbs      []func(ble.ConnectionState)
	closed       bool
	onWrite      func(serviceUUID, charUUID string, data []byte, withResp bool)
	readCount    map[string]int
}

func newFakeRC003Device(id, name, modelStr string) *fakeBLEDevice {
	return &fakeBLEDevice{
		id:   id,
		name: name,
		services: []ble.ServiceInfo{
			{
				UUID: atvv.ServiceATVV,
				Characteristics: []ble.CharacteristicInfo{
					{UUID: atvv.CharTransmit, Properties: []string{"write_without_response", "write"}},
					{UUID: atvv.CharAudio, Properties: []string{"notify"}},
					{UUID: atvv.CharControl, Properties: []string{"notify"}},
				},
			},
			{
				UUID: atvv.ServiceBattery,
				Characteristics: []ble.CharacteristicInfo{
					{UUID: atvv.CharBatteryLevel, Properties: []string{"read", "notify"}},
					{UUID: atvv.CharBatteryLevelStatus, Properties: []string{"read", "notify"}},
				},
			},
			{
				UUID: atvv.ServiceDeviceInfo,
				Characteristics: []ble.CharacteristicInfo{
					{UUID: atvv.CharModelNumber, Properties: []string{"read"}},
				},
			},
		},
		readValues: map[string][]byte{
			atvv.CharModelNumber:        []byte(modelStr),
			atvv.CharBatteryLevel:       {85},
			atvv.CharBatteryLevelStatus: {0x00, 0x21, 0x00}, // present + charging
		},
		notifyCh:  make(chan ble.Packet, 256),
		notifySet: make(map[string]bool),
		readCount: make(map[string]int),
	}
}

func (d *fakeBLEDevice) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.closed = true
		close(d.notifyCh)
	}
	return nil
}

func (d *fakeBLEDevice) ID() string   { return d.id }
func (d *fakeBLEDevice) Name() string { return d.name }
func (d *fakeBLEDevice) Services() []ble.ServiceInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.services
}

func (d *fakeBLEDevice) WriteCharacteristic(ctx context.Context, serviceUUID, charUUID string, data []byte, withResponse bool) error {
	cp := append([]byte(nil), data...)
	d.mu.Lock()
	d.writes = append(d.writes, writeRecord{serviceUUID: serviceUUID, charUUID: charUUID, data: cp, withResponse: withResponse})
	cb := d.onWrite
	d.mu.Unlock()
	if cb != nil {
		cb(serviceUUID, charUUID, cp, withResponse)
	}
	return nil
}

func (d *fakeBLEDevice) ReadCharacteristic(ctx context.Context, serviceUUID, charUUID string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.readCount[charUUID]++
	v, ok := d.readValues[charUUID]
	if !ok {
		return nil, ble.ErrCharacteristicNotFound
	}
	return append([]byte(nil), v...), nil
}

func (d *fakeBLEDevice) SetNotify(ctx context.Context, serviceUUID, charUUID string, enabled bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notifySet[charUUID] = enabled
	return nil
}

func (d *fakeBLEDevice) Notifications(ctx context.Context) iter.Seq2[ble.Packet, error] {
	return func(yield func(ble.Packet, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case pkt, ok := <-d.notifyCh:
				if !ok {
					return
				}
				if !yield(pkt, nil) {
					return
				}
			}
		}
	}
}

func (d *fakeBLEDevice) OnConnectionState(fn func(ble.ConnectionState)) io.Closer {
	d.mu.Lock()
	d.connCbs = append(d.connCbs, fn)
	d.mu.Unlock()
	return closerFunc(func() error { return nil })
}

func (d *fakeBLEDevice) emitNotify(serviceUUID, charUUID string, data []byte) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	ch := d.notifyCh
	d.mu.Unlock()
	ch <- ble.Packet{ServiceUUID: serviceUUID, CharUUID: charUUID, Data: append([]byte(nil), data...)}
}

func (d *fakeBLEDevice) simulateDisconnect() {
	d.mu.Lock()
	cbs := append([]func(ble.ConnectionState){}, d.connCbs...)
	d.mu.Unlock()
	for _, fn := range cbs {
		fn(ble.ConnectionDisconnected)
	}
}

func (d *fakeBLEDevice) getWrites() []writeRecord {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]writeRecord, len(d.writes))
	copy(out, d.writes)
	return out
}

type fakeBLEManager struct {
	mu           sync.Mutex
	state        ble.AdapterState
	stateCbs     []func(ble.AdapterState)
	cached       []ble.DeviceInfo
	connected    []ble.DeviceInfo
	devices      map[string]*fakeBLEDevice
	scanCb       func(ble.Advertisement)
	scanActive   bool
	connectCalls []string
	connectErr   error
}

func newFakeBLEManager() *fakeBLEManager {
	return &fakeBLEManager{
		state:   ble.AdapterPoweredOn,
		devices: make(map[string]*fakeBLEDevice),
	}
}

func (m *fakeBLEManager) State() ble.AdapterState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *fakeBLEManager) OnStateChange(fn func(ble.AdapterState)) io.Closer {
	m.mu.Lock()
	m.stateCbs = append(m.stateCbs, fn)
	m.mu.Unlock()
	return closerFunc(func() error { return nil })
}

func (m *fakeBLEManager) emitStateChange(st ble.AdapterState) {
	m.mu.Lock()
	m.state = st
	cbs := append([]func(ble.AdapterState){}, m.stateCbs...)
	m.mu.Unlock()
	for _, fn := range cbs {
		fn(st)
	}
}

func (m *fakeBLEManager) RetrievePeripherals(ids []string) []ble.DeviceInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ble.DeviceInfo(nil), m.cached...)
}

func (m *fakeBLEManager) RetrieveConnected(serviceUUIDs []string) []ble.DeviceInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ble.DeviceInfo(nil), m.connected...)
}

func (m *fakeBLEManager) StartScan(onDiscover func(ble.Advertisement)) (ble.ScanHandle, error) {
	m.mu.Lock()
	m.scanCb = onDiscover
	m.scanActive = true
	m.mu.Unlock()
	return closerFunc(func() error {
		m.mu.Lock()
		m.scanActive = false
		m.scanCb = nil
		m.mu.Unlock()
		return nil
	}), nil
}

func (m *fakeBLEManager) emitAdv(adv ble.Advertisement) {
	m.mu.Lock()
	cb := m.scanCb
	m.mu.Unlock()
	if cb != nil {
		cb(adv)
	}
}

func (m *fakeBLEManager) Connect(ctx context.Context, deviceID string) (ble.Device, error) {
	m.mu.Lock()
	m.connectCalls = append(m.connectCalls, deviceID)
	err := m.connectErr
	dev, ok := m.devices[deviceID]
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ble.ErrDeviceNotFound
	}
	return dev, nil
}

// ---------------------------------------------------------------------------
// Thread-safe Fake macOS Host
// ---------------------------------------------------------------------------

type hostEvent struct {
	kind  string // "voice_key", "pcm", "drain", "key_stroke", "key_event", "media", "mouse", "click", "mouse_held", "scroll", "app_switcher"
	label string
	down  bool
	n     int
}

type keyEventCall struct {
	stroke macos.KeyStroke
	down   bool
}

type voiceKeyMappingCall struct {
	vendorID             int
	productID            int
	voiceKeyMode         string
	simulateFnTap        bool
	customMappingEnabled bool
}

type fakeMacOSHost struct {
	mu                sync.Mutex
	devices           []macos.AudioDevice
	activeUID         string
	volumePct         int
	writtenPCM        []byte
	events            []hostEvent
	hidCb             func(macos.HIDReport)
	perms             macos.PermissionStatus
	onCheckPerms      func()
	openedPanes       []string
	hidStartErr        error
	hidStartCount      int
	sendKeyStrokeErr   error
	sendKeyEventErr    error
	setMouseHeldErr    error
	appSwitcherErr     error
	appSwitcherActions []string
	keyEvents          []keyEventCall
	mouseHeldCalls     []bool
	releaseAllCount    int
	callOrder          []string
	voiceMappingCalls []voiceKeyMappingCall
	clearMappingCalls [][2]int
	voiceMappingCount int
	voiceMappingErr   error
	onApplyMapping    func()
}

func newFakeMacOSHost() *fakeMacOSHost {
	return &fakeMacOSHost{
		devices: []macos.AudioDevice{
			{UID: "BuiltInSpeaker", Name: "MacBook Pro Speakers", Channels: 2, IsDefault: true},
			{UID: "MiRemoteV2ch_UID", Name: "SayAll Virtual Mic", Channels: 2, IsVirtualMic: true},
		},
		perms: macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "granted",
		},
	}
}

func (h *fakeMacOSHost) ListOutputDevices() []macos.AudioDevice {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]macos.AudioDevice(nil), h.devices...)
}

func (h *fakeMacOSHost) ConfigureAudioOutput(deviceUID string, sampleRate int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.activeUID = deviceUID
	return nil
}

func (h *fakeMacOSHost) SetOutputVolumePercent(percent int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.volumePct = percent
}

func (h *fakeMacOSHost) WritePCM16(pcmLE []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.writtenPCM = append(h.writtenPCM, pcmLE...)
	h.events = append(h.events, hostEvent{kind: "pcm", n: len(pcmLE)})
	return nil
}

func (h *fakeMacOSHost) DrainAudio(ctx context.Context, maxWaitMs int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, hostEvent{kind: "drain", n: maxWaitMs})
	return nil
}

func (h *fakeMacOSHost) StopAudio() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.activeUID = ""
}

func (h *fakeMacOSHost) AudioStats() macos.AudioStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return macos.AudioStats{
		WrittenSamples:  int64(len(h.writtenPCM) / 2),
		Running:         h.activeUID != "",
		ActiveDeviceUID: h.activeUID,
	}
}

func (h *fakeMacOSHost) StartHIDMonitor(vendorID, productID int, onReport func(macos.HIDReport)) (macos.HIDMonitor, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hidStartCount++
	h.callOrder = append(h.callOrder, "start_hid")
	if h.hidStartErr != nil {
		return nil, h.hidStartErr
	}
	h.hidCb = onReport
	return closerFunc(func() error {
		h.mu.Lock()
		h.hidCb = nil
		h.mu.Unlock()
		return nil
	}), nil
}

func (h *fakeMacOSHost) ApplyVoiceKeyMapping(vendorID, productID int, voiceKeyMode string, simulateFnTap, customMappingEnabled bool) (int, error) {
	h.mu.Lock()
	hook := h.onApplyMapping
	h.callOrder = append(h.callOrder, "apply_mapping")
	h.voiceMappingCalls = append(h.voiceMappingCalls, voiceKeyMappingCall{
		vendorID:             vendorID,
		productID:            productID,
		voiceKeyMode:         voiceKeyMode,
		simulateFnTap:        simulateFnTap,
		customMappingEnabled: customMappingEnabled,
	})
	cnt := h.voiceMappingCount
	err := h.voiceMappingErr
	h.mu.Unlock()
	if hook != nil {
		hook()
	}
	return cnt, err
}

func (h *fakeMacOSHost) ClearVoiceKeyMapping(vendorID, productID int) error {
	h.mu.Lock()
	h.clearMappingCalls = append(h.clearMappingCalls, [2]int{vendorID, productID})
	h.mu.Unlock()
	return nil
}

func (h *fakeMacOSHost) getVoiceMappingCalls() []voiceKeyMappingCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]voiceKeyMappingCall(nil), h.voiceMappingCalls...)
}

func (h *fakeMacOSHost) getClearMappingCalls() [][2]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([][2]int(nil), h.clearMappingCalls...)
}

func (h *fakeMacOSHost) emitHID(usages ...uint16) {
	buf := make([]byte, 6)
	for i := 0; i < len(usages) && i < 3; i++ {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], usages[i])
	}
	h.mu.Lock()
	cb := h.hidCb
	h.mu.Unlock()
	if cb != nil {
		cb(macos.HIDReport{DeviceID: "hid-1", ProductName: "Xiaomi Remote", ReportID: 1, Data: buf})
	}
}

func (h *fakeMacOSHost) getCallOrder() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.callOrder...)
}

func (h *fakeMacOSHost) SendKeyStroke(stroke macos.KeyStroke) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sendKeyStrokeErr != nil {
		return h.sendKeyStrokeErr
	}
	h.events = append(h.events, hostEvent{kind: "key_stroke", n: stroke.KeyCode})
	return nil
}

func (h *fakeMacOSHost) SendKeyEvent(stroke macos.KeyStroke, down bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sendKeyEventErr != nil {
		return h.sendKeyEventErr
	}
	h.keyEvents = append(h.keyEvents, keyEventCall{stroke: stroke, down: down})
	h.events = append(h.events, hostEvent{kind: "key_event", n: stroke.KeyCode, down: down})
	return nil
}

func (h *fakeMacOSHost) getKeyEvents() []keyEventCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]keyEventCall(nil), h.keyEvents...)
}

func (h *fakeMacOSHost) AppSwitcherAction(action string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.appSwitcherErr != nil {
		return h.appSwitcherErr
	}
	h.appSwitcherActions = append(h.appSwitcherActions, action)
	h.events = append(h.events, hostEvent{kind: "app_switcher", label: action})
	return nil
}

func (h *fakeMacOSHost) getAppSwitcherActions() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.appSwitcherActions...)
}

func (h *fakeMacOSHost) clearEvents() {
	h.mu.Lock()
	h.events = nil
	h.appSwitcherActions = nil
	h.keyEvents = nil
	h.mouseHeldCalls = nil
	h.releaseAllCount = 0
	h.mu.Unlock()
}

func (h *fakeMacOSHost) SendVoiceKey(mode string, down bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, hostEvent{kind: "voice_key", label: mode, down: down})
	return nil
}

func (h *fakeMacOSHost) SendMediaKey(kind string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, hostEvent{kind: "media", label: kind})
	return nil
}

func (h *fakeMacOSHost) MoveMouse(dx, dy int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, hostEvent{kind: "mouse", n: dx + dy})
	return nil
}

func (h *fakeMacOSHost) ClickMouse() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, hostEvent{kind: "click"})
	return nil
}

func (h *fakeMacOSHost) SetMouseButtonHeld(down bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.setMouseHeldErr != nil {
		return h.setMouseHeldErr
	}
	h.mouseHeldCalls = append(h.mouseHeldCalls, down)
	h.events = append(h.events, hostEvent{kind: "mouse_held", down: down})
	return nil
}

func (h *fakeMacOSHost) getMouseHeldCalls() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bool(nil), h.mouseHeldCalls...)
}

func (h *fakeMacOSHost) ReleaseAllHeldInputs() {
	h.mu.Lock()
	h.releaseAllCount++
	h.mu.Unlock()
}

func (h *fakeMacOSHost) getReleaseAllCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.releaseAllCount
}

func (h *fakeMacOSHost) ScrollWheel(dy int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, hostEvent{kind: "scroll", n: dy})
	return nil
}

func (h *fakeMacOSHost) setPermissions(p macos.PermissionStatus) {
	h.mu.Lock()
	h.perms = p
	h.mu.Unlock()
}

func (h *fakeMacOSHost) CheckPermissions() macos.PermissionStatus {
	h.mu.Lock()
	hook := h.onCheckPerms
	perms := h.perms
	h.mu.Unlock()
	if hook != nil {
		hook()
	}
	return perms
}

func (h *fakeMacOSHost) OpenSystemSettings(pane string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.openedPanes = append(h.openedPanes, pane)
	return nil
}

func (h *fakeMacOSHost) getEvents() []hostEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]hostEvent(nil), h.events...)
}

func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// ---------------------------------------------------------------------------
// Integration Tests
// ---------------------------------------------------------------------------

func TestFullRC003ATVVVoiceRecordingAndAdmission(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	_, _ = st.UpdateSettings(func(s *store.Settings) {
		s.SaveRecordings = true
	})

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	dev := newFakeRC003Device("rc003-uuid", "Xiaomi Bluetooth Remote 2 Pro", "RC003")

	// Automatically answer GET_CAPS with v1.0 16 kHz 120B CAPS_RESP
	dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
		}
	}
	mgr.devices[dev.id] = dev

	ctrl := NewController(mgr, host, st, Options{
		ScanWindow:        5 * time.Second,
		VoiceTickInterval: 20 * time.Millisecond,
	})
	defer ctrl.Close()

	var subMu sync.Mutex
	subUpdates := 0
	unsub := ctrl.Subscribe(func(s Snapshot) {
		subMu.Lock()
		subUpdates++
		subMu.Unlock()
	})
	defer unsub()

	ctrl.Start()

	// Wait until active scan is listening
	waitForCondition(t, time.Second, func() bool {
		return ctrl.Snapshot().Scanning
	}, "scanning active")

	// Emit foreign Chromecast remote + unnamed ATVV remote -> both must be rejected, not connected
	mgr.emitAdv(ble.Advertisement{ID: "cc-1", LocalName: "Chromecast Remote", RSSI: -40, ServiceUUIDs: []string{atvv.ServiceATVV}})
	mgr.emitAdv(ble.Advertisement{ID: "anon-1", LocalName: "", RSSI: -45, ServiceUUIDs: []string{atvv.ServiceATVV}})
	time.Sleep(25 * time.Millisecond)

	snap := ctrl.Snapshot()
	if snap.ConnectedDevice != nil {
		t.Fatalf("foreign/unnamed remotes must not connect, got %+v", snap.ConnectedDevice)
	}
	if len(snap.Discovered) != 2 {
		t.Fatalf("expected 2 discovered entries with rejection decisions, got %+v", snap.Discovered)
	}

	// Emit valid Xiaomi RC003 advertisement -> connects, runs ATVV handshake -> PhaseReady
	mgr.emitAdv(ble.Advertisement{ID: dev.id, LocalName: dev.name, RSSI: -52, ServiceUUIDs: []string{atvv.ServiceATVV}})

	waitForCondition(t, 2*time.Second, func() bool {
		return ctrl.Snapshot().Phase == PhaseReady
	}, "PhaseReady after CAPS_RESP")

	snap = ctrl.Snapshot()
	if snap.ConnectedDevice == nil || snap.ConnectedDevice.Model != atvv.ModelRC003 || snap.ConnectedDevice.BatteryLevel != 85 || snap.ConnectedDevice.PowerState != atvv.PowerCharging {
		t.Fatalf("unexpected connected device telemetry: %+v", snap.ConnectedDevice)
	}
	if !snap.HasVirtualMic || snap.Settings.OutputDeviceUID != "MiRemoteV2ch_UID" {
		t.Fatalf("expected auto-selected virtual mic, got HasVirtualMic=%v UID=%q", snap.HasVirtualMic, snap.Settings.OutputDeviceUID)
	}

	// Simulate remote pressing Voice button: 0x08 (MIC_OPEN_REQ) -> host writes MIC_OPEN
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x08})
	waitForCondition(t, time.Second, func() bool {
		for _, w := range dev.getWrites() {
			if bytes.Equal(w.data, []byte{0x0C, 0x00}) && !w.withResponse {
				return true
			}
		}
		return false
	}, "MIC_OPEN written withoutResponse")

	// Remote sends AUDIO_START (0x04, interaction=1, codec=16kHz, sessionID=3)
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x04, 0x01, 0x02, 0x03})
	waitForCondition(t, time.Second, func() bool {
		return ctrl.Snapshot().VoiceStreaming
	}, "VoiceStreaming true")

	// Remote sends AUDIO_SYNC (0x0A) + 240 bytes of ADPCM audio split into 12 x 20-byte MTU notifications (2 frames = 480 samples)
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0A, 0x00, 0x00, 0x00, 0x00, 0x10, 12})
	adpcmChunk := bytes.Repeat([]byte{0x7A}, 20)
	for range 12 {
		dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, adpcmChunk)
	}

	waitForCondition(t, time.Second, func() bool {
		return host.AudioStats().WrittenSamples >= 480
	}, "480 PCM samples written to macos.Host")

	snap = ctrl.Snapshot()
	if snap.VoiceRMS <= 0 || len(snap.Waveform) != WaveformBars || snap.Waveform[WaveformBars-1] <= 0 {
		t.Fatalf("expected non-zero VoiceRMS and waveform bar, got rms=%f lastBar=%f", snap.VoiceRMS, snap.Waveform[WaveformBars-1])
	}

	// Simulate 60s hardware remote timeout (0x00, 0x08)
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x00, 0x08})
	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return !s.VoiceStreaming && s.LastStopReason == "remote_timeout" && len(s.Recordings) == 1
	}, "voice stopped with remote_timeout and WAV saved")

	recID := ctrl.Snapshot().Recordings[0].ID

	// Play recording, verify playback completes, then delete it
	if err := ctrl.PlayRecording(recID); err != nil {
		t.Fatalf("PlayRecording failed: %v", err)
	}
	waitForCondition(t, time.Second, func() bool {
		return ctrl.Snapshot().PlayingRecordingID == ""
	}, "recording playback completed")

	if err := ctrl.DeleteRecording(recID); err != nil {
		t.Fatalf("DeleteRecording failed: %v", err)
	}
	if len(ctrl.Snapshot().Recordings) != 0 {
		t.Fatalf("expected 0 recordings after delete")
	}

	// Test tone works while idle
	beforeSamples := host.AudioStats().WrittenSamples
	if err := ctrl.PlayTestTone(); err != nil {
		t.Fatalf("PlayTestTone failed: %v", err)
	}
	if host.AudioStats().WrittenSamples-beforeSamples != atvv.SampleRate16k {
		t.Fatalf("expected 16000 test tone samples, got %d", host.AudioStats().WrittenSamples-beforeSamples)
	}

	subMu.Lock()
	if subUpdates == 0 {
		t.Fatal("expected subscriber notifications")
	}
	subMu.Unlock()
}

func TestFnTapPreRollAndDrainOrdering(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	_, _ = st.UpdateSettings(func(s *store.Settings) {
		s.VoiceTool = "typeless"
		s.VoiceKeyMode = "fn"
		s.SimulateFnTap = true
	})

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	dev := newFakeRC003Device("rc-fntap", "Mi RC", "RC001")
	dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
		}
	}
	mgr.devices[dev.id] = dev
	mgr.connected = []ble.DeviceInfo{{ID: dev.id, Name: dev.name}}

	ctrl := NewController(mgr, host, st, Options{
		FnTapStartDelay:     35 * time.Millisecond,
		FnTapDuration:       20 * time.Millisecond,
		FnTapDrainMaxWaitMs: 50,
	})
	defer ctrl.Close()

	ctrl.Start()
	waitForCondition(t, time.Second, func() bool {
		return ctrl.Snapshot().Phase == PhaseReady
	}, "ready via Stage 2 connected device")

	// Start voice and immediately push 120 bytes (1 frame) during the 35ms pre-roll delay
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x04, 0x01, 0x02, 0x01})
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().VoiceStreaming }, "streaming")
	dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, bytes.Repeat([]byte{0x7A}, 120))

	// Wait for opening Fn tap (down + up) + pre-roll flush
	waitForCondition(t, time.Second, func() bool {
		return host.AudioStats().WrittenSamples >= 240
	}, "pre-roll flushed after opening Fn tap")

	// Stop voice and wait for drain + closing Fn tap (down + up)
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x00, 0x00})
	waitForCondition(t, time.Second, func() bool {
		evs := host.getEvents()
		vkCount := 0
		for _, e := range evs {
			if e.kind == "voice_key" {
				vkCount++
			}
		}
		return vkCount >= 4
	}, "opening and closing Fn taps completed")

	// Verify exact ordering: voice_key(down) -> voice_key(up) -> pcm -> drain -> voice_key(down) -> voice_key(up)
	evs := host.getEvents()
	wantSeq := []struct {
		kind string
		down bool
	}{
		{"voice_key", true},
		{"voice_key", false},
		{"pcm", false},
		{"drain", false},
		{"voice_key", true},
		{"voice_key", false},
	}
	if len(evs) < len(wantSeq) {
		t.Fatalf("too few host events: %+v", evs)
	}
	for i, w := range wantSeq {
		if evs[i].kind != w.kind || (w.kind == "voice_key" && evs[i].down != w.down) {
			t.Fatalf("event[%d] = %+v, want %+v (all=%+v)", i, evs[i], w, evs)
		}
	}
}

func TestHIDGesturesExecuteHostActionsAndStats(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	_, _ = st.UpdateSettings(func(s *store.Settings) {
		m := s.ButtonMappings[atvv.ButtonOK]
		m.DoubleClick = "mouse_click"
		m.Hold = store.HoldConfig{Kind: atvv.HoldTrigger, Action: "scroll_down"}
		s.ButtonMappings[atvv.ButtonOK] = m
	})

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	ctrl := NewController(mgr, host, st, Options{
		ScanWindow: 5 * time.Second,
	})
	defer ctrl.Close()

	ctrl.UpdateSettings(func(s *store.Settings) {
		s.DoubleClickMs = 80
		s.LongPressMs = 300
	})
	ctrl.Start()

	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().HIDActive }, "HID active")

	// Press VolUp (no double-click configured -> immediate single click media volume_up)
	host.emitHID(0x0080)
	waitForCondition(t, time.Second, func() bool {
		return ctrl.Snapshot().ActiveButtons[atvv.ButtonVolUp]
	}, "VolUp active in snapshot")
	host.emitHID()

	// Double-click OK -> mouse_click
	host.emitHID(0x0028)
	time.Sleep(15 * time.Millisecond)
	host.emitHID()
	time.Sleep(20 * time.Millisecond)
	host.emitHID(0x0028)
	time.Sleep(15 * time.Millisecond)
	host.emitHID()

	waitForCondition(t, time.Second, func() bool {
		evs := host.getEvents()
		hasVol, hasClick := false, false
		for _, e := range evs {
			if e.kind == "media" && e.label == "volume_up" {
				hasVol = true
			}
			if e.kind == "click" {
				hasClick = true
			}
		}
		return hasVol && hasClick
	}, "media volume_up and mouse click executed")

	snap := ctrl.Snapshot()
	if snap.Stats.TotalPresses < 2 || snap.Stats.ButtonCounts[atvv.ButtonVolUp] < 1 || snap.Stats.ButtonCounts[atvv.ButtonOK] < 1 {
		t.Fatalf("expected HID presses recorded in stats, got %+v", snap.Stats)
	}
}

func Test8kHzRejectionARN9AndBatteryPollingFallback(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()

	// Device 1: 8 kHz only -> rejected during CAPS_RESP
	dev8k := newFakeRC003Device("dev-8k", "Mi RC", "RC001")
	dev8k.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			dev8k.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x00, 0x04, 0x00, 0x01, 0x00, 0x78, 0x00, 0x14})
		}
	}
	mgr.devices[dev8k.id] = dev8k

	// Device 2: ARN9 model (lowNibbleFirst) with read-only Battery (no notify -> polling fallback)
	devARN9 := newFakeRC003Device("dev-arn9", "ARN9", "ARN9")
	devARN9.services[1].Characteristics[0].Properties = []string{"read"} // remove notify
	devARN9.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			devARN9.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
		}
	}
	mgr.devices[devARN9.id] = devARN9

	ctrl := NewController(mgr, host, st, Options{
		BatteryPollInterval: 25 * time.Millisecond,
	})
	defer ctrl.Close()
	ctrl.Start()

	// Connect to 8 kHz device -> must reject and enter waiting_reconnect
	ctrl.Connect(dev8k.id)
	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return s.Phase == PhaseWaitingReconnect && s.LastError != ""
	}, "8 kHz rejection triggers recovery")

	// Connect to ARN9 device -> Ready, LowNibbleFirst=true, battery polled automatically
	ctrl.Connect(devARN9.id)
	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return s.Phase == PhaseReady && s.ConnectedDevice != nil && s.ConnectedDevice.LowNibbleFirst
	}, "ARN9 ready with lowNibbleFirst=true")

	// Mutate battery value and verify polling picks it up without notifications
	devARN9.mu.Lock()
	devARN9.readValues[atvv.CharBatteryLevel] = []byte{64}
	devARN9.mu.Unlock()

	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return s.ConnectedDevice != nil && s.ConnectedDevice.BatteryLevel == 64
	}, "battery poll fallback updated level to 64")
}

func TestVoiceWarningsImplicitStartAndCancelledOpenSuppression(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	dev := newFakeRC003Device("rc-warn", "Mi RC", "RC003")
	dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
		}
	}
	mgr.devices[dev.id] = dev

	var clockMu sync.Mutex
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceNow := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	ctrl := NewController(mgr, host, st, Options{
		Now:                      getNow,
		VoiceTickInterval:        10 * time.Millisecond,
		CancelledOpenSuppression: 2 * time.Second,
		ImplicitStartGrace:       300 * time.Millisecond,
	})
	defer ctrl.Close()
	ctrl.Start()

	ctrl.Connect(dev.id)
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().Phase == PhaseReady }, "ready")

	// Cancelled-open suppression: RequestMicClose while idle sets cancelledOpenAt -> late AUDIO_START ignored
	if err := ctrl.RequestMicClose(); err != nil {
		t.Fatalf("RequestMicClose: %v", err)
	}
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x04, 0x01, 0x02, 0x01})
	time.Sleep(25 * time.Millisecond)
	if ctrl.Snapshot().VoiceStreaming {
		t.Fatal("late AUDIO_START within 2s suppression window should be ignored")
	}

	// Advance past 2s suppression -> implicit audio start on raw audio packet
	advanceNow(3 * time.Second)
	dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, bytes.Repeat([]byte{0x7A}, 120))
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().VoiceStreaming }, "implicit audio start")

	// Advance to 54s -> warning; advance to 58s -> critical
	advanceNow(54 * time.Second)
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().VoiceWarning == "warning" }, "53s warning")

	advanceNow(4 * time.Second)
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().VoiceWarning == "critical" }, "57s critical")
}

func TestRecoveryBudgetLimits(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	rb := NewRecoveryBudget(func() time.Time { return now })

	// Episode 1: allows 3 attempts, 4th blocked within 60s
	for i := range 3 {
		d, ok := rb.NextDelay()
		if !ok {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
		if i == 1 && d != 3*time.Second {
			t.Fatalf("attempt 2 delay = %s, want 3s", d)
		}
		if i == 2 && d != 10*time.Second {
			t.Fatalf("attempt 3 delay = %s, want 10s", d)
		}
		rb.RecordAttempt()
		rb.RecordFailure(i == 0)
	}
	if !rb.BypassCachedTarget() {
		t.Fatal("expected cached target bypass active for 60s")
	}
	if _, ok := rb.NextDelay(); ok {
		t.Fatal("4th attempt in same 60s episode should be denied")
	}

	// Advance 61s -> Episode 2 allows 3 more attempts (total 6 in 10 min)
	now = now.Add(61 * time.Second)
	if rb.BypassCachedTarget() {
		t.Fatal("cached target cooldown should have expired")
	}
	for i := range 3 {
		if _, ok := rb.NextDelay(); !ok {
			t.Fatalf("episode 2 attempt %d should be allowed", i+1)
		}
		rb.RecordAttempt()
		rb.RecordFailure(false)
	}

	// Advance another 61s -> still within 10-minute rolling window (6 attempts already used -> denied)
	now = now.Add(61 * time.Second)
	if _, ok := rb.NextDelay(); ok {
		t.Fatal("7th attempt in 10-minute rolling window should be denied")
	}

	// Verify connect error exhaustion pauses cleanly in Controller
	if errors.Is(ble.ErrDeviceNotFound, ble.ErrTimeout) {
		t.Fatal("sanity check")
	}
}

func TestPermissionsAutoRefreshOnAdapterStateChangeAndConnect(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	mgr := newFakeBLEManager()
	mgr.state = ble.AdapterUnknown

	host := newFakeMacOSHost()
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "not_determined",
		InputMonitoring: "denied",
		Accessibility:   "denied",
	})

	dev := newFakeRC003Device("rc-perm", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
	capsGate := make(chan struct{})
	dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			go func() {
				<-capsGate
				dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
			}()
		}
	}
	mgr.devices[dev.id] = dev

	ctrl := NewController(mgr, host, st, Options{
		ScanWindow: 5 * time.Second,
	})
	defer ctrl.Close()

	// Verify c.mu is never held while host.CheckPermissions() runs (Snapshot() would deadlock if it were).
	host.mu.Lock()
	host.onCheckPerms = func() {
		_ = ctrl.Snapshot()
	}
	host.mu.Unlock()

	ctrl.Start()

	if got := ctrl.Snapshot().Permissions.Bluetooth; got != "not_determined" {
		t.Fatalf("initial Bluetooth permission = %q, want not_determined", got)
	}

	// 1. Adapter state transition to powered_on refreshes Permissions automatically.
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "denied",
		Accessibility:   "denied",
	})
	mgr.emitStateChange(ble.AdapterPoweredOn)

	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return s.AdapterState == ble.AdapterPoweredOn && s.Permissions.Bluetooth == "granted"
	}, "Permissions refreshed on OnStateChange(powered_on)")

	// 2. Successful BLE Connect refreshes Permissions before/at PhaseDiscovering/PhaseAwaitingCaps.
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "granted",
		Accessibility:   "denied",
	})
	ctrl.Connect(dev.id)

	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return s.Phase == PhaseAwaitingCaps && s.Permissions.InputMonitoring == "granted"
	}, "Permissions refreshed after BLE Connect")

	// 3. Entering PhaseReady refreshes Permissions again.
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "granted",
		Accessibility:   "granted",
	})
	close(capsGate)

	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return s.Phase == PhaseReady && s.Permissions.Accessibility == "granted"
	}, "Permissions refreshed on entering PhaseReady")
}

func TestVoiceKeyMappingLifecycle(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	host.voiceMappingCount = 1

	dev := newFakeRC003Device("rc-map", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
	dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
		}
	}
	mgr.devices[dev.id] = dev

	ctrl := NewController(mgr, host, st, Options{
		ScanWindow: 5 * time.Second,
	})

	// Prove c.mu is never held when ApplyVoiceKeyMapping runs.
	host.mu.Lock()
	host.onApplyMapping = func() {
		_ = ctrl.Snapshot()
	}
	host.mu.Unlock()

	// 1. Start() applies voice key mapping BEFORE opening HID (fail-closed: customMappingEnabled=false),
	//    then opens HID monitor, and immediately re-applies mapping with customMappingEnabled=true once active.
	ctrl.Start()
	order := host.getCallOrder()
	if len(order) < 3 || order[0] != "apply_mapping" || order[1] != "start_hid" || order[2] != "apply_mapping" {
		t.Fatalf("expected startup order [apply_mapping, start_hid, apply_mapping], got %v", order)
	}
	calls := host.getVoiceMappingCalls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 ApplyVoiceKeyMapping calls on Start, got %d (%+v)", len(calls), calls)
	}
	if calls[0].vendorID != atvv.XiaomiVendorID || calls[0].productID != atvv.XiaomiProductID || calls[0].voiceKeyMode != "fn" || calls[0].simulateFnTap || calls[0].customMappingEnabled {
		t.Fatalf("unexpected pre-HID Start mapping call (must be fail-closed): %+v", calls[0])
	}
	if calls[1].vendorID != atvv.XiaomiVendorID || calls[1].productID != atvv.XiaomiProductID || calls[1].voiceKeyMode != "fn" || calls[1].simulateFnTap || !calls[1].customMappingEnabled {
		t.Fatalf("unexpected post-HID Start mapping call: %+v", calls[1])
	}

	// 2. Entering PhaseReady re-applies mapping for newly connected remote.
	ctrl.Connect(dev.id)
	waitForCondition(t, time.Second, func() bool {
		return ctrl.Snapshot().Phase == PhaseReady
	}, "PhaseReady")
	calls = host.getVoiceMappingCalls()
	if len(calls) != 3 {
		t.Fatalf("expected 3 ApplyVoiceKeyMapping calls after PhaseReady, got %d (%+v)", len(calls), calls)
	}

	// 3. Updating unrelated setting does NOT re-apply mapping.
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.Language = "zh-Hans"
	})
	if got := len(host.getVoiceMappingCalls()); got != 3 {
		t.Fatalf("unrelated setting should not trigger ApplyVoiceKeyMapping, got %d calls", got)
	}

	// 4. Updating VoiceKeyMode / SimulateFnTap / CustomMappingEnabled triggers ApplyVoiceKeyMapping.
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.VoiceKeyMode = "left_option"
		s.SimulateFnTap = true
		s.CustomMappingEnabled = false
	})
	calls = host.getVoiceMappingCalls()
	if len(calls) != 4 {
		t.Fatalf("expected 4 ApplyVoiceKeyMapping calls after UpdateSettings, got %d", len(calls))
	}
	if calls[3].voiceKeyMode != "left_option" || !calls[3].simulateFnTap || calls[3].customMappingEnabled {
		t.Fatalf("unexpected UpdateSettings mapping call: %+v", calls[3])
	}

	// 5. ImportConfig changing mapping fields triggers ApplyVoiceKeyMapping.
	rawImport := []byte(`{"voice_key_mode":"fn","simulate_fn_tap":false,"custom_mapping_enabled":true}`)
	if _, err := ctrl.ImportConfig(rawImport); err != nil {
		t.Fatalf("ImportConfig failed: %v", err)
	}
	calls = host.getVoiceMappingCalls()
	if len(calls) != 5 {
		t.Fatalf("expected 5 ApplyVoiceKeyMapping calls after ImportConfig, got %d", len(calls))
	}
	if calls[4].voiceKeyMode != "fn" || calls[4].simulateFnTap || !calls[4].customMappingEnabled {
		t.Fatalf("unexpected ImportConfig mapping call: %+v", calls[4])
	}

	// 6. Close() calls ClearVoiceKeyMapping with Xiaomi VID/PID.
	ctrl.Close()
	clears := host.getClearMappingCalls()
	if len(clears) != 1 || clears[0] != [2]int{atvv.XiaomiVendorID, atvv.XiaomiProductID} {
		t.Fatalf("expected 1 ClearVoiceKeyMapping(0x2717, 0x32B8) on Close, got %+v", clears)
	}
}

func TestFailClosedKeyNeutralizationAndHIDRetryOnRefresh(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "denied",
		Accessibility:   "denied",
	})
	host.hidStartErr = macos.ErrPermissionDenied

	ctrl := NewController(mgr, host, st, Options{
		ScanWindow:             5 * time.Second,
		PermissionPollInterval: -1, // deterministic explicit RefreshPermissions testing
	})
	defer ctrl.Close()

	// 1. Start fails HID open -> HIDActive=false, ordinary keys NOT neutralized (effectiveCustom=false).
	ctrl.Start()
	snap := ctrl.Snapshot()
	if snap.HIDActive {
		t.Fatalf("expected HIDActive=false when Input Monitoring denied")
	}
	calls := host.getVoiceMappingCalls()
	if len(calls) != 1 || calls[0].customMappingEnabled {
		t.Fatalf("expected 1 ApplyVoiceKeyMapping with customMappingEnabled=false, got %+v", calls)
	}

	// 2. Grant Input Monitoring only (Accessibility still denied) -> RefreshPermissions starts HID,
	//    but ordinary keys STILL stay un-neutralized (effectiveCustom=false).
	host.mu.Lock()
	host.hidStartErr = nil
	host.mu.Unlock()
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "granted",
		Accessibility:   "denied",
	})
	ctrl.RefreshPermissions()

	snap = ctrl.Snapshot()
	if !snap.HIDActive || snap.HIDError != "" {
		t.Fatalf("expected RefreshPermissions to start HID monitor cleanly, got HIDActive=%v HIDError=%q", snap.HIDActive, snap.HIDError)
	}
	calls = host.getVoiceMappingCalls()
	if len(calls) != 2 || calls[1].customMappingEnabled {
		t.Fatalf("expected effectiveCustom=false while Accessibility denied, got %+v", calls)
	}

	// 3. Grant Accessibility -> RefreshPermissions activates effectiveCustom=true!
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "granted",
		Accessibility:   "granted",
	})
	ctrl.RefreshPermissions()

	calls = host.getVoiceMappingCalls()
	if len(calls) != 3 || !calls[2].customMappingEnabled {
		t.Fatalf("expected effectiveCustom=true once both HIDActive and Accessibility granted, got %+v", calls)
	}

	// 4. Revoke Accessibility -> RefreshPermissions immediately reverts effectiveCustom=false.
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "granted",
		Accessibility:   "denied",
	})
	ctrl.RefreshPermissions()

	calls = host.getVoiceMappingCalls()
	if len(calls) != 4 || calls[3].customMappingEnabled {
		t.Fatalf("expected effectiveCustom=false after Accessibility revoked, got %+v", calls)
	}
}

func TestPermissionWatcherAutoStartsHIDAndSyncsMapping(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "denied",
		Accessibility:   "denied",
	})
	host.hidStartErr = macos.ErrPermissionDenied

	ctrl := NewController(mgr, host, st, Options{
		ScanWindow:             5 * time.Second,
		PermissionPollInterval: 15 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.Start()
	if ctrl.Snapshot().HIDActive {
		t.Fatalf("expected HIDActive=false initially")
	}

	// Flip both permissions to granted without calling RefreshPermissions().
	host.mu.Lock()
	host.hidStartErr = nil
	host.mu.Unlock()
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "granted",
		Accessibility:   "granted",
	})

	waitForCondition(t, time.Second, func() bool {
		if !ctrl.Snapshot().HIDActive {
			return false
		}
		calls := host.getVoiceMappingCalls()
		return len(calls) > 0 && calls[len(calls)-1].customMappingEnabled
	}, "background watcher auto-started HID monitor and activated effectiveCustom")
}

func TestActionPermissionDeniedLogsWarningSkipsFakeStatsAndRefreshes(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	ctrl := NewController(mgr, host, st, Options{
		ScanWindow:             5 * time.Second,
		PermissionPollInterval: -1,
	})
	defer ctrl.Close()

	ctrl.Start()
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().HIDActive }, "HID active")

	// Simulate Accessibility revoked at runtime so SendKeyStroke returns ErrPermissionDenied.
	host.mu.Lock()
	host.sendKeyStrokeErr = macos.ErrPermissionDenied
	host.mu.Unlock()
	host.setPermissions(macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "granted",
		Accessibility:   "denied",
	})

	// OK button defaults to single-click "return" (ActionKeyStroke) with no double-click.
	host.emitHID(0x0028)
	host.emitHID()

	waitForCondition(t, time.Second, func() bool {
		s := ctrl.Snapshot()
		return s.Permissions.Accessibility == "denied"
	}, "RefreshPermissions triggered after ErrPermissionDenied")

	snap := ctrl.Snapshot()
	if snap.Stats.TotalPresses != 0 || len(snap.Stats.ButtonCounts) != 0 {
		t.Fatalf("expected 0 stats recorded when action failed with ErrPermissionDenied, got %+v", snap.Stats)
	}

	foundWarn := false
	for _, entry := range snap.Logs {
		if entry.Level == "warn" && entry.Category == "hid" && bytes.Contains([]byte(entry.Message), []byte("Accessibility permission denied")) {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected warn log about Accessibility permission denied, got logs=%+v", snap.Logs)
	}

	calls := host.getVoiceMappingCalls()
	if len(calls) == 0 || calls[len(calls)-1].customMappingEnabled {
		t.Fatalf("expected effectiveCustom reverted to false after ErrPermissionDenied refresh, got %+v", calls)
	}
}

func TestAudioFrameBroadcastThrottlingPreservesAllPCM(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	dev := newFakeRC003Device("rc-throttle", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
	dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
		}
	}
	mgr.devices[dev.id] = dev

	var clockMu sync.Mutex
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	ctrl := NewController(mgr, host, st, Options{
		Now:                    func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now },
		PermissionPollInterval: -1,
		VoiceTickInterval:      10 * time.Second,
	})
	defer ctrl.Close()
	ctrl.Start()

	ctrl.Connect(dev.id)
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().Phase == PhaseReady }, "ready")

	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x04, 0x01, 0x02, 0x01})
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().VoiceStreaming }, "streaming")

	var subMu sync.Mutex
	audioBroadcasts := 0
	unsub := ctrl.Subscribe(func(s Snapshot) {
		if s.VoiceStreaming {
			subMu.Lock()
			audioBroadcasts++
			subMu.Unlock()
		}
	})
	defer unsub()

	// Emit 10 consecutive 120-byte ADPCM frames (2400 samples) within the same 50ms window.
	frame := bytes.Repeat([]byte{0x7A}, 120)
	for range 10 {
		dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, frame)
	}

	waitForCondition(t, time.Second, func() bool {
		return host.AudioStats().WrittenSamples >= 2400
	}, "all 2400 PCM samples written unthrottled")

	subMu.Lock()
	got := audioBroadcasts
	subMu.Unlock()
	if got != 1 {
		t.Fatalf("expected 1 throttled subscriber broadcast for 10 frames within 50ms window, got %d", got)
	}
}

func TestWaveformTelemetryBinningRingWrapResetAndZeroAlloc(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	dev := newFakeRC003Device("rc-wave", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
	dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
		if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
			dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
		}
	}
	mgr.devices[dev.id] = dev

	var clockMu sync.Mutex
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceNow := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	ctrl := NewController(mgr, host, st, Options{
		Now:                    getNow,
		PermissionPollInterval: -1,
		VoiceTickInterval:      10 * time.Millisecond,
	})
	defer ctrl.Close()
	ctrl.Start()

	// Initial idle telemetry
	wt0 := ctrl.WaveformTelemetry()
	if wt0.Streaming || wt0.Seq != 0 || wt0.BarCount != 0 || wt0.RMS != 0 {
		t.Fatalf("unexpected initial WaveformTelemetry: %+v", wt0)
	}

	ctrl.Connect(dev.id)
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().Phase == PhaseReady }, "ready")

	// 1. Start voice streaming -> Streaming=true, StartedAt populated, clean zero bars.
	session1Start := getNow()
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x04, 0x01, 0x02, 0x01})
	waitForCondition(t, time.Second, func() bool { return ctrl.WaveformTelemetry().Streaming }, "streaming true")

	wt := ctrl.WaveformTelemetry()
	snap := ctrl.Snapshot()
	if !wt.StartedAt.Equal(session1Start) || !snap.VoiceStartedAt.Equal(session1Start) {
		t.Fatalf("StartedAt mismatch: telemetry=%v snap=%v want=%v", wt.StartedAt, snap.VoiceStartedAt, session1Start)
	}
	if wt.Seq != 0 || wt.BarCount != 0 || !wt.LastBarAt.IsZero() {
		t.Fatalf("expected clean session start telemetry, got Seq=%d BarCount=%d LastBarAt=%v", wt.Seq, wt.BarCount, wt.LastBarAt)
	}

	// 2. Single 120B ADPCM frame = 240 samples (< WaveformBinSamples=480) -> Seq stays 0.
	loudFrame := bytes.Repeat([]byte{0x7A}, 120)
	dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, loudFrame)
	waitForCondition(t, time.Second, func() bool { return host.AudioStats().WrittenSamples >= 240 }, "240 samples written")

	wt = ctrl.WaveformTelemetry()
	if wt.Seq != 0 || wt.BarCount != 0 {
		t.Fatalf("240 samples should not finalize a 480-sample bar yet, got Seq=%d BarCount=%d", wt.Seq, wt.BarCount)
	}
	if wt.RMS <= 0 {
		t.Fatalf("expected live RMS > 0 after first 240-sample frame, got %f", wt.RMS)
	}

	// 3. Second 120B ADPCM frame -> 480 samples total -> exactly 1 bar emitted!
	advanceNow(30 * time.Millisecond)
	firstBarTime := getNow()
	dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, loudFrame)
	waitForCondition(t, time.Second, func() bool { return ctrl.WaveformTelemetry().Seq == 1 }, "Seq == 1 after 480 samples")

	wt = ctrl.WaveformTelemetry()
	if wt.BarCount != 1 || wt.Bars[WaveformBars-1] <= 0 || wt.Bars[WaveformBars-2] != 0 {
		t.Fatalf("expected 1 right-aligned bar at Bars[%d], got BarCount=%d last=%f prev=%f",
			WaveformBars-1, wt.BarCount, wt.Bars[WaveformBars-1], wt.Bars[WaveformBars-2])
	}
	if !wt.LastBarAt.Equal(firstBarTime) {
		t.Fatalf("LastBarAt = %v, want %v", wt.LastBarAt, firstBarTime)
	}
	snap = ctrl.Snapshot()
	if snap.WaveformSeq != 1 || len(snap.Waveform) != WaveformBars || snap.Waveform[WaveformBars-1] != wt.Bars[WaveformBars-1] {
		t.Fatalf("Snapshot waveform out of sync with Telemetry: snapSeq=%d snapLast=%f wtLast=%f",
			snap.WaveformSeq, snap.Waveform[WaveformBars-1], wt.Bars[WaveformBars-1])
	}

	// 4. Stream past WaveformBars (160) to verify ring wrap: send 175 more bins (350 frames = 176 total bins).
	// Finish with 20 silent bins (after resetting decoder via AUDIO_SYNC to 0,0) so we can verify chronological ordering.
	for range 155 {
		advanceNow(30 * time.Millisecond)
		dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, loudFrame)
		dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, loudFrame)
	}
	// Reset decoder to silent state (predictor=0, stepIndex=0) and send 20 quiet bins (bytes 0x08/0x80 oscillates near 0).
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0A, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	quietFrame := bytes.Repeat([]byte{0x08}, 120)
	for range 20 {
		advanceNow(30 * time.Millisecond)
		dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, quietFrame)
		dev.emitNotify(atvv.ServiceATVV, atvv.CharAudio, quietFrame)
	}

	waitForCondition(t, 2*time.Second, func() bool {
		return ctrl.WaveformTelemetry().Seq == 176
	}, "Seq == 176 after ring wrap")

	wt = ctrl.WaveformTelemetry()
	if wt.BarCount != WaveformBars {
		t.Fatalf("BarCount = %d after 176 bars, want %d", wt.BarCount, WaveformBars)
	}
	// Oldest retained bar (Bars[0]) came from the loud section; newest bar (Bars[WaveformBars-1]) came from quiet section.
	if wt.Bars[0] <= 0.5 || wt.Bars[WaveformBars-1] >= wt.Bars[0] {
		t.Fatalf("expected loud older bar and decayed quiet newest bar after ring wrap, got oldest=%f newest=%f",
			wt.Bars[0], wt.Bars[WaveformBars-1])
	}
	snap = ctrl.Snapshot()
	if snap.WaveformSeq != 176 {
		t.Fatalf("Snapshot.WaveformSeq = %d, want 176", snap.WaveformSeq)
	}
	for i := range WaveformBars {
		if snap.Waveform[i] != wt.Bars[i] {
			t.Fatalf("Snapshot.Waveform[%d] (%f) != WaveformTelemetry.Bars[%d] (%f)", i, snap.Waveform[i], i, wt.Bars[i])
		}
	}

	// 5. Verify warning state mirrors into WaveformTelemetry.
	advanceNow(50 * time.Second) // total > 55s -> warning
	waitForCondition(t, time.Second, func() bool {
		return ctrl.WaveformTelemetry().Warning == "warning"
	}, "WaveformTelemetry warning at >=53s")
	advanceNow(4 * time.Second) // total > 59s -> critical
	waitForCondition(t, time.Second, func() bool {
		return ctrl.WaveformTelemetry().Warning == "critical"
	}, "WaveformTelemetry critical at >=57s")

	// 6. Zero allocations and zero c.mu contention for WaveformTelemetry() while streaming!
	ctrl.mu.Lock()
	var sink WaveformTelemetry
	allocs := testing.AllocsPerRun(100, func() {
		sink = ctrl.WaveformTelemetry()
	})
	ctrl.mu.Unlock()
	if allocs != 0 {
		t.Fatalf("Controller.WaveformTelemetry() allocated %.1f allocs/run, want 0", allocs)
	}
	if sink.Seq != 176 {
		t.Fatalf("unexpected sink.Seq = %d", sink.Seq)
	}

	// 7. Stop voice streaming -> Streaming=false, Warning="", RMS=0, frozen bars preserved!
	savedBars := wt.Bars
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x00, 0x00})
	waitForCondition(t, time.Second, func() bool { return !ctrl.WaveformTelemetry().Streaming }, "streaming stopped")

	wtStopped := ctrl.WaveformTelemetry()
	if wtStopped.Streaming || wtStopped.Warning != "" || wtStopped.RMS != 0 {
		t.Fatalf("unexpected stopped telemetry: Streaming=%v Warning=%q RMS=%f",
			wtStopped.Streaming, wtStopped.Warning, wtStopped.RMS)
	}
	if wtStopped.Seq != 176 || wtStopped.BarCount != WaveformBars || wtStopped.Bars != savedBars {
		t.Fatalf("stopVoiceStreaming must preserve frozen waveform history: Seq=%d BarCount=%d",
			wtStopped.Seq, wtStopped.BarCount)
	}

	// 8. Start a NEW voice session -> clean reset of Bars, BarCount, Seq, StartedAt, LastBarAt.
	advanceNow(2 * time.Second)
	session2Start := getNow()
	dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x04, 0x01, 0x02, 0x02})
	waitForCondition(t, time.Second, func() bool {
		cur := ctrl.WaveformTelemetry()
		return cur.Streaming && cur.Seq == 0
	}, "new voice session reset")

	wtReset := ctrl.WaveformTelemetry()
	if wtReset.BarCount != 0 || wtReset.Seq != 0 || !wtReset.LastBarAt.IsZero() || !wtReset.StartedAt.Equal(session2Start) {
		t.Fatalf("unexpected telemetry after new session reset: %+v", wtReset)
	}
	for i, v := range wtReset.Bars {
		if v != 0 {
			t.Fatalf("expected zeroed Bars[%d] after new session reset, got %f", i, v)
		}
	}
	snapReset := ctrl.Snapshot()
	if snapReset.WaveformSeq != 0 || !snapReset.VoiceStartedAt.Equal(session2Start) {
		t.Fatalf("unexpected Snapshot after new session reset: seq=%d startedAt=%v",
			snapReset.WaveformSeq, snapReset.VoiceStartedAt)
	}
}

func TestHoldRepeatSingleImmediateAndRepeat(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	ctrl.UpdateSettings(func(s *store.Settings) {
		s.LongPressMs = 400
		s.ButtonMappings[atvv.ButtonUp] = store.ButtonMapping{
			SingleClick: "arrow_up",
			Hold:        store.HoldConfig{Kind: atvv.HoldRepeatSingle},
		}
	})
	host.clearEvents()

	// Press emits first keystroke immediately (arrow_up = keyCode 126).
	host.emitHID(atvv.ButtonUsage(atvv.ButtonUp))
	evs := host.getEvents()
	if len(evs) != 1 || evs[0].kind != "key_stroke" || evs[0].n != 126 {
		t.Fatalf("on Press: events = %+v, want 1 arrow_up key_stroke", evs)
	}

	// Just before LongPressDelay (399ms) -> no repeat yet.
	sched.Advance(399 * time.Millisecond)
	if got := len(host.getEvents()); got != 1 {
		t.Fatalf("at 399ms: events = %d, want 1", got)
	}

	// Cross 400ms -> 2nd click; +250ms (500ms, 600ms) -> 3rd & 4th clicks.
	sched.Advance(251 * time.Millisecond)
	if got := len(host.getEvents()); got != 4 {
		t.Fatalf("at 650ms: events = %d (%+v), want 4", got, host.getEvents())
	}

	// Release stops repeating cleanly.
	host.emitHID()
	sched.Advance(time.Second)
	if got := len(host.getEvents()); got != 4 {
		t.Fatalf("after release: events = %d, want 4", got)
	}
}

func TestHoldTriggerOnceAndRepeat(t *testing.T) {
	t.Run("Once", func(t *testing.T) {
		ctrl, _, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		ctrl.UpdateSettings(func(s *store.Settings) {
			s.LongPressMs = 400
			s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
				SingleClick: "return",
				Hold:        store.HoldConfig{Kind: atvv.HoldTrigger, Action: "scroll_down", Repeat: false},
			}
		})
		host.clearEvents()

		// Short tap -> SingleClick ("return" = 36) on release.
		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		sched.Advance(100 * time.Millisecond)
		host.emitHID()
		evs := host.getEvents()
		if len(evs) != 1 || evs[0].kind != "key_stroke" || evs[0].n != 36 {
			t.Fatalf("short tap: events = %+v, want [key_stroke 36]", evs)
		}

		// Hold past 400ms -> scroll_down fires ONCE, no repeat, no return on release.
		host.clearEvents()
		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		sched.Advance(399 * time.Millisecond)
		if got := len(host.getEvents()); got != 0 {
			t.Fatalf("at 399ms: events = %+v, want []", host.getEvents())
		}
		sched.Advance(time.Millisecond)
		evs = host.getEvents()
		if len(evs) != 1 || evs[0].kind != "scroll" || evs[0].n != -4 {
			t.Fatalf("at 400ms: events = %+v, want [scroll -4]", evs)
		}
		sched.Advance(500 * time.Millisecond)
		host.emitHID()
		if got := len(host.getEvents()); got != 1 {
			t.Fatalf("HoldTrigger(Repeat=false) must fire once, got %+v", host.getEvents())
		}
	})

	t.Run("Repeat", func(t *testing.T) {
		ctrl, _, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		ctrl.UpdateSettings(func(s *store.Settings) {
			s.LongPressMs = 400
			s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
				SingleClick: "return",
				Hold:        store.HoldConfig{Kind: atvv.HoldTrigger, Action: "scroll_down", Repeat: true},
			}
		})
		host.clearEvents()

		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		// 400ms -> 1st; 500ms -> 2nd; 600ms -> 3rd.
		sched.Advance(650 * time.Millisecond)
		host.emitHID()
		sched.Advance(500 * time.Millisecond)

		evs := host.getEvents()
		if len(evs) != 3 {
			t.Fatalf("HoldTrigger(Repeat=true) for 650ms: got %d events (%+v), want 3", len(evs), evs)
		}
		for i, ev := range evs {
			if ev.kind != "scroll" || ev.n != -4 {
				t.Fatalf("event[%d] = %+v, want scroll -4", i, ev)
			}
		}
	})
}

func TestHoldKeepImmediateKeyStroke(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	ctrl.UpdateSettings(func(s *store.Settings) {
		s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
			SingleClick: "space",
			Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
		}
		s.ButtonMappings[atvv.ButtonMenu] = store.ButtonMapping{
			SingleClick: "copy",
			Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
		}
	})
	host.clearEvents()

	// 1. Press ButtonOK -> immediate SendKeyEvent(space=49, true), NO SendKeyStroke.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	kevs := host.getKeyEvents()
	if len(kevs) != 1 || kevs[0].stroke.KeyCode != 49 || !kevs[0].down {
		t.Fatalf("on Press: keyEvents = %+v, want [keyCode=49 down=true]", kevs)
	}
	for _, ev := range host.getEvents() {
		if ev.kind == "key_stroke" {
			t.Fatalf("immediate HoldKeep must not call SendKeyStroke, got %+v", host.getEvents())
		}
	}
	if snap := ctrl.Snapshot(); snap.Stats.TotalPresses != 1 || snap.Stats.ActionCounts["space"] != 1 {
		t.Fatalf("expected 1 press stat on HoldStart, got %+v", snap.Stats)
	}

	// Holding for 1s emits no additional key events or stats.
	sched.Advance(time.Second)
	if got := len(host.getKeyEvents()); got != 1 {
		t.Fatalf("while held: keyEvents = %d, want 1", got)
	}

	// Release -> SendKeyEvent(space=49, false), stats stay at 1.
	host.emitHID()
	kevs = host.getKeyEvents()
	if len(kevs) != 2 || kevs[1].stroke.KeyCode != 49 || kevs[1].down {
		t.Fatalf("on Release: keyEvents = %+v, want [49 down, 49 up]", kevs)
	}
	if snap := ctrl.Snapshot(); snap.Stats.TotalPresses != 1 {
		t.Fatalf("HoldEnd must not increment press stats, got %+v", snap.Stats)
	}

	// 2. Modifier-bearing preset (copy = Cmd+C, keyCode 8) preserves modifiers on down and up.
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonMenu))
	sched.Advance(100 * time.Millisecond)
	host.emitHID()
	kevs = host.getKeyEvents()
	wantDown := macos.KeyStroke{KeyCode: 8, Cmd: true}
	if len(kevs) != 2 || kevs[0].stroke != wantDown || !kevs[0].down || kevs[1].stroke != wantDown || kevs[1].down {
		t.Fatalf("modifier HoldKeep keyEvents = %+v, want down+up of %+v", kevs, wantDown)
	}
}

func TestHoldKeepDelayedKeyStroke(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	ctrl.UpdateSettings(func(s *store.Settings) {
		s.LongPressMs = 400
		s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
			SingleClick: "return",
			Hold:        store.HoldConfig{Kind: atvv.HoldKeep, Action: "space"},
		}
	})
	host.clearEvents()

	// 1. Short tap (<400ms) -> SendKeyStroke(return=36), zero SendKeyEvent calls.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	sched.Advance(120 * time.Millisecond)
	host.emitHID()
	if got := host.getKeyEvents(); len(got) != 0 {
		t.Fatalf("short tap on delayed HoldKeep must not call SendKeyEvent, got %+v", got)
	}
	evs := host.getEvents()
	if len(evs) != 1 || evs[0].kind != "key_stroke" || evs[0].n != 36 {
		t.Fatalf("short tap on delayed HoldKeep: events = %+v, want [key_stroke 36]", evs)
	}

	// 2. Hold >= 400ms -> SendKeyEvent(space=49, true) at 400ms, SendKeyEvent(space=49, false) on Release, no return!
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	sched.Advance(399 * time.Millisecond)
	if got := len(host.getKeyEvents()); got != 0 {
		t.Fatalf("at 399ms: keyEvents = %+v, want []", host.getKeyEvents())
	}
	sched.Advance(time.Millisecond)
	kevs := host.getKeyEvents()
	if len(kevs) != 1 || kevs[0].stroke.KeyCode != 49 || !kevs[0].down {
		t.Fatalf("at 400ms: keyEvents = %+v, want [49 down]", kevs)
	}
	sched.Advance(500 * time.Millisecond)
	host.emitHID()
	kevs = host.getKeyEvents()
	if len(kevs) != 2 || kevs[1].stroke.KeyCode != 49 || kevs[1].down {
		t.Fatalf("on Release: keyEvents = %+v, want [49 down, 49 up]", kevs)
	}
	for _, ev := range host.getEvents() {
		if ev.kind == "key_stroke" {
			t.Fatalf("delayed HoldKeep release must not leak SingleClick return, got %+v", host.getEvents())
		}
	}
}

func TestHoldKeepMouseClick(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	// 1. Immediate HoldKeep mouse_click.
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.LongPressMs = 400
		s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
			SingleClick: "mouse_click",
			Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
		}
	})
	host.clearEvents()

	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	if got := host.getMouseHeldCalls(); len(got) != 1 || !got[0] {
		t.Fatalf("immediate mouse HoldKeep Press: calls = %v, want [true]", got)
	}
	sched.Advance(500 * time.Millisecond)
	host.emitHID()
	if got := host.getMouseHeldCalls(); len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("immediate mouse HoldKeep Release: calls = %v, want [true false]", got)
	}
	if snap := ctrl.Snapshot(); snap.Stats.TotalPresses != 1 || snap.Stats.ActionCounts["mouse_click"] != 1 {
		t.Fatalf("expected 1 mouse_click stat, got %+v", snap.Stats)
	}

	// 2. Delayed HoldKeep mouse_click.
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
			SingleClick: "return",
			Hold:        store.HoldConfig{Kind: atvv.HoldKeep, Action: "mouse_click"},
		}
	})
	host.clearEvents()

	// Short tap -> return.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	sched.Advance(100 * time.Millisecond)
	host.emitHID()
	if got := host.getMouseHeldCalls(); len(got) != 0 {
		t.Fatalf("short tap on delayed mouse HoldKeep: calls = %v, want []", got)
	}

	// Hold >= 400ms -> SetMouseButtonHeld(true) then Release -> SetMouseButtonHeld(false).
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	sched.Advance(400 * time.Millisecond)
	if got := host.getMouseHeldCalls(); len(got) != 1 || !got[0] {
		t.Fatalf("delayed mouse HoldKeep at 400ms: calls = %v, want [true]", got)
	}
	host.emitHID()
	if got := host.getMouseHeldCalls(); len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("delayed mouse HoldKeep Release: calls = %v, want [true false]", got)
	}
}

func TestHoldKeepFailSafeReleaseAllHeldInputs(t *testing.T) {
	setupHeldSpace := func(t *testing.T) (*Controller, *fakeBLEManager, *fakeMacOSHost, *bridgeFakeScheduler) {
		t.Helper()
		ctrl, mgr, host, sched := newAppSwitcherTestController(t)
		ctrl.UpdateSettings(func(s *store.Settings) {
			s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
				SingleClick: "space",
				Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
			}
		})
		host.clearEvents()
		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		kevs := host.getKeyEvents()
		if len(kevs) != 1 || kevs[0].stroke.KeyCode != 49 || !kevs[0].down {
			t.Fatalf("setup failed: keyEvents = %+v", kevs)
		}
		return ctrl, mgr, host, sched
	}

	assertSpaceReleasedAndFailSafe := func(t *testing.T, host *fakeMacOSHost, label string) {
		t.Helper()
		kevs := host.getKeyEvents()
		if len(kevs) != 2 || kevs[1].stroke.KeyCode != 49 || kevs[1].down {
			t.Fatalf("%s: expected space key-up, got keyEvents = %+v", label, kevs)
		}
		if got := host.getReleaseAllCount(); got < 1 {
			t.Fatalf("%s: expected ReleaseAllHeldInputs() >= 1, got %d", label, got)
		}
	}

	t.Run("BLEDisconnect", func(t *testing.T) {
		ctrl, mgr, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		dev := newFakeRC003Device("rc-hold-disc", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
		dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
			if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
				dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
			}
		}
		mgr.devices[dev.id] = dev
		ctrl.Connect(dev.id)
		waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().Phase == PhaseReady }, "ready")

		host.emitHID()
		host.clearEvents()
		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		dev.simulateDisconnect()
		waitForCondition(t, time.Second, func() bool { return host.getReleaseAllCount() >= 1 }, "release on BLE disconnect")
		assertSpaceReleasedAndFailSafe(t, host, "BLEDisconnect")
	})

	t.Run("UserDisconnect", func(t *testing.T) {
		ctrl, _, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		ctrl.Disconnect()
		assertSpaceReleasedAndFailSafe(t, host, "UserDisconnect")
	})

	t.Run("Close", func(t *testing.T) {
		ctrl, _, host, _ := setupHeldSpace(t)
		ctrl.Close()
		assertSpaceReleasedAndFailSafe(t, host, "Close")
	})

	t.Run("AdapterOff", func(t *testing.T) {
		ctrl, mgr, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		mgr.emitStateChange(ble.AdapterPoweredOff)
		assertSpaceReleasedAndFailSafe(t, host, "AdapterOff")
	})

	t.Run("CustomMappingDisabled", func(t *testing.T) {
		ctrl, _, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		ctrl.UpdateSettings(func(s *store.Settings) {
			s.CustomMappingEnabled = false
		})
		assertSpaceReleasedAndFailSafe(t, host, "CustomMappingDisabled")
	})

	t.Run("MappingChangedMidHoldReleasesOriginalKey", func(t *testing.T) {
		ctrl, _, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		// Change ButtonOK from space to return while space is held -> MUST release space (49), NOT return (36)!
		ctrl.UpdateSettings(func(s *store.Settings) {
			s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
				SingleClick: "return",
				Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
			}
		})
		assertSpaceReleasedAndFailSafe(t, host, "MappingChangedMidHold")
	})

	t.Run("RestoreDefaultMappingsAndImportConfig", func(t *testing.T) {
		ctrl, _, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		ctrl.RestoreDefaultMappings()
		assertSpaceReleasedAndFailSafe(t, host, "RestoreDefaultMappings")

		// Re-bind and test ImportConfig while held.
		ctrl.UpdateSettings(func(s *store.Settings) {
			s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
				SingleClick: "space",
				Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
			}
		})
		host.emitHID()
		host.clearEvents()
		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		if _, err := ctrl.ImportConfig([]byte(`{"language":"en"}`)); err != nil {
			t.Fatalf("ImportConfig: %v", err)
		}
		assertSpaceReleasedAndFailSafe(t, host, "ImportConfig")
	})

	t.Run("AccessibilityRevoked", func(t *testing.T) {
		ctrl, _, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		host.setPermissions(macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "denied",
		})
		ctrl.RefreshPermissions()
		assertSpaceReleasedAndFailSafe(t, host, "AccessibilityRevoked")
	})

	t.Run("VoiceStreamStart", func(t *testing.T) {
		ctrl, mgr, host, _ := setupHeldSpace(t)
		defer ctrl.Close()

		dev := newFakeRC003Device("rc-hold-voice", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
		dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
			if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
				dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
			}
		}
		mgr.devices[dev.id] = dev
		ctrl.Connect(dev.id)
		waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().Phase == PhaseReady }, "ready")

		host.emitHID()
		host.clearEvents()
		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x04, 0x01, 0x02, 0x01})
		waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().VoiceStreaming }, "voice streaming")
		assertSpaceReleasedAndFailSafe(t, host, "VoiceStreamStart")
	})

	t.Run("PermissionDeniedOnHoldStart", func(t *testing.T) {
		ctrl, _, host, _ := newAppSwitcherTestController(t)
		defer ctrl.Close()

		ctrl.UpdateSettings(func(s *store.Settings) {
			s.ButtonMappings[atvv.ButtonOK] = store.ButtonMapping{
				SingleClick: "space",
				Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
			}
		})
		host.clearEvents()
		host.mu.Lock()
		host.sendKeyEventErr = macos.ErrPermissionDenied
		host.mu.Unlock()
		host.setPermissions(macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "denied",
		})

		host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
		waitForCondition(t, time.Second, func() bool {
			return ctrl.Snapshot().Permissions.Accessibility == "denied"
		}, "RefreshPermissions after HoldStart ErrPermissionDenied")

		if snap := ctrl.Snapshot(); snap.Stats.TotalPresses != 0 {
			t.Fatalf("expected 0 stats when HoldStart denied, got %+v", snap.Stats)
		}
	})
}
