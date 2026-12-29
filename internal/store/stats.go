package store

import (
	"maps"
	"sort"
	"time"

	"xiaomi-remote/internal/atvv"
)

// VoiceSessionRecord records a single completed voice streaming session for Top-10 rankings.
type VoiceSessionRecord struct {
	ID          string    `json:"id"`
	StartedAt   time.Time `json:"started_at"`
	DurationSec float64   `json:"duration_sec"`
	RemoteName  string    `json:"remote_name"`
	StopReason  string    `json:"stop_reason"`
}

// Stats holds local usage statistics persisted in stats.json.
type Stats struct {
	TotalPresses      int                       `json:"total_presses"`
	TotalVoiceSeconds float64                   `json:"total_voice_seconds"`
	WeeklyPresses     int                       `json:"weekly_presses"`
	LongestSessionSec float64                   `json:"longest_session_sec"`
	ButtonCounts      map[atvv.RemoteButton]int `json:"button_counts"`
	ActionCounts      map[string]int            `json:"action_counts"`
	DailyCounts       map[string]int            `json:"daily_counts"`
	DailyPressCounts  map[string]int            `json:"daily_press_counts,omitempty"`
	TopVoiceSessions  []VoiceSessionRecord      `json:"top_voice_sessions"`
}

// DefaultStats returns an empty initialized Stats value.
func DefaultStats() Stats {
	return Stats{
		ButtonCounts:     make(map[atvv.RemoteButton]int),
		ActionCounts:     make(map[string]int),
		DailyCounts:      make(map[string]int),
		DailyPressCounts: make(map[string]int),
		TopVoiceSessions: []VoiceSessionRecord{},
	}
}

// Clone returns a deep copy of Stats with WeeklyPresses computed relative to now.
func (s Stats) Clone(now time.Time) Stats {
	cp := s
	cp.ButtonCounts = make(map[atvv.RemoteButton]int, len(s.ButtonCounts))
	maps.Copy(cp.ButtonCounts, s.ButtonCounts)
	cp.ActionCounts = make(map[string]int, len(s.ActionCounts))
	maps.Copy(cp.ActionCounts, s.ActionCounts)
	cp.DailyCounts = make(map[string]int, len(s.DailyCounts))
	maps.Copy(cp.DailyCounts, s.DailyCounts)
	cp.DailyPressCounts = make(map[string]int, len(s.DailyPressCounts))
	maps.Copy(cp.DailyPressCounts, s.DailyPressCounts)
	if len(s.TopVoiceSessions) > 0 {
		cp.TopVoiceSessions = make([]VoiceSessionRecord, len(s.TopVoiceSessions))
		copy(cp.TopVoiceSessions, s.TopVoiceSessions)
	} else {
		cp.TopVoiceSessions = []VoiceSessionRecord{}
	}
	pressDaily := cp.DailyPressCounts
	if len(pressDaily) == 0 && cp.TotalPresses > 0 {
		pressDaily = cp.DailyCounts
	}
	cp.WeeklyPresses = computeWeeklyPresses(pressDaily, now)
	return cp
}

func (s *Stats) ensureMaps() {
	if s.ButtonCounts == nil {
		s.ButtonCounts = make(map[atvv.RemoteButton]int)
	}
	if s.ActionCounts == nil {
		s.ActionCounts = make(map[string]int)
	}
	if s.DailyCounts == nil {
		s.DailyCounts = make(map[string]int)
	}
	if s.DailyPressCounts == nil {
		s.DailyPressCounts = make(map[string]int)
	}
	if s.TopVoiceSessions == nil {
		s.TopVoiceSessions = []VoiceSessionRecord{}
	}
}

func (s *Stats) normalize() {
	s.ensureMaps()
	// Migrate legacy stats.json where DailyCounts tracked only button presses and DailyPressCounts did not exist.
	if len(s.DailyPressCounts) == 0 && s.TotalPresses > 0 && len(s.DailyCounts) > 0 {
		maps.Copy(s.DailyPressCounts, s.DailyCounts)
	}
	// Backfill DailyCounts from recorded TopVoiceSessions so legacy voice-only usage lights up the heatmap.
	sessionCounts := make(map[string]int)
	for _, sess := range s.TopVoiceSessions {
		if sess.StartedAt.IsZero() {
			continue
		}
		dayKey := sess.StartedAt.Local().Format("2006-01-02")
		sessionCounts[dayKey]++
	}
	for dayKey, cnt := range sessionCounts {
		if s.DailyCounts[dayKey] < cnt {
			s.DailyCounts[dayKey] = cnt
		}
	}
}

func computeWeeklyPresses(daily map[string]int, now time.Time) int {
	if len(daily) == 0 {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	localNow := now.Local()
	total := 0
	for i := range 7 {
		key := localNow.AddDate(0, 0, -i).Format("2006-01-02")
		total += daily[key]
	}
	return total
}

func (s *Stats) recordPress(btn atvv.RemoteButton, actionID string, at time.Time) {
	s.ensureMaps()
	if at.IsZero() {
		at = time.Now()
	}
	s.TotalPresses++
	if btn != "" {
		s.ButtonCounts[btn]++
	}
	if actionID != "" && actionID != "none" {
		s.ActionCounts[actionID]++
	}
	dayKey := at.Local().Format("2006-01-02")
	s.DailyCounts[dayKey]++
	s.DailyPressCounts[dayKey]++
	s.WeeklyPresses = computeWeeklyPresses(s.DailyPressCounts, at)
}

func (s *Stats) recordVoiceSession(rec VoiceSessionRecord) {
	s.ensureMaps()
	if rec.DurationSec <= 0 {
		return
	}
	s.TotalVoiceSeconds += rec.DurationSec
	if rec.DurationSec > s.LongestSessionSec {
		s.LongestSessionSec = rec.DurationSec
	}
	startedAt := rec.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	dayKey := startedAt.Local().Format("2006-01-02")
	s.DailyCounts[dayKey]++
	s.TopVoiceSessions = append(s.TopVoiceSessions, rec)
	sort.SliceStable(s.TopVoiceSessions, func(i, j int) bool {
		if s.TopVoiceSessions[i].DurationSec != s.TopVoiceSessions[j].DurationSec {
			return s.TopVoiceSessions[i].DurationSec > s.TopVoiceSessions[j].DurationSec
		}
		return s.TopVoiceSessions[i].StartedAt.After(s.TopVoiceSessions[j].StartedAt)
	})
	if len(s.TopVoiceSessions) > 10 {
		s.TopVoiceSessions = s.TopVoiceSessions[:10]
	}
}
