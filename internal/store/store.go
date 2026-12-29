package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"xiaomi-remote/internal/atvv"
)

const (
	settingsFileName = "settings.json"
	statsFileName    = "stats.json"
)

// DefaultRootDir returns ~/Library/Application Support/XiaomiRemoteMyGo.
func DefaultRootDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("store: locate home directory: %w", err)
	}
	return filepath.Join(home, "Library", "Application Support", "XiaomiRemoteMyGo"), nil
}

// Store manages atomic persistence for settings, usage statistics, and local recordings.
type Store struct {
	mu         sync.RWMutex
	rootDir    string
	settings   Settings
	stats      Stats
	recordings *RecordingStore
}

// Open opens or initializes a Store at rootDir. If rootDir is empty, DefaultRootDir() is used.
func Open(rootDir string) (*Store, error) {
	if strings.TrimSpace(rootDir) == "" {
		var err error
		rootDir, err = DefaultRootDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create root dir: %w", err)
	}

	st := &Store{
		rootDir:    rootDir,
		settings:   DefaultSettings(),
		stats:      DefaultStats(),
		recordings: NewRecordingStore(rootDir),
	}

	if err := st.loadSettings(); err != nil {
		return nil, err
	}
	if err := st.loadStats(); err != nil {
		return nil, err
	}
	return st, nil
}

// RootDir returns the directory backing this store.
func (s *Store) RootDir() string {
	return s.rootDir
}

// Recordings returns the local WAV recording store.
func (s *Store) Recordings() *RecordingStore {
	return s.recordings
}

// Settings returns a deep copy of the current Settings.
func (s *Store) Settings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.Clone()
}

// UpdateSettings mutates Settings under lock, sanitizes, and persists atomically.
func (s *Store) UpdateSettings(fn func(*Settings)) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.settings.Clone()
	if fn != nil {
		fn(&next)
	}
	next.Sanitize()
	if err := s.saveSettingsLocked(next); err != nil {
		return s.settings.Clone(), err
	}
	s.settings = next
	return next.Clone(), nil
}

// RestoreDefaultMappings resets all button mappings and gesture timing thresholds to defaults.
func (s *Store) RestoreDefaultMappings() (Settings, error) {
	return s.UpdateSettings(func(cfg *Settings) {
		cfg.ButtonMappings = DefaultButtonMappings()
		cfg.DoubleClickMs = 300
		cfg.LongPressMs = 550
	})
}

// UpsertKnownRemote inserts or updates a remote in KnownRemotes and sets TargetRemoteID if unset.
func (s *Store) UpsertKnownRemote(remote SavedRemote) (Settings, error) {
	return s.UpdateSettings(func(cfg *Settings) {
		if strings.TrimSpace(remote.ID) == "" {
			return
		}
		updated := false
		for i := range cfg.KnownRemotes {
			if strings.EqualFold(cfg.KnownRemotes[i].ID, remote.ID) {
				if remote.Name != "" {
					cfg.KnownRemotes[i].Name = remote.Name
				}
				if remote.Model != "" && remote.Model != atvv.ModelUnknown {
					cfg.KnownRemotes[i].Model = remote.Model
				}
				if !remote.LastConnectedAt.IsZero() {
					cfg.KnownRemotes[i].LastConnectedAt = remote.LastConnectedAt
				}
				updated = true
				break
			}
		}
		if !updated {
			if remote.Model == "" {
				remote.Model = atvv.ModelUnknown
			}
			cfg.KnownRemotes = append(cfg.KnownRemotes, remote)
		}
		if strings.TrimSpace(cfg.TargetRemoteID) == "" {
			cfg.TargetRemoteID = remote.ID
		}
	})
}

// ExportSettingsJSON serializes the current settings into a backup JSON payload.
func (s *Store) ExportSettingsJSON() ([]byte, error) {
	s.mu.RLock()
	cur := s.settings.Clone()
	s.mu.RUnlock()
	return ExportSettingsJSON(cur)
}

// ImportSettingsJSON validates and imports settings from a JSON payload and persists atomically.
func (s *Store) ImportSettingsJSON(raw []byte) (ImportReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next, rep, err := ImportSettingsJSON(s.settings, raw)
	if err != nil {
		return ImportReport{}, err
	}
	if err := s.saveSettingsLocked(next); err != nil {
		return rep, err
	}
	s.settings = next
	return rep, nil
}

// Stats returns a deep copy of usage statistics with WeeklyPresses computed at time.Now().
func (s *Store) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stats.Clone(time.Now())
}

// StatsAt returns a deep copy of usage statistics with WeeklyPresses computed at now.
func (s *Store) StatsAt(now time.Time) Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stats.Clone(now)
}

// RecordButtonPress increments button, action, and daily heatmap counters and persists stats.json.
func (s *Store) RecordButtonPress(btn atvv.RemoteButton, actionID string, at time.Time) (Stats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.stats.recordPress(btn, actionID, at)
	if err := s.saveStatsLocked(s.stats); err != nil {
		return s.stats.Clone(at), err
	}
	return s.stats.Clone(at), nil
}

// RecordVoiceSession records a completed voice session and persists stats.json.
func (s *Store) RecordVoiceSession(rec VoiceSessionRecord) (Stats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.stats.recordVoiceSession(rec)
	if err := s.saveStatsLocked(s.stats); err != nil {
		return s.stats.Clone(time.Now()), err
	}
	return s.stats.Clone(time.Now()), nil
}

func (s *Store) loadSettings() error {
	path := filepath.Join(s.rootDir, settingsFileName)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: read settings: %w", err)
	}
	cfg := DefaultSettings()
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("store: decode settings: %w", err)
	}
	cfg.Sanitize()
	s.settings = cfg
	return nil
}

func (s *Store) saveSettingsLocked(cfg Settings) error {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode settings: %w", err)
	}
	return writeFileAtomic(filepath.Join(s.rootDir, settingsFileName), raw, 0o600)
}

func (s *Store) loadStats() error {
	path := filepath.Join(s.rootDir, statsFileName)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: read stats: %w", err)
	}
	st := DefaultStats()
	if err := json.Unmarshal(raw, &st); err != nil {
		return fmt.Errorf("store: decode stats: %w", err)
	}
	st.normalize()
	s.stats = st
	return nil
}

func (s *Store) saveStatsLocked(st Stats) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode stats: %w", err)
	}
	return writeFileAtomic(filepath.Join(s.rootDir, statsFileName), raw, 0o600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("store: mkdir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("store: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("store: write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("store: chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("store: close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("store: rename temp file: %w", err)
	}
	cleanup = false
	return nil
}
