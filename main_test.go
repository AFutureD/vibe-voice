package main

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/internal/uiapp"
	"xiaomi-remote/modules/macos"
)

func TestMainViewComposition(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	ctrl := bridge.NewController(nil, nil, st)
	t.Cleanup(ctrl.Close)

	app := uiapp.New(ctrl, "")
	tt := ui.NewTester(app.View, 1060, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("en-US")
	tt.Frame()

	if !tt.HasText("Xiaomi Remote") {
		t.Fatalf("expected app title in texts, got %q", tt.Texts())
	}
	if !tt.HasText("Home") || !tt.HasText("Button Mapping") {
		t.Fatalf("expected sidebar navigation items in texts, got %q", tt.Texts())
	}
	if !tt.HasText("Hold Home + Menu for 3s to pair") {
		t.Fatalf("expected unpaired 3D Home pairing guidance, got %q", tt.Texts())
	}
	// Verify Home page has ZERO traditional UI buttons (only the 7 sidebar buttons: top status card + 6 nav items).
	btnCount := 0
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton {
			btnCount++
		}
	}
	if btnCount != 7 {
		t.Fatalf("expected strictly 7 buttons (sidebar status card + 6 nav items only) on Home stage, got %d", btnCount)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func sampleConnectedSnapshot() bridge.Snapshot {
	settings := store.DefaultSettings()
	settings.Language = "en"
	settings.OutputDeviceUID = "miremote-uid"
	settings.OutputVolumePercent = 100
	settings.CustomMappingEnabled = true

	waveform := make([]float32, bridge.WaveformBars)
	waveform[0] = 0.25

	return bridge.Snapshot{
		Phase: bridge.PhaseReady,
		ConnectedDevice: &bridge.ConnectedRemoteInfo{
			ID:           "dev-1",
			Name:         "Xiaomi Bluetooth Remote",
			Model:        atvv.ModelRC003,
			BatteryLevel: 52,
			PowerState:   atvv.PowerOnBattery,
		},
		VoiceStreaming:   false,
		VoiceDurationSec: 0,
		VoiceWarning:     "",
		VoiceRMS:         0.1,
		Waveform:         waveform,
		OutputDevices: []macos.AudioDevice{
			{UID: "builtin", Name: "MacBook Pro Speakers", Channels: 2, IsDefault: true},
			{UID: "miremote-uid", Name: "MiRemoteV 2ch", Channels: 2, IsVirtualMic: true},
		},
		AudioStats: macos.AudioStats{
			ActiveDeviceUID: "miremote-uid",
			Running:         true,
		},
		Permissions: macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "granted",
		},
		HIDActive: true,
		Settings:  settings,
	}
}

func TestTraySignatureIgnoresHighFrequencyAudioTicks(t *testing.T) {
	base := sampleConnectedSnapshot()
	sigA := traySignatureFromSnapshot(base, "en-US")

	// Simulate 60Hz RMS, waveform, duration, and active-button updates.
	tick := base.Clone()
	tick.VoiceRMS = 0.87
	tick.VoiceDurationSec = 12.48
	tick.Waveform[0] = 0.99
	tick.Waveform[1] = 0.72
	tick.AudioStats.WrittenSamples = 480000
	tick.AudioStats.PendingBuffers = 4
	tick.ActiveButtons[atvv.ButtonUp] = true

	sigB := traySignatureFromSnapshot(tick, "en-US")
	if sigA != sigB {
		t.Fatalf("expected high-frequency RMS/waveform/duration changes not to alter traySignature:\nA=%+v\nB=%+v", sigA, sigB)
	}
}

func TestTraySignatureDetectsMeaningfulStateChanges(t *testing.T) {
	base := sampleConnectedSnapshot()
	baseSig := traySignatureFromSnapshot(base, "en-US")

	cases := []struct {
		name   string
		mutate func(*bridge.Snapshot)
	}{
		{
			name: "connection phase",
			mutate: func(s *bridge.Snapshot) {
				s.Phase = bridge.PhaseWaitingReconnect
			},
		},
		{
			name: "battery level",
			mutate: func(s *bridge.Snapshot) {
				s.ConnectedDevice.BatteryLevel = 49
			},
		},
		{
			name: "power state",
			mutate: func(s *bridge.Snapshot) {
				s.ConnectedDevice.PowerState = atvv.PowerCharging
			},
		},
		{
			name: "voice streaming started",
			mutate: func(s *bridge.Snapshot) {
				s.VoiceStreaming = true
			},
		},
		{
			name: "voice warning changed",
			mutate: func(s *bridge.Snapshot) {
				s.VoiceWarning = "warning"
			},
		},
		{
			name: "language switched",
			mutate: func(s *bridge.Snapshot) {
				s.Settings.Language = "zh-Hans"
			},
		},
		{
			name: "output device changed",
			mutate: func(s *bridge.Snapshot) {
				s.AudioStats.ActiveDeviceUID = "builtin"
			},
		},
		{
			name: "output volume changed",
			mutate: func(s *bridge.Snapshot) {
				s.Settings.OutputVolumePercent = 140
			},
		},
		{
			name: "custom mapping toggled",
			mutate: func(s *bridge.Snapshot) {
				s.Settings.CustomMappingEnabled = false
			},
		},
		{
			name: "permissions changed",
			mutate: func(s *bridge.Snapshot) {
				s.Permissions.Accessibility = "denied"
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := base.Clone()
			tc.mutate(&next)
			nextSig := traySignatureFromSnapshot(next, "en-US")
			if nextSig == baseSig {
				t.Fatalf("expected traySignature to change for %s", tc.name)
			}
		})
	}
}

func TestTrayMenuLabelsBilingual(t *testing.T) {
	t.Run("English connected", func(t *testing.T) {
		snap := sampleConnectedSnapshot()
		snap.Settings.Language = "en"
		sig := traySignatureFromSnapshot(snap, "zh-CN")
		labels := formatTrayMenuLabels(sig)

		if labels.OpenWindow != "Open Main Window…" {
			t.Errorf("OpenWindow = %q", labels.OpenWindow)
		}
		if labels.Status != "Connected • Xiaomi Bluetooth Remote (RC003)" {
			t.Errorf("Status = %q", labels.Status)
		}
		if labels.Battery != "Battery: 52% • On Battery" {
			t.Errorf("Battery = %q", labels.Battery)
		}
		if labels.AudioOutput != "Audio Output: MiRemoteV 2ch (100%)" {
			t.Errorf("AudioOutput = %q", labels.AudioOutput)
		}
		if labels.ButtonMapping != "Button Mapping: Enabled" {
			t.Errorf("ButtonMapping = %q", labels.ButtonMapping)
		}
		if labels.Reconnect != "Reconnect Now" || labels.Scan != "Scan for Remotes" || labels.CheckUpdates != "Check for Updates…" || labels.Quit != "Quit Xiaomi Remote" {
			t.Errorf("unexpected action labels: %+v", labels)
		}
	})

	t.Run("Simplified Chinese connected", func(t *testing.T) {
		snap := sampleConnectedSnapshot()
		snap.Settings.Language = "zh-Hans"
		snap.ConnectedDevice.Name = "小米蓝牙语音遥控器"
		sig := traySignatureFromSnapshot(snap, "en-US")
		labels := formatTrayMenuLabels(sig)

		if labels.OpenWindow != "打开主窗口…" {
			t.Errorf("OpenWindow = %q", labels.OpenWindow)
		}
		if labels.Status != "已连接 • 小米蓝牙语音遥控器 (RC003)" {
			t.Errorf("Status = %q", labels.Status)
		}
		if labels.Battery != "电量: 52% • 电池供电" {
			t.Errorf("Battery = %q", labels.Battery)
		}
		if labels.AudioOutput != "音频输出: MiRemoteV 2ch (100%)" {
			t.Errorf("AudioOutput = %q", labels.AudioOutput)
		}
		if labels.ButtonMapping != "按键映射: 已启用" {
			t.Errorf("ButtonMapping = %q", labels.ButtonMapping)
		}
		if labels.Reconnect != "立即重连" || labels.Scan != "扫描设备" || labels.CheckUpdates != "检查更新…" || labels.Quit != "退出 Xiaomi Remote" {
			t.Errorf("unexpected action labels: %+v", labels)
		}
	})

	t.Run("Update available bilingual labels", func(t *testing.T) {
		snap := sampleConnectedSnapshot()
		snap.Settings.Language = "en"
		sigEN := traySignatureFromSnapshot(snap, "en-US")
		sigEN.AvailableVersion = "0.2.0"
		if got := formatTrayMenuLabels(sigEN).CheckUpdates; got != "Update Available: v0.2.0…" {
			t.Errorf("EN CheckUpdates = %q, want %q", got, "Update Available: v0.2.0…")
		}

		sigZH := sigEN
		sigZH.Language = "zh-Hans"
		sigZH.AvailableVersion = "v0.2.0"
		if got := formatTrayMenuLabels(sigZH).CheckUpdates; got != "有新版本 v0.2.0…" {
			t.Errorf("ZH CheckUpdates = %q, want %q", got, "有新版本 v0.2.0…")
		}
	})

	t.Run("Simplified Chinese disconnected and missing permissions", func(t *testing.T) {
		snap := bridge.Snapshot{
			Phase: bridge.PhaseStopped,
			Permissions: macos.PermissionStatus{
				InputMonitoring: "denied",
				Accessibility:   "denied",
			},
			HIDActive: false,
			Settings: store.Settings{
				Language:             "system",
				OutputVolumePercent:  100,
				CustomMappingEnabled: true,
			},
		}
		sig := traySignatureFromSnapshot(snap, "zh-Hans-CN")
		labels := formatTrayMenuLabels(sig)

		if labels.Status != "未连接" {
			t.Errorf("Status = %q, want 未连接", labels.Status)
		}
		if labels.Battery != "" {
			t.Errorf("expected empty Battery when disconnected, got %q", labels.Battery)
		}
		if labels.AudioOutput != "音频输出: 系统默认 (100%)" {
			t.Errorf("AudioOutput = %q", labels.AudioOutput)
		}
		if labels.ButtonMapping != "按键映射: 需输入监控与辅助功能权限" {
			t.Errorf("ButtonMapping = %q", labels.ButtonMapping)
		}
	})

	t.Run("Voice streaming keeps status bar icon-only while swapping icon and menu status", func(t *testing.T) {
		snap := sampleConnectedSnapshot()
		if got := formatTrayTitle(snap); got != "" {
			t.Errorf("idle title = %q, want empty", got)
		}

		snap.VoiceStreaming = true
		snap.VoiceDurationSec = 12.9
		if got := formatTrayTitle(snap); got != "" {
			t.Errorf("streaming title = %q, want empty (icon-only menu bar)", got)
		}

		snap.VoiceWarning = "warning"
		snap.VoiceDurationSec = 54.2
		if got := formatTrayTitle(snap); got != "" {
			t.Errorf("warning title = %q, want empty (icon-only menu bar)", got)
		}

		snap.VoiceWarning = "critical"
		snap.VoiceDurationSec = 58.1
		if got := formatTrayTitle(snap); got != "" {
			t.Errorf("critical title = %q, want empty (icon-only menu bar)", got)
		}

		sig := traySignatureFromSnapshot(snap, "zh-Hans")
		sig.Language = "zh-Hans"
		labels := formatTrayMenuLabels(sig)
		if !strings.Contains(labels.Status, "语音传输中") || !strings.Contains(labels.Status, "即将超时") {
			t.Errorf("expected streaming warning status in ZH, got %q", labels.Status)
		}
		if trayIconStateFromSignature(sig) != trayIconStreaming {
			t.Errorf("expected trayIconStreaming state when VoiceStreaming is true")
		}
	})
}

func TestTraySVGIconsRenderCleanly(t *testing.T) {
	for name, svg := range map[string]*ui.SVG{
		"disconnected": trayDisconnectedSVG,
		"connected":    trayConnectedSVG,
		"streaming":    trayStreamingSVG,
	} {
		if unsupported := svg.Unsupported(); len(unsupported) > 0 {
			t.Errorf("%s SVG has unsupported elements/attrs: %v", name, unsupported)
		}
	}

	assets, err := buildTrayIconAssets()
	if err != nil {
		t.Fatalf("buildTrayIconAssets: %v", err)
	}
	for name, raw := range map[string][]byte{
		"disconnected": assets.disconnectedPNG,
		"connected":    assets.connectedPNG,
		"streaming":    assets.streamingPNG,
	} {
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s PNG decode failed: %v", name, err)
		}
		if b := img.Bounds(); b.Dx() != trayIconPixelSize || b.Dy() != trayIconPixelSize {
			t.Errorf("%s PNG size = %v, want %dx%d", name, b, trayIconPixelSize, trayIconPixelSize)
		}
	}
	if assets.disconnectedMenu == nil || assets.connectedMenu == nil || assets.streamingMenu == nil {
		t.Fatalf("expected all NewMenuIconSVG icons to be non-nil")
	}
}

func TestTrayBuildMenuStructureAndThrottling(t *testing.T) {
	assets, err := buildTrayIconAssets()
	if err != nil {
		t.Fatalf("buildTrayIconAssets: %v", err)
	}

	checkClicks := 0
	m := &trayManager{
		assets:         assets,
		sysLocale:      "en-US",
		onCheckUpdates: func() { checkClicks++ },
	}

	// Connected snapshot should produce 12 menu items (including battery, check_updates, and 3 separators).
	connSnap := sampleConnectedSnapshot()
	connSig := traySignatureFromSnapshot(connSnap, "en-US")
	connMenu := m.buildMenu(connSig)
	connItems := connMenu.Items()
	if len(connItems) != 12 {
		t.Fatalf("connected menu item count = %d, want 12", len(connItems))
	}
	if connItems[0].ID != "open_window" || connItems[0].Disabled {
		t.Errorf("item[0] = %+v, want enabled open_window", connItems[0])
	}
	if connItems[2].ID != "status" || !connItems[2].Disabled || connItems[2].Icon == nil {
		t.Errorf("item[2] = %+v, want disabled status with icon", connItems[2])
	}
	if connItems[3].ID != "battery" || !connItems[3].Disabled {
		t.Errorf("item[3] = %+v, want disabled battery", connItems[3])
	}
	if connItems[4].ID != "audio_output" || !connItems[4].Disabled {
		t.Errorf("item[4] = %+v, want disabled audio_output", connItems[4])
	}
	if connItems[5].ID != "button_mapping" || !connItems[5].Disabled {
		t.Errorf("item[5] = %+v, want disabled button_mapping", connItems[5])
	}
	if connItems[7].ID != "reconnect" || connItems[8].ID != "scan" || connItems[10].ID != "check_updates" || connItems[11].ID != "quit" {
		t.Errorf("unexpected action item IDs: %q, %q, %q, %q", connItems[7].ID, connItems[8].ID, connItems[10].ID, connItems[11].ID)
	}
	if connItems[10].Label != "Check for Updates…" {
		t.Errorf("check_updates label = %q, want %q", connItems[10].Label, "Check for Updates…")
	}
	connItems[10].Click(connItems[10], nil)
	if checkClicks != 1 {
		t.Errorf("expected check_updates click to invoke callback once, got %d", checkClicks)
	}

	// Available version updates the check_updates label right above Quit.
	availSig := connSig
	availSig.AvailableVersion = "0.2.0"
	availMenu := m.buildMenu(availSig)
	if item := availMenu.ItemByID("check_updates"); item == nil || item.Label != "Update Available: v0.2.0…" {
		t.Errorf("available check_updates item = %+v, want label %q", item, "Update Available: v0.2.0…")
	}

	// Disconnected snapshot should omit the battery row (11 items total).
	discSnap := connSnap.Clone()
	discSnap.Phase = bridge.PhaseStopped
	discSnap.ConnectedDevice = nil
	discSnap.Settings.Language = "zh-Hans"
	discSig := traySignatureFromSnapshot(discSnap, "en-US")
	discSig.AvailableVersion = "0.3.1"
	discMenu := m.buildMenu(discSig)
	if got := len(discMenu.Items()); got != 11 {
		t.Fatalf("disconnected menu item count = %d, want 11", got)
	}
	if discMenu.ItemByID("battery") != nil {
		t.Errorf("expected battery item to be omitted when disconnected")
	}
	if item := discMenu.ItemByID("check_updates"); item == nil || item.Label != "有新版本 v0.3.1…" {
		t.Errorf("ZH available check_updates item = %+v, want label %q", item, "有新版本 v0.3.1…")
	}

	// Verify handleSnapshot does not schedule updates on high-frequency RMS/waveform/duration ticks.
	m.appliedSig = connSig
	m.pendingSig = connSig

	tickSnap := connSnap.Clone()
	tickSnap.VoiceRMS = 0.91
	tickSnap.VoiceDurationSec = 15.4
	tickSnap.Waveform[3] = 0.88
	m.handleSnapshot(tickSnap)

	m.mu.Lock()
	scheduled := m.scheduled
	dirtySig := m.dirtySig
	m.mu.Unlock()
	if scheduled || dirtySig {
		t.Fatalf("expected no tray update on RMS/waveform/duration tick, got scheduled=%v dirtySig=%v", scheduled, dirtySig)
	}

	// Verify handleUpdateChange updates availableVer and detects changes cleanly.
	availVer := "0.4.0"
	m.getAvailableVer = func() string { return availVer }
	m.handleUpdateChange()
	m.mu.Lock()
	gotAvail := m.availableVer
	m.mu.Unlock()
	if gotAvail != "0.4.0" {
		t.Fatalf("expected m.availableVer = 0.4.0 after handleUpdateChange, got %q", gotAvail)
	}
}

func TestLocaleForSetting(t *testing.T) {
	cases := map[string]string{
		"system":  "",
		"":        "",
		"zh-Hans": "zh-Hans",
		"en":      "en",
		"other":   "",
	}
	for in, want := range cases {
		if got := localeForSetting(in); got != want {
			t.Errorf("localeForSetting(%q) = %q, want %q", in, got, want)
		}
	}
}
