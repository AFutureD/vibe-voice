// Package atvv implements the Android TV Voice (ATVV) BLE protocol,
// Xiaomi remote telemetry & admission rules, IMA-ADPCM decoding,
// PCM post-processing, and raw HID report/gesture parsing.
package atvv

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// GATT Service and Characteristic UUIDs used by Xiaomi RC001 / RC003 remotes.
const (
	ServiceATVV  = "AB5E0001-5A21-4F05-BC7D-AF01F617B664"
	CharTransmit = "AB5E0002-5A21-4F05-BC7D-AF01F617B664"
	CharAudio    = "AB5E0003-5A21-4F05-BC7D-AF01F617B664"
	CharControl  = "AB5E0004-5A21-4F05-BC7D-AF01F617B664"

	ServiceBattery         = "180F"
	CharBatteryLevel       = "2A19"
	CharBatteryLevelStatus = "2BED"

	ServiceDeviceInfo = "180A"
	CharModelNumber   = "2A24"

	XiaomiVendorID  = 0x2717
	XiaomiProductID = 0x32B8
)

// ATVV Host -> Remote command opcodes (written to CharTransmit).
const (
	OpcodeGetCaps   byte = 0x0A
	OpcodeMicOpen   byte = 0x0C
	OpcodeMicClose  byte = 0x0D
	OpcodeMicExtend byte = 0x0E
)

// ATVV Remote -> Host control opcodes (notified on CharControl).
const (
	ControlOpcodeAudioStop  byte = 0x00
	ControlOpcodeAudioStart byte = 0x04
	ControlOpcodeMicOpenReq byte = 0x08
	ControlOpcodeAudioSync  byte = 0x0A
	ControlOpcodeCapsResp   byte = 0x0B
)

// ATVV audio codec bitmask / identifiers and framing constants.
const (
	CodecADPCM8k     byte = 0x01
	CodecADPCM16k    byte = 0x02
	DefaultFrameSize      = 120
	SampleRate8k          = 8000
	SampleRate16k         = 16000
)

// Capabilities describes the negotiated ATVV capabilities reported by CAPS_RESP.
type Capabilities struct {
	Version       uint16 `json:"version"`
	Codecs        byte   `json:"codecs"`
	Interaction   byte   `json:"interaction"`
	FrameSize     int    `json:"frame_size"`
	SelectedCodec byte   `json:"selected_codec"`
	SampleRate    int    `json:"sample_rate"`
}

// Is16kHz reports whether the remote supports and selected the required 16 kHz IMA-ADPCM codec.
func (c Capabilities) Is16kHz() bool {
	return c.SelectedCodec == CodecADPCM16k && c.SampleRate == SampleRate16k
}

// ControlKind classifies a parsed ATVV control notification.
type ControlKind string

const (
	ControlCapsResp   ControlKind = "caps_resp"
	ControlMicOpenReq ControlKind = "mic_open_req"
	ControlAudioStart ControlKind = "audio_start"
	ControlAudioStop  ControlKind = "audio_stop"
	ControlAudioSync  ControlKind = "audio_sync"
)

// ControlEvent represents a decoded ATVV notification from CharControl.
type ControlEvent struct {
	Kind   ControlKind
	Opcode byte

	// Populated when Kind == ControlCapsResp.
	Capabilities *Capabilities

	// Populated when Kind == ControlAudioStart.
	HasCodec    bool
	Interaction byte
	Codec       byte
	SessionID   byte

	// Populated when Kind == ControlAudioStop.
	StopCode      byte
	RemoteTimeout bool

	// Populated when Kind == ControlAudioSync.
	Predictor int
	StepIndex int
}

// BuildGetCaps builds the ATVV GET_CAPS command requesting v1.0, 8k+16k codecs, and interaction 0x03.
func BuildGetCaps() []byte {
	return []byte{OpcodeGetCaps, 0x01, 0x00, 0x00, 0x03, 0x03}
}

// BuildMicOpen builds the ATVV MIC_OPEN command for the negotiated protocol version and codec.
func BuildMicOpen(version uint16, codec byte) []byte {
	if version >= 0x0100 {
		return []byte{OpcodeMicOpen, 0x00}
	}
	if codec == 0 {
		codec = CodecADPCM16k
	}
	return []byte{OpcodeMicOpen, 0x00, codec}
}

// BuildMicClose builds the ATVV MIC_CLOSE command for the negotiated protocol version and session ID.
func BuildMicClose(version uint16, sessionID byte) []byte {
	if version >= 0x0100 {
		return []byte{OpcodeMicClose, sessionID}
	}
	return []byte{OpcodeMicClose}
}

// BuildMicExtend builds the ATVV MIC_EXTEND command (supported on v1.0+; returns nil for pre-1.0).
func BuildMicExtend(version uint16, sessionID byte) []byte {
	if version >= 0x0100 {
		return []byte{OpcodeMicExtend, sessionID}
	}
	return nil
}

// ParseCapsResp parses an ATVV CAPS_RESP (0x0B) control notification.
func ParseCapsResp(data []byte) (Capabilities, error) {
	if len(data) < 7 {
		return Capabilities{}, fmt.Errorf("atvv: CAPS_RESP too short (%d bytes)", len(data))
	}
	if data[0] != ControlOpcodeCapsResp {
		return Capabilities{}, fmt.Errorf("atvv: unexpected CAPS_RESP opcode 0x%02X", data[0])
	}

	version := binary.BigEndian.Uint16(data[1:3])
	var codecs byte
	var interaction byte

	if version >= 0x0100 {
		codecs = data[3]
		interaction = data[4]
		if codecs == 0 && len(data) >= 9 && (data[4]&0x03) != 0 {
			codecs = data[4]
			interaction = 0x03
		}
	} else {
		if len(data) < 9 {
			return Capabilities{}, fmt.Errorf("atvv: pre-1.0 CAPS_RESP requires at least 9 bytes, got %d", len(data))
		}
		codecs = data[4]
		interaction = 0
	}

	frameSize := int(binary.BigEndian.Uint16(data[5:7]))
	if frameSize == 0 {
		frameSize = DefaultFrameSize
	}

	selectedCodec := CodecADPCM8k
	sampleRate := SampleRate8k
	if (codecs & CodecADPCM16k) != 0 {
		selectedCodec = CodecADPCM16k
		sampleRate = SampleRate16k
	}

	return Capabilities{
		Version:       version,
		Codecs:        codecs,
		Interaction:   interaction,
		FrameSize:     frameSize,
		SelectedCodec: selectedCodec,
		SampleRate:    sampleRate,
	}, nil
}

// ParseControlPacket decodes an ATVV notification received on CharControl (AB5E0004).
func ParseControlPacket(data []byte) (ControlEvent, error) {
	if len(data) == 0 {
		return ControlEvent{}, errors.New("atvv: empty control packet")
	}

	opcode := data[0]
	switch opcode {
	case ControlOpcodeCapsResp:
		caps, err := ParseCapsResp(data)
		if err != nil {
			return ControlEvent{}, err
		}
		return ControlEvent{
			Kind:         ControlCapsResp,
			Opcode:       opcode,
			Capabilities: &caps,
		}, nil

	case ControlOpcodeMicOpenReq:
		return ControlEvent{
			Kind:   ControlMicOpenReq,
			Opcode: opcode,
		}, nil

	case ControlOpcodeAudioStart:
		ev := ControlEvent{
			Kind:   ControlAudioStart,
			Opcode: opcode,
		}
		if len(data) >= 3 {
			ev.HasCodec = true
			ev.Interaction = data[1]
			ev.Codec = data[2]
		}
		if len(data) >= 4 {
			ev.SessionID = data[3]
		}
		return ev, nil

	case ControlOpcodeAudioStop:
		ev := ControlEvent{
			Kind:   ControlAudioStop,
			Opcode: opcode,
		}
		if len(data) >= 2 {
			ev.StopCode = data[1]
			ev.RemoteTimeout = data[1] == 0x08
		}
		return ev, nil

	case ControlOpcodeAudioSync:
		if len(data) < 7 {
			return ControlEvent{}, fmt.Errorf("atvv: AUDIO_SYNC too short (%d bytes)", len(data))
		}
		predBits := binary.BigEndian.Uint16(data[4:6])
		return ControlEvent{
			Kind:      ControlAudioSync,
			Opcode:    opcode,
			Predictor: int(int16(predBits)),
			StepIndex: int(data[6]),
		}, nil

	default:
		return ControlEvent{}, fmt.Errorf("atvv: unknown control opcode 0x%02X", opcode)
	}
}

const bluetoothBaseUUIDSuffix = "-0000-1000-8000-00805F9B34FB"

// EqualUUID compares two BLE UUID strings case-insensitively, normalizing
// 16-bit/32-bit Bluetooth SIG short UUIDs against their full 128-bit forms.
func EqualUUID(a, b string) bool {
	return normalizeUUID(a) == normalizeUUID(b)
}

func normalizeUUID(u string) string {
	s := strings.ToUpper(strings.TrimSpace(u))
	if len(s) == 4 {
		return "0000" + s + bluetoothBaseUUIDSuffix
	}
	if len(s) == 8 && !strings.Contains(s, "-") {
		return s + bluetoothBaseUUIDSuffix
	}
	return s
}
