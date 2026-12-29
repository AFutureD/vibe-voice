package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"xiaomi-remote/internal/atvv"
)

// RecordingMeta holds caller-supplied metadata when saving a voice recording.
type RecordingMeta struct {
	ID          string
	StartedAt   time.Time
	EndedAt     time.Time
	RemoteName  string
	RemoteModel atvv.RemoteModel
	StopReason  string
}

// RecordingManifest describes a persisted 16 kHz mono 16-bit PCM WAV recording on disk.
type RecordingManifest struct {
	SchemaVersion int              `json:"schema_version"`
	ID            string           `json:"id"`
	StartedAt     time.Time        `json:"started_at"`
	EndedAt       time.Time        `json:"ended_at"`
	LocalDate     string           `json:"local_date"`
	RemoteName    string           `json:"remote_name"`
	RemoteModel   atvv.RemoteModel `json:"remote_model"`
	StopReason    string           `json:"stop_reason"`
	SampleRate    int              `json:"sample_rate"`
	Channels      int              `json:"channels"`
	BitsPerSample int              `json:"bits_per_sample"`
	DurationMs    int64            `json:"duration_ms"`
	ByteCount     int64            `json:"byte_count"`
	SHA256        string           `json:"sha256"`
	RelativePath  string           `json:"relative_path"`
}

// RecordingStore manages local WAV recordings under <root>/recordings/YYYY-MM-DD/<id>/.
type RecordingStore struct {
	mu      sync.RWMutex
	rootDir string
}

// NewRecordingStore creates a RecordingStore rooted at rootDir.
func NewRecordingStore(rootDir string) *RecordingStore {
	return &RecordingStore{rootDir: rootDir}
}

// Save encodes 16 kHz mono 16-bit PCM samples as a WAV file and writes manifest.json atomically.
func (r *RecordingStore) Save(meta RecordingMeta, pcm []int16) (RecordingManifest, error) {
	if len(pcm) == 0 {
		return RecordingManifest{}, errors.New("store: cannot save empty recording")
	}

	startedAt := meta.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	endedAt := meta.EndedAt
	if endedAt.IsZero() {
		endedAt = startedAt.Add(time.Duration(len(pcm)) * time.Second / atvv.SampleRate16k)
	}
	id := sanitizeRecordingID(meta.ID)
	if id == "" {
		id = generateRecordingID(startedAt)
	}
	localDate := startedAt.Format("2006-01-02")

	wavBytes := encodeWAV16kMono(pcm)
	sum := sha256.Sum256(wavBytes)
	durationMs := int64(len(pcm)) * 1000 / atvv.SampleRate16k

	relDir := filepath.Join("recordings", localDate, id)
	relWav := filepath.Join(relDir, "recording.wav")
	absDir := filepath.Join(r.rootDir, relDir)
	absWav := filepath.Join(r.rootDir, relWav)
	absManifest := filepath.Join(absDir, "manifest.json")

	manifest := RecordingManifest{
		SchemaVersion: 1,
		ID:            id,
		StartedAt:     startedAt,
		EndedAt:       endedAt,
		LocalDate:     localDate,
		RemoteName:    meta.RemoteName,
		RemoteModel:   meta.RemoteModel,
		StopReason:    meta.StopReason,
		SampleRate:    atvv.SampleRate16k,
		Channels:      1,
		BitsPerSample: 16,
		DurationMs:    durationMs,
		ByteCount:     int64(len(wavBytes)),
		SHA256:        hex.EncodeToString(sum[:]),
		RelativePath:  filepath.ToSlash(relWav),
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return RecordingManifest{}, fmt.Errorf("store: marshal recording manifest: %w", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if err := writeFileAtomic(absWav, wavBytes, 0o600); err != nil {
		return RecordingManifest{}, err
	}
	if err := writeFileAtomic(absManifest, manifestBytes, 0o600); err != nil {
		return RecordingManifest{}, err
	}
	return manifest, nil
}

// List scans the recordings directory and returns all manifests sorted newest-first.
func (r *RecordingStore) List() ([]RecordingManifest, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listLocked()
}

func (r *RecordingStore) listLocked() ([]RecordingManifest, error) {
	base := filepath.Join(r.rootDir, "recordings")
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		return []RecordingManifest{}, nil
	}

	var manifests []RecordingManifest
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() || d.Name() != "manifest.json" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var m RecordingManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil
		}
		manifests = append(manifests, m)
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(manifests, func(i, j int) bool {
		if !manifests[i].StartedAt.Equal(manifests[j].StartedAt) {
			return manifests[i].StartedAt.After(manifests[j].StartedAt)
		}
		return manifests[i].ID > manifests[j].ID
	})
	if manifests == nil {
		manifests = []RecordingManifest{}
	}
	return manifests, nil
}

// FilePath resolves the absolute path to recording.wav for the given recording ID.
func (r *RecordingStore) FilePath(id string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	m, err := r.findManifestLocked(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.rootDir, filepath.FromSlash(m.RelativePath)), nil
}

// ReadPCM loads and decodes the 16-bit PCM samples for the given recording ID.
func (r *RecordingStore) ReadPCM(id string) ([]int16, RecordingManifest, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	m, err := r.findManifestLocked(id)
	if err != nil {
		return nil, RecordingManifest{}, err
	}
	wavPath := filepath.Join(r.rootDir, filepath.FromSlash(m.RelativePath))
	raw, err := os.ReadFile(wavPath)
	if err != nil {
		return nil, RecordingManifest{}, fmt.Errorf("store: read recording wav: %w", err)
	}
	pcm, err := decodeWAV16kMono(raw)
	if err != nil {
		return nil, RecordingManifest{}, err
	}
	return pcm, m, nil
}

// Delete removes the recording directory (recording.wav + manifest.json) for the given ID.
func (r *RecordingStore) Delete(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	m, err := r.findManifestLocked(id)
	if err != nil {
		return err
	}
	wavPath := filepath.Join(r.rootDir, filepath.FromSlash(m.RelativePath))
	dir := filepath.Dir(wavPath)
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("store: delete recording %s: %w", id, err)
	}
	// Best-effort cleanup of empty date directory.
	_ = os.Remove(filepath.Dir(dir))
	return nil
}

func (r *RecordingStore) findManifestLocked(id string) (RecordingManifest, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RecordingManifest{}, os.ErrNotExist
	}
	manifests, err := r.listLocked()
	if err != nil {
		return RecordingManifest{}, err
	}
	for _, m := range manifests {
		if m.ID == id {
			return m, nil
		}
	}
	return RecordingManifest{}, fmt.Errorf("store: recording %q: %w", id, os.ErrNotExist)
}

func encodeWAV16kMono(pcm []int16) []byte {
	const (
		numChannels   = 1
		sampleRate    = atvv.SampleRate16k
		bitsPerSample = 16
		blockAlign    = numChannels * (bitsPerSample / 8)
		byteRate      = sampleRate * blockAlign
	)
	dataSize := uint32(len(pcm) * 2)
	buf := make([]byte, 44+dataSize)

	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataSize)
	copy(buf[8:12], "WAVE")

	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(buf[20:22], 1)  // AudioFormat = PCM
	binary.LittleEndian.PutUint16(buf[22:24], numChannels)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], byteRate)
	binary.LittleEndian.PutUint16(buf[32:34], blockAlign)
	binary.LittleEndian.PutUint16(buf[34:36], bitsPerSample)

	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataSize)
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(buf[44+i*2:44+i*2+2], uint16(s))
	}
	return buf
}

func decodeWAV16kMono(raw []byte) ([]int16, error) {
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, errors.New("store: invalid WAV header")
	}
	offset := 12
	for offset+8 <= len(raw) {
		chunkID := string(raw[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		dataStart := offset + 8
		dataEnd := dataStart + chunkSize
		if dataEnd > len(raw) {
			dataEnd = len(raw)
		}
		if chunkID == "data" {
			return atvv.LEBytesToInt16(raw[dataStart:dataEnd]), nil
		}
		// Chunks are 2-byte aligned in RIFF.
		offset = dataEnd
		if chunkSize%2 == 1 {
			offset++
		}
	}
	return nil, errors.New("store: WAV missing data chunk")
}

func sanitizeRecordingID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func generateRecordingID(t time.Time) string {
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("%s-%s", t.UTC().Format("150405"), hex.EncodeToString(rnd[:]))
}
