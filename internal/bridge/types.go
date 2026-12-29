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

// WaveformBars is the fixed number of normalized audio energy bars carried in Snapshot.Waveform
// and WaveformTelemetry.Bars (160 bars × 30 ms = 4.80 s rolling history).
const WaveformBars = 160

// WaveformBinSamples is the exact number of 16 kHz PCM samples accumulated per waveform bar
// (480 samples = 30.0 ms/bar = 33.33 bars/sec, an exact 2× multiple of default 120B ADPCM frames).
const WaveformBinSamples = 480

// WaveformBarPeriodMs is the duration of one waveform bar in milliseconds (480 samples at 16 kHz).
const WaveformBarPeriodMs = 30

// MaxLogEntries is the bounded ring buffer capacity for Snapshot.Logs.
const MaxLogEntries = 200

// WaveformTelemetry is a fixed-size value snapshot of the live or frozen voice waveform,
// designed for zero-allocation 60 fps UI rendering without contending with Controller.mu.
//
// Indexing contract for Bars:
//   - Bars is always right-aligned in chronological order (oldest -> newest).
//   - BarCount is the count of valid bars currently populated, in [0, WaveformBars],
//     equal to min(Seq, WaveformBars).
//   - Valid bars occupy Bars[WaveformBars-BarCount : WaveformBars]; earlier entries
//     Bars[0 : WaveformBars-BarCount] are zero-padded.
//   - When BarCount > 0, the newest bar (sequence number Seq) is at Bars[WaveformBars-1],
//     and the bar with sequence number (Seq - age) for 0 <= age < BarCount is at
//     Bars[WaveformBars-1-age].
//   - Bars matches Snapshot.Waveform element-for-element.
type WaveformTelemetry struct {
	Bars        [WaveformBars]float32 // right-aligned oldest -> newest; valid slice is Bars[WaveformBars-BarCount : WaveformBars]
	BarCount    int                   // number of valid bars in [0, WaveformBars], equal to min(Seq, WaveformBars)
	Seq         uint64                // monotonic finalized 480-sample bar count in current/last session
	Streaming   bool                  // true while voice streaming is active
	StartedAt   time.Time             // timestamp when the current/last voice session started
	LastBarAt   time.Time             // timestamp when the most recent bar (Seq) was finalized
	DurationSec float64               // elapsed duration of the active or last voice session in seconds
	Warning     string                // "", "warning" (>=53s), "critical" (>=57s)
	RMS         float32               // latest normalized RMS amplitude in [0, 1]
	Peak        float32               // latest normalized peak amplitude in [0, 1]
	LevelDB     float32               // latest blended RMS/Peak level in dBFS [-120, 0]
}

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
	VoiceStartedAt   time.Time `json:"voice_started_at,omitempty"`
	VoiceDurationSec float64   `json:"voice_duration_sec"`
	VoiceWarning     string    `json:"voice_warning"` // "", "warning" (>=53s), "critical" (>=57s)
	VoiceRMS         float32   `json:"voice_rms"`
	VoicePeak        float32   `json:"voice_peak"`
	VoiceDB          float32   `json:"voice_db"`
	Waveform         []float32 `json:"waveform"`     // 160 recent perceptual bars [0..1], right-aligned (oldest->newest)
	WaveformSeq      uint64    `json:"waveform_seq"` // monotonic finalized bar count in current/last session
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
