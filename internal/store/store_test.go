package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"xiaomi-remote/internal/atvv"
)

func TestStoreSettingsPersistenceAndExportImport(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Verify defaults & 12 ordinary button mappings
	cfg := st.Settings()
	if cfg.OutputVolumePercent != 100 || cfg.DoubleClickMs != 300 || cfg.LongPressMs != 550 || cfg.SaveRecordings {
		t.Fatalf("unexpected default settings: %+v", cfg)
	}
	if len(cfg.ButtonMappings) != 12 {
		t.Fatalf("expected 12 button mappings, got %d", len(cfg.ButtonMappings))
	}
	if cfg.ButtonMappings[atvv.ButtonPower].SingleClick != "esc" ||
		cfg.ButtonMappings[atvv.ButtonPower].Hold.Kind != atvv.HoldNone ||
		cfg.ButtonMappings[atvv.ButtonTV].SingleClick != "app_switcher" ||
		cfg.ButtonMappings[atvv.ButtonTV].Hold.Kind != atvv.HoldNone ||
		cfg.ButtonMappings[atvv.ButtonUp].Hold.Kind != atvv.HoldRepeatSingle ||
		cfg.ButtonMappings[atvv.ButtonVolUp].Hold.Kind != atvv.HoldRepeatSingle {
		t.Fatalf("unexpected default mappings: %+v", cfg.ButtonMappings)
	}

	// Update settings and verify atomic write + permissions
	_, err = st.UpdateSettings(func(s *Settings) {
		s.OutputVolumePercent = 240
		s.VoiceTool = "typeless"
		s.SimulateFnTap = true
		s.Language = "zh-Hans"
		m := s.ButtonMappings[atvv.ButtonOK]
		m.DoubleClick = "copy"
		m.Hold = HoldConfig{Kind: atvv.HoldTrigger, Action: "paste", Repeat: true}
		s.ButtonMappings[atvv.ButtonOK] = m
		mTV := s.ButtonMappings[atvv.ButtonTV]
		mTV.Hold = HoldConfig{Kind: atvv.HoldKeep}
		s.ButtonMappings[atvv.ButtonTV] = mTV
	})
	if err != nil {
		t.Fatalf("UpdateSettings failed: %v", err)
	}

	info, err := os.Stat(filepath.Join(dir, settingsFileName))
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("settings.json perm = %o, want 0600", perm)
	}

	// Reopen from disk
	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	got := st2.Settings()
	if got.OutputVolumePercent != 240 ||
		got.VoiceTool != "typeless" ||
		!got.SimulateFnTap ||
		got.Language != "zh-Hans" ||
		got.ButtonMappings[atvv.ButtonOK].DoubleClick != "copy" ||
		got.ButtonMappings[atvv.ButtonOK].Hold != (HoldConfig{Kind: atvv.HoldTrigger, Action: "paste", Repeat: true}) ||
		got.ButtonMappings[atvv.ButtonTV].Hold != (HoldConfig{Kind: atvv.HoldKeep}) {
		t.Fatalf("reopened settings mismatch: %+v", got)
	}

	// Export & Import valid backup into a fresh store
	exported, err := st2.ExportSettingsJSON()
	if err != nil {
		t.Fatalf("ExportSettingsJSON failed: %v", err)
	}

	st3, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open st3: %v", err)
	}
	rep, err := st3.ImportSettingsJSON(exported)
	if err != nil {
		t.Fatalf("ImportSettingsJSON failed: %v", err)
	}
	if len(rep.Rejected) != 0 {
		t.Fatalf("expected 0 rejected on clean export, got %v", rep.Rejected)
	}
	if st3.Settings().OutputVolumePercent != 240 ||
		st3.Settings().Language != "zh-Hans" ||
		st3.Settings().ButtonMappings[atvv.ButtonOK].Hold != (HoldConfig{Kind: atvv.HoldTrigger, Action: "paste", Repeat: true}) ||
		st3.Settings().ButtonMappings[atvv.ButtonTV].Hold != (HoldConfig{Kind: atvv.HoldKeep}) {
		t.Fatalf("imported settings mismatch: %+v", st3.Settings())
	}

	// Import with invalid ranges, foreign remote, and invalid hold configs -> safely rejected while valid fields apply
	badJSON := []byte(`{
		"output_volume_percent": 5000,
		"double_click_ms": 10,
		"long_press_ms": 5000,
		"voice_tool": "unknown_tool",
		"language": "en",
		"known_remotes": [
			{"id": "bad-1", "name": "Chromecast Remote", "model": "Unknown"},
			{"id": "good-1", "name": "Xiaomi Bluetooth Remote 2 Pro", "model": "RC003"}
		],
		"button_mappings": {
			"ok": {"single_click": "nonexistent_action", "hold": {"kind": "invalid_kind"}},
			"home": {"single_click": "show_desktop", "hold": {"kind": "trigger", "action": "none"}},
			"vol_up": {"single_click": "volume_up", "hold": {"kind": "hold_key"}},
			"not_a_button": {"single_click": "esc"}
		}
	}`)
	rep, err = st3.ImportSettingsJSON(badJSON)
	if err != nil {
		t.Fatalf("ImportSettingsJSON partial error: %v", err)
	}
	if len(rep.Rejected) < 8 {
		t.Fatalf("expected multiple rejected entries, got %v", rep.Rejected)
	}
	after := st3.Settings()
	if after.Language != "en" {
		t.Fatalf("valid language field should still import, got %q", after.Language)
	}
	if after.OutputVolumePercent != 240 {
		t.Fatalf("invalid volume should leave previous value untouched, got %d", after.OutputVolumePercent)
	}
	if len(after.KnownRemotes) != 1 || after.KnownRemotes[0].ID != "good-1" {
		t.Fatalf("foreign remote should be rejected from known_remotes, got %+v", after.KnownRemotes)
	}
	if after.ButtonMappings[atvv.ButtonOK].Hold != (HoldConfig{Kind: atvv.HoldTrigger, Action: "paste", Repeat: true}) {
		t.Fatalf("invalid hold kind should leave previous OK hold untouched, got %+v", after.ButtonMappings[atvv.ButtonOK])
	}
	if after.ButtonMappings[atvv.ButtonVolUp].Hold.Kind == atvv.HoldKeep {
		t.Fatalf("unsupported hold_key for media key should not be imported, got %+v", after.ButtonMappings[atvv.ButtonVolUp])
	}
}

func TestHoldKeepHelpersAndNormalization(t *testing.T) {
	// ActionPreset.SupportsHoldKeep
	supportCases := map[string]bool{
		"none":         false, // ActionNone
		"return":       true,  // ActionKeyStroke
		"mouse_click":  true,  // ActionMouseClick
		"app_switcher": true,  // ActionAppSwitcher
		"volume_up":    false, // ActionMediaKey
		"mouse_up":     false, // ActionMouseMove
		"scroll_up":    false, // ActionScroll
	}
	for id, want := range supportCases {
		p, ok := FindActionPreset(id)
		if !ok {
			t.Fatalf("missing preset %q", id)
		}
		if got := p.SupportsHoldKeep(); got != want {
			t.Fatalf("preset %q SupportsHoldKeep() = %v, want %v", id, got, want)
		}
	}

	// EffectiveHoldKeepAction & IsImmediateHoldKeep
	mImmEmpty := ButtonMapping{SingleClick: "space", Hold: HoldConfig{Kind: atvv.HoldKeep}}
	if mImmEmpty.EffectiveHoldKeepAction() != "space" || !mImmEmpty.IsImmediateHoldKeep() {
		t.Fatalf("expected immediate HoldKeep fallback to space, got eff=%q imm=%v", mImmEmpty.EffectiveHoldKeepAction(), mImmEmpty.IsImmediateHoldKeep())
	}

	mImmSame := ButtonMapping{SingleClick: "space", DoubleClick: "none", Hold: HoldConfig{Kind: atvv.HoldKeep, Action: "space"}}
	if mImmSame.EffectiveHoldKeepAction() != "space" || !mImmSame.IsImmediateHoldKeep() {
		t.Fatalf("expected immediate HoldKeep when Hold.Action == SingleClick and DoubleClick == none, got eff=%q imm=%v", mImmSame.EffectiveHoldKeepAction(), mImmSame.IsImmediateHoldKeep())
	}

	mDelayedDouble := ButtonMapping{SingleClick: "space", DoubleClick: "copy", Hold: HoldConfig{Kind: atvv.HoldKeep}}
	if mDelayedDouble.EffectiveHoldKeepAction() != "space" || mDelayedDouble.IsImmediateHoldKeep() {
		t.Fatalf("expected delayed HoldKeep when DoubleClick is set, got eff=%q imm=%v", mDelayedDouble.EffectiveHoldKeepAction(), mDelayedDouble.IsImmediateHoldKeep())
	}

	mDelayedDiff := ButtonMapping{SingleClick: "space", Hold: HoldConfig{Kind: atvv.HoldKeep, Action: "mouse_click"}}
	if mDelayedDiff.EffectiveHoldKeepAction() != "mouse_click" || mDelayedDiff.IsImmediateHoldKeep() {
		t.Fatalf("expected delayed HoldKeep when Hold.Action differs from SingleClick, got eff=%q imm=%v", mDelayedDiff.EffectiveHoldKeepAction(), mDelayedDiff.IsImmediateHoldKeep())
	}

	mNotHoldKeep := ButtonMapping{SingleClick: "space", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}}
	if mNotHoldKeep.IsImmediateHoldKeep() {
		t.Fatal("IsImmediateHoldKeep must be false when Hold.Kind != HoldKeep")
	}

	// normalizeButtonMapping rules
	fb := ButtonMapping{SingleClick: "return", Hold: HoldConfig{Kind: atvv.HoldNone}}

	// 1. Unknown/empty Hold.Kind -> HoldNone, clears Action & Repeat
	got := normalizeButtonMapping(ButtonMapping{
		SingleClick: "esc",
		Hold:        HoldConfig{Kind: "bogus", Action: "copy", Repeat: true},
	}, fb)
	if got.Hold != (HoldConfig{Kind: atvv.HoldNone}) {
		t.Fatalf("unknown hold kind got %+v, want HoldNone", got.Hold)
	}

	// 2. HoldNone & HoldRepeatSingle clear Action & Repeat
	for _, kind := range []atvv.HoldKind{atvv.HoldNone, atvv.HoldRepeatSingle} {
		got = normalizeButtonMapping(ButtonMapping{
			SingleClick: "arrow_up",
			Hold:        HoldConfig{Kind: kind, Action: "copy", Repeat: true},
		}, fb)
		if got.Hold != (HoldConfig{Kind: kind}) {
			t.Fatalf("%s should clear Action/Repeat, got %+v", kind, got.Hold)
		}
	}

	// 3. HoldTrigger with empty/none/unknown action downgrades to HoldNone
	for _, act := range []string{"", "none", "does_not_exist"} {
		got = normalizeButtonMapping(ButtonMapping{
			SingleClick: "return",
			Hold:        HoldConfig{Kind: atvv.HoldTrigger, Action: act, Repeat: true},
		}, fb)
		if got.Hold != (HoldConfig{Kind: atvv.HoldNone}) {
			t.Fatalf("HoldTrigger with action=%q should downgrade to HoldNone, got %+v", act, got.Hold)
		}
	}

	// 4. HoldTrigger with valid action preserves Action and Repeat
	got = normalizeButtonMapping(ButtonMapping{
		SingleClick: "return",
		Hold:        HoldConfig{Kind: atvv.HoldTrigger, Action: "volume_up", Repeat: true},
	}, fb)
	if got.Hold != (HoldConfig{Kind: atvv.HoldTrigger, Action: "volume_up", Repeat: true}) {
		t.Fatalf("valid HoldTrigger should be preserved, got %+v", got.Hold)
	}

	// 5. HoldKeep clears Repeat; invalid Hold.Action clears to "" and falls back to supported SingleClick
	got = normalizeButtonMapping(ButtonMapping{
		SingleClick: "space",
		Hold:        HoldConfig{Kind: atvv.HoldKeep, Action: "unknown_action", Repeat: true},
	}, fb)
	if got.Hold != (HoldConfig{Kind: atvv.HoldKeep}) {
		t.Fatalf("HoldKeep with invalid action + supported single_click should fallback cleanly, got %+v", got.Hold)
	}

	// 6. HoldKeep with valid but unsupported Hold.Action (ActionMediaKey) downgrades to HoldNone
	got = normalizeButtonMapping(ButtonMapping{
		SingleClick: "space",
		Hold:        HoldConfig{Kind: atvv.HoldKeep, Action: "volume_up"},
	}, fb)
	if got.Hold != (HoldConfig{Kind: atvv.HoldNone}) {
		t.Fatalf("HoldKeep with unsupported media_key action should downgrade to HoldNone, got %+v", got.Hold)
	}

	// 7. HoldKeep falling back to unsupported SingleClick (ActionScroll / ActionMouseMove / ActionNone) downgrades to HoldNone
	for _, sc := range []string{"", "none", "volume_up", "scroll_up", "mouse_up"} {
		got = normalizeButtonMapping(ButtonMapping{
			SingleClick: sc,
			Hold:        HoldConfig{Kind: atvv.HoldKeep},
		}, fb)
		if got.Hold != (HoldConfig{Kind: atvv.HoldNone}) {
			t.Fatalf("HoldKeep with unsupported SingleClick=%q should downgrade to HoldNone, got %+v", sc, got.Hold)
		}
	}

	// 8. HoldKeep with SingleClick="none" and valid supported Hold.Action="mouse_click" or "app_switcher" is preserved
	for _, act := range []string{"mouse_click", "app_switcher", "space"} {
		got = normalizeButtonMapping(ButtonMapping{
			SingleClick: "none",
			Hold:        HoldConfig{Kind: atvv.HoldKeep, Action: act, Repeat: true},
		}, fb)
		if got.Hold != (HoldConfig{Kind: atvv.HoldKeep, Action: act}) {
			t.Fatalf("HoldKeep with supported Hold.Action=%q should be preserved (Repeat cleared), got %+v", act, got.Hold)
		}
	}
}

func TestStoreStatsAndTop10VoiceSessions(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	base := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	_, _ = st.RecordButtonPress(atvv.ButtonOK, "return", base)
	_, _ = st.RecordButtonPress(atvv.ButtonOK, "return", base.AddDate(0, 0, -2))
	_, _ = st.RecordButtonPress(atvv.ButtonVolUp, "volume_up", base.AddDate(0, 0, -10)) // outside 7-day window

	for i := 1; i <= 12; i++ {
		_, err := st.RecordVoiceSession(VoiceSessionRecord{
			ID:          time.Duration(i).String(),
			StartedAt:   base.Add(time.Duration(i) * time.Minute),
			DurationSec: float64(i * 3),
			RemoteName:  "RC003",
			StopReason:  "remote_release",
		})
		if err != nil {
			t.Fatalf("RecordVoiceSession: %v", err)
		}
	}

	got := st.StatsAt(base)
	if got.TotalPresses != 3 || got.WeeklyPresses != 2 {
		t.Fatalf("press counts mismatch: total=%d weekly=%d", got.TotalPresses, got.WeeklyPresses)
	}
	baseDay := base.Local().Format("2006-01-02")
	if got.DailyCounts[baseDay] != 13 {
		t.Fatalf("expected DailyCounts[%s] = 13 (1 press + 12 voice), got %d", baseDay, got.DailyCounts[baseDay])
	}
	if got.ButtonCounts[atvv.ButtonOK] != 2 || got.ActionCounts["return"] != 2 {
		t.Fatalf("button/action counts mismatch: %+v %+v", got.ButtonCounts, got.ActionCounts)
	}
	if got.LongestSessionSec != 36 || len(got.TopVoiceSessions) != 10 || got.TopVoiceSessions[0].DurationSec != 36 || got.TopVoiceSessions[9].DurationSec != 9 {
		t.Fatalf("top voice sessions mismatch: longest=%.1f top=%+v", got.LongestSessionSec, got.TopVoiceSessions)
	}

	// Reopen and verify stats persisted
	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen stats: %v", err)
	}
	got2 := st2.StatsAt(base)
	if got2.TotalPresses != 3 || got2.WeeklyPresses != 2 || got2.LongestSessionSec != 36 || len(got2.TopVoiceSessions) != 10 || got2.DailyCounts[baseDay] != 13 {
		t.Fatalf("persisted stats mismatch: %+v", got2)
	}
}

func TestVoiceSessionDailyCountsAndLegacyBackfill(t *testing.T) {
	// 1. Voice-only usage increments DailyCounts without requiring button presses.
	dir1 := t.TempDir()
	st, err := Open(dir1)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	day1 := time.Date(2026, 12, 29, 9, 0, 0, 0, time.Local)
	day2 := day1.AddDate(0, 0, -1)
	day1Key := day1.Format("2006-01-02")
	day2Key := day2.Format("2006-01-02")

	for i := range 2 {
		if _, err := st.RecordVoiceSession(VoiceSessionRecord{
			ID:          "v-d1-" + time.Duration(i).String(),
			StartedAt:   day1.Add(time.Duration(i) * time.Minute),
			DurationSec: 3.5,
			RemoteName:  "小米蓝牙语音遥控器",
			StopReason:  "remote_release",
		}); err != nil {
			t.Fatalf("RecordVoiceSession day1: %v", err)
		}
	}
	if _, err := st.RecordVoiceSession(VoiceSessionRecord{
		ID:          "v-d2-0",
		StartedAt:   day2,
		DurationSec: 4.2,
		RemoteName:  "小米蓝牙语音遥控器",
		StopReason:  "remote_release",
	}); err != nil {
		t.Fatalf("RecordVoiceSession day2: %v", err)
	}

	got := st.StatsAt(day1)
	if got.DailyCounts[day1Key] != 2 || got.DailyCounts[day2Key] != 1 {
		t.Fatalf("unexpected voice-only DailyCounts: %+v", got.DailyCounts)
	}
	if got.TotalPresses != 0 || got.WeeklyPresses != 0 {
		t.Fatalf("voice-only usage must not inflate press counters: total=%d weekly=%d", got.TotalPresses, got.WeeklyPresses)
	}

	// 2. Legacy stats.json with TopVoiceSessions but empty DailyCounts backfills accurately on Open.
	dir2 := t.TempDir()
	legacyVoiceOnly := `{
		"total_presses": 0,
		"total_voice_seconds": 31.0,
		"weekly_presses": 0,
		"longest_session_sec": 4.4,
		"button_counts": {},
		"action_counts": {},
		"daily_counts": {},
		"top_voice_sessions": [
			{"id": "s1", "started_at": "` + day1.UTC().Format(time.RFC3339) + `", "duration_sec": 4.4, "remote_name": "RC003", "stop_reason": "remote_release"},
			{"id": "s2", "started_at": "` + day1.Add(2*time.Minute).UTC().Format(time.RFC3339) + `", "duration_sec": 3.1, "remote_name": "RC003", "stop_reason": "remote_release"},
			{"id": "s3", "started_at": "` + day1.Add(5*time.Minute).UTC().Format(time.RFC3339) + `", "duration_sec": 2.8, "remote_name": "RC003", "stop_reason": "remote_release"},
			{"id": "s4", "started_at": "` + day2.UTC().Format(time.RFC3339) + `", "duration_sec": 2.5, "remote_name": "RC003", "stop_reason": "remote_release"}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir2, statsFileName), []byte(legacyVoiceOnly), 0o600); err != nil {
		t.Fatalf("write legacy stats.json: %v", err)
	}

	stLegacy, err := Open(dir2)
	if err != nil {
		t.Fatalf("Open legacy stats failed: %v", err)
	}
	legacyStats := stLegacy.StatsAt(day1)
	if legacyStats.DailyCounts[day1Key] != 3 || legacyStats.DailyCounts[day2Key] != 1 {
		t.Fatalf("expected backfilled DailyCounts[%s]=3 and DailyCounts[%s]=1, got %+v", day1Key, day2Key, legacyStats.DailyCounts)
	}
	if legacyStats.WeeklyPresses != 0 {
		t.Fatalf("expected WeeklyPresses=0 for legacy voice-only stats, got %d", legacyStats.WeeklyPresses)
	}

	// 3. Legacy stats.json with partial DailyCounts preserves higher counts and keeps WeeklyPresses accurate.
	dir3 := t.TempDir()
	day3Key := day1.AddDate(0, 0, -2).Format("2006-01-02")
	legacyMixed := `{
		"total_presses": 5,
		"total_voice_seconds": 10.0,
		"weekly_presses": 5,
		"longest_session_sec": 4.0,
		"button_counts": {"ok": 5},
		"action_counts": {"return": 5},
		"daily_counts": {"` + day1Key + `": 1, "` + day3Key + `": 4},
		"top_voice_sessions": [
			{"id": "m1", "started_at": "` + day1.UTC().Format(time.RFC3339) + `", "duration_sec": 4.0, "remote_name": "RC003", "stop_reason": "remote_release"},
			{"id": "m2", "started_at": "` + day1.Add(time.Minute).UTC().Format(time.RFC3339) + `", "duration_sec": 3.0, "remote_name": "RC003", "stop_reason": "remote_release"},
			{"id": "m3", "started_at": "` + day1.Add(2*time.Minute).UTC().Format(time.RFC3339) + `", "duration_sec": 3.0, "remote_name": "RC003", "stop_reason": "remote_release"}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir3, statsFileName), []byte(legacyMixed), 0o600); err != nil {
		t.Fatalf("write legacy mixed stats.json: %v", err)
	}

	stMixed, err := Open(dir3)
	if err != nil {
		t.Fatalf("Open legacy mixed stats failed: %v", err)
	}
	mixedStats := stMixed.StatsAt(day1)
	if mixedStats.DailyCounts[day1Key] != 3 || mixedStats.DailyCounts[day3Key] != 4 {
		t.Fatalf("unexpected mixed backfilled DailyCounts: %+v", mixedStats.DailyCounts)
	}
	if mixedStats.WeeklyPresses != 5 {
		t.Fatalf("expected WeeklyPresses=5 preserved from legacy button presses, got %d", mixedStats.WeeklyPresses)
	}
}

func TestRecordingStoreWAVRoundTrip(t *testing.T) {
	dir := t.TempDir()
	rs := NewRecordingStore(dir)

	samples := atvv.GenerateTestTone440Hz()[:3200] // 200 ms at 16 kHz
	started := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)

	m, err := rs.Save(RecordingMeta{
		ID:          "rec-test-1",
		StartedAt:   started,
		RemoteName:  "Xiaomi Bluetooth Remote 2 Pro",
		RemoteModel: atvv.ModelRC003,
		StopReason:  "remote_release",
	}, samples)
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if m.SampleRate != 16000 || m.Channels != 1 || m.BitsPerSample != 16 || m.DurationMs != 200 || m.SHA256 == "" {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if m.RelativePath != "recordings/2026-06-15/rec-test-1/recording.wav" {
		t.Fatalf("unexpected relative path: %s", m.RelativePath)
	}

	list, err := rs.List()
	if err != nil || len(list) != 1 || list[0].ID != "rec-test-1" {
		t.Fatalf("List failed: %+v err=%v", list, err)
	}

	path, err := rs.FilePath("rec-test-1")
	if err != nil {
		t.Fatalf("FilePath failed: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("WAV file missing at %s: %v", path, err)
	}

	decoded, _, err := rs.ReadPCM("rec-test-1")
	if err != nil {
		t.Fatalf("ReadPCM failed: %v", err)
	}
	if len(decoded) != len(samples) {
		t.Fatalf("decoded len = %d, want %d", len(decoded), len(samples))
	}
	for i := range samples {
		if decoded[i] != samples[i] {
			t.Fatalf("PCM mismatch at %d: got %d want %d", i, decoded[i], samples[i])
		}
	}

	if err := rs.Delete("rec-test-1"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	list, err = rs.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty list after Delete, got %+v err=%v", list, err)
	}
}
