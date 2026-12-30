package macos_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"xiaomi-remote/modules/macos"
)

func TestHostCatalogPermissionsAndValidation(t *testing.T) {
	host, err := macos.NewHost()
	if err != nil {
		t.Fatalf("NewHost() failed: %v", err)
	}

	// 1. CoreAudio Output Device Catalog
	devices := host.ListOutputDevices()
	t.Logf("found %d output devices", len(devices))
	for _, d := range devices {
		if d.UID == "" {
			t.Errorf("device %+v has empty UID", d)
		}
		if strings.HasPrefix(d.UID, "CADefaultDeviceAggregate-") {
			t.Errorf("aggregate device should be excluded: %+v", d)
		}
		if d.Channels <= 0 {
			t.Errorf("device %+v has non-positive channel count", d)
		}
	}

	// 2. Permissions check returns recognized status values
	perms := host.CheckPermissions()
	t.Logf("permissions: %+v", perms)
	validTriState := map[string]bool{
		"granted":        true,
		"denied":         true,
		"not_determined": true,
		"unknown":        true,
	}
	if !validTriState[perms.Bluetooth] {
		t.Errorf("unexpected Bluetooth permission status: %q", perms.Bluetooth)
	}
	if !validTriState[perms.InputMonitoring] {
		t.Errorf("unexpected InputMonitoring permission status: %q", perms.InputMonitoring)
	}
	if perms.Accessibility != "granted" && perms.Accessibility != "denied" {
		t.Errorf("unexpected Accessibility permission status: %q", perms.Accessibility)
	}

	// 3. Volume clamping & initial audio stats
	host.SetOutputVolumePercent(-50)
	host.SetOutputVolumePercent(2500)
	host.SetOutputVolumePercent(100)

	stats := host.AudioStats()
	if stats.Running {
		t.Errorf("expected audio not running before configure, got %+v", stats)
	}
	if stats.PendingBuffers != 0 {
		t.Errorf("expected 0 pending buffers initially, got %d", stats.PendingBuffers)
	}

	// WritePCM16 before configure fails with ErrAudioEngineFailed
	if err := host.WritePCM16(make([]byte, 32)); !errors.Is(err, macos.ErrAudioEngineFailed) {
		t.Errorf("WritePCM16 before configure = %v, want %v", err, macos.ErrAudioEngineFailed)
	}

	// Drain on idle host returns immediately without error.
	if err := host.DrainAudio(context.Background(), 50); err != nil {
		t.Errorf("DrainAudio on idle host returned unexpected error: %v", err)
	}
	host.StopAudio()

	// 4. Configure error handling
	if err := host.ConfigureAudioOutput("nonexistent-device-uid-test-9999", 16000); !errors.Is(err, macos.ErrDeviceNotFound) {
		t.Errorf("ConfigureAudioOutput(nonexistent) = %v, want %v", err, macos.ErrDeviceNotFound)
	}
	if err := host.ConfigureAudioOutput("", -1); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("ConfigureAudioOutput(negative sampleRate) = %v, want %v", err, macos.ErrInvalidArgument)
	}

	// 5. Invalid argument validation
	if err := host.OpenSystemSettings("invalid"); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("OpenSystemSettings(\"invalid\") = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if err := host.SendVoiceKey("invalid", true); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("SendVoiceKey(\"invalid\", true) = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if err := host.SendMediaKey("invalid"); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("SendMediaKey(\"invalid\") = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if err := host.SendKeyStroke(macos.KeyStroke{KeyCode: -1}); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("SendKeyStroke(KeyCode:-1) = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if err := host.SendKeyEvent(macos.KeyStroke{KeyCode: -1}, true); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("SendKeyEvent(KeyCode:-1, down:true) = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if err := host.SendKeyEvent(macos.KeyStroke{KeyCode: 0x10000}, false); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("SendKeyEvent(KeyCode:0x10000, down:false) = %v, want %v", err, macos.ErrInvalidArgument)
	}
	// Idempotent no-op release when no inputs are held.
	host.ReleaseAllHeldInputs()
	if err := host.AppSwitcherAction("invalid"); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("AppSwitcherAction(\"invalid\") = %v, want %v", err, macos.ErrInvalidArgument)
	}
	// Idempotent no-op when Command is not held.
	if err := host.AppSwitcherAction("cancel"); err != nil {
		t.Errorf("AppSwitcherAction(\"cancel\") when idle = %v, want nil", err)
	}
	if err := host.AppSwitcherAction("confirm"); err != nil {
		t.Errorf("AppSwitcherAction(\"confirm\") when idle = %v, want nil", err)
	}
	if _, err := host.StartHIDMonitor(-1, 0, func(macos.HIDReport) {}); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("StartHIDMonitor(-1, 0) = %v, want %v", err, macos.ErrInvalidArgument)
	}

	// 6. Permission gating & HID monitor lifecycle
	if perms.InputMonitoring != "granted" {
		if mon, err := host.StartHIDMonitor(0x2717, 0x32B8, func(macos.HIDReport) {}); !errors.Is(err, macos.ErrPermissionDenied) {
			if mon != nil {
				_ = mon.Close()
			}
			t.Errorf("StartHIDMonitor without InputMonitoring = %v, want %v", err, macos.ErrPermissionDenied)
		}
	} else {
		// With InputMonitoring granted, opening and closing a monitor on a non-existent VID/PID
		// exercises IOHIDManager setup, .commonModes scheduling, timestamp callback registration,
		// TVKeySuppressor custom-mapping toggle lifecycle, and teardown.
		mon, err := host.StartHIDMonitor(0xFFFE, 0xFFFE, func(macos.HIDReport) {})
		if err != nil {
			t.Errorf("StartHIDMonitor(0xFFFE, 0xFFFE) with InputMonitoring granted failed: %v", err)
		} else {
			if _, err := host.ApplyVoiceKeyMapping(0xFFFE, 0xFFFE, "fn", false, true); err != nil {
				t.Errorf("ApplyVoiceKeyMapping(0xFFFE, 0xFFFE, custom=true) failed: %v", err)
			}
			if _, err := host.ApplyVoiceKeyMapping(0xFFFE, 0xFFFE, "fn", false, false); err != nil {
				t.Errorf("ApplyVoiceKeyMapping(0xFFFE, 0xFFFE, custom=false) failed: %v", err)
			}
			if err := host.ClearVoiceKeyMapping(0xFFFE, 0xFFFE); err != nil {
				t.Errorf("ClearVoiceKeyMapping(0xFFFE, 0xFFFE) failed: %v", err)
			}
			if err := mon.Close(); err != nil {
				t.Errorf("HIDMonitor.Close() failed: %v", err)
			}
		}
	}
	if perms.Accessibility != "granted" {
		if err := host.SendKeyStroke(macos.KeyStroke{KeyCode: 0}); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SendKeyStroke without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SendKeyEvent(macos.KeyStroke{KeyCode: 0}, true); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SendKeyEvent(down:true) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SendKeyEvent(macos.KeyStroke{KeyCode: 0}, false); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SendKeyEvent(down:false) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.AppSwitcherAction("open"); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("AppSwitcherAction(\"open\") without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SendVoiceKey("fn", true); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SendVoiceKey without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SendMediaKey("volume_up"); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SendMediaKey without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.MoveMouse(0, 0); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("MoveMouse without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.ClickMouse(); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("ClickMouse without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SetMouseButtonHeld(true); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SetMouseButtonHeld(true) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SetMouseButtonHeld(false); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SetMouseButtonHeld(false) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.ScrollWheel(0); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("ScrollWheel without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
	}
}

func TestHostHeldInputsValidationAndSafety(t *testing.T) {
	host, err := macos.NewHost()
	if err != nil {
		t.Fatalf("NewHost() failed: %v", err)
	}
	defer host.ReleaseAllHeldInputs()

	// KeyCode boundary validation must run before permission checks.
	invalidStrokes := []macos.KeyStroke{
		{KeyCode: -1},
		{KeyCode: -1, Cmd: true, Shift: true},
		{KeyCode: 65536},
		{KeyCode: 0x1FFFF, Alt: true, Ctrl: true, Fn: true},
	}
	for _, stroke := range invalidStrokes {
		for _, down := range []bool{true, false} {
			if err := host.SendKeyEvent(stroke, down); !errors.Is(err, macos.ErrInvalidArgument) {
				t.Errorf("SendKeyEvent(%+v, %v) = %v, want %v", stroke, down, err, macos.ErrInvalidArgument)
			}
		}
	}

	perms := host.CheckPermissions()
	if perms.Accessibility != "granted" {
		if err := host.SendKeyEvent(macos.KeyStroke{KeyCode: 49, Cmd: true, Shift: true}, true); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SendKeyEvent(valid, true) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SendKeyEvent(macos.KeyStroke{KeyCode: 49, Cmd: true, Shift: true}, false); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SendKeyEvent(valid, false) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SetMouseButtonHeld(true); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SetMouseButtonHeld(true) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
		if err := host.SetMouseButtonHeld(false); !errors.Is(err, macos.ErrPermissionDenied) {
			t.Errorf("SetMouseButtonHeld(false) without Accessibility = %v, want %v", err, macos.ErrPermissionDenied)
		}
	} else {
		// Releasing mouse button while not held is a safe idempotent no-op.
		if err := host.SetMouseButtonHeld(false); err != nil {
			t.Errorf("SetMouseButtonHeld(false) when idle = %v, want nil", err)
		}
	}

	// Repeated and concurrent ReleaseAllHeldInputs calls when idle must be safe and race-free.
	done := make(chan struct{}, 4)
	for range 4 {
		go func() {
			for range 10 {
				host.ReleaseAllHeldInputs()
			}
			done <- struct{}{}
		}()
	}
	for range 4 {
		<-done
	}
}

func TestHostVoiceKeyMapping(t *testing.T) {
	host, err := macos.NewHost()
	if err != nil {
		t.Fatalf("NewHost() failed: %v", err)
	}

	// Non-existent test VID/PID should match 0 HID services cleanly without modifying real hardware.
	const nonexistentVID = 0xFFFE
	const nonexistentPID = 0xFFFE

	modes := []struct {
		mode                 string
		simulateFnTap        bool
		customMappingEnabled bool
	}{
		{mode: "fn", simulateFnTap: false, customMappingEnabled: false},
		{mode: "fn", simulateFnTap: false, customMappingEnabled: true},
		{mode: "fn", simulateFnTap: true, customMappingEnabled: false},
		{mode: "fn", simulateFnTap: true, customMappingEnabled: true},
		{mode: "left_command", simulateFnTap: false, customMappingEnabled: false},
		{mode: "right_command", simulateFnTap: false, customMappingEnabled: true},
		{mode: "left_option", simulateFnTap: false, customMappingEnabled: false},
		{mode: "right_option", simulateFnTap: false, customMappingEnabled: true},
	}

	for _, tc := range modes {
		updated, err := host.ApplyVoiceKeyMapping(nonexistentVID, nonexistentPID, tc.mode, tc.simulateFnTap, tc.customMappingEnabled)
		if err != nil {
			t.Errorf("ApplyVoiceKeyMapping(%+v) returned unexpected error: %v", tc, err)
		}
		if updated != 0 {
			t.Errorf("ApplyVoiceKeyMapping(%+v) updated = %d, want 0", tc, updated)
		}
	}

	if err := host.ClearVoiceKeyMapping(nonexistentVID, nonexistentPID); err != nil {
		t.Errorf("ClearVoiceKeyMapping(nonexistent) returned unexpected error: %v", err)
	}

	// Invalid voiceKeyMode must return ErrInvalidArgument.
	for _, invalidMode := range []string{"", "invalid", "FN", "command", "ctrl"} {
		if _, err := host.ApplyVoiceKeyMapping(nonexistentVID, nonexistentPID, invalidMode, false, false); !errors.Is(err, macos.ErrInvalidArgument) {
			t.Errorf("ApplyVoiceKeyMapping(mode=%q) = %v, want %v", invalidMode, err, macos.ErrInvalidArgument)
		}
	}

	// Out-of-range VID/PID must return ErrInvalidArgument.
	if _, err := host.ApplyVoiceKeyMapping(-1, 0x32B8, "fn", false, false); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("ApplyVoiceKeyMapping(vid=-1) = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if _, err := host.ApplyVoiceKeyMapping(0x2717, 0x10000, "fn", false, false); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("ApplyVoiceKeyMapping(pid=0x10000) = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if err := host.ClearVoiceKeyMapping(-1, 0x32B8); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("ClearVoiceKeyMapping(vid=-1) = %v, want %v", err, macos.ErrInvalidArgument)
	}
	if err := host.ClearVoiceKeyMapping(0x2717, 0x10000); !errors.Is(err, macos.ErrInvalidArgument) {
		t.Errorf("ClearVoiceKeyMapping(pid=0x10000) = %v, want %v", err, macos.ErrInvalidArgument)
	}
}

func TestHostSilentAudioPipeline(t *testing.T) {
	host, err := macos.NewHost()
	if err != nil {
		t.Fatalf("NewHost() failed: %v", err)
	}
	defer host.StopAudio()

	devices := host.ListOutputDevices()
	if len(devices) == 0 {
		t.Skip("no CoreAudio output devices available on host")
	}

	// Mute output gain and configure default output device: engine stays lazily stopped until first write.
	host.SetOutputVolumePercent(0)
	if err := host.ConfigureAudioOutput("", 16000); err != nil {
		t.Fatalf("ConfigureAudioOutput(\"\", 16000) failed: %v", err)
	}
	preWrite := host.AudioStats()
	if preWrite.Running {
		t.Errorf("expected lazy audio engine Running=false right after ConfigureAudioOutput, got %+v", preWrite)
	}
	if preWrite.ActiveDeviceUID == "" {
		t.Errorf("expected non-empty ActiveDeviceUID right after ConfigureAudioOutput, got empty")
	}

	silence := make([]byte, 640) // 320 samples = 20ms @ 16kHz
	if err := host.WritePCM16(silence); err != nil {
		t.Fatalf("WritePCM16(silence) failed: %v", err)
	}

	stats := host.AudioStats()
	if !stats.Running {
		t.Errorf("expected Running=true after WritePCM16, got %+v", stats)
	}
	if stats.WrittenSamples != 320 {
		t.Errorf("WrittenSamples = %d, want 320", stats.WrittenSamples)
	}
	if stats.ClippedSamples != 0 {
		t.Errorf("ClippedSamples = %d, want 0", stats.ClippedSamples)
	}
	if stats.ActiveDeviceUID == "" {
		t.Errorf("expected non-empty ActiveDeviceUID, got empty")
	}

	if err := host.DrainAudio(context.Background(), 1000); err != nil {
		t.Fatalf("DrainAudio failed: %v", err)
	}

	host.StopAudio()
	afterStop := host.AudioStats()
	if afterStop.Running {
		t.Errorf("expected Running=false after StopAudio, got %+v", afterStop)
	}
	if afterStop.PendingBuffers != 0 {
		t.Errorf("expected PendingBuffers=0 after StopAudio, got %d", afterStop.PendingBuffers)
	}
	if afterStop.WrittenSamples != 320 {
		t.Errorf("expected WrittenSamples preserved after StopAudio, got %d", afterStop.WrittenSamples)
	}

	// Auto-restart after StopAudio on next WritePCM16
	if err := host.WritePCM16(silence); err != nil {
		t.Fatalf("WritePCM16 after StopAudio failed: %v", err)
	}
	afterRestart := host.AudioStats()
	if !afterRestart.Running || afterRestart.WrittenSamples != 640 {
		t.Errorf("unexpected stats after auto-restart: %+v", afterRestart)
	}
}
