package atvv

import (
	"bytes"
	"encoding/binary"
	"math"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestPacketBuilders(t *testing.T) {
	wantGetCaps := []byte{0x0A, 0x01, 0x00, 0x00, 0x03, 0x03}
	if got := BuildGetCaps(); !bytes.Equal(got, wantGetCaps) {
		t.Fatalf("BuildGetCaps = %x, want %x", got, wantGetCaps)
	}

	if got := BuildMicOpen(0x0100, CodecADPCM16k); !bytes.Equal(got, []byte{0x0C, 0x00}) {
		t.Fatalf("BuildMicOpen v1.0 = %x, want 0c00", got)
	}
	if got := BuildMicOpen(0x0004, CodecADPCM16k); !bytes.Equal(got, []byte{0x0C, 0x00, 0x02}) {
		t.Fatalf("BuildMicOpen pre-1.0 = %x, want 0c0002", got)
	}

	if got := BuildMicClose(0x0100, 0x07); !bytes.Equal(got, []byte{0x0D, 0x07}) {
		t.Fatalf("BuildMicClose v1.0 = %x, want 0d07", got)
	}
	if got := BuildMicClose(0x0004, 0x07); !bytes.Equal(got, []byte{0x0D}) {
		t.Fatalf("BuildMicClose pre-1.0 = %x, want 0d", got)
	}

	if got := BuildMicExtend(0x0100, 0x05); !bytes.Equal(got, []byte{0x0E, 0x05}) {
		t.Fatalf("BuildMicExtend v1.0 = %x, want 0e05", got)
	}
	if got := BuildMicExtend(0x0004, 0x05); got != nil {
		t.Fatalf("BuildMicExtend pre-1.0 = %x, want nil", got)
	}
}

func TestParseCapsRespAndControlPackets(t *testing.T) {
	// v1.0 standard 16 kHz, 120B frame
	caps, err := ParseCapsResp([]byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
	if err != nil {
		t.Fatalf("ParseCapsResp v1.0 error: %v", err)
	}
	if caps.Version != 0x0100 || caps.Codecs != 0x03 || caps.Interaction != 0x03 || caps.FrameSize != 120 || !caps.Is16kHz() {
		t.Fatalf("unexpected v1.0 caps: %+v", caps)
	}

	// v1.0 fallback when codecs==0 and len>=9 with (bytes[4] & 0x03) != 0, plus frameSize==0 -> 120 default
	capsFallback, err := ParseCapsResp([]byte{0x0B, 0x01, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 0x14})
	if err != nil {
		t.Fatalf("ParseCapsResp fallback error: %v", err)
	}
	if capsFallback.Codecs != 0x02 || capsFallback.Interaction != 0x03 || capsFallback.FrameSize != 120 || !capsFallback.Is16kHz() {
		t.Fatalf("unexpected fallback caps: %+v", capsFallback)
	}

	// Pre-1.0 8 kHz only
	caps8k, err := ParseCapsResp([]byte{0x0B, 0x00, 0x04, 0x00, 0x01, 0x00, 0x80, 0x00, 0x14})
	if err != nil {
		t.Fatalf("ParseCapsResp pre-1.0 error: %v", err)
	}
	if caps8k.Is16kHz() || caps8k.SampleRate != SampleRate8k || caps8k.FrameSize != 128 {
		t.Fatalf("unexpected pre-1.0 caps: %+v", caps8k)
	}

	// Pre-1.0 too short (<9 bytes)
	if _, err := ParseCapsResp([]byte{0x0B, 0x00, 0x04, 0x00, 0x02, 0x00, 0x78}); err == nil {
		t.Fatal("expected error for short pre-1.0 CAPS_RESP")
	}

	// Control 0x08 MicOpenReq
	ev, err := ParseControlPacket([]byte{0x08})
	if err != nil || ev.Kind != ControlMicOpenReq {
		t.Fatalf("expected ControlMicOpenReq, got %+v err=%v", ev, err)
	}

	// Control 0x04 AudioStart
	ev, err = ParseControlPacket([]byte{0x04, 0x01, 0x02, 0x09})
	if err != nil || ev.Kind != ControlAudioStart || !ev.HasCodec || ev.Interaction != 0x01 || ev.Codec != 0x02 || ev.SessionID != 0x09 {
		t.Fatalf("unexpected AudioStart: %+v err=%v", ev, err)
	}

	// Control 0x00 AudioStop normal vs timeout
	ev, err = ParseControlPacket([]byte{0x00, 0x00})
	if err != nil || ev.Kind != ControlAudioStop || ev.RemoteTimeout {
		t.Fatalf("unexpected normal AudioStop: %+v err=%v", ev, err)
	}
	ev, err = ParseControlPacket([]byte{0x00, 0x08})
	if err != nil || ev.Kind != ControlAudioStop || !ev.RemoteTimeout {
		t.Fatalf("unexpected timeout AudioStop: %+v err=%v", ev, err)
	}

	// Control 0x0A AudioSync with negative signed BE int16 (-1234 = 0xFB2E) and stepIndex 42
	syncPkt := []byte{0x0A, 0x00, 0x00, 0x00, 0xFB, 0x2E, 42}
	ev, err = ParseControlPacket(syncPkt)
	if err != nil || ev.Kind != ControlAudioSync || ev.Predictor != -1234 || ev.StepIndex != 42 {
		t.Fatalf("unexpected AudioSync: %+v err=%v", ev, err)
	}
}

func TestTelemetryParsing(t *testing.T) {
	if _, ok := ParseBatteryLevel(nil); ok {
		t.Fatal("expected false for empty battery payload")
	}
	if lvl, ok := ParseBatteryLevel([]byte{87}); !ok || lvl != 87 {
		t.Fatalf("got (%d, %v), want (87, true)", lvl, ok)
	}
	if lvl, ok := ParseBatteryLevel([]byte{150}); !ok || lvl != 100 {
		t.Fatalf("expected clamped 100, got (%d, %v)", lvl, ok)
	}

	makeStatus := func(ps uint16) []byte {
		b := make([]byte, 3)
		b[0] = 0x00
		binary.LittleEndian.PutUint16(b[1:3], ps)
		return b
	}

	// Not present (bit 0 = 0) -> unknown
	if got := ParseBatteryLevelStatus(makeStatus(0x0020)); got != PowerUnknown {
		t.Fatalf("not present got %s, want unknown", got)
	}
	// Present + on battery (wired=0, wireless=0, charge=0)
	if got := ParseBatteryLevelStatus(makeStatus(0x0001)); got != PowerOnBattery {
		t.Fatalf("on battery got %s, want on_battery", got)
	}
	// Present + wired external power (bits 1..2 = 1 -> 0x0002)
	if got := ParseBatteryLevelStatus(makeStatus(0x0001 | (1 << 1))); got != PowerExternalPower {
		t.Fatalf("wired got %s, want external_power", got)
	}
	// Present + wireless external power (bits 3..4 = 1 -> 0x0008)
	if got := ParseBatteryLevelStatus(makeStatus(0x0001 | (1 << 3))); got != PowerExternalPower {
		t.Fatalf("wireless got %s, want external_power", got)
	}
	// Present + charging (bits 5..6 = 1 -> 0x0020) takes priority
	if got := ParseBatteryLevelStatus(makeStatus(0x0001 | (1 << 1) | (1 << 5))); got != PowerCharging {
		t.Fatalf("charging got %s, want charging", got)
	}

	// Model identification
	if m, low := IdentifyModel("RC001-v2"); m != ModelRC001 || low {
		t.Fatalf("RC001 got (%s, %v)", m, low)
	}
	if m, low := IdentifyModel("  xiaomi-rc003 "); m != ModelRC003 || low {
		t.Fatalf("RC003 got (%s, %v)", m, low)
	}
	if m, low := IdentifyModel("ARN9-legacy"); m != ModelUnknown || !low {
		t.Fatalf("ARN9 got (%s, %v)", m, low)
	}
}

func TestAdmissionPolicy(t *testing.T) {
	// Step 1: Foreign ATVV product rejected even if saved as TargetID!
	foreignNames := []string{
		"Chromecast",
		"Chromecast_Remote",
		"Chromecast-Remote",
		"Chromecast 遥控器",
		"Remote G10",
		"RemoteG10",
		"g10",
	}
	for _, name := range foreignNames {
		res := AdmissionDecide(AdmissionInput{
			DeviceID:       "uuid-foreign",
			AdvertisedName: name,
			TargetID:       "uuid-foreign",
			ServiceUUIDs:   []string{ServiceATVV},
		})
		if res.Accepted || res.Reason != RejectForeignProduct || !res.ForeignProduct {
			t.Fatalf("foreign name %q should be rejected, got %+v", name, res)
		}
	}

	// Step 2: Saved target match & mismatch
	res := AdmissionDecide(AdmissionInput{
		DeviceID:       "uuid-1",
		PeripheralName: "User Renamed Remote",
		TargetID:       "UUID-1",
	})
	if !res.Accepted || res.Reason != AdmitSavedTarget {
		t.Fatalf("saved target should be accepted, got %+v", res)
	}

	res = AdmissionDecide(AdmissionInput{
		DeviceID:       "uuid-2",
		AdvertisedName: "Mi RC",
		TargetID:       "uuid-1",
	})
	if res.Accepted || res.Reason != RejectTargetMismatch {
		t.Fatalf("non-target should be rejected when target set, got %+v", res)
	}

	// Known UUID match (no TargetID)
	res = AdmissionDecide(AdmissionInput{
		DeviceID:       "uuid-known",
		PeripheralName: "Living Room Remote",
		KnownIDs:       map[string]bool{"uuid-known": true},
	})
	if !res.Accepted || res.Reason != AdmitKnownDevice {
		t.Fatalf("known device should be accepted, got %+v", res)
	}

	// Step 3: Xiaomi name whitelist
	whitelist := []string{
		"Mi RC",
		"Xiaomi Bluetooth Remote 2",
		"Xiaomi Bluetooth Remote 2 Pro",
		"小米蓝牙语音遥控器",
		"小米蓝牙遥控器2",
		"小米蓝牙遥控器2 Pro",
		"ARN9",
	}
	for _, name := range whitelist {
		res := AdmissionDecide(AdmissionInput{
			DeviceID:       "uuid-new",
			AdvertisedName: name,
		})
		if !res.Accepted || res.Reason != AdmitXiaomiName {
			t.Fatalf("whitelisted name %q should be accepted, got %+v", name, res)
		}
	}

	// Step 4: Unnamed or unrecognized rejected even with ServiceATVV
	res = AdmissionDecide(AdmissionInput{
		DeviceID:     "uuid-unnamed",
		ServiceUUIDs: []string{ServiceATVV},
	})
	if res.Accepted || res.Reason != RejectUnnamed {
		t.Fatalf("unnamed ATVV should be rejected, got %+v", res)
	}

	res = AdmissionDecide(AdmissionInput{
		DeviceID:       "uuid-other",
		AdvertisedName: "Some Random TV Remote",
		ServiceUUIDs:   []string{ServiceATVV},
	})
	if res.Accepted || res.Reason != RejectUnrecognizedName {
		t.Fatalf("unrecognized ATVV should be rejected, got %+v", res)
	}
}

func TestIMAADPCMAndAudioDSP(t *testing.T) {
	// Verify hand-computed high-nibble-first decode of 0x7A:
	// First nibble = 0x7 (sign=0, mag=7): step[0]=7 -> diff = 0 + 1 + 3 + 7 = 11 -> pred=11, idx=0+8=8
	// Second nibble = 0xA (sign=1, mag=2): step[8]=16 -> diff = 2 + 8 = 10 -> pred=11-10=1, idx=8-1=7
	decHi := NewIMAADPCMDecoder(false)
	samplesHi := decHi.DecodeFrame([]byte{0x7A})
	if len(samplesHi) != 2 || samplesHi[0] != 11 || samplesHi[1] != 1 {
		t.Fatalf("high-nibble decode got %v, want [11 1]", samplesHi)
	}
	pred, idx := decHi.State()
	if pred != 1 || idx != 7 {
		t.Fatalf("high-nibble state got (%d, %d), want (1, 7)", pred, idx)
	}

	// Low-nibble-first of 0xA7 must match high-nibble-first of 0x7A!
	decLo := NewIMAADPCMDecoder(true)
	samplesLo := decLo.DecodeFrame([]byte{0xA7})
	if len(samplesLo) != 2 || samplesLo[0] != 11 || samplesLo[1] != 1 {
		t.Fatalf("low-nibble decode got %v, want [11 1]", samplesLo)
	}

	// Reset clamping
	decHi.Reset(99999, 200)
	pred, idx = decHi.State()
	if pred != 32767 || idx != 88 {
		t.Fatalf("reset clamp high got (%d, %d), want (32767, 88)", pred, idx)
	}
	decHi.Reset(-99999, -5)
	pred, idx = decHi.State()
	if pred != -32768 || idx != 0 {
		t.Fatalf("reset clamp low got (%d, %d), want (-32768, 0)", pred, idx)
	}

	// FrameAccumulator with 20-byte BLE MTU chunks -> 120-byte frames
	acc := NewFrameAccumulator(120)
	for i := range 5 {
		chunk := bytes.Repeat([]byte{byte(i + 1)}, 20)
		if frames := acc.Append(chunk); len(frames) != 0 {
			t.Fatalf("chunk %d yielded unexpected frame", i)
		}
	}
	frames := acc.Append(bytes.Repeat([]byte{0x06}, 30))
	if len(frames) != 1 || len(frames[0]) != 120 || acc.PendingLen() != 10 {
		t.Fatalf("got %d frames (pending=%d), want 1 frame (pending=10)", len(frames), acc.PendingLen())
	}
	acc.Reset()
	if acc.PendingLen() != 0 {
		t.Fatalf("expected 0 pending after Reset, got %d", acc.PendingLen())
	}

	// PostprocessPCM: 3-point [1, 2, 1] >> 2 filter
	// input: [0, 1000, 0, 1000, 0] -> filtered: [0, (0+2000+0)>>2=500, (1000+0+1000)>>2=500, 500, 0]
	out := PostprocessPCM([]int16{0, 1000, 0, 1000, 0}, 0)
	want := []int16{0, 500, 500, 500, 0}
	for i := range want {
		if out[i] != want[i] {
			t.Fatalf("PostprocessPCM[%d] = %d, want %d", i, out[i], want[i])
		}
	}

	// Gain clamping & saturation
	sat := PostprocessPCM([]int16{20000, 20000, 20000}, 24.0)
	if sat[1] != 32767 {
		t.Fatalf("expected int16 clamp 32767, got %d", sat[1])
	}

	// LE round-trip
	orig := []int16{-32768, -1, 0, 1234, 32767}
	rt := LEBytesToInt16(Int16ToLEBytes(orig))
	for i := range orig {
		if rt[i] != orig[i] {
			t.Fatalf("LE round-trip[%d] = %d, want %d", i, rt[i], orig[i])
		}
	}

	// Test tone 440 Hz
	tone := GenerateTestTone440Hz()
	if len(tone) != SampleRate16k {
		t.Fatalf("tone len = %d, want %d", len(tone), SampleRate16k)
	}
	var maxAbs int16
	for _, s := range tone {
		if s < 0 {
			s = -s
		}
		if s > maxAbs {
			maxAbs = s
		}
	}
	wantPeak := int16(math.Round(0.15 * 32767.0))
	if math.Abs(float64(maxAbs-wantPeak)) > 2 {
		t.Fatalf("tone peak = %d, want ~%d", maxAbs, wantPeak)
	}
	rms := ComputeRMS(tone)
	if rms < 0.09 || rms > 0.12 {
		t.Fatalf("tone RMS = %f, expected ~0.106", rms)
	}
}

func TestComputePCMStatsAndVoiceMetering(t *testing.T) {
	// Empty & silence
	if st := ComputePCMStats(nil); st.RMS != 0 || st.Peak != 0 {
		t.Fatalf("empty PCMStats = %+v, want zero", st)
	}
	silence := make([]int16, 480)
	if st := ComputePCMStats(silence); st.RMS != 0 || st.Peak != 0 {
		t.Fatalf("silence PCMStats = %+v, want zero", st)
	}

	// Full-scale negative DC (-32768 must not overflow int16 negation)
	fullNeg := make([]int16, 480)
	for i := range fullNeg {
		fullNeg[i] = -32768
	}
	stFull := ComputePCMStats(fullNeg)
	if stFull.RMS != 1.0 || stFull.Peak != 1.0 {
		t.Fatalf("full-scale -32768 PCMStats = %+v, want {1, 1}", stFull)
	}

	// 440 Hz test tone (0.15 amplitude -> rms ~0.106, peak ~0.15)
	tone := GenerateTestTone440Hz()
	stTone := ComputePCMStats(tone)
	if math.Abs(float64(stTone.RMS-ComputeRMS(tone))) > 1e-6 {
		t.Fatalf("ComputePCMStats.RMS (%f) != ComputeRMS (%f)", stTone.RMS, ComputeRMS(tone))
	}
	if stTone.RMS < 0.10 || stTone.RMS > 0.115 {
		t.Fatalf("tone RMS = %f, want ~0.106", stTone.RMS)
	}
	if stTone.Peak < 0.145 || stTone.Peak > 0.155 {
		t.Fatalf("tone Peak = %f, want ~0.150", stTone.Peak)
	}

	// NormalizeVoiceLevel calibration points
	dbToLin := func(db float64) float32 {
		return float32(math.Pow(10.0, db/20.0))
	}

	if got := NormalizeVoiceLevel(0, 0); got != 0 {
		t.Fatalf("silence NormalizeVoiceLevel = %f, want 0", got)
	}
	if got := NormalizeVoiceLevel(dbToLin(-60), dbToLin(-52)); got != 0 {
		t.Fatalf("room floor NormalizeVoiceLevel = %f, want 0", got)
	}
	if got := NormalizeVoiceLevel(dbToLin(-38), dbToLin(-28)); got < 0.18 || got > 0.28 {
		t.Fatalf("soft whisper NormalizeVoiceLevel = %f, want ~0.22", got)
	}
	if got := NormalizeVoiceLevel(dbToLin(-24), dbToLin(-14)); got < 0.45 || got > 0.62 {
		t.Fatalf("normal speech NormalizeVoiceLevel = %f, want ~0.53", got)
	}
	if got := NormalizeVoiceLevel(stTone.RMS, stTone.Peak); got < 0.52 || got > 0.66 {
		t.Fatalf("440Hz tone NormalizeVoiceLevel = %f, want ~0.59", got)
	}
	if got := NormalizeVoiceLevel(dbToLin(-14), dbToLin(-4)); got < 0.72 || got > 0.86 {
		t.Fatalf("emphatic speech NormalizeVoiceLevel = %f, want ~0.80", got)
	}
	if got := NormalizeVoiceLevel(1.0, 1.0); got != 1.0 {
		t.Fatalf("full-scale NormalizeVoiceLevel = %f, want 1.0", got)
	}

	// Monotonicity across [-56, 0] dBFS
	prev := float32(-1)
	for db := -56.0; db <= 0.0; db += 2.0 {
		lin := dbToLin(db)
		cur := NormalizeVoiceLevel(lin, lin)
		if cur < prev {
			t.Fatalf("NormalizeVoiceLevel not monotonic at %.1f dBFS: %f < %f", db, cur, prev)
		}
		prev = cur
	}

	// Out-of-range & NaN safety
	if got := NormalizeVoiceLevel(-1, float32(math.NaN())); got != 0 {
		t.Fatalf("NaN/negative NormalizeVoiceLevel = %f, want 0", got)
	}
	if got := NormalizeVoiceLevel(2.5, 3.0); got != 1.0 {
		t.Fatalf("above-1 NormalizeVoiceLevel = %f, want 1.0", got)
	}

	// SmoothVoiceLevel asymmetric envelope: 0.85 attack / 0.55 release
	atk := SmoothVoiceLevel(0.0, 1.0)
	if math.Abs(float64(atk-0.85)) > 1e-5 {
		t.Fatalf("attack SmoothVoiceLevel(0, 1) = %f, want 0.85", atk)
	}
	rel := SmoothVoiceLevel(1.0, 0.0)
	if math.Abs(float64(rel-0.45)) > 1e-5 {
		t.Fatalf("release SmoothVoiceLevel(1, 0) = %f, want 0.45", rel)
	}
	// Attack moves 0.85 of delta while release moves 0.55 of delta (gentler decay)
	attackDelta := atk - 0.0
	releaseDelta := 1.0 - rel
	if !(attackDelta > releaseDelta) {
		t.Fatalf("expected faster attack (%f) than release (%f)", attackDelta, releaseDelta)
	}
	rel2 := SmoothVoiceLevel(rel, 0.0)
	if !(rel2 < rel && rel2 > 0) {
		t.Fatalf("expected monotonic release decay: rel=%f rel2=%f", rel, rel2)
	}

	// Zero-allocation verification on DSP hot path
	bin := tone[:480]
	if allocs := testing.AllocsPerRun(100, func() {
		st := ComputePCMStats(bin)
		lvl := NormalizeVoiceLevel(st.RMS, st.Peak)
		_ = SmoothVoiceLevel(0.25, lvl)
	}); allocs != 0 {
		t.Fatalf("DSP metering hot path allocated %.1f allocs/run, want 0", allocs)
	}
}

func TestParseHIDReport(t *testing.T) {
	// Non-reportID-1 rejected
	if _, ok := ParseHIDReport(2, []byte{0x28, 0x00, 0, 0, 0, 0}); ok {
		t.Fatal("expected reportID != 1 to be rejected")
	}

	// 6-byte report: OK (0x0028) + VolUp (0x0080)
	btns, ok := ParseHIDReport(1, []byte{0x28, 0x00, 0x80, 0x00, 0x00, 0x00})
	if !ok || len(btns) != 2 || btns[0] != ButtonOK || btns[1] != ButtonVolUp {
		t.Fatalf("6-byte parse got (%v, %v)", btns, ok)
	}

	// 7-byte 0x01-prefixed report: Back (0x00F1)
	btns, ok = ParseHIDReport(1, []byte{0x01, 0xF1, 0x00, 0x00, 0x00, 0x00, 0x00})
	if !ok || len(btns) != 1 || btns[0] != ButtonBack {
		t.Fatalf("7-byte parse got (%v, %v)", btns, ok)
	}

	// Release (all zeros)
	btns, ok = ParseHIDReport(1, []byte{0, 0, 0, 0, 0, 0})
	if !ok || len(btns) != 0 {
		t.Fatalf("release parse got (%v, %v)", btns, ok)
	}
}

// Deterministic virtual scheduler for GestureRecognizer tests.
type fakeTimer struct {
	sched    *fakeScheduler
	deadline time.Time
	fn       func()
	stopped  bool
}

func (f *fakeTimer) Stop() bool {
	f.sched.mu.Lock()
	defer f.sched.mu.Unlock()
	if f.stopped {
		return false
	}
	f.stopped = true
	return true
}

type fakeScheduler struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeScheduler() *fakeScheduler {
	return &fakeScheduler{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
}

func (s *fakeScheduler) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

func (s *fakeScheduler) AfterFunc(d time.Duration, f func()) TimerHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	ft := &fakeTimer{sched: s, deadline: s.now.Add(d), fn: f}
	s.timers = append(s.timers, ft)
	return ft
}

func (s *fakeScheduler) Advance(d time.Duration) {
	s.mu.Lock()
	target := s.now.Add(d)
	s.mu.Unlock()

	for {
		s.mu.Lock()
		sort.SliceStable(s.timers, func(i, j int) bool {
			return s.timers[i].deadline.Before(s.timers[j].deadline)
		})
		var next *fakeTimer
		nextIdx := -1
		for i, tm := range s.timers {
			if tm.stopped {
				continue
			}
			if !tm.deadline.After(target) {
				next = tm
				nextIdx = i
				break
			}
		}
		if next == nil {
			s.now = target
			s.mu.Unlock()
			return
		}
		next.stopped = true
		s.now = next.deadline
		s.timers = append(s.timers[:nextIdx], s.timers[nextIdx+1:]...)
		fn := next.fn
		s.mu.Unlock()

		fn()
	}
}

func TestIsValidHoldKind(t *testing.T) {
	for _, k := range []HoldKind{HoldNone, HoldRepeatSingle, HoldTrigger, HoldKeep} {
		if !IsValidHoldKind(k) {
			t.Fatalf("expected %q to be valid HoldKind", k)
		}
	}
	for _, k := range []HoldKind{"", "once", "repeat_long", "single_hold", "long_hold", "invalid"} {
		if IsValidHoldKind(k) {
			t.Fatalf("expected %q to be invalid HoldKind", k)
		}
	}
}

func TestGestureRecognizerAllModes(t *testing.T) {
	sched := newFakeScheduler()
	var events []GestureEvent

	kinds := map[RemoteButton]HoldKind{
		ButtonPower:   HoldNone,
		ButtonOK:      HoldNone,
		ButtonVolUp:   HoldRepeatSingle,
		ButtonUp:      HoldRepeatSingle,
		ButtonMenu:    HoldTrigger,
		ButtonHome:    HoldTrigger,
		ButtonLeft:    HoldKeep,
		ButtonRight:   HoldKeep,
		ButtonBack:    HoldKeep,
	}
	repeats := map[RemoteButton]bool{
		ButtonHome: true,
	}
	immediates := map[RemoteButton]bool{
		ButtonLeft: true,
	}
	doubles := map[RemoteButton]bool{
		ButtonOK:    true,
		ButtonUp:    true,
		ButtonMenu:  true,
		ButtonRight: true,
	}

	g := NewGestureRecognizer(GestureConfig{
		DoubleClickDelay:     200 * time.Millisecond,
		LongPressDelay:       500 * time.Millisecond,
		RepeatInterval:       100 * time.Millisecond,
		HoldKindFor:          func(b RemoteButton) HoldKind { return kinds[b] },
		HoldRepeatFor:        func(b RemoteButton) bool { return repeats[b] },
		HoldKeepImmediateFor: func(b RemoteButton) bool { return immediates[b] },
		HasDoubleClick:       func(b RemoteButton) bool { return doubles[b] },
	}, sched, func(ev GestureEvent) {
		events = append(events, ev)
	})

	// 1a. HoldNone without DoubleClick: fires SingleClick on Release even after holding >= LongPressDelay.
	events = nil
	g.Press(ButtonPower)
	sched.Advance(700 * time.Millisecond)
	if len(events) != 0 {
		t.Fatalf("HoldNone should not fire while held, got %v", events)
	}
	g.Release(ButtonPower)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonPower, Kind: GestureSingleClick}) {
		t.Fatalf("HoldNone release got %v, want single click", events)
	}

	// 1b. HoldNone with DoubleClick: SingleClick waits DoubleClickDelay.
	events = nil
	g.Press(ButtonOK)
	sched.Advance(50 * time.Millisecond)
	g.Release(ButtonOK)
	if len(events) != 0 {
		t.Fatalf("expected pending double-click delay, got %v", events)
	}
	sched.Advance(200 * time.Millisecond)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonOK, Kind: GestureSingleClick}) {
		t.Fatalf("expected single click after delay, got %v", events)
	}

	// 1c. HoldNone with DoubleClick: DoubleClick completes on second press.
	events = nil
	g.Press(ButtonOK)
	sched.Advance(40 * time.Millisecond)
	g.Release(ButtonOK)
	sched.Advance(100 * time.Millisecond)
	g.Press(ButtonOK)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonOK, Kind: GestureDoubleClick}) {
		t.Fatalf("expected double click on second press, got %v", events)
	}
	sched.Advance(40 * time.Millisecond)
	g.Release(ButtonOK)
	sched.Advance(300 * time.Millisecond)
	if len(events) != 1 {
		t.Fatalf("unexpected extra events after double click release: %v", events)
	}

	// 2a. HoldRepeatSingle without DoubleClick: quick tap emits SingleClick on Press, nothing on Release.
	events = nil
	g.Press(ButtonVolUp)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonVolUp, Kind: GestureSingleClick, Repeat: false}) {
		t.Fatalf("expected immediate single click on press, got %v", events)
	}
	sched.Advance(100 * time.Millisecond)
	g.Release(ButtonVolUp)
	sched.Advance(600 * time.Millisecond)
	if len(events) != 1 {
		t.Fatalf("quick tap HoldRepeatSingle should not emit on release, got %v", events)
	}

	// 2b. HoldRepeatSingle without DoubleClick: hold emits immediate + repeat ticks.
	events = nil
	g.Press(ButtonVolUp)
	sched.Advance(750 * time.Millisecond) // 500ms initial + 2*100ms repeats = 3 repeats
	g.Release(ButtonVolUp)
	if len(events) != 4 ||
		events[0] != (GestureEvent{Button: ButtonVolUp, Kind: GestureSingleClick, Repeat: false}) ||
		events[1] != (GestureEvent{Button: ButtonVolUp, Kind: GestureSingleClick, Repeat: true}) ||
		events[2] != (GestureEvent{Button: ButtonVolUp, Kind: GestureSingleClick, Repeat: true}) ||
		events[3] != (GestureEvent{Button: ButtonVolUp, Kind: GestureSingleClick, Repeat: true}) {
		t.Fatalf("expected 1 initial + 3 repeats, got %v", events)
	}

	// 2c. HoldRepeatSingle WITH DoubleClick: does NOT emit on Press; early release enters double-click window.
	events = nil
	g.Press(ButtonUp)
	if len(events) != 0 {
		t.Fatalf("HoldRepeatSingle with DoubleClick must not emit on press, got %v", events)
	}
	sched.Advance(100 * time.Millisecond)
	g.Release(ButtonUp)
	if len(events) != 0 {
		t.Fatalf("expected double-click window on early release, got %v", events)
	}
	sched.Advance(200 * time.Millisecond)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonUp, Kind: GestureSingleClick}) {
		t.Fatalf("expected single click after double-click expiry, got %v", events)
	}

	// 2d. HoldRepeatSingle WITH DoubleClick: double click works.
	events = nil
	g.Press(ButtonUp)
	sched.Advance(40 * time.Millisecond)
	g.Release(ButtonUp)
	sched.Advance(80 * time.Millisecond)
	g.Press(ButtonUp)
	sched.Advance(40 * time.Millisecond)
	g.Release(ButtonUp)
	sched.Advance(300 * time.Millisecond)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonUp, Kind: GestureDoubleClick}) {
		t.Fatalf("expected double click on HoldRepeatSingle+DoubleClick, got %v", events)
	}

	// 2e. HoldRepeatSingle WITH DoubleClick: holding >= LongPressDelay emits SingleClick{Repeat:true} + repeat loop.
	events = nil
	g.Press(ButtonUp)
	sched.Advance(750 * time.Millisecond) // 500ms + 2*100ms = 3 repeat events
	g.Release(ButtonUp)
	sched.Advance(300 * time.Millisecond)
	if len(events) != 3 ||
		events[0] != (GestureEvent{Button: ButtonUp, Kind: GestureSingleClick, Repeat: true}) ||
		events[1] != (GestureEvent{Button: ButtonUp, Kind: GestureSingleClick, Repeat: true}) ||
		events[2] != (GestureEvent{Button: ButtonUp, Kind: GestureSingleClick, Repeat: true}) {
		t.Fatalf("expected 3 repeat single clicks, got %v", events)
	}

	// 3a. HoldTrigger once (HoldRepeatFor=false, HasDoubleClick=true): early release enters double-click window.
	events = nil
	g.Press(ButtonMenu)
	sched.Advance(200 * time.Millisecond)
	g.Release(ButtonMenu)
	if len(events) != 0 {
		t.Fatalf("expected double-click window on early release of HoldTrigger, got %v", events)
	}
	sched.Advance(200 * time.Millisecond)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonMenu, Kind: GestureSingleClick}) {
		t.Fatalf("expected single click after early release delay, got %v", events)
	}

	// 3b. HoldTrigger once: holding >= LongPressDelay fires GestureHoldTrigger once without repeating.
	events = nil
	g.Press(ButtonMenu)
	sched.Advance(900 * time.Millisecond)
	g.Release(ButtonMenu)
	sched.Advance(300 * time.Millisecond)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonMenu, Kind: GestureHoldTrigger, Repeat: false}) {
		t.Fatalf("expected single HoldTrigger without repeat, got %v", events)
	}

	// 3c. HoldTrigger repeat (HoldRepeatFor=true, HasDoubleClick=false): early release fires SingleClick.
	events = nil
	g.Press(ButtonHome)
	sched.Advance(200 * time.Millisecond)
	g.Release(ButtonHome)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonHome, Kind: GestureSingleClick}) {
		t.Fatalf("expected immediate single click on early release, got %v", events)
	}

	// 3d. HoldTrigger repeat: holding fires initial HoldTrigger{Repeat:false} then HoldTrigger{Repeat:true} every RepeatInterval.
	events = nil
	g.Press(ButtonHome)
	sched.Advance(720 * time.Millisecond) // 500ms + 2*100ms
	g.Release(ButtonHome)
	sched.Advance(300 * time.Millisecond)
	if len(events) != 3 ||
		events[0] != (GestureEvent{Button: ButtonHome, Kind: GestureHoldTrigger, Repeat: false}) ||
		events[1] != (GestureEvent{Button: ButtonHome, Kind: GestureHoldTrigger, Repeat: true}) ||
		events[2] != (GestureEvent{Button: ButtonHome, Kind: GestureHoldTrigger, Repeat: true}) {
		t.Fatalf("expected HoldTrigger + 2 repeats, got %v", events)
	}

	// 4a. HoldKeep immediate (HoldKeepImmediateFor=true): quick tap & long hold emit HoldStart on Press, HoldEnd on Release.
	events = nil
	g.HandleButtons([]RemoteButton{ButtonLeft})
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonLeft, Kind: GestureHoldStart}) {
		t.Fatalf("expected immediate HoldStart on press, got %v", events)
	}
	sched.Advance(50 * time.Millisecond)
	g.HandleButtons(nil)
	if len(events) != 2 || events[1] != (GestureEvent{Button: ButtonLeft, Kind: GestureHoldEnd}) {
		t.Fatalf("expected HoldEnd on release, got %v", events)
	}

	// 4b. HoldKeep delayed (HoldKeepImmediateFor=false, HasDoubleClick=true): early release enters double-click window.
	events = nil
	g.Press(ButtonRight)
	sched.Advance(200 * time.Millisecond)
	g.Release(ButtonRight)
	if len(events) != 0 {
		t.Fatalf("expected double-click window for delayed HoldKeep early release, got %v", events)
	}
	sched.Advance(200 * time.Millisecond)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonRight, Kind: GestureSingleClick}) {
		t.Fatalf("expected single click after delayed HoldKeep early release, got %v", events)
	}

	// 4c. HoldKeep delayed (HoldKeepImmediateFor=false, HasDoubleClick=false): early release fires SingleClick immediately.
	events = nil
	g.Press(ButtonBack)
	sched.Advance(200 * time.Millisecond)
	g.Release(ButtonBack)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonBack, Kind: GestureSingleClick}) {
		t.Fatalf("expected immediate single click on delayed HoldKeep early release, got %v", events)
	}

	// 4d. HoldKeep delayed: holding >= LongPressDelay emits HoldStart, release emits HoldEnd.
	events = nil
	g.Press(ButtonRight)
	sched.Advance(499 * time.Millisecond)
	if len(events) != 0 {
		t.Fatalf("delayed HoldKeep should not start before LongPressDelay, got %v", events)
	}
	sched.Advance(1 * time.Millisecond)
	if len(events) != 1 || events[0] != (GestureEvent{Button: ButtonRight, Kind: GestureHoldStart}) {
		t.Fatalf("expected HoldStart at LongPressDelay, got %v", events)
	}
	sched.Advance(500 * time.Millisecond)
	g.Release(ButtonRight)
	if len(events) != 2 || events[1] != (GestureEvent{Button: ButtonRight, Kind: GestureHoldEnd}) {
		t.Fatalf("expected HoldEnd on release, got %v", events)
	}
}

func TestGestureRecognizerResetEmitsHoldEndAndCancelsTimers(t *testing.T) {
	sched := newFakeScheduler()
	var events []GestureEvent

	g := NewGestureRecognizer(GestureConfig{
		DoubleClickDelay: 200 * time.Millisecond,
		LongPressDelay:   500 * time.Millisecond,
		RepeatInterval:   100 * time.Millisecond,
		HoldKindFor: func(b RemoteButton) HoldKind {
			switch b {
			case ButtonLeft, ButtonRight, ButtonBack:
				return HoldKeep
			case ButtonHome:
				return HoldTrigger
			default:
				return HoldNone
			}
		},
		HoldRepeatFor: func(b RemoteButton) bool { return b == ButtonHome },
		HoldKeepImmediateFor: func(b RemoteButton) bool {
			return b == ButtonLeft
		},
		HasDoubleClick: func(b RemoteButton) bool { return b == ButtonOK },
	}, sched, func(ev GestureEvent) {
		events = append(events, ev)
	})

	// 1. Immediate HoldKeep active on ButtonLeft.
	g.Press(ButtonLeft)
	// 2. Delayed HoldKeep active on ButtonRight (hold past LongPressDelay).
	g.Press(ButtonRight)
	sched.Advance(500 * time.Millisecond)
	// 3. Delayed HoldKeep NOT yet active on ButtonBack (pending timer).
	g.Press(ButtonBack)
	// 4. HoldTrigger pending on ButtonHome.
	g.Press(ButtonHome)
	// 5. DoubleClick window pending on ButtonOK.
	g.Press(ButtonOK)
	g.Release(ButtonOK)

	events = nil
	g.Reset()

	// Exactly two HoldEnd events (ButtonLeft and ButtonRight), none for pending timers.
	if len(events) != 2 {
		t.Fatalf("expected 2 HoldEnd events from Reset, got %v", events)
	}
	gotEnds := map[RemoteButton]bool{}
	for _, ev := range events {
		if ev.Kind != GestureHoldEnd {
			t.Fatalf("expected GestureHoldEnd from Reset, got %v", ev)
		}
		gotEnds[ev.Button] = true
	}
	if !gotEnds[ButtonLeft] || !gotEnds[ButtonRight] {
		t.Fatalf("expected HoldEnd for ButtonLeft and ButtonRight, got %v", events)
	}

	// Advancing time and releasing previously pressed buttons must not emit anything.
	events = nil
	sched.Advance(2 * time.Second)
	g.Release(ButtonLeft)
	g.Release(ButtonRight)
	g.Release(ButtonBack)
	g.Release(ButtonHome)
	if len(events) != 0 {
		t.Fatalf("expected no events after Reset + time advance + release, got %v", events)
	}
}
