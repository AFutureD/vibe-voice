// Package macos defines the Go interface contract for the macOS host native module
// (CoreAudio/AVFoundation output, IOKit HID monitoring, input synthesis, and permissions).
package macos

import (
	"context"
	"io"

	"github.com/egoist/mygo/native"
)

// AudioDevice describes a macOS CoreAudio output device.
type AudioDevice struct {
	UID          string
	Name         string
	Channels     int
	IsVirtualMic bool
	IsDefault    bool
}

// AudioStats reports live audio output engine counters and status.
type AudioStats struct {
	WrittenSamples  int64
	ClippedSamples  int64
	PendingBuffers  int
	Running         bool
	ActiveDeviceUID string
}

// HIDReport carries a raw IOKit HID input report from a matched device.
type HIDReport struct {
	DeviceID    string
	ProductName string
	ReportID    int
	Data        []byte
}

// PermissionStatus reports macOS privacy permission states ("granted", "denied", "not_determined", "restricted", "unknown").
type PermissionStatus struct {
	Bluetooth       string
	InputMonitoring string
	Accessibility   string
}

// KeyStroke describes a synthesized keyboard event.
type KeyStroke struct {
	KeyCode int
	Cmd     bool
	Shift   bool
	Alt     bool
	Ctrl    bool
	Fn      bool
}

// Package errors returned by the native macOS host implementation.
var (
	ErrDeviceNotFound    = native.NewError("device_not_found")
	ErrAudioEngineFailed = native.NewError("audio_engine_failed")
	ErrPermissionDenied  = native.NewError("permission_denied")
	ErrInvalidArgument   = native.NewError("invalid_argument")
)

// Host provides macOS CoreAudio output, IOKit HID monitoring, input synthesis, and permissions.
//
//mygo:native
type Host interface {
	ListOutputDevices() []AudioDevice
	ConfigureAudioOutput(deviceUID string, sampleRate int) error
	SetOutputVolumePercent(percent int)
	WritePCM16(pcmLE []byte) error
	DrainAudio(ctx context.Context, maxWaitMs int) error
	StopAudio()
	AudioStats() AudioStats
	StartHIDMonitor(vendorID, productID int, onReport func(HIDReport)) (HIDMonitor, error)
	ApplyVoiceKeyMapping(vendorID, productID int, voiceKeyMode string, simulateFnTap, customMappingEnabled bool) (int, error)
	ClearVoiceKeyMapping(vendorID, productID int) error
	SendKeyStroke(stroke KeyStroke) error
	SendKeyEvent(stroke KeyStroke, down bool) error
	AppSwitcherAction(action string) error
	SendVoiceKey(mode string, down bool) error
	SendMediaKey(kind string) error
	MoveMouse(dx, dy int) error
	ClickMouse() error
	SetMouseButtonHeld(down bool) error
	ReleaseAllHeldInputs()
	ScrollWheel(dy int) error
	CheckPermissions() PermissionStatus
	OpenSystemSettings(pane string) error
}

// HIDMonitor stops an active IOKit HID monitor when closed.
type HIDMonitor interface {
	io.Closer
}
