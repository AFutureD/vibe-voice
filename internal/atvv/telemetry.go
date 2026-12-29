package atvv

import "strings"

// PowerState represents the battery charging/power state reported by GATT 2BED.
type PowerState string

const (
	PowerUnknown       PowerState = "unknown"
	PowerOnBattery     PowerState = "on_battery"
	PowerExternalPower PowerState = "external_power"
	PowerCharging      PowerState = "charging"
)

// RemoteModel identifies the Xiaomi remote hardware revision from DIS Model Number (2A24).
type RemoteModel string

const (
	ModelUnknown RemoteModel = "Unknown"
	ModelRC001   RemoteModel = "RC001"
	ModelRC003   RemoteModel = "RC003"
)

// ParseBatteryLevel decodes a GATT Battery Level (2A19) payload and clamps it to 0..100.
func ParseBatteryLevel(data []byte) (int, bool) {
	if len(data) < 1 {
		return 0, false
	}
	level := int(data[0])
	if level < 0 {
		level = 0
	}
	if level > 100 {
		level = 100
	}
	return level, true
}

// ParseBatteryLevelStatus decodes the GATT Battery Level Status (2BED) power state bitfield.
//
// Layout (requires >= 3 bytes):
//   - powerState = uint16(data[1]) | (uint16(data[2]) << 8)
//   - bit 0 (0x0001): batteryPresent (if 0 -> unknown)
//   - bits 1..2: wiredExternalPower (1 = connected)
//   - bits 3..4: wirelessExternalPower (1 = connected)
//   - bits 5..6: chargeState (1 = charging)
func ParseBatteryLevelStatus(data []byte) PowerState {
	if len(data) < 3 {
		return PowerUnknown
	}
	powerState := uint16(data[1]) | (uint16(data[2]) << 8)
	batteryPresent := (powerState & 0x0001) != 0
	if !batteryPresent {
		return PowerUnknown
	}

	wired := (powerState >> 1) & 0x03
	wireless := (powerState >> 3) & 0x03
	chargeState := (powerState >> 5) & 0x03

	if chargeState == 1 {
		return PowerCharging
	}
	if wired == 1 || wireless == 1 {
		return PowerExternalPower
	}
	if wired == 0 && wireless == 0 {
		return PowerOnBattery
	}
	return PowerUnknown
}

// IdentifyModel inspects a DIS Model Number string (2A24) and returns the recognized
// Xiaomi remote model along with whether the firmware uses low-nibble-first ADPCM (ARN9).
func IdentifyModel(modelStr string) (model RemoteModel, lowNibbleFirst bool) {
	upper := strings.ToUpper(strings.TrimSpace(modelStr))
	lowNibbleFirst = strings.Contains(upper, "ARN9")
	switch {
	case strings.Contains(upper, "RC003"):
		return ModelRC003, lowNibbleFirst
	case strings.Contains(upper, "RC001"):
		return ModelRC001, lowNibbleFirst
	default:
		return ModelUnknown, lowNibbleFirst
	}
}
