// Package bridge coordinates CoreBluetooth ATVV remotes, macOS audio/HID host services,
// and persistent settings/statistics/recordings into a single thread-safe Snapshot API for the UI.
package bridge

import (
	"maps"
	"time"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/modules/ble"
	"xiaomi-remote/modules/macos"
)

// LifecyclePhase represents the current BLE remote connection lifecycle state.
type LifecyclePhase string

const (
	PhaseStopped              LifecyclePhase = "stopped"
	PhaseScanning             LifecyclePhase = "scanning"
	PhaseConnecting           LifecyclePhase = "connecting"
	PhaseDiscovering          LifecyclePhase = "discovering"
	PhaseAwaitingCaps         LifecyclePhase = "awaiting_caps"
	PhaseReady                LifecyclePhase = "ready"
	PhaseWaitingReconnect     LifecyclePhase = "waiting_reconnect"
	PhaseBluetoothUnavailable LifecyclePhase = "bluetooth_unavailable"
)

// DiscoveredDevice describes a peripheral seen during cached retrieval, system-connected
// lookup, or active BLE scanning, together with its admission decision and RSSI.
type DiscoveredDevice struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	LocalName    string               `json:"local_name"`
	RSSI         int                  `json:"rssi"`
	ServiceUUIDs []string             `json:"service_uuids"`
	Connectable  bool                 `json:"connectable"`
	Admission    atvv.AdmissionResult `json:"admission"`
	Source       string               `json:"source"` // "cached", "connected", or "scan"
	LastSeen     time.Time            `json:"last_seen"`
}

// ConnectedRemoteInfo summarizes the currently connected Xiaomi remote and its telemetry.
type ConnectedRemoteInfo struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Model          atvv.RemoteModel  `json:"model"`
	LowNibbleFirst bool              `json:"low_nibble_first"`
	BatteryLevel   int               `json:"battery_level"` // -1 when unknown, else 0..100
	PowerState     atvv.PowerState   `json:"power_state"`
	Capabilities   atvv.Capabilities `json:"capabilities"`
	ConnectedAt    time.Time         `json:"connected_at"`
}

// LogEntry represents a single privacy-safe runtime log message.
type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`    // "info", "warn", "error"
	Category  string    `json:"category"` // "ble", "atvv", "audio", "hid", "system"
	Message   string    `json:"message"`
}

// WaveformBars is the fixed number of normalized audio energy bars carried in Snapshot.Waveform.
const WaveformBars = 64

// MaxLogEntries is the bounded ring buffer capacity for Snapshot.Logs.
const MaxLogEntries = 200

// Snapshot is an immutable-by-convention deep value copy of the bridge state,
// safe to read from UI signals and concurrent goroutines without locking.
type Snapshot struct {
	AdapterState    ble.AdapterState `json:"adapter_state"`
	Phase           LifecyclePhase   `json:"phase"`
	StatusMessage   string           `json:"status_message"`
	LastError       string           `json:"last_error"`
	Scanning        bool             `json:"scanning"`
	Discovered      []DiscoveredDevice
	ConnectedDevice *ConnectedRemoteInfo

	VoiceStreaming   bool      `json:"voice_streaming"`
	VoiceDurationSec float64   `json:"voice_duration_sec"`
	VoiceWarning     string    `json:"voice_warning"` // "", "warning" (>=53s), "critical" (>=57s)
	VoiceRMS         float32   `json:"voice_rms"`
	Waveform         []float32 `json:"waveform"` // 64 recent normalized energy bars [0..1]
	LastStopReason   string    `json:"last_stop_reason"`

	OutputDevices []macos.AudioDevice `json:"output_devices"`
	AudioStats    macos.AudioStats    `json:"audio_stats"`
	HasVirtualMic bool                `json:"has_virtual_mic"`

	Permissions macos.PermissionStatus `json:"permissions"`

	ActiveButtons map[atvv.RemoteButton]bool `json:"active_buttons"`
	HIDActive     bool                       `json:"hid_active"`
	HIDError      string                     `json:"hid_error"`

	Settings           store.Settings            `json:"settings"`
	Stats              store.Stats               `json:"stats"`
	Recordings         []store.RecordingManifest `json:"recordings"`
	PlayingRecordingID string                    `json:"playing_recording_id"`

	Logs []LogEntry `json:"logs"`
}

// Clone produces a deep value copy of Snapshot so mutations never alias across subscribers.
func (s Snapshot) Clone() Snapshot {
	cp := s

	if len(s.Discovered) > 0 {
		cp.Discovered = make([]DiscoveredDevice, len(s.Discovered))
		for i, d := range s.Discovered {
			dCopy := d
			if len(d.ServiceUUIDs) > 0 {
				dCopy.ServiceUUIDs = append([]string(nil), d.ServiceUUIDs...)
			}
			cp.Discovered[i] = dCopy
		}
	} else {
		cp.Discovered = []DiscoveredDevice{}
	}

	if s.ConnectedDevice != nil {
		info := *s.ConnectedDevice
		cp.ConnectedDevice = &info
	}

	cp.Waveform = make([]float32, WaveformBars)
	copy(cp.Waveform, s.Waveform)

	if len(s.OutputDevices) > 0 {
		cp.OutputDevices = append([]macos.AudioDevice(nil), s.OutputDevices...)
	} else {
		cp.OutputDevices = []macos.AudioDevice{}
	}

	cp.ActiveButtons = make(map[atvv.RemoteButton]bool, len(s.ActiveButtons))
	maps.Copy(cp.ActiveButtons, s.ActiveButtons)

	cp.Settings = s.Settings.Clone()
	cp.Stats = s.Stats.Clone(time.Now())

	if len(s.Recordings) > 0 {
		cp.Recordings = append([]store.RecordingManifest(nil), s.Recordings...)
	} else {
		cp.Recordings = []store.RecordingManifest{}
	}

	if len(s.Logs) > 0 {
		cp.Logs = append([]LogEntry(nil), s.Logs...)
	} else {
		cp.Logs = []LogEntry{}
	}

	return cp
}
