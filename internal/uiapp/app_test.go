package uiapp_test

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/internal/uiapp"
	"xiaomi-remote/modules/ble"
	"xiaomi-remote/modules/macos"
)

// ---------------------------------------------------------------------------
// Thread-safe Fake BLE Manager & Device for headless UI tests
// ---------------------------------------------------------------------------

type fakeCloser struct {
	fn func()
}

func (f fakeCloser) Close() error {
	if f.fn != nil {
		f.fn()
	}
	return nil
}

type fakeBLEManager struct {
	mu           sync.Mutex
	state        ble.AdapterState
	stateSubs    []func(ble.AdapterState)
	advertised   []ble.Advertisement
	cached       []ble.DeviceInfo
	devices      map[string]*fakeBLEDevice
	scanCallback func(ble.Advertisement)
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
	m.stateSubs = append(m.stateSubs, fn)
	m.mu.Unlock()
	return fakeCloser{}
}

func (m *fakeBLEManager) RetrievePeripherals(ids []string) []ble.DeviceInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ble.DeviceInfo(nil), m.cached...)
}

func (m *fakeBLEManager) RetrieveConnected(serviceUUIDs []string) []ble.DeviceInfo {
	return nil
}

func (m *fakeBLEManager) StartScan(onDiscover func(ble.Advertisement)) (ble.ScanHandle, error) {
	m.mu.Lock()
	m.scanCallback = onDiscover
	ads := append([]ble.Advertisement(nil), m.advertised...)
	m.mu.Unlock()

	if onDiscover != nil {
		go func() {
			for _, ad := range ads {
				onDiscover(ad)
			}
		}()
	}
	return fakeCloser{fn: func() {
		m.mu.Lock()
		m.scanCallback = nil
		m.mu.Unlock()
	}}, nil
}

func (m *fakeBLEManager) EmitAdvertisement(ad ble.Advertisement) {
	m.mu.Lock()
	m.advertised = append(m.advertised, ad)
	cb := m.scanCallback
	m.mu.Unlock()
	if cb != nil {
		cb(ad)
	}
}

func (m *fakeBLEManager) Connect(ctx context.Context, deviceID string) (ble.Device, error) {
	m.mu.Lock()
	dev, ok := m.devices[deviceID]
	m.mu.Unlock()
	if !ok {
		return nil, ble.ErrDeviceNotFound
	}
	return dev, nil
}

type fakeBLEDevice struct {
	id           string
	name         string
	modelStr     string
	batteryLevel byte
	powerStatus  []byte

	mu       sync.Mutex
	closed   bool
	packets  chan ble.Packet
	connSubs []func(ble.ConnectionState)
}

func newFakeRC003Device(id, name string, battery byte) *fakeBLEDevice {
	return &fakeBLEDevice{
		id:           id,
		name:         name,
		modelStr:     "RC003",
		batteryLevel: battery,
		// batteryPresent=1, wired=0, wireless=0, chargeState=1 (charging) -> 0b0010_0001 = 0x21
		powerStatus: []byte{0x00, 0x21, 0x00},
		packets:     make(chan ble.Packet, 64),
	}
}

func (d *fakeBLEDevice) Close() error {
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		close(d.packets)
	}
	d.mu.Unlock()
	return nil
}

func (d *fakeBLEDevice) ID() string   { return d.id }
func (d *fakeBLEDevice) Name() string { return d.name }

func (d *fakeBLEDevice) Services() []ble.ServiceInfo {
	return []ble.ServiceInfo{
		{
			UUID: atvv.ServiceATVV,
			Characteristics: []ble.CharacteristicInfo{
				{UUID: atvv.CharTransmit, Properties: []string{"writeWithoutResponse", "write"}},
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
	}
}

func (d *fakeBLEDevice) WriteCharacteristic(ctx context.Context, serviceUUID, charUUID string, data []byte, withResponse bool) error {
	if len(data) == 0 {
		return nil
	}
	switch data[0] {
	case atvv.OpcodeGetCaps:
		// CAPS_RESP v1.0, codecs=0x02 (16kHz), interaction=0x03, frameSize=120
		d.emitPacket(atvv.ServiceATVV, atvv.CharControl, []byte{
			atvv.ControlOpcodeCapsResp, 0x01, 0x00, atvv.CodecADPCM16k, 0x03, 0x00, 120,
		})
	case atvv.OpcodeMicOpen:
		d.emitPacket(atvv.ServiceATVV, atvv.CharControl, []byte{
			atvv.ControlOpcodeAudioStart, 0x03, atvv.CodecADPCM16k, 0x01,
		})
		// Emit a 120-byte ADPCM frame so waveform and RMS animate.
		frame := make([]byte, 120)
		for i := range frame {
			frame[i] = 0x5A
		}
		d.emitPacket(atvv.ServiceATVV, atvv.CharAudio, frame)
	case atvv.OpcodeMicClose:
		d.emitPacket(atvv.ServiceATVV, atvv.CharControl, []byte{
			atvv.ControlOpcodeAudioStop, 0x00,
		})
	}
	return nil
}

func (d *fakeBLEDevice) ReadCharacteristic(ctx context.Context, serviceUUID, charUUID string) ([]byte, error) {
	switch {
	case atvv.EqualUUID(charUUID, atvv.CharModelNumber):
		return []byte(d.modelStr), nil
	case atvv.EqualUUID(charUUID, atvv.CharBatteryLevel):
		return []byte{d.batteryLevel}, nil
	case atvv.EqualUUID(charUUID, atvv.CharBatteryLevelStatus):
		return append([]byte(nil), d.powerStatus...), nil
	default:
		return nil, ble.ErrCharacteristicNotFound
	}
}

func (d *fakeBLEDevice) SetNotify(ctx context.Context, serviceUUID, charUUID string, enabled bool) error {
	return nil
}

func (d *fakeBLEDevice) Notifications(ctx context.Context) iter.Seq2[ble.Packet, error] {
	return func(yield func(ble.Packet, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case pkt, ok := <-d.packets:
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
	d.connSubs = append(d.connSubs, fn)
	d.mu.Unlock()
	return fakeCloser{}
}

func (d *fakeBLEDevice) emitPacket(svc, ch string, data []byte) {
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return
	}
	select {
	case d.packets <- ble.Packet{ServiceUUID: svc, CharUUID: ch, Data: append([]byte(nil), data...)}:
	default:
	}
}

// ---------------------------------------------------------------------------
// Thread-safe Fake macOS Host
// ---------------------------------------------------------------------------

type fakeHost struct {
	mu           sync.Mutex
	devices      []macos.AudioDevice
	volume       int
	stats        macos.AudioStats
	perms        macos.PermissionStatus
	openedPanes  []string
	hidCallback  func(macos.HIDReport)
	hidStartErr  error
	sentKeyCount int
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		devices: []macos.AudioDevice{
			{UID: "BlackHole2ch_UID", Name: "BlackHole 2ch", Channels: 2, IsVirtualMic: true},
			{UID: "BuiltInSpeakerDevice", Name: "MacBook Pro Speakers", Channels: 2, IsDefault: true},
		},
		volume: 100,
		perms: macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "not_determined",
		},
	}
}

func (h *fakeHost) ListOutputDevices() []macos.AudioDevice {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]macos.AudioDevice(nil), h.devices...)
}

func (h *fakeHost) ConfigureAudioOutput(deviceUID string, sampleRate int) error {
	h.mu.Lock()
	h.stats.Running = true
	h.stats.ActiveDeviceUID = deviceUID
	h.mu.Unlock()
	return nil
}

func (h *fakeHost) SetOutputVolumePercent(percent int) {
	h.mu.Lock()
	h.volume = percent
	h.mu.Unlock()
}

func (h *fakeHost) WritePCM16(pcmLE []byte) error {
	h.mu.Lock()
	h.stats.WrittenSamples += int64(len(pcmLE) / 2)
	h.mu.Unlock()
	return nil
}

func (h *fakeHost) DrainAudio(ctx context.Context, maxWaitMs int) error { return nil }

func (h *fakeHost) StopAudio() {
	h.mu.Lock()
	h.stats.Running = false
	h.mu.Unlock()
}

func (h *fakeHost) AudioStats() macos.AudioStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stats
}

func (h *fakeHost) StartHIDMonitor(vendorID, productID int, onReport func(macos.HIDReport)) (macos.HIDMonitor, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hidStartErr != nil {
		return nil, h.hidStartErr
	}
	h.hidCallback = onReport
	return fakeCloser{}, nil
}

func (h *fakeHost) SendKeyStroke(stroke macos.KeyStroke) error {
	h.mu.Lock()
	h.sentKeyCount++
	h.mu.Unlock()
	return nil
}

func (h *fakeHost) SendKeyEvent(stroke macos.KeyStroke, down bool) error { return nil }
func (h *fakeHost) SetMouseButtonHeld(down bool) error                   { return nil }
func (h *fakeHost) ReleaseAllHeldInputs()                                {}
func (h *fakeHost) AppSwitcherAction(action string) error                { return nil }
func (h *fakeHost) SendVoiceKey(mode string, down bool) error { return nil }
func (h *fakeHost) SendMediaKey(kind string) error            { return nil }
func (h *fakeHost) MoveMouse(dx, dy int) error                { return nil }
func (h *fakeHost) ClickMouse() error                         { return nil }
func (h *fakeHost) ScrollWheel(dy int) error                  { return nil }

func (h *fakeHost) CheckPermissions() macos.PermissionStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.perms
}

func (h *fakeHost) OpenSystemSettings(pane string) error {
	h.mu.Lock()
	h.openedPanes = append(h.openedPanes, pane)
	h.mu.Unlock()
	return nil
}

func (h *fakeHost) ApplyVoiceKeyMapping(vendorID, productID int, voiceKeyMode string, simulateFnTap, customMappingEnabled bool) (int, error) {
	return 0, nil
}

func (h *fakeHost) ClearVoiceKeyMapping(vendorID, productID int) error {
	return nil
}

// waitForText polls tt.Frame() until needle appears or deadline expires.
func waitForText(t *testing.T, tt *ui.Tester, needle string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText(needle) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	t.Fatalf("timed out waiting for text %q; visible texts: %q", needle, tt.Texts())
}

func assertReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

// ---------------------------------------------------------------------------
// Comprehensive Headless UI Tests
// ---------------------------------------------------------------------------

func TestInitialRenderAndAllSixPages(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	// Seed stats & a local recording so Statistics and Recordings pages render rich data too.
	_, _ = st.RecordButtonPress(atvv.ButtonOK, "return", time.Now())
	_, _ = st.RecordVoiceSession(store.VoiceSessionRecord{
		ID: "vs-1", StartedAt: time.Now().Add(-time.Minute), DurationSec: 18.5, RemoteName: "Mi RC", StopReason: "remote_release",
	})
	_, _ = st.Recordings().Save(store.RecordingMeta{
		ID: "rec-1", StartedAt: time.Now(), RemoteName: "Xiaomi Remote 2 Pro", RemoteModel: atvv.ModelRC003, StopReason: "remote_release",
	}, make([]int16, 1600))

	bleMgr := newFakeBLEManager()
	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st)
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// Page 1: Sculptural 3D Home Stage (default) — ZERO traditional UI buttons, whisper-quiet unpaired guidance
	if !tt.HasText("Xiaomi Remote") || !tt.HasText("Home") || !tt.HasText("Hold Home + Menu for 3s to pair") {
		t.Fatalf("expected Home stage with unpaired pairing guidance, got %q", tt.Texts())
	}
	if tt.HasText("mygo.run") || tt.HasText("Manage Xiaomi BLE ATVV") || tt.HasText("Advanced & Diagnostics") || tt.HasText("Hardware & Audio Diagnostics") {
		t.Fatalf("expected sidebar tagline, subtitle, and debug drawer absent from Home, got %q", tt.Texts())
	}
	if tt.HasText("Virtual Microphone") || tt.HasExactText("Scan") || tt.HasExactText("Reconnect") {
		t.Fatalf("expected zero traditional controls on Home stage, got %q", tt.Texts())
	}
	assertReactiveClean(t, tt)

	// Verify sidebar hides ⌘1–⌘6 shortcut hint labels while keeping keyboard shortcuts active.
	if tt.HasText("⌘1") || tt.HasText("⌘2") || tt.HasText("⌘6") {
		t.Fatalf("expected sidebar shortcut hints ⌘1–⌘6 hidden, got %q", tt.Texts())
	}

	isBtnChecked := func(label string) bool {
		for _, acc := range tt.AccessAll() {
			if acc.Role == ui.RoleButton && strings.Contains(acc.Name, label) && acc.Checked {
				return true
			}
		}
		return false
	}

	// Click top-left sidebar connection status card -> opens dedicated PageConnection view!
	if err := tt.Click("Remote Connection"); err != nil {
		t.Fatalf("click sidebar status card (Remote Connection): %v", err)
	}
	tt.Frame()
	if !tt.HasText("Remote Connection") || !tt.HasText("No Remote Connected") || !tt.HasText("Remotes & Devices") {
		t.Fatalf("expected PageConnection Hero card + Remotes & Devices, got %q", tt.Texts())
	}
	if !tt.HasText("Scan") && !tt.HasText("Stop Scan") {
		t.Fatalf("expected Scan/Stop Scan button on PageConnection, got %q", tt.Texts())
	}
	if tt.HasText("Virtual Microphone") {
		t.Fatalf("expected Virtual Microphone NOT duplicated on PageConnection (stays in Voice Input), got %q", tt.Texts())
	}
	if !isBtnChecked("Remote Connection") {
		t.Fatalf("expected sidebar connection status card checked on PageConnection")
	}
	for _, navLabel := range []string{"Home", "Button Mapping", "Voice Input", "Recordings", "Statistics", "Settings & Logs"} {
		if isBtnChecked(navLabel) {
			t.Fatalf("expected lower nav item %q NOT checked while on PageConnection", navLabel)
		}
	}
	assertReactiveClean(t, tt)

	// Clicking Home returns to the button-free 3D Home Stage and unchecks the sidebar status card.
	if err := tt.Click("Home"); err != nil {
		t.Fatalf("click Home: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Hold Home + Menu for 3s to pair") {
		t.Fatalf("expected Home 3D stage after clicking Home, got %q", tt.Texts())
	}
	if !isBtnChecked("Home") || isBtnChecked("Remote Connection") {
		t.Fatalf("expected Home checked and Remote Connection unchecked")
	}
	assertReactiveClean(t, tt)

	// Navigate to Page 2: Button Mapping (clean header — enable/timing/reset relocated to Settings & Logs)
	if err := tt.Click("Button Mapping"); err != nil {
		t.Fatalf("click Button Mapping: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Voice") || !tt.HasText("TOP") || !tt.HasText("D-PAD") || !tt.HasText("CONTROLS") {
		t.Fatalf("expected Button Mapping hardware zones and structured Voice row, got %q", tt.Texts())
	}
	if tt.HasText("Dictation") || tt.HasText("语音听写") {
		t.Fatalf("expected Dictation pill removed from Voice row on Button Mapping, got %q", tt.Texts())
	}
	if tt.HasText("Enable Custom Mapping") || tt.HasText("Restore Defaults") || tt.HasText("300/550ms") {
		t.Fatalf("expected mapping enable/timing/reset controls relocated out of Button Mapping header, got %q", tt.Texts())
	}
	if tt.HasText("Disabled") || tt.HasText("Click to locate") || tt.HasText("Configure each Xiaomi") || tt.HasText("Dedicated voice streaming") {
		t.Fatalf("expected zero dead Disabled cells or commentary prose on Button Mapping, got %q", tt.Texts())
	}
	assertReactiveClean(t, tt)

	// Navigate to Page 3: Voice Input (now owns Virtual Microphone + Gain + Apple Voice Memos Waveform!)
	if err := tt.Click("Voice Input"); err != nil {
		t.Fatalf("click Voice Input: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Voice Test") || !tt.HasText("Hold to Dictate") || !tt.HasText("Tap to Toggle") || !tt.HasText("Virtual Microphone") {
		t.Fatalf("expected Voice Input structured cards + Virtual Microphone, got %q", tt.Texts())
	}
	if tt.HasText("MacBook Pro Speakers") {
		t.Fatalf("expected physical speakers tucked inside Other Outputs submenu on Voice Input, got %q", tt.Texts())
	}
	if tt.HasText("Choose how your dictation") || tt.HasText("Match the shortcut key") || tt.HasText("For hold-to-speak tools") {
		t.Fatalf("expected zero commentary prose on Voice Input, got %q", tt.Texts())
	}
	assertReactiveClean(t, tt)

	// Navigate to Page 4: Recordings
	if err := tt.Click("Recordings"); err != nil {
		t.Fatalf("click Recordings: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Save Local Recordings") || !tt.HasText("Local") {
		t.Fatalf("expected Recordings page with Local pill, got %q", tt.Texts())
	}
	if _, ok := tt.Find("Copy Path"); !ok {
		t.Fatalf("expected accessible Copy Path icon button on seeded recording clip")
	}
	if tt.HasText("Opt-in local 16 kHz") || tt.HasText("Off by default.") {
		t.Fatalf("expected zero privacy essays on Recordings page, got %q", tt.Texts())
	}
	assertReactiveClean(t, tt)

	// Navigate to Page 5: Statistics
	if err := tt.Click("Statistics"); err != nil {
		t.Fatalf("click Statistics: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Total Button Presses") || !tt.HasText("Activity Heatmap") {
		t.Fatalf("expected Statistics page, got %q", tt.Texts())
	}
	if tt.HasText("Local-only counters") {
		t.Fatalf("expected page subtitle removed on Statistics, got %q", tt.Texts())
	}
	assertReactiveClean(t, tt)

	// Navigate to Page 6: Settings & Logs (also owns relocated Button Mapping controls)
	if err := tt.Click("Settings & Logs"); err != nil {
		t.Fatalf("click Settings & Logs: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Permissions") || !tt.HasText("Configuration Backup") || !tt.HasText("Hardware & Audio Diagnostics") || !tt.HasText("Custom Mapping") || !tt.HasText("Double-Click & Long-Press") || !tt.HasText("Restore Defaults") || !tt.HasText("Runtime Logs") {
		t.Fatalf("expected streamlined Settings & Logs sections including Diagnostics and Button Mapping, got %q", tt.Texts())
	}
	if !tt.HasText("Credits") || !tt.HasText("Kubai Icons") || !tt.HasText("mygo.run") || !tt.HasText("HD838A/remote-mic-app") {
		t.Fatalf("expected Credits footer with Kubai Icons, mygo.run, and HD838A/remote-mic-app, got %q", tt.Texts())
	}
	if tt.HasText("Required for discovering") || tt.HasText("Switch interface language live") || tt.HasText("Export settings to clipboard") {
		t.Fatalf("expected zero commentary prose on Settings & Logs, got %q", tt.Texts())
	}
	if tt.HasExactText("Scan") || tt.HasExactText("Stop Scan") {
		t.Fatalf("expected duplicate Remote Connection row removed from Settings & Logs, got %q", tt.Texts())
	}
	assertReactiveClean(t, tt)

	// Test keyboard shortcut ⌘1 returns to Home stage
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if !tt.HasText("Hold Home + Menu for 3s to pair") {
		t.Fatalf("expected Cmd+1 to navigate back to Home stage, got %q", tt.Texts())
	}
	assertReactiveClean(t, tt)
}

func TestScanConnectVoiceStreamingAndTimeoutWarnings(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	var clockMu sync.Mutex
	fakeNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		fakeNow = fakeNow.Add(d)
		clockMu.Unlock()
	}

	bleMgr := newFakeBLEManager()
	devID := "11111111-2222-3333-4444-555555555555"
	fakeDev := newFakeRC003Device(devID, "Xiaomi Bluetooth Remote 2 Pro", 87)
	bleMgr.devices[devID] = fakeDev

	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{
		Now:               nowFn,
		VoiceTickInterval: 15 * time.Millisecond,
	})
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// Click the sidebar connection status card to open PageConnection where Scan/Connect controls live.
	if err := tt.Click("Remote Connection"); err != nil {
		t.Fatalf("click Remote Connection sidebar card: %v", err)
	}
	tt.Frame()

	// Wait for initial scan or click Scan explicitly, then emit advertisement for RC003.
	if tt.HasText("Stop Scan") {
		if err := tt.Click("Stop Scan"); err != nil {
			t.Fatalf("click Stop Scan: %v", err)
		}
		tt.Frame()
	}
	if err := tt.Click("Scan"); err != nil {
		t.Fatalf("click Scan: %v", err)
	}
	tt.Frame()

	bleMgr.EmitAdvertisement(ble.Advertisement{
		ID:           devID,
		Name:         "Xiaomi Bluetooth Remote 2 Pro",
		LocalName:    "Xiaomi Bluetooth Remote 2 Pro",
		RSSI:         -54,
		ServiceUUIDs: []string{atvv.ServiceATVV},
		Connectable:  true,
	})

	// Discovered device row appears in Settings with Connect button.
	waitForText(t, tt, "Xiaomi Bluetooth Remote 2 Pro", 2*time.Second)
	waitForText(t, tt, "Accepted", 2*time.Second)

	// Connect to discovered remote.
	if err := tt.Click("Connect"); err != nil {
		t.Fatalf("click Connect: %v", err)
	}

	// Connected RC003 + Battery 87% render reactively on Home stage too!
	waitForText(t, tt, "RC003", 2*time.Second)
	waitForText(t, tt, "87%", 2*time.Second)

	// Switch to Home stage -> Pure paired 3D showcase (status/battery in sidebar; ZERO nameplate, caption, buttons, or idle waveform on Home)!
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if !tt.HasText("Connected") || !tt.HasText("87%") {
		t.Fatalf("expected sidebar connected status and 87%% on paired Home, texts=%q", tt.Texts())
	}
	if tt.HasText("Xiaomi Bluetooth Remote 2 Pro") || tt.HasText("RC003") || tt.HasText("Drag to orbit") || tt.HasText("On Battery") || tt.HasText("电池供电") || tt.HasText("Voice Recording") || tt.HasText("ATVV Audio Codec") {
		t.Fatalf("expected pure paired idle Home stage without nameplate, caption, verbose prose, or idle waveform, texts=%q", tt.Texts())
	}

	// Navigate to Tab 3 (Voice Input) and verify Virtual Microphone dropdown menu works cleanly!
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if tt.HasText("BlackHole2ch_UID") || tt.HasText("BuiltInSpeakerDevice") || tt.HasText("MacBook Pro Speakers") {
		t.Fatalf("expected raw UIDs and physical speakers hidden in submenu on Voice Input, texts=%q", tt.Texts())
	}
	if err := tt.Click("Audio Output Route"); err != nil {
		t.Fatalf("click Audio Output Route dropdown: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Other Outputs (Monitor)", "MacBook Pro Speakers"); err != nil {
		t.Fatalf("choose Other Outputs (Monitor) -> MacBook Pro Speakers: %v", err)
	}
	tt.Frame()
	if got := st.Settings().OutputDeviceUID; got != "BuiltInSpeakerDevice" {
		t.Fatalf("expected OutputDeviceUID=BuiltInSpeakerDevice, got %q", got)
	}
	if err := tt.Click("Audio Output Route"); err != nil {
		t.Fatalf("re-open Audio Output Route dropdown: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("BlackHole 2ch"); err != nil {
		t.Fatalf("choose BlackHole 2ch virtual mic: %v", err)
	}
	tt.Frame()
	if got := st.Settings().OutputDeviceUID; got != "BlackHole2ch_UID" {
		t.Fatalf("expected OutputDeviceUID=BlackHole2ch_UID, got %q", got)
	}

	// Navigate to Tab 6 (Settings & Logs) and expand Hardware & Audio Diagnostics to access Open Mic debug trigger.
	tt.Key(ui.Cmd, ui.Key6)
	tt.Frame()
	if tt.HasText("ATVV Audio Codec") {
		t.Fatalf("expected diagnostics collapsed by default on Tab 6")
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 260)
	tt.Frame()
	if err := tt.Click("Hardware & Audio Diagnostics"); err != nil {
		t.Fatalf("click Hardware & Audio Diagnostics: %v", err)
	}
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 180)
	tt.Frame()
	if !tt.HasText("ATVV Audio Codec") || !tt.HasText("Last Stop Reason") || !tt.HasText("Engine:") || !tt.HasText("Samples:") || !tt.HasText("Clipped:") || !tt.HasText("Hold to Talk") || !tt.HasText("Open Mic") || !tt.HasText("Play 440 Hz Test Tone") {
		t.Fatalf("expected expanded real hardware/audio diagnostics controls on Tab 6, texts=%q", tt.Texts())
	}
	if tt.HasText("Preview Unpaired Guide") || tt.HasText("Simulate Voice Waveform") || tt.HasText("预览未配对引导") || tt.HasText("模拟语音波形") {
		t.Fatalf("expected dev-preview toggles removed from Hardware & Audio Diagnostics, texts=%q", tt.Texts())
	}

	// Start voice streaming via Open Mic button on Tab 6.
	if err := tt.Click("Open Mic"); err != nil {
		t.Fatalf("click Open Mic: %v", err)
	}
	waitForText(t, tt, "Close Mic", 2*time.Second)
	waitForText(t, tt, "Streaming ", 2*time.Second)
	if tt.HasExactText("Recording") || tt.HasExactText("Approaching 60s Limit") || tt.HasExactText("Limit Reached Soon") {
		t.Fatalf("expected no duplicate voice waveform monitor inside Hardware & Audio Diagnostics, texts=%q", tt.Texts())
	}

	// Verify Voice Input -> Voice Test (Tab 3) owns the live waveform monitor ("Recording" while streaming).
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if !tt.HasText("Voice Test") || !tt.HasExactText("Recording") {
		t.Fatalf("expected Voice Test section with live Recording waveform monitor on Voice Input page, texts=%q", tt.Texts())
	}

	// Switch back to Tab 1 (Home) while streaming -> Home stays waveform-free (pure 3D remote + sidebar Voice Channel)!
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if tt.HasText("Voice Recording") || tt.HasText("Voice · 60s Limit") || tt.HasText("60s Limit Approaching") {
		t.Fatalf("expected no bottom voice waveform card on Home while streaming, texts=%q", tt.Texts())
	}
	waitForText(t, tt, "Streaming ", 2*time.Second)

	// Advance fake clock to 54s -> 53s warning state updates in sidebar Voice Channel without adding any Home waveform card.
	advanceClock(54 * time.Second)
	waitForText(t, tt, "• 60s", 2*time.Second)
	if tt.HasText("Voice Recording") || tt.HasText("Voice · 60s Limit") {
		t.Fatalf("expected no bottom waveform card on Home at 54s warning, texts=%q", tt.Texts())
	}

	// Advance fake clock +4s (58s total) -> 57s critical warning updates in sidebar Voice Channel without adding any Home waveform card.
	advanceClock(4 * time.Second)
	waitForText(t, tt, "• Limit!", 2*time.Second)
	if tt.HasText("Voice Recording") || tt.HasText("60s Limit Approaching") {
		t.Fatalf("expected no bottom waveform card on Home at 58s critical warning, texts=%q", tt.Texts())
	}

	// Verify Voice Input page (Tab 3) still renders the Apple Voice Memos waveform monitor intact.
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	waitForText(t, tt, "Limit Reached Soon", 2*time.Second)

	// Return to Tab 6 (diagnostics still expanded), scroll to Close Mic, and close cleanly.
	tt.Key(ui.Cmd, ui.Key6)
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 400)
	tt.Frame()
	if err := tt.Click("Close Mic"); err != nil {
		t.Fatalf("click Close Mic: %v", err)
	}
	waitForText(t, tt, "Open Mic", 2*time.Second)
	assertReactiveClean(t, tt)
}

func TestPersistenceVolumeMappingAndLanguageSwitching(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	bleMgr := newFakeBLEManager()
	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st)
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// 1. Navigate to Voice Input, adjust output volume (+20% twice: 100% -> 140%) and verify persistence.
	if err := tt.Click("Voice Input"); err != nil {
		t.Fatalf("click Voice Input: %v", err)
	}
	tt.Frame()
	if err := tt.Click("+20%"); err != nil {
		t.Fatalf("click +20%% (1): %v", err)
	}
	tt.Frame()
	if err := tt.Click("+20%"); err != nil {
		t.Fatalf("click +20%% (2): %v", err)
	}
	tt.Frame()
	if got := st.Settings().OutputVolumePercent; got != 140 {
		t.Fatalf("expected persisted OutputVolumePercent=140, got %d", got)
	}
	if !tt.HasText("140%") {
		t.Fatalf("expected 140%% readout in UI, got %q", tt.Texts())
	}

	// 2. Navigate to Button Mapping and assign a preset to OK button.
	if err := tt.Click("Button Mapping"); err != nil {
		t.Fatalf("click Button Mapping: %v", err)
	}
	tt.Frame()

	// Assign "Copy" action to OK -> Single Click via the hierarchical cascading menu (Basic Keys -> Copy).
	tt.Scroll(ui.Point{X: 700, Y: 500}, 0, 220)
	tt.Frame()
	if err := tt.Click("OK Single"); err != nil {
		t.Fatalf("click OK Single trigger menu: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Basic Keys", "Copy"); err != nil {
		t.Fatalf("choose Basic Keys -> Copy: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonOK].SingleClick; got != "copy" {
		t.Fatalf("expected ButtonOK SingleClick='copy', got %q", got)
	}

	// 3. Navigate to Settings & Logs, toggle Custom Mapping switch, switch language to 简体中文, and verify reactive UI translation!
	if err := tt.Click("Settings & Logs"); err != nil {
		t.Fatalf("click Settings & Logs: %v", err)
	}
	tt.Frame()

	// Toggle Custom Mapping off, adjust Button Speed, and Restore Defaults via relocated Settings & Logs section.
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 320)
	tt.Frame()
	if err := tt.Click("Enable Custom Mapping"); err != nil {
		t.Fatalf("click Enable Custom Mapping switch in Settings: %v", err)
	}
	tt.Frame()
	if st.Settings().CustomMappingEnabled {
		t.Fatalf("expected CustomMappingEnabled=false after toggling switch")
	}
	if err := tt.Click("Button Speed"); err != nil {
		t.Fatalf("click Button Speed toggle in Settings: %v", err)
	}
	tt.Frame()
	if !tt.HasText("300 ms") || !tt.HasText("550 ms") {
		t.Fatalf("expected expanded Button Speed controls in Settings, texts=%q", tt.Texts())
	}
	if err := tt.Click("Decrease Double-Click"); err != nil {
		t.Fatalf("click Decrease Double-Click in Settings: %v", err)
	}
	tt.Frame()
	if got := st.Settings().DoubleClickMs; got != 250 {
		t.Fatalf("expected DoubleClickMs=250 after -50 step in Settings, got %d", got)
	}
	if err := tt.Click("Button Speed"); err != nil {
		t.Fatalf("click Button Speed toggle to collapse in Settings: %v", err)
	}
	tt.Frame()
	if tt.HasText("250 ms") {
		t.Fatalf("expected Button Speed sliders collapsed after toggling off")
	}
	if err := tt.Click("Restore Defaults"); err != nil {
		t.Fatalf("click Restore Defaults in Settings: %v", err)
	}
	tt.Frame()
	if got := st.Settings().DoubleClickMs; got != 300 {
		t.Fatalf("expected DoubleClickMs restored to 300 after Restore Defaults, got %d", got)
	}
	// Scroll back up to Language chips.
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -320)
	tt.Frame()

	if err := tt.Click("简体中文"); err != nil {
		t.Fatalf("click 简体中文: %v", err)
	}
	tt.Frame()

	if got := st.Settings().Language; got != "zh-Hans" {
		t.Fatalf("expected persisted language zh-Hans, got %q", got)
	}
	if !tt.HasText("设置与日志") || !tt.HasText("主页") || !tt.HasText("按键映射") {
		t.Fatalf("expected Simplified Chinese UI labels after live language switch, got %q", tt.Texts())
	}

	// Test Export JSON writes valid JSON to clipboard.
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 220)
	tt.Frame()
	if err := tt.Click("导出 JSON"); err != nil {
		t.Fatalf("click 导出 JSON: %v", err)
	}
	tt.Frame()
	clip := tt.Clipboard()
	if !strings.Contains(clip, `"output_volume_percent": 140`) {
		t.Fatalf("expected exported JSON in clipboard with volume 140, got %q", clip)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(clip), &parsed); err != nil {
		t.Fatalf("exported clipboard JSON invalid: %v", err)
	}

	// Switch back to English and verify reactive update.
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -220)
	tt.Frame()
	if err := tt.Click("English"); err != nil {
		t.Fatalf("click English: %v", err)
	}
	tt.Frame()
	if got := st.Settings().Language; got != "en" {
		t.Fatalf("expected persisted language en, got %q", got)
	}
	if !tt.HasText("Settings & Logs") || !tt.HasText("Home") {
		t.Fatalf("expected English UI labels after switching back, got %q", tt.Texts())
	}

	assertReactiveClean(t, tt)
}

func TestLiveRowUpdatesStatsHoldToTalkAndLogKeys(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	fixedNow := time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)

	bleMgr := newFakeBLEManager()
	devID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	bleMgr.devices[devID] = newFakeRC003Device(devID, "Xiaomi Bluetooth Remote 2 Pro", 91)

	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{
		Now: func() time.Time { return fixedNow },
	})
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// 1. Live discovered-row updates on the SAME device ID on PageConnection.
	if err := tt.Click("Remote Connection"); err != nil {
		t.Fatalf("click Remote Connection sidebar card: %v", err)
	}
	tt.Frame()
	if tt.HasText("Stop Scan") {
		if err := tt.Click("Stop Scan"); err != nil {
			t.Fatalf("click Stop Scan: %v", err)
		}
		tt.Frame()
	}
	if err := tt.Click("Scan"); err != nil {
		t.Fatalf("click Scan: %v", err)
	}
	tt.Frame()

	bleMgr.EmitAdvertisement(ble.Advertisement{
		ID:           devID,
		RSSI:         -74,
		ServiceUUIDs: []string{atvv.ServiceATVV},
		Connectable:  true,
	})
	waitForText(t, tt, "Unnamed BLE Device", 2*time.Second)
	waitForText(t, tt, "-74 dBm", 2*time.Second)

	// Re-emit same device ID with updated name and stronger RSSI.
	bleMgr.EmitAdvertisement(ble.Advertisement{
		ID:           devID,
		Name:         "Xiaomi Bluetooth Remote 2 Pro",
		LocalName:    "Xiaomi Bluetooth Remote 2 Pro",
		RSSI:         -41,
		ServiceUUIDs: []string{atvv.ServiceATVV},
		Connectable:  true,
	})
	waitForText(t, tt, "Xiaomi Bluetooth Remote 2 Pro", 2*time.Second)
	waitForText(t, tt, "-41 dBm", 2*time.Second)

	// 2. Connect, navigate to Settings -> Hardware & Audio Diagnostics, press & hold "Hold to Talk", disconnect mid-hold, release -> no stuck state.
	if err := tt.Click("Connect"); err != nil {
		t.Fatalf("click Connect: %v", err)
	}
	waitForText(t, tt, "RC003", 2*time.Second)

	if err := tt.Click("Settings & Logs"); err != nil {
		t.Fatalf("click Settings & Logs: %v", err)
	}
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 260)
	tt.Frame()
	if err := tt.Click("Hardware & Audio Diagnostics"); err != nil {
		t.Fatalf("expand Hardware & Audio Diagnostics: %v", err)
	}
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 480)
	tt.Frame()

	if rect, ok := tt.Find("Hold to Talk"); ok {
		center := ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
		tt.Press(center, 0)
		tt.Frame()
		ctrl.Disconnect()
		waitForText(t, tt, "Disconnected", 2*time.Second)
		tt.Release(center)
		tt.Frame()
	} else {
		t.Fatalf("Hold to Talk button not found")
	}

	// 3. Duplicate-timestamp log entries on Settings & Logs page (fixed clock produces identical timestamps).
	ctrl.ClearLogs()
	ctrl.RestoreDefaultMappings()
	ctrl.RestoreDefaultMappings()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 600)
	tt.Frame()
	waitForText(t, tt, "Restored default button mappings", 2*time.Second)
	assertReactiveClean(t, tt)

	// 4. Live Statistics ranked-bar update & live bilingual label translation.
	if err := tt.Click("Statistics"); err != nil {
		t.Fatalf("click Statistics: %v", err)
	}
	tt.Frame()

	// Simulate two OK button presses via fake HID monitor (usage 0x0028 little-endian: 0x28, 0x00).
	host.mu.Lock()
	hidCB := host.hidCallback
	host.mu.Unlock()
	if hidCB == nil {
		t.Fatalf("expected HID callback registered")
	}
	pressOK := func() {
		hidCB(macos.HIDReport{DeviceID: "hid-1", ReportID: 1, Data: []byte{0x28, 0x00, 0x00, 0x00, 0x00, 0x00}})
		hidCB(macos.HIDReport{DeviceID: "hid-1", ReportID: 1, Data: []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00}})
	}
	pressOK()
	waitForText(t, tt, "OK", 2*time.Second)
	pressOK()
	waitForText(t, tt, "2", 2*time.Second)

	// Switch language live while on Statistics -> existing "OK" row updates to "确认键".
	ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.Language = "zh-Hans" })
	waitForText(t, tt, "确认键", 2*time.Second)
	assertReactiveClean(t, tt)
}

func TestQAFixesLayoutScrollLocalizationAndUX(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	// Pre-seed a saved remote so Saved Remotes list renders on Connection page.
	devID := "11111111-2222-3333-4444-555555555555"
	_, _ = st.UpdateSettings(func(cfg *store.Settings) {
		cfg.TargetRemoteID = devID
		cfg.KnownRemotes = []store.SavedRemote{
			{ID: devID, Name: "小米蓝牙语音遥控器", Model: atvv.ModelRC003},
		}
	})

	bleMgr := newFakeBLEManager()
	bleMgr.devices[devID] = newFakeRC003Device(devID, "小米蓝牙语音遥控器", 78)
	// Also seed a second cached peripheral so we can verify cached -> 已缓存 localization too.
	cachedID := "99999999-2222-3333-4444-555555555555"
	bleMgr.cached = []ble.DeviceInfo{
		{ID: cachedID, Name: "Cached Mi Remote"},
	}

	host := newFakeHost()
	// Start with Bluetooth permission as not_determined to verify auto-refresh on entering Settings.
	host.perms.Bluetooth = "not_determined"

	ctrl := bridge.NewController(bleMgr, host, st)
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// Verify Home is checked initially, then go to Settings -> Remote Connection to discover & connect.
	isNavChecked := func(label string) bool {
		for _, acc := range tt.AccessAll() {
			if acc.Role == ui.RoleButton && strings.Contains(acc.Name, label) && acc.Checked {
				return true
			}
		}
		return false
	}

	if !isNavChecked("Home") {
		t.Fatalf("expected Home nav item to be checked initially")
	}

	// Click the top sidebar connection status card to open PageConnection, scan, and connect the remote.
	if err := tt.Click("Remote Connection"); err != nil {
		t.Fatalf("click Remote Connection sidebar card: %v", err)
	}
	tt.Frame()
	if !isNavChecked("Remote Connection") || isNavChecked("Home") {
		t.Fatalf("expected Remote Connection checked and Home unchecked after clicking status card")
	}
	if tt.HasText("Stop Scan") {
		_ = tt.Click("Stop Scan")
		tt.Frame()
	}
	if err := tt.Click("Scan"); err != nil {
		t.Fatalf("click Scan: %v", err)
	}
	tt.Frame()
	bleMgr.EmitAdvertisement(ble.Advertisement{
		ID:           devID,
		Name:         "小米蓝牙语音遥控器",
		LocalName:    "小米蓝牙语音遥控器",
		RSSI:         -52,
		ServiceUUIDs: []string{atvv.ServiceATVV},
		Connectable:  true,
	})
	waitForText(t, tt, "小米蓝牙语音遥控器", 2*time.Second)

	// Connect via the discovered row.
	if err := tt.Click("Connect"); err != nil {
		t.Fatalf("click Connect: %v", err)
	}
	waitForText(t, tt, "78%", 2*time.Second)

	// Deduplicated device list on PageConnection: the connected remote renders ONLY ONCE with a single disabled "Connected" button,
	// while the unconnected cached device keeps an enabled "Connect" button.
	foundDisabledConnected := 0
	foundEnabledConnect := 0
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && acc.Name == "Connected" && acc.Disabled {
			foundDisabledConnected++
		}
		if acc.Role == ui.RoleButton && acc.Name == "Connect" && !acc.Disabled {
			foundEnabledConnect++
		}
	}
	if foundDisabledConnected != 1 {
		t.Fatalf("expected 1 deduplicated disabled 'Connected' button, got %d", foundDisabledConnected)
	}
	if foundEnabledConnect != 1 {
		t.Fatalf("expected 1 enabled 'Connect' button (for the unconnected cached remote), got %d", foundEnabledConnect)
	}
	if tt.HasText("0 dBm") {
		t.Fatalf("expected noisy '0 dBm' hidden from deduplicated device rows, texts=%q", tt.Texts())
	}

	// Bug #4 + #2: Resize to 900x620, verify Tab 3 (Voice Input) Virtual Microphone layout has zero overflow/collision!
	tt.Resize(900, 620)
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 200)
	tt.Frame()
	if btn100, ok := tt.Find("100%"); !ok {
		t.Fatalf("100%% button not found on Voice Input at 900x620")
	} else if btn100.X+btn100.W > 900-24 {
		t.Fatalf("100%% button overflows right card border at 900x620: rect=%+v", btn100)
	}
	if hdr, ok := tt.Find("Virtual Microphone"); ok {
		if refBtn, ok2 := tt.Find("Refresh Devices"); ok2 {
			if hdr.X+hdr.W > refBtn.X {
				t.Fatalf("Virtual Microphone header collides with Refresh Devices icon button at 900x620: hdr=%+v refresh=%+v", hdr, refBtn)
			}
		}
	}
	if routeBtn, ok := tt.Find("Audio Output Route"); !ok {
		t.Fatalf("Audio Output Route dropdown not found on Voice Input at 900x620")
	} else if routeBtn.X+routeBtn.W > 900-24 {
		t.Fatalf("Audio Output Route dropdown overflows right card border at 900x620: rect=%+v", routeBtn)
	}

	// Switch to Tab 6, expand Hardware & Audio Diagnostics, scroll down, and verify scroll moves and resets on tab switch.
	tt.Key(ui.Cmd, ui.Key6)
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 300)
	tt.Frame()
	if err := tt.Click("Hardware & Audio Diagnostics"); err != nil {
		t.Fatalf("expand Hardware & Audio Diagnostics at 900x620: %v", err)
	}
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -300)
	tt.Frame()
	beforeHdr, okBefore := tt.Find("Permissions")
	if !okBefore {
		t.Fatalf("expected Permissions header visible before scrolling")
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 500)
	tt.Frame()
	if afterHdr, okAfter := tt.Find("Permissions"); okAfter && afterHdr.Y >= beforeHdr.Y {
		t.Fatalf("expected Settings ScrollView to actually scroll down: before=%+v after=%+v", beforeHdr, afterHdr)
	}
	// Collapse diagnostics back so subsequent Settings assertions start clean.
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -100)
	tt.Frame()
	_ = tt.Click("Hardware & Audio Diagnostics")
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 300)
	tt.Frame()

	// Switch to Statistics via ⌘5 -> fresh ScrollView must start at top (page title visible near top).
	tt.Key(ui.Cmd, ui.Key5)
	tt.Frame()
	if !isNavChecked("Statistics") {
		t.Fatalf("expected Statistics nav item checked after Cmd+5")
	}
	if metricRect, ok := tt.Find("Total Button Presses"); !ok || metricRect.Y < 40 || metricRect.Y > 220 {
		t.Fatalf("expected Statistics top metric card visible near top after tab switch (scroll reset), found=%v rect=%+v", ok, metricRect)
	}

	// Verify Statistics heatmap title & Less/More legend do not crowd/overlap at 900x620.
	if hmTitle, ok := tt.Find("Activity Heatmap"); ok {
		if lessLbl, ok2 := tt.Find("Less"); ok2 {
			if hmTitle.X+hmTitle.W+4 > lessLbl.X {
				t.Fatalf("expected Activity Heatmap title and Less legend separated by gap at 900x620: title=%+v less=%+v", hmTitle, lessLbl)
			}
		}
	}
	if !tt.HasText("No Data") || tt.HasText("No button presses recorded yet.") {
		t.Fatalf("expected concise No Data empty states on Statistics, texts=%q", tt.Texts())
	}

	// Bug #3 + #10 + Redesign: Button Mapping at 900x620 ->
	// clean header (controls relocated to Settings), top-to-bottom button list, cascading action & hold-mode menus, zero clipping, Voice key jump.
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if tt.HasText("Enable Custom Mapping") || tt.HasText("Restore Defaults") || tt.HasText("300/550ms") {
		t.Fatalf("expected Button Mapping header free of relocated Settings controls, texts=%q", tt.Texts())
	}

	// Verify top-to-bottom ordering of right-hand hardware-zone keycap rows (Power above Up above OK).
	pwrSingle, okPwr := tt.Find("Power Single")
	upSingle, okUp := tt.Find("Up Single")
	if !okPwr || !okUp || pwrSingle.Y >= upSingle.Y {
		t.Fatalf("expected top-to-bottom button order (Power above Up), pwr=%+v(ok=%v) up=%+v(ok=%v)", pwrSingle, okPwr, upSingle, okUp)
	}

	// Pick a long action ("Lock Screen") via cascading menu on Power -> Single keycap.
	if err := tt.Click("Power Single"); err != nil {
		t.Fatalf("click Power Single menu: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("System & Media", "Lock Screen"); err != nil {
		t.Fatalf("choose System & Media -> Lock Screen: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].SingleClick; got != "lock_screen" {
		t.Fatalf("expected Power SingleClick='lock_screen', got %q", got)
	}

	// Double-Click & Hold chips are hidden on Power by default (HoldNone & no double-click).
	if _, ok := tt.Find("Power Double"); ok {
		t.Fatalf("expected Power Double chip hidden before double-click is configured")
	}
	if _, ok := tt.Find("Power Hold"); ok {
		t.Fatalf("expected Power Hold chip hidden when Hold.Kind is HoldNone")
	}

	// Add a Double-Click action (Basic Keys -> Copy) via the right-edge '+' cascading menu and verify its chip appears!
	if err := tt.Click("Power Add"); err != nil {
		t.Fatalf("click Power Add (+) menu: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Double-Click", "Basic Keys", "Copy"); err != nil {
		t.Fatalf("choose Double-Click -> Basic Keys -> Copy: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].DoubleClick; got != "copy" {
		t.Fatalf("expected Power DoubleClick='copy', got %q", got)
	}
	pwrDouble, okDouble := tt.Find("Power Double")
	if !okDouble {
		t.Fatalf("expected Power Double chip to appear after assigning Double-Click")
	}
	// Verify Single & Double keycap chips share identical peer height and use crisp Kubai Line SVG icons.
	if pwrSinglePeer, okSP := tt.Find("Power Single"); !okSP {
		t.Fatalf("expected Power Single peer keycap chip")
	} else if pwrSinglePeer.H != pwrDouble.H {
		t.Fatalf("expected Single and Double peer keycap chips to have identical height, single=%+v double=%+v", pwrSinglePeer, pwrDouble)
	}
	for _, glyph := range []string{"⎋", "↑", "↩", "⌫", "⌘C", "Vol+", "Vol−"} {
		if tt.HasExactText(glyph) {
			t.Fatalf("expected Unicode/Menlo keycap glyph %q replaced by crisp Kubai Line SVG icon, texts=%q", glyph, tt.Texts())
		}
	}
	if !tt.HasText("Tap") || !tt.HasText("Double") || !tt.HasText("Copy") {
		t.Fatalf("expected peer Single (Tap) and Double (Double Copy) keycaps rendered symmetrically, texts=%q", tt.Texts())
	}

	// Configure Hold via the '+' cascading menu (Hold -> Repeat Tap) and confirm equal-tier Hold chip appears & '+' hides!
	if err := tt.Click("Power Add"); err != nil {
		t.Fatalf("click Power Add (+) menu for Hold: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Hold", "Repeat Tap"); err != nil {
		t.Fatalf("choose Hold -> Repeat Tap: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].Hold.Kind; got != atvv.HoldRepeatSingle {
		t.Fatalf("expected Power Hold.Kind=repeat_single, got %q", got)
	}
	pwrHold, okHold := tt.Find("Power Hold")
	if !okHold {
		t.Fatalf("expected Power Hold chip to appear when Hold.Kind != HoldNone")
	}
	if pwrHold.H != pwrDouble.H {
		t.Fatalf("expected Hold chip to share exact same equal-tier height as Double chip, hold=%+v double=%+v", pwrHold, pwrDouble)
	}
	if _, ok := tt.Find("Power Add"); ok {
		t.Fatalf("expected Power Add (+) button hidden once both Double-Click and Hold are configured")
	}
	// Clicking the Hold chip directly switches to Hold Key -> Hold Tap Key.
	if err := tt.Click("Power Hold"); err != nil {
		t.Fatalf("click Power Hold chip directly: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Hold Key", "Hold Tap Key"); err != nil {
		t.Fatalf("choose Hold Key -> Hold Tap Key from Hold chip menu: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].Hold; got.Kind != atvv.HoldKeep || got.Action != "" {
		t.Fatalf("expected Power Hold={Kind:hold_key, Action:''}, got %+v", got)
	}

	// Verify zero clipping/overflow at 900x620 for long action label ("Lock Screen").
	if pwrTrigger, ok := tt.Find("Power Single"); !ok {
		t.Fatalf("Power Single trigger not found at 900x620")
	} else if pwrTrigger.X+pwrTrigger.W > 900-24 {
		t.Fatalf("Power Single trigger overflows 900px viewport: %+v", pwrTrigger)
	}
	if lockLabel, ok := tt.Find("Lock Screen"); !ok {
		t.Fatalf("expected Lock Screen label visible at 900x620")
	} else if lockLabel.X+lockLabel.W > 900-24 {
		t.Fatalf("Lock Screen label overflows 900px viewport: %+v", lockLabel)
	}

	// Verify embedded 3D RC003 remote render & all 13 button anchors loaded cleanly.
	imgW, imgH, anchors, assetErr := uiapp.LoadedRemoteAssets()
	if assetErr != nil {
		t.Fatalf("LoadedRemoteAssets: %v", assetErr)
	}
	if imgW != 628 || imgH != 2336 {
		t.Fatalf("expected 628x2336 3D remote asset, got %dx%d", imgW, imgH)
	}
	expectedButtons := []atvv.RemoteButton{
		atvv.ButtonPower, atvv.ButtonVoice, atvv.ButtonUp, atvv.ButtonDown,
		atvv.ButtonLeft, atvv.ButtonRight, atvv.ButtonOK, atvv.ButtonBack,
		atvv.ButtonHome, atvv.ButtonMenu, atvv.ButtonVolUp, atvv.ButtonVolDown, atvv.ButtonTV,
	}
	if len(anchors) != len(expectedButtons) {
		t.Fatalf("expected %d remote button anchors, got %d", len(expectedButtons), len(anchors))
	}
	for _, btn := range expectedButtons {
		a, ok := anchors[btn]
		if !ok || a.RX <= 0 || a.RY <= 0 || a.CX <= 0 || a.CY <= 0 {
			t.Fatalf("invalid or missing anchor for button %q: %+v (ok=%v)", btn, a, ok)
		}
	}

	// Verify 3 hardware zone headers replace spreadsheet table headers and no developer hex pills clutter rows.
	if !tt.HasText("TOP") || !tt.HasText("D-PAD") || !tt.HasText("CONTROLS") {
		t.Fatalf("expected hardware zone headers (TOP / D-PAD / CONTROLS), texts=%q", tt.Texts())
	}
	if tt.HasText("0x004F") || tt.HasText("0x0028") {
		t.Fatalf("expected developer hex pills removed from visible rows, texts=%q", tt.Texts())
	}

	// Verify 3D remote stays 100% FIXED & FULLY VISIBLE when the right-hand button table scrolls down!
	pwrBefore, okPwrR := tt.Find("Remote Power")
	tvBefore, okTVR := tt.Find("Remote TV")
	if !okPwrR || !okTVR {
		t.Fatalf("expected both Remote Power and Remote TV hotspots visible at 900x620, okPwr=%v okTV=%v", okPwrR, okTVR)
	}
	if pwrBefore.Y < 0 || tvBefore.Y+tvBefore.H > 620 {
		t.Fatalf("expected entire 3D remote visible inside 900x620 viewport, pwr=%+v tv=%+v", pwrBefore, tvBefore)
	}
	tt.Scroll(ui.Point{X: 650, Y: 400}, 0, 600)
	tt.Frame()
	pwrAfter, _ := tt.Find("Remote Power")
	tvAfter, _ := tt.Find("Remote TV")
	if pwrAfter.Y != pwrBefore.Y || tvAfter.Y != tvBefore.Y {
		t.Fatalf("expected left 3D remote to stay fixed when scrolling right table: pwr %v->%v, tv %v->%v", pwrBefore.Y, pwrAfter.Y, tvBefore.Y, tvAfter.Y)
	}
	// Scroll right table back up before clicking Remote OK / Power checks.
	tt.Scroll(ui.Point{X: 650, Y: 400}, 0, -600)
	tt.Frame()

	// Clicking a mappable hotspot ("Remote OK") on the 3D remote selects OK and keeps its row in view.
	if err := tt.Click("Remote OK"); err != nil {
		t.Fatalf("click Remote OK 3D hotspot: %v", err)
	}
	tt.Frame()
	if okRow, ok := tt.Find("OK Single"); !ok || okRow.Y < 0 || okRow.Y > 620 {
		t.Fatalf("expected Remote OK click to scroll OK Single row into view at 900x620, ok=%v rect=%+v", ok, okRow)
	}

	// Click the always-visible fixed Voice hotspot ("Remote Voice") -> navigates to Voice Input cleanly with ZERO redundant navigation toast!
	if err := tt.Click("Remote Voice"); err != nil {
		t.Fatalf("click Remote Voice 3D hotspot: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Trigger Mode") || !isNavChecked("Voice Input") {
		t.Fatalf("expected clicking 3D remote Voice hotspot to navigate to Voice Input, texts=%q", tt.Texts())
	}
	if tt.HasText("Opened Voice Input") || tt.HasText("opened Voice Input") || tt.HasText("已跳转至语音输入设置") {
		t.Fatalf("expected zero redundant navigation toast when jumping to Voice Input, texts=%q", tt.Texts())
	}

	// Voice Input 2-card Trigger Mode layout at 900x620 and 1060x760 (vertical stack, zero clipping, zero commentary/app lists).
	if tt.HasText("Simulate Fn Tap") || tt.HasText("Kernel Fn") || tt.HasText("150ms Pre-roll") || tt.HasText("Vokie") || tt.HasText("Typeless") {
		t.Fatalf("expected technical pills, app lists, and redundant Simulate Fn Tap switch removed from Voice Input, texts=%q", tt.Texts())
	}
	for _, sz := range [][2]float32{{900, 620}, {1060, 760}} {
		tt.Resize(sz[0], sz[1])
		tt.Frame()
		holdTitle, okHT := tt.Find("Hold to Dictate")
		holdSpec, okHB := tt.Find("Hold · Release")
		toggleTitle, okTT := tt.Find("Tap to Toggle")
		toggleSpec, okTB := tt.Find("Tap On · Tap Off")
		if !okHT || !okHB || !okTT || !okTB {
			t.Fatalf("missing Trigger Mode card elements at %.0fx%.0f: okHT=%v okHB=%v okTT=%v okTB=%v", sz[0], sz[1], okHT, okHB, okTT, okTB)
		}
		if holdTitle.Y+holdTitle.H > holdSpec.Y+2 || toggleTitle.Y+toggleTitle.H > toggleSpec.Y+2 {
			t.Fatalf("expected vertical stack inside Trigger Mode cards at %.0fx%.0f: holdTitle=%+v holdSpec=%+v toggleTitle=%+v toggleSpec=%+v", sz[0], sz[1], holdTitle, holdSpec, toggleTitle, toggleSpec)
		}
		if holdTitle.X+holdTitle.W > toggleTitle.X {
			t.Fatalf("expected 2-column side-by-side Trigger Mode cards at %.0fx%.0f: hold=%+v toggle=%+v", sz[0], sz[1], holdTitle, toggleTitle)
		}
		if toggleTitle.X+toggleTitle.W > sz[0]-24 || toggleSpec.X+toggleSpec.W > sz[0]-24 {
			t.Fatalf("Toggle Mode card overflows %.0fx%.0f viewport: title=%+v spec=%+v", sz[0], sz[1], toggleTitle, toggleSpec)
		}
	}

	if err := tt.Click("Tap to Toggle"); err != nil {
		t.Fatalf("click Tap to Toggle: %v", err)
	}
	tt.Frame()
	if !st.Settings().SimulateFnTap || st.Settings().VoiceTool != "typeless" {
		t.Fatalf("expected SimulateFnTap=true and VoiceTool='typeless' after clicking Toggle Mode, got fnTap=%v tool=%q", st.Settings().SimulateFnTap, st.Settings().VoiceTool)
	}

	if err := tt.Click("Hold to Dictate"); err != nil {
		t.Fatalf("click Hold to Dictate: %v", err)
	}
	tt.Frame()
	if st.Settings().SimulateFnTap || st.Settings().VoiceTool != "other" {
		t.Fatalf("expected SimulateFnTap=false and VoiceTool='other' after clicking Hold Mode, got fnTap=%v tool=%q", st.Settings().SimulateFnTap, st.Settings().VoiceTool)
	}

	// Bug #6 UI-side + Bug #10 Newest-first Logs:
	// Update fakeHost Bluetooth permission to "granted" and emit two distinct ordered log events,
	// then navigate to Settings & Logs -> Bluetooth auto-refreshes to Granted AND newest log is at top!
	host.mu.Lock()
	host.perms.Bluetooth = "granted"
	host.mu.Unlock()

	ctrl.ClearLogs()
	ctrl.RestoreDefaultMappings() // older log entry
	_ = ctrl.PlayTestTone()       // newer log entry
	tt.Key(ui.Cmd, ui.Key6)
	tt.Frame()

	// Verify Bluetooth permission refreshed automatically upon entering Settings.
	if ctrl.Snapshot().Permissions.Bluetooth != "granted" {
		t.Fatalf("expected Bluetooth permission auto-refreshed on entering Settings, got %q", ctrl.Snapshot().Permissions.Bluetooth)
	}
	waitForText(t, tt, "Granted", 2*time.Second)

	// Scroll to bottom of Settings to inspect Runtime Diagnostics Log ordering.
	tt.Scroll(ui.Point{X: 600, Y: 500}, 0, 900)
	tt.Frame()
	olderLog, okOld := tt.Find("Restored default button mappings")
	newerLog, okNew := tt.Find("Played 440 Hz test tone")
	if !okOld || !okNew {
		t.Fatalf("expected both older and newer log entries visible, okOld=%v okNew=%v", okOld, okNew)
	}
	if newerLog.Y >= olderLog.Y {
		t.Fatalf("expected newest log entry above older log entry, newer=%+v older=%+v", newerLog, olderLog)
	}

	// Bug #9: Chinese localization for Ready, discovery source (scan + cached), and JSON import feedback.
	// Scroll back to top of Settings, switch to 简体中文, export & import JSON.
	tt.Scroll(ui.Point{X: 600, Y: 300}, 0, -900)
	tt.Frame()
	if err := tt.Click("简体中文"); err != nil {
		t.Fatalf("click 简体中文: %v", err)
	}
	tt.Frame()

	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 260)
	tt.Frame()
	if err := tt.Click("导出 JSON"); err != nil {
		t.Fatalf("click 导出 JSON: %v", err)
	}
	tt.Frame()
	if err := tt.Click("导入 JSON"); err != nil {
		t.Fatalf("click 导入 JSON to open inline drawer: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认导入"); err != nil {
		t.Fatalf("click 确认导入: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导入 13 项配置（拒绝 0 项）") || tt.HasText("Imported 13 fields") {
		t.Fatalf("expected Chinese JSON import summary without English 'Imported 13 fields', got texts=%q", tt.Texts())
	}

	// Click sidebar status card (遥控器连接) -> verify deduplicated Chinese device rows on PageConnection.
	if err := tt.Click("遥控器连接"); err != nil {
		t.Fatalf("click 遥控器连接 sidebar card: %v", err)
	}
	tt.Frame()
	if !tt.HasText("遥控器连接") || !tt.HasText("遥控器设备") || !tt.HasText("已保存") || tt.HasText("• scan") || tt.HasText("• cached") || tt.HasText("0 dBm") {
		t.Fatalf("expected clean localized Chinese PageConnection without raw scan/cached/0 dBm noise, texts=%q", tt.Texts())
	}
	foundZHDisabledConnected := 0
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && acc.Name == "已连接" && acc.Disabled {
			foundZHDisabledConnected++
		}
	}
	if foundZHDisabledConnected != 1 {
		t.Fatalf("expected 1 deduplicated disabled '已连接' button in Chinese mode, got %d", foundZHDisabledConnected)
	}

	// Navigate to Home in 简体中文 -> verify pure paired 3D showcase (sidebar shows 已连接 + 78%; ZERO Home nameplate/caption/buttons!).
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if !tt.HasText("已连接") || !tt.HasText("78%") || tt.HasText("RC003") || tt.HasText("拖动 360° 旋转") || tt.HasExactText("Ready") || tt.HasText("电池供电") {
		t.Fatalf("expected pure Chinese paired Home stage without nameplate/caption/raw 'Ready', texts=%q", tt.Texts())
	}

	assertReactiveClean(t, tt)
}

func TestMappingPermissionBannersBilingualAndReactive(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	bleMgr := newFakeBLEManager()
	host := newFakeHost()
	host.perms = macos.PermissionStatus{
		Bluetooth:       "granted",
		InputMonitoring: "denied",
		Accessibility:   "denied",
	}
	host.hidStartErr = macos.ErrPermissionDenied

	ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{
		PermissionPollInterval: -1,
	})
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// Navigate to Button Mapping -> compact single-line permission status + compact buttons + Refresh icon button shown.
	if err := tt.Click("Button Mapping"); err != nil {
		t.Fatalf("click Button Mapping: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Missing: Input Monitoring, Accessibility") || !tt.HasText("Input Monitoring") || !tt.HasText("Accessibility") {
		t.Fatalf("expected compact permission banner and buttons on Button Mapping, got %q", tt.Texts())
	}
	if _, ok := tt.Find("Refresh"); !ok {
		t.Fatalf("expected accessible Refresh icon button on Button Mapping")
	}
	if tt.HasText("Native keys stay preserved") {
		t.Fatalf("expected verbose permission prose removed, got %q", tt.Texts())
	}

	// Clicking Input Monitoring & Accessibility opens the right macOS panes.
	if err := tt.Click("Input Monitoring"); err != nil {
		t.Fatalf("click Input Monitoring: %v", err)
	}
	if err := tt.Click("Accessibility"); err != nil {
		t.Fatalf("click Accessibility: %v", err)
	}
	host.mu.Lock()
	panes := append([]string(nil), host.openedPanes...)
	host.mu.Unlock()
	if len(panes) != 2 || panes[0] != "input_monitoring" || panes[1] != "accessibility" {
		t.Fatalf("expected opened panes [input_monitoring accessibility], got %v", panes)
	}
	assertReactiveClean(t, tt)

	// Switch language to 简体中文 -> verify compact Chinese banner & button labels.
	ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.Language = "zh-Hans" })
	waitForText(t, tt, "缺少权限：输入监控、辅助功能", 2*time.Second)
	if !tt.HasText("输入监控") || !tt.HasText("辅助功能") {
		t.Fatalf("expected compact Chinese permission banner buttons, got %q", tt.Texts())
	}
	if _, ok := tt.Find("刷新"); !ok {
		t.Fatalf("expected accessible 刷新 icon button on Button Mapping")
	}
	assertReactiveClean(t, tt)

	// Grant Input Monitoring only, click 刷新 -> HID starts, Input Monitoring button disappears, Accessibility stays.
	host.mu.Lock()
	host.hidStartErr = nil
	host.perms.InputMonitoring = "granted"
	host.mu.Unlock()
	if err := tt.Click("刷新"); err != nil {
		t.Fatalf("click 刷新: %v", err)
	}
	waitForText(t, tt, "缺少权限：辅助功能", 2*time.Second)
	if tt.HasExactText("输入监控") {
		t.Fatalf("expected 输入监控 button hidden once Input Monitoring granted & HIDActive")
	}
	if !tt.HasExactText("辅助功能") {
		t.Fatalf("expected 辅助功能 button still visible while Accessibility denied")
	}
	assertReactiveClean(t, tt)

	// Switch back to English and verify Accessibility-only banner.
	ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.Language = "en" })
	waitForText(t, tt, "Missing: Accessibility", 2*time.Second)
	if tt.HasExactText("Input Monitoring") {
		t.Fatalf("expected Input Monitoring hidden in EN mode once granted")
	}

	// Grant Accessibility and click Refresh -> entire warning banner disappears cleanly!
	host.mu.Lock()
	host.perms.Accessibility = "granted"
	host.mu.Unlock()
	if err := tt.Click("Refresh"); err != nil {
		t.Fatalf("click Refresh: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if !tt.HasText("Missing:") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tt.HasText("Missing:") {
		t.Fatalf("expected permission banner hidden once both permissions granted, texts=%q", tt.Texts())
	}
	assertReactiveClean(t, tt)
}

func TestVoiceTriggerModeCardsBilingual(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	bleMgr := newFakeBLEManager()
	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{
		PermissionPollInterval: -1,
	})
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// Navigate to Voice Input in English.
	if err := tt.Click("Voice Input"); err != nil {
		t.Fatalf("click Voice Input: %v", err)
	}
	tt.Frame()

	// Default is Hold Mode (SimulateFnTap == false).
	if st.Settings().SimulateFnTap {
		t.Fatalf("expected default SimulateFnTap=false")
	}
	if !tt.HasText("Hold to Dictate") || !tt.HasText("Tap to Toggle") {
		t.Fatalf("expected EN trigger mode cards, texts=%q", tt.Texts())
	}
	if !tt.HasText("Hold · Release") || !tt.HasText("Tap On · Tap Off") {
		t.Fatalf("expected EN trigger mode primary behavior pills, texts=%q", tt.Texts())
	}
	if tt.HasText("Simulate Fn Tap") || tt.HasText("For hold-to-speak tools") || tt.HasText("Kernel Fn") || tt.HasText("150ms Pre-roll") || tt.HasText("Vokie") || tt.HasText("Typeless") {
		t.Fatalf("expected no commentary, technical pills, app lists, or redundant Simulate Fn Tap switch, texts=%q", tt.Texts())
	}

	// Toggle EN -> Toggle Mode -> Hold Mode.
	if err := tt.Click("Tap to Toggle"); err != nil {
		t.Fatalf("click Tap to Toggle (EN): %v", err)
	}
	tt.Frame()
	if !st.Settings().SimulateFnTap || st.Settings().VoiceTool != "typeless" {
		t.Fatalf("expected SimulateFnTap=true VoiceTool=typeless, got %v %q", st.Settings().SimulateFnTap, st.Settings().VoiceTool)
	}

	if err := tt.Click("Hold to Dictate"); err != nil {
		t.Fatalf("click Hold to Dictate (EN): %v", err)
	}
	tt.Frame()
	if st.Settings().SimulateFnTap || st.Settings().VoiceTool != "other" {
		t.Fatalf("expected SimulateFnTap=false VoiceTool=other, got %v %q", st.Settings().SimulateFnTap, st.Settings().VoiceTool)
	}
	assertReactiveClean(t, tt)

	// Switch to Simplified Chinese and verify both cards, structured pills, zero clipping at 900x620 & 1060x760, and toggling.
	ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.Language = "zh-Hans" })
	waitForText(t, tt, "按住说话", 2*time.Second)

	if tt.HasText("内核直通") || tt.HasText("150ms 预录") || tt.HasText("Vokie") || tt.HasText("Typeless") {
		t.Fatalf("expected ZH technical pills and app lists removed from trigger mode cards, texts=%q", tt.Texts())
	}
	for _, sz := range [][2]float32{{900, 620}, {1060, 760}} {
		tt.Resize(sz[0], sz[1])
		tt.Frame()
		holdT, okHT := tt.Find("按住说话")
		holdB, okHB := tt.Find("按住说 · 松手停")
		toggleT, okTT := tt.Find("单击切换")
		toggleB, okTB := tt.Find("按一下开 · 再按一下关")
		if !okHT || !okHB || !okTT || !okTB {
			t.Fatalf("missing ZH trigger mode card elements at %.0fx%.0f: okHT=%v okHB=%v okTT=%v okTB=%v", sz[0], sz[1], okHT, okHB, okTT, okTB)
		}
		if holdT.Y+holdT.H > holdB.Y+2 || toggleT.Y+toggleT.H > toggleB.Y+2 {
			t.Fatalf("expected vertical layout inside ZH cards at %.0fx%.0f: holdT=%+v holdB=%+v toggleT=%+v toggleB=%+v", sz[0], sz[1], holdT, holdB, toggleT, toggleB)
		}
		if holdT.X+holdT.W > toggleT.X {
			t.Fatalf("expected 2-column layout in ZH at %.0fx%.0f: holdT=%+v toggleT=%+v", sz[0], sz[1], holdT, toggleT)
		}
		if toggleT.X+toggleT.W > sz[0]-24 || toggleB.X+toggleB.W > sz[0]-24 {
			t.Fatalf("ZH trigger mode cards overflow %.0fx%.0f viewport: toggleT=%+v toggleB=%+v", sz[0], sz[1], toggleT, toggleB)
		}
	}

	if err := tt.Click("单击切换"); err != nil {
		t.Fatalf("click ZH Toggle Mode: %v", err)
	}
	tt.Frame()
	if !st.Settings().SimulateFnTap || st.Settings().VoiceTool != "typeless" {
		t.Fatalf("expected SimulateFnTap=true VoiceTool=typeless after ZH Toggle Mode click, got %v %q", st.Settings().SimulateFnTap, st.Settings().VoiceTool)
	}

	if err := tt.Click("按住说话"); err != nil {
		t.Fatalf("click ZH Hold Mode: %v", err)
	}
	tt.Frame()
	if st.Settings().SimulateFnTap || st.Settings().VoiceTool != "other" {
		t.Fatalf("expected SimulateFnTap=false VoiceTool=other after ZH Hold Mode click, got %v %q", st.Settings().SimulateFnTap, st.Settings().VoiceTool)
	}

	assertReactiveClean(t, tt)
}

type fakeUpdater struct {
	mu               sync.Mutex
	version          string
	enabled          bool
	availableVersion string
	lastCheck        time.Time
	autoChecks       bool
	checkCalls       int
	nextListenerID   int
	listeners        map[int]func()
}

func newFakeUpdater() *fakeUpdater {
	return &fakeUpdater{
		version:    "0.1.0",
		enabled:    false,
		autoChecks: true,
		listeners:  make(map[int]func()),
	}
}

func (f *fakeUpdater) hooks() *uiapp.UpdateHooks {
	return &uiapp.UpdateHooks{
		Version: func() string {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.version
		},
		Enabled: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.enabled
		},
		AvailableVersion: func() string {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.availableVersion
		},
		LastCheck: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.lastCheck
		},
		AutomaticChecks: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.autoChecks
		},
		SetAutomaticChecks: func(on bool) {
			f.mu.Lock()
			f.autoChecks = on
			f.mu.Unlock()
			f.notify()
		},
		CheckForUpdates: func() {
			f.mu.Lock()
			f.checkCalls++
			f.mu.Unlock()
		},
		OnChange: func(fn func()) func() {
			f.mu.Lock()
			f.nextListenerID++
			id := f.nextListenerID
			f.listeners[id] = fn
			f.mu.Unlock()
			return func() {
				f.mu.Lock()
				delete(f.listeners, id)
				f.mu.Unlock()
			}
		},
	}
}

func (f *fakeUpdater) notify() {
	f.mu.Lock()
	cbs := make([]func(), 0, len(f.listeners))
	for _, cb := range f.listeners {
		cbs = append(cbs, cb)
	}
	f.mu.Unlock()
	for _, cb := range cbs {
		cb()
	}
}

func TestSoftwareUpdateSettingsRowBilingualAndReactive(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	bleMgr := newFakeBLEManager()
	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{
		PermissionPollInterval: -1,
	})
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	upd := newFakeUpdater()
	app := uiapp.New(ctrl, "").SetUpdateHooks(upd.hooks())
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// Navigate to Settings & Logs in English.
	if err := tt.Click("Settings & Logs"); err != nil {
		t.Fatalf("click Settings & Logs: %v", err)
	}
	tt.Frame()

	// Initial state: version pill v0.1.0 + Dev Build (!Enabled) + Auto switch + Check button.
	if !tt.HasText("Software Update") || !tt.HasText("v0.1.0") || !tt.HasText("Dev Build") {
		t.Fatalf("expected Software Update row with v0.1.0 and Dev Build, texts=%q", tt.Texts())
	}
	if !tt.HasText("Auto") || !tt.HasText("Check") {
		t.Fatalf("expected Auto toggle and Check button, texts=%q", tt.Texts())
	}

	// Toggle Automatic Checks off.
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 120)
	tt.Frame()
	if err := tt.Click("Automatic Update Checks"); err != nil {
		t.Fatalf("click Automatic Update Checks switch: %v", err)
	}
	tt.Frame()
	upd.mu.Lock()
	autoAfterOff := upd.autoChecks
	upd.mu.Unlock()
	if autoAfterOff {
		t.Fatalf("expected AutomaticChecks to toggle off")
	}

	// Click Check for Updates.
	if err := tt.Click("Check for Updates"); err != nil {
		t.Fatalf("click Check for Updates: %v", err)
	}
	tt.Frame()
	upd.mu.Lock()
	callsAfterEN := upd.checkCalls
	upd.mu.Unlock()
	if callsAfterEN != 1 {
		t.Fatalf("expected CheckForUpdates count=1, got %d", callsAfterEN)
	}
	assertReactiveClean(t, tt)

	// Simulate an available update arriving from a background goroutine.
	go func() {
		upd.mu.Lock()
		upd.enabled = true
		upd.availableVersion = "0.2.0"
		upd.lastCheck = time.Date(2026, 12, 29, 14, 30, 0, 0, time.UTC)
		upd.mu.Unlock()
		upd.notify()
	}()
	waitForText(t, tt, "v0.2.0 available", 2*time.Second)
	if tt.HasText("Dev Build") {
		t.Fatalf("expected Dev Build hidden once update is enabled & available")
	}
	assertReactiveClean(t, tt)

	// Switch UI language to Simplified Chinese and verify bilingual labels & layout.
	ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.Language = "zh-Hans" })
	waitForText(t, tt, "软件更新", 2*time.Second)
	waitForText(t, tt, "有新版本 v0.2.0", 2*time.Second)

	for _, sz := range [][2]float32{{900, 620}, {1060, 760}} {
		tt.Resize(sz[0], sz[1])
		tt.Frame()
		checkBtn, ok := tt.Find("检查更新")
		if !ok {
			t.Fatalf("expected 检查更新 button at %.0fx%.0f, texts=%q", sz[0], sz[1], tt.Texts())
		}
		if checkBtn.X+checkBtn.W > sz[0]-24 {
			t.Fatalf("检查更新 button overflows %.0fx%.0f viewport: rect=%+v", sz[0], sz[1], checkBtn)
		}
	}

	// Toggle Automatic Checks back on in Chinese and click Check again.
	if err := tt.Click("自动检查更新"); err != nil {
		t.Fatalf("click 自动检查更新 switch: %v", err)
	}
	tt.Frame()
	upd.mu.Lock()
	autoAfterOn := upd.autoChecks
	upd.mu.Unlock()
	if !autoAfterOn {
		t.Fatalf("expected AutomaticChecks to toggle back on in ZH")
	}

	if err := tt.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 button: %v", err)
	}
	tt.Frame()
	upd.mu.Lock()
	callsAfterZH := upd.checkCalls
	upd.mu.Unlock()
	if callsAfterZH != 2 {
		t.Fatalf("expected CheckForUpdates count=2, got %d", callsAfterZH)
	}

	// Clear available version (up to date) -> shows 已是最新.
	upd.mu.Lock()
	upd.availableVersion = ""
	upd.mu.Unlock()
	upd.notify()
	waitForText(t, tt, "已是最新", 2*time.Second)

	assertReactiveClean(t, tt)
}

func TestHiddenInsetTitleBarClearanceAndDragRegions(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	bleMgr := newFakeBLEManager()
	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{PermissionPollInterval: -1})
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	// 1. Default zero TitleBar (e.g. headless / full-screen): sidebar uses compact 16 DIP top inset
	// instead of leaving an oversized void when traffic lights are hidden.
	brandRect, ok := tt.Find("Xiaomi Remote")
	if !ok {
		t.Fatalf("expected Xiaomi Remote brand title in sidebar")
	}
	if brandRect.Y < 16 || brandRect.Y > 24 {
		t.Fatalf("expected brand title near compact 16 DIP full-screen inset, got Y=%.1f", brandRect.Y)
	}
	if !tt.DragRegionAt(ui.Point{X: 120, Y: 10}) {
		t.Fatalf("expected sidebar top clearance to be a window drag region")
	}
	if !tt.DragRegionAt(ui.Point{X: 560, Y: 14}) {
		t.Fatalf("expected PageHome top 28 DIP overlay to be a window drag region")
	}
	if tt.DragRegionAt(ui.Point{X: 635, Y: 380}) {
		t.Fatalf("expected PageHome 3D remote stage center NOT to be a window drag region")
	}

	// 2. macOS TitleBarHiddenInset metrics (e.g. macOS 26/27 Height=66, Bottom=33, Left=79):
	// sidebar clearance anchors to TitleBar.Bottom (+12 DIP) instead of inflating to the empty
	// 66 DIP NSToolbar band, so Xiaomi Remote sits crisply below the traffic lights without
	// overlapping them and the top region remains draggable.
	tt.SetTitleBar(ui.TitleBar{Height: 66, Left: 79, Bottom: 33, ControlsLeft: 19})
	tt.Frame()
	brandRectInset, ok := tt.Find("Xiaomi Remote")
	if !ok {
		t.Fatalf("expected Xiaomi Remote brand title after SetTitleBar")
	}
	if brandRectInset.Y < 45 {
		t.Fatalf("expected brand title at Y >= 45 DIP (Bottom 33 + 12) under TitleBarHiddenInset, got Y=%.1f", brandRectInset.Y)
	}
	if brandRectInset.Y >= 54 {
		t.Fatalf("expected tightened gap below traffic lights (not inflated to Height=66), got Y=%.1f", brandRectInset.Y)
	}
	if !tt.DragRegionAt(ui.Point{X: 140, Y: 24}) {
		t.Fatalf("expected sidebar clearance beside traffic lights to be draggable")
	}

	// Verify press and double-click on the sidebar titlebar clearance invoke host window drag / zoom.
	dragsBefore := tt.WindowDrags()
	tt.Press(ui.Point{X: 140, Y: 24}, 0)
	tt.Release(ui.Point{X: 140, Y: 24})
	tt.Frame()
	if tt.WindowDrags() != dragsBefore+1 {
		t.Fatalf("expected pressing sidebar titlebar clearance to start window drag: before=%d after=%d", dragsBefore, tt.WindowDrags())
	}
	dblBefore := tt.TitleBarDoubleClicks()
	tt.ClickCount(ui.Point{X: 560, Y: 14}, 2)
	tt.Frame()
	if tt.TitleBarDoubleClicks() != dblBefore+1 {
		t.Fatalf("expected double-clicking right top drag strip to fire TitleBarDoubleClick: before=%d after=%d", dblBefore, tt.TitleBarDoubleClicks())
	}

	// 2b. macOS Sequoia TitleBarHiddenInset metrics (Height=52, Bottom=33, Left=78):
	// stays consistently anchored at Bottom+12 without inflating to Height=52.
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 78, Bottom: 33, ControlsLeft: 19})
	tt.Frame()
	brandRectSeq, ok := tt.Find("Xiaomi Remote")
	if !ok {
		t.Fatalf("expected Xiaomi Remote brand title after Sequoia SetTitleBar")
	}
	if brandRectSeq.Y < 45 || brandRectSeq.Y >= 52 {
		t.Fatalf("expected brand title tightly below Bottom=33 (45 <= Y < 52), got Y=%.1f", brandRectSeq.Y)
	}

	// 3. Compact TitleBar where Bottom+12 > Height: clearance still guarantees 12 DIP below traffic lights.
	tt.SetTitleBar(ui.TitleBar{Height: 28, Left: 70, Bottom: 32, ControlsLeft: 14})
	tt.Frame()
	brandRectCompact, ok := tt.Find("Xiaomi Remote")
	if !ok {
		t.Fatalf("expected Xiaomi Remote brand title after compact SetTitleBar")
	}
	if brandRectCompact.Y < 44 || brandRectCompact.Y >= 52 {
		t.Fatalf("expected brand title tightly below Bottom=32 (44 <= Y < 52), got Y=%.1f", brandRectCompact.Y)
	}

	// 4. PageMapping: top 20 DIP overlay + clean header space are draggable, AND interactive mapping controls
	// sit completely below Y=20 and stay 100% clickable without squeezing the frameless remote column.
	if err := tt.Click("Button Mapping"); err != nil {
		t.Fatalf("click Button Mapping: %v", err)
	}
	tt.Frame()
	if !tt.DragRegionAt(ui.Point{X: 560, Y: 10}) {
		t.Fatalf("expected PageMapping top 20 DIP overlay to be draggable")
	}
	if !tt.DragRegionAt(ui.Point{X: 480, Y: 34}) {
		t.Fatalf("expected PageMapping empty header space to be draggable")
	}
	pwrSingleRect, ok := tt.Find("Power Single")
	if !ok {
		t.Fatalf("expected Power Single keycap on PageMapping")
	}
	if pwrSingleRect.Y < 20 {
		t.Fatalf("expected Power Single keycap below 20 DIP top drag overlay, got rect=%+v", pwrSingleRect)
	}
	if tt.DragRegionAt(ui.Point{X: pwrSingleRect.X + pwrSingleRect.W/2, Y: pwrSingleRect.Y + pwrSingleRect.H/2}) {
		t.Fatalf("expected Power Single keycap NOT to be blocked by drag region")
	}
	if err := tt.Click("Remote OK"); err != nil {
		t.Fatalf("click Remote OK hotspot on PageMapping: %v", err)
	}
	tt.Frame()

	// 5. Scrollable page (Settings & Logs): top 28 DIP drag strip stays pinned and draggable even after scrolling.
	if err := tt.Click("Settings & Logs"); err != nil {
		t.Fatalf("click Settings & Logs: %v", err)
	}
	tt.Frame()
	if !tt.DragRegionAt(ui.Point{X: 560, Y: 14}) {
		t.Fatalf("expected Settings & Logs top 28 DIP strip to be draggable")
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 300)
	tt.Frame()
	if !tt.DragRegionAt(ui.Point{X: 560, Y: 14}) {
		t.Fatalf("expected Settings & Logs top 28 DIP strip to remain draggable after scrolling")
	}

	// 6. Toast viewport placement: verify toasts render cleanly at bottom-center of the main content area
	// (24 DIP above bottom window edge, centered inside [210, 1060], NEVER jammed at Y=0 top-right).
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -300)
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 260)
	tt.Frame()
	if err := tt.Click("Restore Defaults"); err != nil {
		t.Fatalf("click Restore Defaults to trigger toast: %v", err)
	}
	tt.Frame()
	var toastRect ui.Rect
	foundToast := false
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleStatus && acc.Name == "Restored default button mappings" {
			toastRect = acc.Bounds
			foundToast = true
			break
		}
	}
	if !foundToast {
		t.Fatalf("expected RoleStatus toast for Restore Defaults")
	}
	// Bottom-24 DIP check on 760px tall window: toast bottom edge should sit cleanly near 760 - 24 = 736 (definitely Y > 650, never Y=0).
	if toastRect.Y < 650 || toastRect.Y+toastRect.H > 745 {
		t.Fatalf("expected toast near bottom of 760px window (~24 DIP bottom margin), got rect=%+v", toastRect)
	}
	// Horizontal centering inside main content area [210, 1060] -> expected center = 635 DIP.
	toastCenterX := toastRect.X + toastRect.W/2
	if toastCenterX < 625 || toastCenterX > 645 {
		t.Fatalf("expected toast horizontally centered in main content pane (~635 DIP), got centerX=%.1f rect=%+v", toastCenterX, toastRect)
	}

	assertReactiveClean(t, tt)
}

func TestButtonMappingThreeModesAndHoldKinds(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	bleMgr := newFakeBLEManager()
	host := newFakeHost()
	ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{PermissionPollInterval: -1})
	ctrl.Start()
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	if err := tt.Click("Button Mapping"); err != nil {
		t.Fatalf("click Button Mapping: %v", err)
	}
	tt.Frame()

	// 1. Default Up row has SingleClick=arrow_up + Hold=HoldRepeatSingle -> Single & Hold chips visible, '+' visible for Double-Click.
	upSingle, okUS := tt.Find("Up Single")
	upHold, okUH := tt.Find("Up Hold")
	if !okUS || !okUH {
		t.Fatalf("expected Up Single and Up Hold chips by default, okUS=%v okUH=%v", okUS, okUH)
	}
	if upSingle.H != upHold.H {
		t.Fatalf("expected Single and Hold chips to have identical equal-tier height, single=%+v hold=%+v", upSingle, upHold)
	}
	if _, ok := tt.Find("Up Add"); !ok {
		t.Fatalf("expected Up Add (+) button visible because Double-Click is still unset")
	}

	// 2. On Power (default SingleClick=esc, DoubleClick="", Hold=HoldNone):
	//    Add Hold -> Long Press -> System & Media -> Lock Screen.
	if err := tt.Click("Power Add"); err != nil {
		t.Fatalf("click Power Add: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Hold", "Long Press", "System & Media", "Lock Screen"); err != nil {
		t.Fatalf("choose Hold -> Long Press -> System & Media -> Lock Screen: %v", err)
	}
	tt.Frame()
	gotHold := st.Settings().ButtonMappings[atvv.ButtonPower].Hold
	if gotHold.Kind != atvv.HoldTrigger || gotHold.Action != "lock_screen" || gotHold.Repeat {
		t.Fatalf("expected HoldTrigger(lock_screen, repeat=false), got %+v", gotHold)
	}
	if !tt.HasText("Long") || !tt.HasText("Lock Screen") {
		t.Fatalf("expected Long | Lock Screen chip rendered, texts=%q", tt.Texts())
	}

	// 3. Toggle "Repeat While Held" directly from the Hold chip menu.
	if err := tt.Click("Power Hold"); err != nil {
		t.Fatalf("click Power Hold chip to toggle Repeat While Held: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Repeat While Held"); err != nil {
		t.Fatalf("choose Repeat While Held: %v", err)
	}
	tt.Frame()
	gotHold = st.Settings().ButtonMappings[atvv.ButtonPower].Hold
	if gotHold.Kind != atvv.HoldTrigger || gotHold.Action != "lock_screen" || !gotHold.Repeat {
		t.Fatalf("expected HoldTrigger(lock_screen, repeat=true), got %+v", gotHold)
	}

	// Toggle Repeat While Held back off.
	if err := tt.Click("Power Hold"); err != nil {
		t.Fatalf("click Power Hold chip to disable Repeat While Held: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Repeat While Held"); err != nil {
		t.Fatalf("choose Repeat While Held (off): %v", err)
	}
	tt.Frame()
	if st.Settings().ButtonMappings[atvv.ButtonPower].Hold.Repeat {
		t.Fatalf("expected Hold.Repeat=false after toggling off")
	}

	// 4. Switch Hold to HoldKeep (same key as SingleClick = Escape) via Hold Tap Key.
	if err := tt.Click("Power Hold"); err != nil {
		t.Fatalf("click Power Hold chip for HoldKey same-key: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Hold Key", "Hold Tap Key"); err != nil {
		t.Fatalf("choose Hold Key -> Hold Tap Key: %v", err)
	}
	tt.Frame()
	gotHold = st.Settings().ButtonMappings[atvv.ButtonPower].Hold
	if gotHold.Kind != atvv.HoldKeep || gotHold.Action != "" {
		t.Fatalf("expected HoldKeep same-key (Action=''), got %+v", gotHold)
	}
	if !tt.HasText("Hold Key") {
		t.Fatalf("expected Hold Key chip text, texts=%q", tt.Texts())
	}

	// 5. Switch Hold to HoldKeep with dedicated key (Space).
	if err := tt.Click("Power Hold"); err != nil {
		t.Fatalf("click Power Hold chip for HoldKey dedicated Space: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Hold Key", "Basic Keys", "Space"); err != nil {
		t.Fatalf("choose Hold Key -> Basic Keys -> Space: %v", err)
	}
	tt.Frame()
	gotHold = st.Settings().ButtonMappings[atvv.ButtonPower].Hold
	if gotHold.Kind != atvv.HoldKeep || gotHold.Action != "space" {
		t.Fatalf("expected HoldKeep dedicated Action='space', got %+v", gotHold)
	}
	if !tt.HasText("Space") {
		t.Fatalf("expected dedicated Hold Key Space label, texts=%q", tt.Texts())
	}

	// 6. Verify SupportsHoldKeep() filtering: non-holdable actions (e.g. Scroll Up) are excluded from Hold Key submenu,
	//    and when SingleClick is non-holdable (Scroll Up), Hold Tap Key is disabled while Mouse Click stays selectable.
	if err := tt.Click("Power Single"); err != nil {
		t.Fatalf("click Power Single to set Scroll Up: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Navigation & Scroll", "Scroll Up"); err != nil {
		t.Fatalf("choose Navigation & Scroll -> Scroll Up: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Power Hold"); err != nil {
		t.Fatalf("click Power Hold chip with non-holdable SingleClick: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Hold Key", "Navigation & Scroll", "Scroll Up"); err == nil {
		t.Fatalf("expected non-holdable Scroll Up to be filtered out of Hold Key submenu")
	}
	// Hold Tap Key is disabled when SingleClick is non-holdable (Scroll Up).
	if err := tt.ChooseMenuItem("Hold Key", "Hold Tap Key"); err == nil {
		t.Fatalf("expected Hold Tap Key disabled when SingleClick (Scroll Up) does not support HoldKeep")
	}
	// Close and re-open menu cleanly to pick Mouse -> Mouse Left Click (which supports HoldKeep).
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("Power Hold"); err != nil {
		t.Fatalf("re-open Power Hold chip: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Hold Key", "Mouse", "Mouse Left Click"); err != nil {
		t.Fatalf("choose Hold Key -> Mouse -> Mouse Left Click: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].Hold; got.Kind != atvv.HoldKeep || got.Action != "mouse_click" {
		t.Fatalf("expected HoldKeep(mouse_click), got %+v", got)
	}

	// 7. Add Double-Click on Power -> now all 3 chips exist and '+' disappears!
	if err := tt.Click("Power Add"); err != nil {
		t.Fatalf("click Power Add to set Double-Click: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Double-Click", "Basic Keys", "Copy"); err != nil {
		t.Fatalf("choose Double-Click -> Basic Keys -> Copy: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Power Add"); ok {
		t.Fatalf("expected Power Add (+) hidden when both Double-Click and Hold are set")
	}

	// 8. Switch language to Simplified Chinese and verify all 3 slots, zero legacy jargon, and clean removal flows!
	ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.Language = "zh-Hans" })
	waitForText(t, tt, "按住保持", 2*time.Second)
	for _, legacy := range []string{"单按按住", "单击按住", "长按按住", "连发单击", "连发长按"} {
		if tt.HasText(legacy) {
			t.Fatalf("expected legacy hold jargon %q removed from UI, texts=%q", legacy, tt.Texts())
		}
	}
	if !tt.HasText("单击") || !tt.HasText("双击") || !tt.HasText("按住保持") {
		t.Fatalf("expected ZH 3-slot prefixes (单击 / 双击 / 按住保持), texts=%q", tt.Texts())
	}

	// Remove Hold via Hold chip menu ("移除长按") -> Hold chip disappears and '+' reappears.
	if err := tt.Click("电源键 长按"); err != nil {
		t.Fatalf("click 电源键 长按: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("移除长按"); err != nil {
		t.Fatalf("choose 移除长按: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].Hold.Kind; got != atvv.HoldNone {
		t.Fatalf("expected Hold.Kind=none after 移除长按, got %q", got)
	}
	if _, ok := tt.Find("电源键 长按"); ok {
		t.Fatalf("expected 电源键 长按 chip hidden after 移除长按")
	}
	if _, ok := tt.Find("电源键 添加"); !ok {
		t.Fatalf("expected 电源键 添加 (+) button to reappear after removing Hold")
	}

	// Re-add Hold via '+' menu using the Chinese "长按" submenu, then remove it again.
	if err := tt.Click("电源键 添加"); err != nil {
		t.Fatalf("click 电源键 添加: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("长按", "按住连发"); err != nil {
		t.Fatalf("choose 长按 -> 按住连发: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].Hold.Kind; got != atvv.HoldRepeatSingle {
		t.Fatalf("expected Hold.Kind=repeat_single after 长按 -> 按住连发, got %q", got)
	}
	if err := tt.Click("电源键 长按"); err != nil {
		t.Fatalf("click 电源键 长按 to remove again: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("移除长按"); err != nil {
		t.Fatalf("choose 移除长按 again: %v", err)
	}
	tt.Frame()

	// Remove Double-Click via Double chip menu ("移除双击") -> Double chip disappears.
	if err := tt.Click("电源键 双击"); err != nil {
		t.Fatalf("click 电源键 双击: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("移除双击"); err != nil {
		t.Fatalf("choose 移除双击: %v", err)
	}
	tt.Frame()
	if got := st.Settings().ButtonMappings[atvv.ButtonPower].DoubleClick; got != "" {
		t.Fatalf("expected DoubleClick='' after 移除双击, got %q", got)
	}
	if _, ok := tt.Find("电源键 双击"); ok {
		t.Fatalf("expected 电源键 双击 chip hidden after 移除双击")
	}

	// Verify 900x620 layout has zero overflow in ZH too.
	tt.Resize(900, 620)
	tt.Frame()
	if upHoldZH, ok := tt.Find("方向上 长按"); !ok {
		t.Fatalf("expected 方向上 长按 chip at 900x620")
	} else if upHoldZH.X+upHoldZH.W > 900-12 {
		t.Fatalf("expected 方向上 长按 chip not to overflow 900px viewport: %+v", upHoldZH)
	}

	assertReactiveClean(t, tt)
}
