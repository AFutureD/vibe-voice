package uiapp

import (
	"fmt"
	"strings"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/modules/ble"
)

// effectiveLang resolves "system", "zh-Hans", or "en" into "zh-Hans" or "en".
func effectiveLang(settingLang, systemLocale string) string {
	switch settingLang {
	case "zh-Hans":
		return "zh-Hans"
	case "en":
		return "en"
	default:
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(systemLocale)), "zh") {
			return "zh-Hans"
		}
		return "en"
	}
}

// tr picks the English or Simplified Chinese string for lang.
func tr(lang, en, zh string) string {
	if lang == "zh-Hans" {
		return zh
	}
	return en
}

func formatPhase(lang string, p bridge.LifecyclePhase) string {
	switch p {
	case bridge.PhaseReady:
		return tr(lang, "Connected", "已连接")
	case bridge.PhaseScanning:
		return tr(lang, "Scanning", "扫描中")
	case bridge.PhaseConnecting:
		return tr(lang, "Connecting", "连接中")
	case bridge.PhaseDiscovering:
		return tr(lang, "Discovering GATT", "发现服务")
	case bridge.PhaseAwaitingCaps:
		return tr(lang, "ATVV Handshake", "ATVV 握手中")
	case bridge.PhaseWaitingReconnect:
		return tr(lang, "Reconnecting", "等待重连")
	case bridge.PhaseBluetoothUnavailable:
		return tr(lang, "Bluetooth Unavailable", "蓝牙不可用")
	default:
		return tr(lang, "Disconnected", "未连接")
	}
}

func formatStatusMessage(lang string, snap bridge.Snapshot) string {
	msg := strings.TrimSpace(snap.StatusMessage)
	if lang != "zh-Hans" {
		if msg != "" {
			return msg
		}
		return formatPhase(lang, snap.Phase)
	}

	switch msg {
	case "Ready":
		return "就绪"
	case "Voice streaming...":
		return "正在传输语音..."
	case "Scanning for Xiaomi remotes...":
		return "正在扫描小米遥控器..."
	case "Scan stopped":
		return "扫描已停止"
	case "Scan complete":
		return "扫描完成"
	case "Scan window elapsed without finding remote":
		return "扫描结束，未发现遥控器"
	case "Connecting to remote...", "Connecting to Xiaomi remote...":
		return "正在连接小米遥控器..."
	case "Discovering ATVV services...":
		return "正在发现 ATVV 服务..."
	case "Negotiating ATVV capabilities...":
		return "正在协商 ATVV 语音能力..."
	case "Disconnected":
		return "已断开连接"
	case "Stopped":
		return "已停止"
	case "Bluetooth is unavailable", "Bluetooth manager unavailable":
		return "蓝牙不可用"
	case "Searching for Xiaomi remote...", "Bluetooth ready, searching for remote...":
		return "正在搜索小米遥控器..."
	case "Auto-reconnect paused (recovery budget exhausted)":
		return "自动重连已暂停（已达重连次数上限）"
	}

	if strings.HasPrefix(msg, "Reconnecting in ") {
		dur := strings.TrimSuffix(strings.TrimPrefix(msg, "Reconnecting in "), "...")
		return fmt.Sprintf("将在 %s 后重连...", dur)
	}
	if strings.HasPrefix(msg, "Bluetooth ") {
		return fmt.Sprintf("蓝牙状态：%s", formatAdapterState(lang, snap.AdapterState))
	}

	switch snap.Phase {
	case bridge.PhaseReady:
		return "就绪"
	case bridge.PhaseScanning:
		return "正在扫描小米遥控器..."
	case bridge.PhaseConnecting:
		return "正在连接小米遥控器..."
	case bridge.PhaseDiscovering:
		return "正在发现 ATVV 服务..."
	case bridge.PhaseAwaitingCaps:
		return "正在协商 ATVV 语音能力..."
	case bridge.PhaseWaitingReconnect:
		return "等待自动重连..."
	case bridge.PhaseBluetoothUnavailable:
		return "蓝牙不可用"
	default:
		if msg != "" {
			return msg
		}
		return formatPhase(lang, snap.Phase)
	}
}

func formatDiscoverySource(lang, source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "cached":
		return tr(lang, "cached", "已缓存")
	case "connected":
		return tr(lang, "connected", "系统已连接")
	case "scan":
		return tr(lang, "scan", "扫描发现")
	default:
		return source
	}
}

func formatAdapterState(lang string, st ble.AdapterState) string {
	switch st {
	case ble.AdapterPoweredOn:
		return tr(lang, "Powered On", "已开启")
	case ble.AdapterPoweredOff:
		return tr(lang, "Powered Off", "蓝牙已关闭")
	case ble.AdapterUnauthorized:
		return tr(lang, "Unauthorized", "未授权")
	case ble.AdapterUnsupported:
		return tr(lang, "Unsupported", "不支持")
	case ble.AdapterResetting:
		return tr(lang, "Resetting", "重置中")
	default:
		return tr(lang, "Unknown", "未知")
	}
}

func formatModel(lang string, model atvv.RemoteModel, lowNibble bool) string {
	_ = lang
	var base string
	switch model {
	case atvv.ModelRC001:
		base = "RC001"
	case atvv.ModelRC003:
		base = "RC003"
	default:
		if lowNibble {
			return "ARN9"
		}
		return "ATVV"
	}
	if lowNibble {
		return base + " · ARN9"
	}
	return base
}

func formatPowerState(lang string, ps atvv.PowerState) string {
	switch ps {
	case atvv.PowerCharging:
		return tr(lang, "Charging", "充电中")
	case atvv.PowerExternalPower:
		return tr(lang, "External Power", "外接电源")
	case atvv.PowerOnBattery:
		return tr(lang, "On Battery", "电池供电")
	default:
		return tr(lang, "Battery", "电池")
	}
}

func formatAdmission(lang string, adm atvv.AdmissionResult) string {
	if adm.ForeignProduct || adm.Reason == atvv.RejectForeignProduct {
		return tr(lang, "Foreign Rejected", "非小米已拒")
	}
	if adm.Accepted {
		if adm.Reason == atvv.AdmitSavedTarget || adm.Reason == atvv.AdmitKnownDevice {
			return tr(lang, "Saved", "已保存")
		}
		return tr(lang, "Accepted", "已接受")
	}
	return tr(lang, "Ignored", "已忽略")
}

func formatStopReason(lang, reason string) string {
	switch reason {
	case "":
		return tr(lang, "None", "无")
	case "remote_release":
		return tr(lang, "Remote Release", "松开语音键")
	case "remote_timeout":
		return tr(lang, "60s Hardware Timeout", "60 秒硬件超时")
	case "host_close":
		return tr(lang, "Closed by Host", "主机主动关闭")
	case "disconnected":
		return tr(lang, "Disconnected", "连接断开")
	default:
		return reason
	}
}

func formatButtonName(lang string, btn atvv.RemoteButton) string {
	switch btn {
	case atvv.ButtonPower:
		return tr(lang, "Power", "电源键")
	case atvv.ButtonUp:
		return tr(lang, "Up", "方向上")
	case atvv.ButtonDown:
		return tr(lang, "Down", "方向下")
	case atvv.ButtonLeft:
		return tr(lang, "Left", "方向左")
	case atvv.ButtonRight:
		return tr(lang, "Right", "方向右")
	case atvv.ButtonOK:
		return tr(lang, "OK", "确认键")
	case atvv.ButtonBack:
		return tr(lang, "Back", "返回键")
	case atvv.ButtonHome:
		return tr(lang, "Home", "主页键")
	case atvv.ButtonMenu:
		return tr(lang, "Menu", "菜单键")
	case atvv.ButtonTV:
		return tr(lang, "TV", "TV 键")
	case atvv.ButtonVolUp:
		return tr(lang, "Volume +", "音量加")
	case atvv.ButtonVolDown:
		return tr(lang, "Volume −", "音量减")
	case atvv.ButtonVoice:
		return tr(lang, "Voice", "语音键")
	default:
		return string(btn)
	}
}

func formatButtonShort(lang string, btn atvv.RemoteButton) string {
	switch btn {
	case atvv.ButtonPower:
		return tr(lang, "PWR", "电源")
	case atvv.ButtonUp:
		return "▲"
	case atvv.ButtonDown:
		return "▼"
	case atvv.ButtonLeft:
		return "◀"
	case atvv.ButtonRight:
		return "▶"
	case atvv.ButtonOK:
		return "OK"
	case atvv.ButtonBack:
		return tr(lang, "Back", "返回")
	case atvv.ButtonHome:
		return tr(lang, "Home", "主页")
	case atvv.ButtonMenu:
		return tr(lang, "Menu", "菜单")
	case atvv.ButtonTV:
		return "TV"
	case atvv.ButtonVolUp:
		return "Vol+"
	case atvv.ButtonVolDown:
		return "Vol−"
	case atvv.ButtonVoice:
		return tr(lang, "Voice", "语音")
	default:
		return string(btn)
	}
}

func formatHoldMode(lang string, mode atvv.HoldMode) string {
	switch mode {
	case atvv.HoldOnce:
		return tr(lang, "Once", "单次触发")
	case atvv.HoldRepeatSingle:
		return tr(lang, "Repeat Single", "连发单击")
	case atvv.HoldRepeatLong:
		return tr(lang, "Repeat Long", "连发长按")
	case atvv.HoldSingleHold:
		return tr(lang, "Single Hold", "单击按住")
	case atvv.HoldLongHold:
		return tr(lang, "Long Hold", "长按按住")
	default:
		return string(mode)
	}
}

func formatHoldModeShort(lang string, mode atvv.HoldMode) string {
	switch mode {
	case atvv.HoldOnce:
		return tr(lang, "Once", "单次")
	case atvv.HoldRepeatSingle:
		return tr(lang, "Repeat", "连发")
	case atvv.HoldRepeatLong:
		return tr(lang, "Repeat Long", "长按连发")
	case atvv.HoldSingleHold:
		return tr(lang, "Hold", "按住")
	case atvv.HoldLongHold:
		return tr(lang, "Long Hold", "长按按住")
	default:
		return string(mode)
	}
}

func formatPresetLabel(lang, presetID string) string {
	if presetID == "" || presetID == "none" {
		return tr(lang, "Disabled", "禁用")
	}
	if p, ok := store.FindActionPreset(presetID); ok {
		if lang == "zh-Hans" {
			return p.LabelZH
		}
		return p.LabelEN
	}
	return presetID
}

func formatPresetBadge(presetID string) string {
	if presetID == "" || presetID == "none" {
		return "—"
	}
	if p, ok := store.FindActionPreset(presetID); ok {
		return p.Badge
	}
	return presetID
}

// formatKeycapBadge returns a crisp monochrome macOS keycap glyph (avoiding color emoji inside Menlo keycaps).
func formatKeycapBadge(presetID string) string {
	switch presetID {
	case "volume_up":
		return "Vol+"
	case "volume_down":
		return "Vol−"
	case "volume_mute":
		return "Mute"
	case "play_pause":
		return "▶︎‖"
	case "next_track":
		return "»"
	case "prev_track":
		return "«"
	case "mouse_up":
		return "M↑"
	case "mouse_down":
		return "M↓"
	case "mouse_left":
		return "M←"
	case "mouse_right":
		return "M→"
	case "mouse_click":
		return "Click"
	default:
		return formatPresetBadge(presetID)
	}
}

func formatCategory(lang, cat string) string {
	switch cat {
	case "all":
		return tr(lang, "All", "全部")
	case store.CategoryBasic:
		return tr(lang, "Basic Keys", "基础按键")
	case store.CategoryNavigation:
		return tr(lang, "Navigation & Scroll", "导航与滚动")
	case store.CategorySystemMedia:
		return tr(lang, "System & Media", "系统与媒体")
	case store.CategoryMouse:
		return tr(lang, "Mouse", "鼠标控制")
	default:
		return cat
	}
}

func formatVoiceKeyMode(lang, mode string) string {
	switch mode {
	case "fn":
		return tr(lang, "Fn / Globe", "Fn / 地球键")
	case "left_command":
		return tr(lang, "Left ⌘", "左 ⌘ Command")
	case "right_command":
		return tr(lang, "Right ⌘", "右 ⌘ Command")
	case "left_option":
		return tr(lang, "Left ⌥", "左 ⌥ Option")
	case "right_option":
		return tr(lang, "Right ⌥", "右 ⌥ Option")
	default:
		return mode
	}
}

func isPermissionGranted(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "granted")
}

func formatMappingPermissionSummary(lang string, missInput, missAX bool) string {
	switch {
	case missInput && missAX:
		return tr(lang,
			"Missing: Input Monitoring, Accessibility",
			"缺少权限：输入监控、辅助功能",
		)
	case missInput:
		return tr(lang,
			"Missing: Input Monitoring",
			"缺少权限：输入监控",
		)
	case missAX:
		return tr(lang,
			"Missing: Accessibility",
			"缺少权限：辅助功能",
		)
	default:
		return ""
	}
}

func formatPermission(lang, status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "granted":
		return tr(lang, "Granted", "已授权")
	case "denied":
		return tr(lang, "Denied", "已拒绝")
	case "not_determined":
		return tr(lang, "Not Determined", "尚未授权")
	case "restricted":
		return tr(lang, "Restricted", "受限制")
	default:
		return tr(lang, "Unknown", "未知")
	}
}

func formatDuration(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	if sec < 60 {
		return fmt.Sprintf("%.1fs", sec)
	}
	total := int(sec + 0.5)
	h := total / 3600
	m := (total % 3600) / 60
	rem := total % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm", h, m)
	}
	return fmt.Sprintf("%dm %02ds", m, rem)
}

func formatBytes(n int64) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func shortDeviceID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 12 {
		return id
	}
	return "…" + id[len(id)-8:]
}
