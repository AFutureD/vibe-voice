package store

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"xiaomi-remote/internal/atvv"
)

// SavedRemote stores a previously paired or connected Xiaomi remote identity.
type SavedRemote struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Model           atvv.RemoteModel `json:"model"`
	LastConnectedAt time.Time        `json:"last_connected_at"`
}

// HoldConfig defines how a button behaves when pressed and held.
type HoldConfig struct {
	Kind   atvv.HoldKind `json:"kind"`
	Action string        `json:"action,omitempty"`
	Repeat bool          `json:"repeat,omitempty"`
}

// ButtonMapping defines the actions bound to a physical remote button.
type ButtonMapping struct {
	SingleClick string     `json:"single_click"`
	DoubleClick string     `json:"double_click,omitempty"`
	Hold        HoldConfig `json:"hold,omitempty"`
}

// EffectiveHoldKeepAction returns the action ID used when Hold.Kind is HoldKeep.
// If Hold.Action is unset or "none", it falls back to SingleClick.
func (m ButtonMapping) EffectiveHoldKeepAction() string {
	if m.Hold.Action != "" && m.Hold.Action != "none" {
		return m.Hold.Action
	}
	return m.SingleClick
}

// IsImmediateHoldKeep reports whether HoldKeep should start immediately on Press
// rather than waiting for LongPressDelay.
func (m ButtonMapping) IsImmediateHoldKeep() bool {
	return m.Hold.Kind == atvv.HoldKeep &&
		(m.DoubleClick == "" || m.DoubleClick == "none") &&
		(m.Hold.Action == "" || m.Hold.Action == "none" || m.Hold.Action == m.SingleClick)
}

// Settings holds all persistent user preferences and button mappings.
type Settings struct {
	KnownRemotes         []SavedRemote                        `json:"known_remotes"`
	TargetRemoteID       string                               `json:"target_remote_id"`
	OutputDeviceUID      string                               `json:"output_device_uid"`
	OutputVolumePercent  int                                  `json:"output_volume_percent"`
	VoiceTool            string                               `json:"voice_tool"`
	VoiceKeyMode         string                               `json:"voice_key_mode"`
	SimulateFnTap        bool                                 `json:"simulate_fn_tap"`
	CustomMappingEnabled bool                                 `json:"custom_mapping_enabled"`
	DoubleClickMs        int                                  `json:"double_click_ms"`
	LongPressMs          int                                  `json:"long_press_ms"`
	ButtonMappings       map[atvv.RemoteButton]ButtonMapping  `json:"button_mappings"`
	SaveRecordings       bool                                 `json:"save_recordings"`
	Language             string                               `json:"language"`
}

// ImportReport summarizes what was imported, adjusted, or rejected during ImportSettingsJSON.
type ImportReport struct {
	ImportedFields []string `json:"imported_fields"`
	Warnings       []string `json:"warnings"`
	Rejected       []string `json:"rejected"`
}

// DefaultSettings returns a new Settings populated with safe default values.
func DefaultSettings() Settings {
	return Settings{
		KnownRemotes:         []SavedRemote{},
		TargetRemoteID:       "",
		OutputDeviceUID:      "",
		OutputVolumePercent:  100,
		VoiceTool:            "other",
		VoiceKeyMode:         "fn",
		SimulateFnTap:        false,
		CustomMappingEnabled: true,
		DoubleClickMs:        300,
		LongPressMs:          550,
		ButtonMappings:       DefaultButtonMappings(),
		SaveRecordings:       false,
		Language:             "system",
	}
}

// Clone returns a deep copy of Settings safe to share across goroutines.
func (s Settings) Clone() Settings {
	cp := s
	if s.KnownRemotes != nil {
		cp.KnownRemotes = make([]SavedRemote, len(s.KnownRemotes))
		copy(cp.KnownRemotes, s.KnownRemotes)
	} else {
		cp.KnownRemotes = []SavedRemote{}
	}
	cp.ButtonMappings = make(map[atvv.RemoteButton]ButtonMapping, len(s.ButtonMappings))
	maps.Copy(cp.ButtonMappings, s.ButtonMappings)
	return cp
}

// Sanitize clamps out-of-range values and fills missing defaults in-place.
func (s *Settings) Sanitize() {
	if s.KnownRemotes == nil {
		s.KnownRemotes = []SavedRemote{}
	}
	if s.OutputVolumePercent < 0 {
		s.OutputVolumePercent = 0
	} else if s.OutputVolumePercent > 1000 {
		s.OutputVolumePercent = 1000
	}
	if !isValidVoiceTool(s.VoiceTool) {
		s.VoiceTool = "other"
	}
	if !isValidVoiceKeyMode(s.VoiceKeyMode) {
		s.VoiceKeyMode = "fn"
	}
	if s.DoubleClickMs < 50 {
		if s.DoubleClickMs == 0 {
			s.DoubleClickMs = 300
		} else {
			s.DoubleClickMs = 50
		}
	} else if s.DoubleClickMs > 500 {
		s.DoubleClickMs = 500
	}
	if s.LongPressMs < 300 {
		if s.LongPressMs == 0 {
			s.LongPressMs = 550
		} else {
			s.LongPressMs = 300
		}
	} else if s.LongPressMs > 1000 {
		s.LongPressMs = 1000
	}
	if !isValidLanguage(s.Language) {
		s.Language = "system"
	}

	defaults := DefaultButtonMappings()
	if s.ButtonMappings == nil {
		s.ButtonMappings = defaults
		return
	}
	for _, btn := range atvv.AllOrdinaryButtons() {
		m, ok := s.ButtonMappings[btn]
		if !ok {
			s.ButtonMappings[btn] = defaults[btn]
			continue
		}
		s.ButtonMappings[btn] = normalizeButtonMapping(m, defaults[btn])
	}
	// Remove non-ordinary buttons if present.
	for btn := range s.ButtonMappings {
		if _, ok := defaults[btn]; !ok {
			delete(s.ButtonMappings, btn)
		}
	}
}

func normalizeButtonMapping(m ButtonMapping, fallback ButtonMapping) ButtonMapping {
	if m.SingleClick != "" {
		if _, valid := FindActionPreset(m.SingleClick); !valid {
			m.SingleClick = fallback.SingleClick
		}
	}
	if m.DoubleClick != "" {
		if _, valid := FindActionPreset(m.DoubleClick); !valid {
			m.DoubleClick = ""
		}
	}

	if !atvv.IsValidHoldKind(m.Hold.Kind) {
		m.Hold = HoldConfig{Kind: atvv.HoldNone}
	}
	switch m.Hold.Kind {
	case atvv.HoldNone, atvv.HoldRepeatSingle:
		m.Hold.Action = ""
		m.Hold.Repeat = false

	case atvv.HoldTrigger:
		if m.Hold.Action == "" || m.Hold.Action == "none" {
			m.Hold = HoldConfig{Kind: atvv.HoldNone}
		} else if _, valid := FindActionPreset(m.Hold.Action); !valid {
			m.Hold = HoldConfig{Kind: atvv.HoldNone}
		}

	case atvv.HoldKeep:
		m.Hold.Repeat = false
		if m.Hold.Action != "" {
			if m.Hold.Action == "none" {
				m.Hold.Action = ""
			} else if _, valid := FindActionPreset(m.Hold.Action); !valid {
				m.Hold.Action = ""
			}
		}
		eff := m.EffectiveHoldKeepAction()
		if eff == "" || eff == "none" {
			m.Hold = HoldConfig{Kind: atvv.HoldNone}
		} else if p, ok := FindActionPreset(eff); !ok || !p.SupportsHoldKeep() {
			m.Hold = HoldConfig{Kind: atvv.HoldNone}
		}
	}

	return m
}

func isValidVoiceTool(v string) bool {
	switch v {
	case "typeless", "vokie", "other":
		return true
	default:
		return false
	}
}

func isValidVoiceKeyMode(v string) bool {
	switch v {
	case "fn", "left_command", "right_command", "left_option", "right_option":
		return true
	default:
		return false
	}
}

func isValidLanguage(v string) bool {
	switch v {
	case "system", "zh-Hans", "en":
		return true
	default:
		return false
	}
}

type settingsExportEnvelope struct {
	SchemaVersion int      `json:"schema_version"`
	ExportedAt    string   `json:"exported_at"`
	Settings      Settings `json:"settings"`
}

// ExportSettingsJSON serializes s into a versioned JSON backup envelope.
func ExportSettingsJSON(s Settings) ([]byte, error) {
	cp := s.Clone()
	cp.Sanitize()
	env := settingsExportEnvelope{
		SchemaVersion: 1,
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		Settings:      cp,
	}
	return json.MarshalIndent(env, "", "  ")
}

// ImportSettingsJSON validates raw JSON (either an export envelope or a plain Settings JSON object),
// merges valid fields into base, and reports accepted, adjusted, and rejected entries.
func ImportSettingsJSON(base Settings, raw []byte) (Settings, ImportReport, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return base, ImportReport{}, fmt.Errorf("store: invalid settings JSON: %w", err)
	}

	// Support either envelope {"schema_version": 1, "settings": {...}} or flat Settings JSON.
	fields := top
	if nested, ok := top["settings"]; ok {
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(nested, &inner); err != nil {
			return base, ImportReport{}, fmt.Errorf("store: invalid settings object in envelope: %w", err)
		}
		fields = inner
	}

	next := base.Clone()
	next.Sanitize()
	var rep ImportReport

	if v, ok := fields["output_volume_percent"]; ok {
		var vol int
		if err := json.Unmarshal(v, &vol); err != nil || vol < 0 || vol > 1000 {
			rep.Rejected = append(rep.Rejected, "output_volume_percent: must be integer in 0..1000")
		} else {
			next.OutputVolumePercent = vol
			rep.ImportedFields = append(rep.ImportedFields, "output_volume_percent")
		}
	}

	if v, ok := fields["voice_tool"]; ok {
		var tool string
		if err := json.Unmarshal(v, &tool); err != nil || !isValidVoiceTool(tool) {
			rep.Rejected = append(rep.Rejected, fmt.Sprintf("voice_tool: invalid value %q", tool))
		} else {
			next.VoiceTool = tool
			rep.ImportedFields = append(rep.ImportedFields, "voice_tool")
		}
	}

	if v, ok := fields["voice_key_mode"]; ok {
		var mode string
		if err := json.Unmarshal(v, &mode); err != nil || !isValidVoiceKeyMode(mode) {
			rep.Rejected = append(rep.Rejected, fmt.Sprintf("voice_key_mode: invalid value %q", mode))
		} else {
			next.VoiceKeyMode = mode
			rep.ImportedFields = append(rep.ImportedFields, "voice_key_mode")
		}
	}

	if v, ok := fields["simulate_fn_tap"]; ok {
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			rep.Rejected = append(rep.Rejected, "simulate_fn_tap: must be boolean")
		} else {
			next.SimulateFnTap = b
			rep.ImportedFields = append(rep.ImportedFields, "simulate_fn_tap")
		}
	}

	if v, ok := fields["custom_mapping_enabled"]; ok {
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			rep.Rejected = append(rep.Rejected, "custom_mapping_enabled: must be boolean")
		} else {
			next.CustomMappingEnabled = b
			rep.ImportedFields = append(rep.ImportedFields, "custom_mapping_enabled")
		}
	}

	if v, ok := fields["double_click_ms"]; ok {
		var ms int
		if err := json.Unmarshal(v, &ms); err != nil || ms < 50 || ms > 500 {
			rep.Rejected = append(rep.Rejected, "double_click_ms: must be integer in 50..500")
		} else {
			next.DoubleClickMs = ms
			rep.ImportedFields = append(rep.ImportedFields, "double_click_ms")
		}
	}

	if v, ok := fields["long_press_ms"]; ok {
		var ms int
		if err := json.Unmarshal(v, &ms); err != nil || ms < 300 || ms > 1000 {
			rep.Rejected = append(rep.Rejected, "long_press_ms: must be integer in 300..1000")
		} else {
			next.LongPressMs = ms
			rep.ImportedFields = append(rep.ImportedFields, "long_press_ms")
		}
	}

	if v, ok := fields["save_recordings"]; ok {
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			rep.Rejected = append(rep.Rejected, "save_recordings: must be boolean")
		} else {
			next.SaveRecordings = b
			rep.ImportedFields = append(rep.ImportedFields, "save_recordings")
		}
	}

	if v, ok := fields["language"]; ok {
		var lang string
		if err := json.Unmarshal(v, &lang); err != nil || !isValidLanguage(lang) {
			rep.Rejected = append(rep.Rejected, fmt.Sprintf("language: invalid value %q", lang))
		} else {
			next.Language = lang
			rep.ImportedFields = append(rep.ImportedFields, "language")
		}
	}

	if v, ok := fields["output_device_uid"]; ok {
		var uid string
		if err := json.Unmarshal(v, &uid); err != nil {
			rep.Rejected = append(rep.Rejected, "output_device_uid: must be string")
		} else {
			next.OutputDeviceUID = strings.TrimSpace(uid)
			rep.ImportedFields = append(rep.ImportedFields, "output_device_uid")
		}
	}

	if v, ok := fields["target_remote_id"]; ok {
		var id string
		if err := json.Unmarshal(v, &id); err != nil {
			rep.Rejected = append(rep.Rejected, "target_remote_id: must be string")
		} else {
			next.TargetRemoteID = strings.TrimSpace(id)
			rep.ImportedFields = append(rep.ImportedFields, "target_remote_id")
		}
	}

	if v, ok := fields["known_remotes"]; ok {
		var remotes []SavedRemote
		if err := json.Unmarshal(v, &remotes); err != nil {
			rep.Rejected = append(rep.Rejected, "known_remotes: invalid list")
		} else {
			valid := make([]SavedRemote, 0, len(remotes))
			for _, r := range remotes {
				if strings.TrimSpace(r.ID) == "" {
					rep.Rejected = append(rep.Rejected, "known_remotes: skipped entry with empty id")
					continue
				}
				if atvv.IsForeignATVVProduct(r.Name) {
					rep.Rejected = append(rep.Rejected, fmt.Sprintf("known_remotes: rejected foreign device %q", r.Name))
					continue
				}
				valid = append(valid, r)
			}
			next.KnownRemotes = valid
			rep.ImportedFields = append(rep.ImportedFields, "known_remotes")
		}
	}

	if v, ok := fields["button_mappings"]; ok {
		var rawMappings map[string]ButtonMapping
		if err := json.Unmarshal(v, &rawMappings); err != nil {
			rep.Rejected = append(rep.Rejected, "button_mappings: invalid object")
		} else {
			defaults := DefaultButtonMappings()
			importedAny := false
			for key, m := range rawMappings {
				btn := atvv.RemoteButton(key)
				if _, allowed := defaults[btn]; !allowed {
					rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s: unknown button", key))
					continue
				}
				cur := next.ButtonMappings[btn]
				if m.SingleClick != "" {
					if _, ok := FindActionPreset(m.SingleClick); ok {
						cur.SingleClick = m.SingleClick
					} else {
						rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s.single_click: unknown preset %q", key, m.SingleClick))
					}
				}
				if m.DoubleClick != "" {
					if _, ok := FindActionPreset(m.DoubleClick); ok {
						cur.DoubleClick = m.DoubleClick
					} else {
						rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s.double_click: unknown preset %q", key, m.DoubleClick))
					}
				} else {
					cur.DoubleClick = ""
				}
				if m.Hold.Kind != "" && !atvv.IsValidHoldKind(m.Hold.Kind) {
					rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s.hold.kind: invalid hold kind %q", key, m.Hold.Kind))
				} else {
					hold := m.Hold
					if hold.Kind == "" {
						hold.Kind = atvv.HoldNone
					}
					actionValid := true
					if hold.Action != "" {
						if _, ok := FindActionPreset(hold.Action); !ok {
							rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s.hold.action: unknown preset %q", key, hold.Action))
							hold.Action = ""
							actionValid = false
						}
					}
					switch hold.Kind {
					case atvv.HoldNone, atvv.HoldRepeatSingle:
						cur.Hold = HoldConfig{Kind: hold.Kind}
					case atvv.HoldTrigger:
						if !actionValid || hold.Action == "" || hold.Action == "none" {
							if actionValid {
								rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s.hold.action: trigger requires a valid action", key))
							}
						} else {
							cur.Hold = hold
						}
					case atvv.HoldKeep:
						hold.Repeat = false
						if hold.Action == "none" {
							hold.Action = ""
						}
						probe := ButtonMapping{SingleClick: cur.SingleClick, DoubleClick: cur.DoubleClick, Hold: hold}
						eff := probe.EffectiveHoldKeepAction()
						if eff == "" || eff == "none" {
							rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s.hold: hold_key requires a supported action", key))
						} else if p, ok := FindActionPreset(eff); !ok || !p.SupportsHoldKeep() {
							rep.Rejected = append(rep.Rejected, fmt.Sprintf("button_mappings.%s.hold: action %q does not support hold_key", key, eff))
						} else {
							cur.Hold = hold
						}
					}
				}
				next.ButtonMappings[btn] = normalizeButtonMapping(cur, defaults[btn])
				importedAny = true
			}
			if importedAny {
				rep.ImportedFields = append(rep.ImportedFields, "button_mappings")
			}
		}
	}

	next.Sanitize()
	return next, rep, nil
}
