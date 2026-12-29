package atvv

import (
	"encoding/binary"
	"math"
)

// 89-entry IMA/DVI ADPCM step size table (indices 0..88).
var stepTable = [89]int{
	7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31,
	34, 37, 41, 45, 50, 55, 60, 66, 73, 80, 88, 97, 107, 118, 130,
	143, 157, 173, 190, 209, 230, 253, 279, 307, 337, 371, 408, 449,
	494, 544, 598, 658, 724, 796, 876, 963, 1060, 1166, 1282, 1411,
	1552, 1707, 1878, 2066, 2272, 2499, 2749, 3024, 3327, 3660, 4026,
	4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442,
	11487, 12635, 13899, 15289, 16818, 18500, 20350, 22385, 24623,
	27086, 29794, 32767,
}

// 8-entry IMA-ADPCM step index delta table (indexed by nibble & 7).
var indexTable = [8]int{-1, -1, -1, -1, 2, 4, 6, 8}

// IMAADPCMDecoder decodes 4-bit IMA/DVI ADPCM frames into 16-bit signed PCM samples.
type IMAADPCMDecoder struct {
	LowNibbleFirst bool
	predictor      int
	stepIndex      int
}

// NewIMAADPCMDecoder returns a fresh IMA-ADPCM decoder initialized at predictor=0, stepIndex=0.
func NewIMAADPCMDecoder(lowNibbleFirst bool) *IMAADPCMDecoder {
	return &IMAADPCMDecoder{LowNibbleFirst: lowNibbleFirst}
}

// Reset updates the decoder state with clamped predictor [-32768, 32767] and stepIndex [0, 88].
func (d *IMAADPCMDecoder) Reset(predictor, stepIndex int) {
	if predictor < -32768 {
		predictor = -32768
	} else if predictor > 32767 {
		predictor = 32767
	}
	if stepIndex < 0 {
		stepIndex = 0
	} else if stepIndex > 88 {
		stepIndex = 88
	}
	d.predictor = predictor
	d.stepIndex = stepIndex
}

// State returns the current internal predictor and stepIndex.
func (d *IMAADPCMDecoder) State() (predictor, stepIndex int) {
	return d.predictor, d.stepIndex
}

// DecodeFrame decodes a byte slice of 4-bit ADPCM nibbles into 2*len(frame) PCM samples.
func (d *IMAADPCMDecoder) DecodeFrame(frame []byte) []int16 {
	if len(frame) == 0 {
		return nil
	}
	out := make([]int16, 0, len(frame)*2)
	for _, b := range frame {
		var n0, n1 byte
		if d.LowNibbleFirst {
			n0 = b & 0x0F
			n1 = (b >> 4) & 0x0F
		} else {
			n0 = (b >> 4) & 0x0F
			n1 = b & 0x0F
		}
		out = append(out, d.decodeNibble(n0), d.decodeNibble(n1))
	}
	return out
}

func (d *IMAADPCMDecoder) decodeNibble(nibble byte) int16 {
	step := stepTable[d.stepIndex]
	diff := step >> 3
	if (nibble & 1) != 0 {
		diff += step >> 2
	}
	if (nibble & 2) != 0 {
		diff += step >> 1
	}
	if (nibble & 4) != 0 {
		diff += step
	}

	if (nibble & 8) != 0 {
		d.predictor -= diff
	} else {
		d.predictor += diff
	}
	if d.predictor > 32767 {
		d.predictor = 32767
	} else if d.predictor < -32768 {
		d.predictor = -32768
	}

	d.stepIndex += indexTable[nibble&7]
	if d.stepIndex < 0 {
		d.stepIndex = 0
	} else if d.stepIndex > 88 {
		d.stepIndex = 88
	}
	return int16(d.predictor)
}

// FrameAccumulator collects MTU-fragmented BLE audio chunks into fixed-size ADPCM frames.
type FrameAccumulator struct {
	frameSize int
	pending   []byte
}

// NewFrameAccumulator creates a FrameAccumulator with the specified frame size (default 120).
func NewFrameAccumulator(frameSize int) *FrameAccumulator {
	if frameSize <= 0 {
		frameSize = DefaultFrameSize
	}
	return &FrameAccumulator{
		frameSize: frameSize,
		pending:   make([]byte, 0, frameSize*2),
	}
}

// FrameSize returns the configured frame size in bytes.
func (a *FrameAccumulator) FrameSize() int {
	return a.frameSize
}

// SetFrameSize updates the target frame size (defaulting to 120 if <= 0) and discards partial bytes.
func (a *FrameAccumulator) SetFrameSize(frameSize int) {
	if frameSize <= 0 {
		frameSize = DefaultFrameSize
	}
	a.frameSize = frameSize
	a.Reset()
}

// Append adds incoming BLE audio bytes and returns zero or more complete frames.
func (a *FrameAccumulator) Append(chunk []byte) [][]byte {
	if len(chunk) == 0 {
		return nil
	}
	a.pending = append(a.pending, chunk...)
	if len(a.pending) < a.frameSize {
		return nil
	}

	count := len(a.pending) / a.frameSize
	frames := make([][]byte, 0, count)
	offset := 0
	for range count {
		frame := make([]byte, a.frameSize)
		copy(frame, a.pending[offset:offset+a.frameSize])
		frames = append(frames, frame)
		offset += a.frameSize
	}
	rem := len(a.pending) - offset
	copy(a.pending[:rem], a.pending[offset:])
	a.pending = a.pending[:rem]
	return frames
}

// PendingLen returns the number of incomplete trailing bytes currently buffered.
func (a *FrameAccumulator) PendingLen() int {
	return len(a.pending)
}

// Reset discards any incomplete partial frame bytes.
func (a *FrameAccumulator) Reset() {
	a.pending = a.pending[:0]
}

// PostprocessPCM applies the 3-point [1, 2, 1] >> 2 smoothing filter, optional gain in dB
// (clamped to [-24, +24]), and Int16 clamping.
func PostprocessPCM(input []int16, gainDB float64) []int16 {
	n := len(input)
	if n == 0 {
		return nil
	}

	out := make([]int16, n)
	if gainDB == 0.0 {
		if n >= 3 {
			out[0] = input[0]
			for i := 1; i < n-1; i++ {
				out[i] = int16((int(input[i-1]) + 2*int(input[i]) + int(input[i+1])) >> 2)
			}
			out[n-1] = input[n-1]
		} else {
			copy(out, input)
		}
		return out
	}

	safeGain := gainDB
	if safeGain < -24.0 {
		safeGain = -24.0
	} else if safeGain > 24.0 {
		safeGain = 24.0
	}
	gain := math.Pow(10.0, safeGain/20.0)

	for i := range n {
		var f int
		if n >= 3 && i > 0 && i < n-1 {
			f = (int(input[i-1]) + 2*int(input[i]) + int(input[i+1])) >> 2
		} else {
			f = int(input[i])
		}
		scaled := math.Round(float64(f) * gain)
		if scaled > 32767 {
			scaled = 32767
		} else if scaled < -32768 {
			scaled = -32768
		}
		out[i] = int16(scaled)
	}
	return out
}

// PCMStats holds normalized root-mean-square and peak amplitudes in [0, 1] for a PCM slice.
type PCMStats struct {
	RMS  float32
	Peak float32
}

const (
	voiceMinLevelLinear = 1e-6
	voiceMinDB          = -52.0
	voiceMaxDB          = -4.0
	voiceFloorDB        = -120.0
	voiceRMSWeight      = 0.70
	voicePeakWeight     = 0.30
	voicePerceptualPow  = 1.45
	voiceAttackCoeff    = 0.85
	voiceReleaseCoeff   = 0.55
)

// ComputePCMStats returns the normalized RMS and peak amplitude in [0, 1] in a single zero-alloc pass.
func ComputePCMStats(samples []int16) PCMStats {
	n := len(samples)
	if n == 0 {
		return PCMStats{}
	}
	var sumSq float64
	var peakAbs int32
	for _, s := range samples {
		v := int32(s)
		if v < 0 {
			v = -v
		}
		if v > peakAbs {
			peakAbs = v
		}
		norm := float64(s) / 32768.0
		sumSq += norm * norm
	}
	rms := math.Sqrt(sumSq / float64(n))
	if rms > 1.0 {
		rms = 1.0
	}
	peak := float64(peakAbs) / 32768.0
	if peak > 1.0 {
		peak = 1.0
	}
	return PCMStats{
		RMS:  float32(rms),
		Peak: float32(peak),
	}
}

// VoiceLevelDB returns the blended 70% RMS / 30% peak level in dBFS, clamped to [-120, 0].
func VoiceLevelDB(rms, peak float32) float32 {
	r := float64(rms)
	if math.IsNaN(r) || r < voiceMinLevelLinear {
		r = voiceMinLevelLinear
	} else if r > 1.0 {
		r = 1.0
	}
	p := float64(peak)
	if math.IsNaN(p) || p < voiceMinLevelLinear {
		p = voiceMinLevelLinear
	} else if p > 1.0 {
		p = 1.0
	}

	rmsDB := 20.0 * math.Log10(r)
	peakDB := 20.0 * math.Log10(p)
	blended := voiceRMSWeight*rmsDB + voicePeakWeight*peakDB
	if blended < voiceFloorDB {
		blended = voiceFloorDB
	} else if blended > 0.0 {
		blended = 0.0
	}
	return float32(blended)
}

// NormalizeVoiceLevel maps linear (rms, peak) into an Apple Voice Memos-grade perceptual level
// in [0, 1] using 0.70*rmsDB + 0.30*peakDB clamped over [-52, -4] dBFS and raised to pow 1.45.
func NormalizeVoiceLevel(rms, peak float32) float32 {
	blendedDB := float64(VoiceLevelDB(rms, peak))
	norm := (blendedDB - voiceMinDB) / (voiceMaxDB - voiceMinDB)
	if norm <= 0.0 {
		return 0
	}
	if norm >= 1.0 {
		return 1
	}
	level := math.Pow(norm, voicePerceptualPow)
	if level <= 0.0 {
		return 0
	}
	if level >= 1.0 {
		return 1
	}
	return float32(level)
}

// SmoothVoiceLevel applies an asymmetric attack/release envelope (0.85 attack / 0.55 release)
// clamped to [0, 1].
func SmoothVoiceLevel(prev, target float32) float32 {
	p := float64(prev)
	if math.IsNaN(p) || p < 0.0 {
		p = 0.0
	} else if p > 1.0 {
		p = 1.0
	}
	t := float64(target)
	if math.IsNaN(t) || t < 0.0 {
		t = 0.0
	} else if t > 1.0 {
		t = 1.0
	}

	var out float64
	if t >= p {
		out = voiceAttackCoeff*t + (1.0-voiceAttackCoeff)*p
	} else {
		out = voiceReleaseCoeff*t + (1.0-voiceReleaseCoeff)*p
	}
	if out <= 0.0 {
		return 0
	}
	if out >= 1.0 {
		return 1
	}
	return float32(out)
}

// ComputeRMS returns the normalized root-mean-square amplitude in [0, 1].
func ComputeRMS(samples []int16) float32 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, s := range samples {
		norm := float64(s) / 32768.0
		sum += norm * norm
	}
	rms := math.Sqrt(sum / float64(len(samples)))
	if rms > 1.0 {
		rms = 1.0
	}
	return float32(rms)
}

// Int16ToLEBytes encodes 16-bit signed PCM samples into little-endian bytes.
func Int16ToLEBytes(samples []int16) []byte {
	if len(samples) == 0 {
		return nil
	}
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

// LEBytesToInt16 decodes little-endian 16-bit signed PCM bytes into int16 samples.
func LEBytesToInt16(data []byte) []int16 {
	n := len(data) / 2
	if n == 0 {
		return nil
	}
	out := make([]int16, n)
	for i := range n {
		out[i] = int16(binary.LittleEndian.Uint16(data[i*2 : i*2+2]))
	}
	return out
}

// GenerateTestTone440Hz generates a 1.0-second 440 Hz sine wave at 16 kHz mono with 0.15 amplitude.
func GenerateTestTone440Hz() []int16 {
	const (
		freq      = 440.0
		amplitude = 0.15
		samples   = SampleRate16k
	)
	out := make([]int16, samples)
	scale := amplitude * 32767.0
	twoPiF := 2.0 * math.Pi * freq / float64(SampleRate16k)
	for i := range samples {
		v := math.Sin(twoPiF * float64(i))
		out[i] = int16(math.Round(v * scale))
	}
	return out
}
