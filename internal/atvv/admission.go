package atvv

import "strings"

// AdmissionReason explains why a discovered peripheral was accepted or rejected.
type AdmissionReason string

const (
	AdmitSavedTarget       AdmissionReason = "saved_target"
	AdmitKnownDevice       AdmissionReason = "known_device"
	AdmitXiaomiName        AdmissionReason = "xiaomi_name"
	RejectForeignProduct   AdmissionReason = "foreign_product"
	RejectTargetMismatch   AdmissionReason = "target_mismatch"
	RejectUnrecognizedName AdmissionReason = "unrecognized_name"
	RejectUnnamed          AdmissionReason = "unnamed"
)

// AdmissionInput contains all discovery metadata evaluated by AdmissionDecide.
type AdmissionInput struct {
	DeviceID       string
	AdvertisedName string
	PeripheralName string
	TargetID       string
	KnownIDs       map[string]bool
	ServiceUUIDs   []string
}

// AdmissionResult is the outcome of the 4-step Xiaomi ATVV admission policy.
type AdmissionResult struct {
	Accepted       bool            `json:"accepted"`
	Reason         AdmissionReason `json:"reason"`
	ForeignProduct bool            `json:"foreign_product"`
}

var foreignATVVNames = map[string]struct{}{
	"chromecast":        {},
	"chromecast remote": {},
	"chromecast 遥控器":    {},
	"remote g10":        {},
	"remoteg10":         {},
	"g10":               {},
}

var xiaomiWhitelistNames = map[string]struct{}{
	"mi rc":                        {},
	"xiaomi bluetooth remote 2":    {},
	"xiaomi bluetooth remote 2 pro": {},
	"小米蓝牙语音遥控器":                    {},
	"小米蓝牙遥控器2":                     {},
	"小米蓝牙遥控器2 pro":                 {},
	"arn9":                         {},
}

// NormalizeDeviceName trims, lowercases, replaces '_' and '-' with spaces, and collapses whitespace.
func NormalizeDeviceName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	replacer := strings.NewReplacer("_", " ", "-", " ")
	s = replacer.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// IsForeignATVVProduct reports whether name matches a known non-Xiaomi ATVV product (e.g., Chromecast G10).
func IsForeignATVVProduct(name string) bool {
	norm := NormalizeDeviceName(name)
	if norm == "" {
		return false
	}
	_, ok := foreignATVVNames[norm]
	return ok
}

// IsXiaomiWhitelistedName reports whether name matches the Xiaomi Bluetooth voice remote whitelist.
func IsXiaomiWhitelistedName(name string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return false
	}
	if _, ok := xiaomiWhitelistNames[trimmed]; ok {
		return true
	}
	norm := strings.Join(strings.Fields(trimmed), " ")
	_, ok := xiaomiWhitelistNames[norm]
	return ok
}

// AdmissionDecide applies the strict 4-step Xiaomi ATVV discovery admission policy:
//  1. Reject foreign ATVV products first (overrides even saved UUIDs).
//  2. Match saved target UUID or known device UUID.
//  3. Match Xiaomi advertised/peripheral name whitelist.
//  4. Reject unnamed or unrecognized devices even if advertising ServiceATVV.
func AdmissionDecide(in AdmissionInput) AdmissionResult {
	// Step 1: Reject foreign ATVV products first.
	if IsForeignATVVProduct(in.AdvertisedName) || IsForeignATVVProduct(in.PeripheralName) {
		return AdmissionResult{
			Accepted:       false,
			Reason:         RejectForeignProduct,
			ForeignProduct: true,
		}
	}

	// Step 2: Saved target / known UUID match.
	if target := strings.TrimSpace(in.TargetID); target != "" {
		if strings.EqualFold(strings.TrimSpace(in.DeviceID), target) {
			return AdmissionResult{Accepted: true, Reason: AdmitSavedTarget}
		}
		return AdmissionResult{Accepted: false, Reason: RejectTargetMismatch}
	}

	if hasKnownID(in.KnownIDs, in.DeviceID) {
		return AdmissionResult{Accepted: true, Reason: AdmitKnownDevice}
	}

	// Step 3: Xiaomi name whitelist (advertisedName takes precedence over peripheralName).
	effectiveName := strings.TrimSpace(in.AdvertisedName)
	if effectiveName == "" {
		effectiveName = strings.TrimSpace(in.PeripheralName)
	}
	if IsXiaomiWhitelistedName(effectiveName) {
		return AdmissionResult{Accepted: true, Reason: AdmitXiaomiName}
	}

	// Step 4: Strict reject on unnamed / unrecognized devices even if advertising AB5E0001.
	if effectiveName == "" {
		return AdmissionResult{Accepted: false, Reason: RejectUnnamed}
	}
	return AdmissionResult{Accepted: false, Reason: RejectUnrecognizedName}
}

// ShouldInspectScanAdvertisement is the cheap pre-filter for active BLE scan callbacks.
// It returns true if the peripheral is a saved/known ID, advertises ATVV, matches the Xiaomi
// name whitelist, or matches a known foreign product (so the caller can record its rejection).
func ShouldInspectScanAdvertisement(in AdmissionInput) bool {
	if target := strings.TrimSpace(in.TargetID); target != "" && strings.EqualFold(strings.TrimSpace(in.DeviceID), target) {
		return true
	}
	if hasKnownID(in.KnownIDs, in.DeviceID) {
		return true
	}
	for _, svc := range in.ServiceUUIDs {
		if EqualUUID(svc, ServiceATVV) {
			return true
		}
	}
	if IsXiaomiWhitelistedName(in.AdvertisedName) || IsXiaomiWhitelistedName(in.PeripheralName) {
		return true
	}
	if IsForeignATVVProduct(in.AdvertisedName) || IsForeignATVVProduct(in.PeripheralName) {
		return true
	}
	return false
}

func hasKnownID(known map[string]bool, id string) bool {
	if len(known) == 0 || strings.TrimSpace(id) == "" {
		return false
	}
	if known[id] {
		return true
	}
	for k, v := range known {
		if v && strings.EqualFold(k, id) {
			return true
		}
	}
	return false
}
