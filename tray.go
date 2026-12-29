package main

import (
	"bytes"
	"fmt"
	"image/color"
	"image/png"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/modules/macos"
)

const trayIconPixelSize = 36 // 18pt × 2x Retina for macOS menu bar

// Crisp monochrome template SVGs (24×24 viewBox) for the macOS status bar item and menu status row.
var (
	trayDisconnectedSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9 5a3 3 0 0 1 6 0v5a3 3 0 0 1-.4 1.5"/><path d="M9 9.5V11a3 3 0 0 0 4.6 2.5"/><path d="M5 10v1a7 7 0 0 0 11.4 5.4"/><path d="M19 10v1a7 7 0 0 1-.6 2.8"/><line x1="12" y1="18" x2="12" y2="21"/><line x1="8.5" y1="21" x2="15.5" y2="21"/><line x1="3" y1="3" x2="21" y2="21"/></svg>`))

	trayConnectedSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="2.5" width="6" height="11" rx="3"/><path d="M5.5 10.5v.5a6.5 6.5 0 0 0 13 0v-.5"/><line x1="12" y1="17.5" x2="12" y2="21"/><line x1="8.5" y1="21" x2="15.5" y2="21"/></svg>`))

	trayStreamingSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="2.5" width="6" height="11" rx="3" fill="currentColor"/><path d="M6 10.5v.5a6 6 0 0 0 12 0v-.5"/><line x1="12" y1="17" x2="12" y2="21"/><line x1="8.5" y1="21" x2="15.5" y2="21"/><path d="M3.2 7.5a5 5 0 0 0 0 6"/><path d="M20.8 7.5a5 5 0 0 1 0 6"/></svg>`))
)

type trayIconState int

const (
	trayIconDisconnected trayIconState = iota
	trayIconConnected
	trayIconStreaming
)

type trayIconAssets struct {
	disconnectedPNG  []byte
	connectedPNG     []byte
	streamingPNG     []byte
	disconnectedMenu *mygo.MenuIcon
	connectedMenu    *mygo.MenuIcon
	streamingMenu    *mygo.MenuIcon
}

func buildTrayIconAssets() (trayIconAssets, error) {
	discPNG, err := svgToTemplatePNG(trayDisconnectedSVG, trayIconPixelSize)
	if err != nil {
		return trayIconAssets{}, fmt.Errorf("render disconnected tray icon: %w", err)
	}
	connPNG, err := svgToTemplatePNG(trayConnectedSVG, trayIconPixelSize)
	if err != nil {
		return trayIconAssets{}, fmt.Errorf("render connected tray icon: %w", err)
	}
	streamPNG, err := svgToTemplatePNG(trayStreamingSVG, trayIconPixelSize)
	if err != nil {
		return trayIconAssets{}, fmt.Errorf("render streaming tray icon: %w", err)
	}

	discMenu, err := mygo.NewMenuIconSVG(trayDisconnectedSVG, true)
	if err != nil {
		return trayIconAssets{}, fmt.Errorf("build disconnected menu icon: %w", err)
	}
	connMenu, err := mygo.NewMenuIconSVG(trayConnectedSVG, true)
	if err != nil {
		return trayIconAssets{}, fmt.Errorf("build connected menu icon: %w", err)
	}
	streamMenu, err := mygo.NewMenuIconSVG(trayStreamingSVG, true)
	if err != nil {
		return trayIconAssets{}, fmt.Errorf("build streaming menu icon: %w", err)
	}

	return trayIconAssets{
		disconnectedPNG:  discPNG,
		connectedPNG:     connPNG,
		streamingPNG:     streamPNG,
		disconnectedMenu: discMenu,
		connectedMenu:    connMenu,
		streamingMenu:    streamMenu,
	}, nil
}

func svgToTemplatePNG(svg *ui.SVG, size int) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, svg.Image(size, size, color.Black)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (a trayIconAssets) statusBarPNG(state trayIconState) []byte {
	switch state {
	case trayIconStreaming:
		return a.streamingPNG
	case trayIconConnected:
		return a.connectedPNG
	default:
		return a.disconnectedPNG
	}
}

func (a trayIconAssets) menuIcon(state trayIconState) *mygo.MenuIcon {
	switch state {
	case trayIconStreaming:
		return a.streamingMenu
	case trayIconConnected:
		return a.connectedMenu
	default:
		return a.disconnectedMenu
	}
}

// traySignature holds ONLY the Snapshot fields that affect the tray icon, tooltip, or menu.
// High-frequency RMS/waveform telemetry is intentionally excluded so NSMenu is never rebuilt at 60Hz.
type traySignature struct {
	Phase                bridge.LifecyclePhase
	DeviceName           string
	Model                atvv.RemoteModel
	BatteryLevel         int
	PowerState           atvv.PowerState
	VoiceStreaming       bool
	VoiceWarning         string
	OutputDeviceName     string
	OutputVolumePercent  int
	CustomMappingEnabled bool
	HIDActive            bool
	Permissions          macos.PermissionStatus
	Language             string
	AvailableVersion     string
}

// trayMenuLabels holds the formatted bilingual strings rendered into the tray dropdown menu.
type trayMenuLabels struct {
	OpenWindow    string
	Status        string
	Battery       string // empty when disconnected or battery level is unknown
	AudioOutput   string
	ButtonMapping string
	Reconnect     string
	Scan          string
	CheckUpdates  string
	Quit          string
	ToolTip       string
}

// effectiveTrayLang resolves "system", "zh-Hans", or "en" into "zh-Hans" or "en".
func effectiveTrayLang(settingLang, systemLocale string) string {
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

func trayTR(lang, en, zh string) string {
	if lang == "zh-Hans" {
		return zh
	}
	return en
}

// resolveOutputDeviceName finds the display name of the active or configured CoreAudio output device.
func resolveOutputDeviceName(snap bridge.Snapshot) string {
	if activeUID := strings.TrimSpace(snap.AudioStats.ActiveDeviceUID); activeUID != "" {
		for _, dev := range snap.OutputDevices {
			if dev.UID == activeUID && strings.TrimSpace(dev.Name) != "" {
				return dev.Name
			}
		}
	}
	if cfgUID := strings.TrimSpace(snap.Settings.OutputDeviceUID); cfgUID != "" {
		for _, dev := range snap.OutputDevices {
			if dev.UID == cfgUID && strings.TrimSpace(dev.Name) != "" {
				return dev.Name
			}
		}
	}
	for _, dev := range snap.OutputDevices {
		if dev.IsDefault && strings.TrimSpace(dev.Name) != "" {
			return dev.Name
		}
	}
	return ""
}

// traySignatureFromSnapshot extracts the minimal comparable signature that determines
// whether the tray icon, tooltip, or dropdown menu needs to be updated.
func traySignatureFromSnapshot(snap bridge.Snapshot, systemLocale string) traySignature {
	sig := traySignature{
		Phase:                snap.Phase,
		BatteryLevel:         -1,
		VoiceStreaming:       snap.VoiceStreaming,
		VoiceWarning:         snap.VoiceWarning,
		OutputDeviceName:     resolveOutputDeviceName(snap),
		OutputVolumePercent:  snap.Settings.OutputVolumePercent,
		CustomMappingEnabled: snap.Settings.CustomMappingEnabled,
		HIDActive:            snap.HIDActive,
		Permissions:          snap.Permissions,
		Language:             effectiveTrayLang(snap.Settings.Language, systemLocale),
	}
	if snap.ConnectedDevice != nil {
		sig.DeviceName = strings.TrimSpace(snap.ConnectedDevice.Name)
		sig.Model = snap.ConnectedDevice.Model
		sig.BatteryLevel = snap.ConnectedDevice.BatteryLevel
		sig.PowerState = snap.ConnectedDevice.PowerState
	}
	return sig
}

func trayIconStateFromSignature(sig traySignature) trayIconState {
	if sig.VoiceStreaming {
		return trayIconStreaming
	}
	if sig.Phase == bridge.PhaseReady {
		return trayIconConnected
	}
	return trayIconDisconnected
}

// formatTrayTitle builds the compact status-bar text shown next to the icon during active voice streaming.
// It uses whole seconds so updates occur at most at 1Hz and never rebuild NSMenu.
func formatTrayTitle(snap bridge.Snapshot) string {
	if !snap.VoiceStreaming {
		return ""
	}
	secs := max(0, int(snap.VoiceDurationSec))
	switch snap.VoiceWarning {
	case "critical":
		return fmt.Sprintf("⚠ %ds!", secs)
	case "warning":
		return fmt.Sprintf("⚠ %ds", secs)
	default:
		if snap.VoiceWarning != "" {
			return fmt.Sprintf("⚠ %ds", secs)
		}
		return fmt.Sprintf("● %ds", secs)
	}
}

func formatTrayDeviceLabel(sig traySignature) string {
	name := strings.TrimSpace(sig.DeviceName)
	if name == "" {
		name = trayTR(sig.Language, "Xiaomi Remote", "小米蓝牙语音遥控器")
	}
	if sig.Model != "" && sig.Model != atvv.ModelUnknown {
		return fmt.Sprintf("%s (%s)", name, sig.Model)
	}
	return name
}

func formatTrayPhaseLabel(lang string, phase bridge.LifecyclePhase) string {
	switch phase {
	case bridge.PhaseReady:
		return trayTR(lang, "Connected", "已连接")
	case bridge.PhaseScanning:
		return trayTR(lang, "Scanning…", "扫描中…")
	case bridge.PhaseConnecting:
		return trayTR(lang, "Connecting…", "连接中…")
	case bridge.PhaseDiscovering:
		return trayTR(lang, "Discovering Services…", "发现服务中…")
	case bridge.PhaseAwaitingCaps:
		return trayTR(lang, "ATVV Handshake…", "ATVV 握手中…")
	case bridge.PhaseWaitingReconnect:
		return trayTR(lang, "Reconnecting…", "等待重连…")
	case bridge.PhaseBluetoothUnavailable:
		return trayTR(lang, "Bluetooth Unavailable", "蓝牙不可用")
	default:
		return trayTR(lang, "Disconnected", "未连接")
	}
}

func formatTrayPowerState(lang string, ps atvv.PowerState) string {
	switch ps {
	case atvv.PowerOnBattery:
		return trayTR(lang, "On Battery", "电池供电")
	case atvv.PowerCharging:
		return trayTR(lang, "Charging", "充电中")
	case atvv.PowerExternalPower:
		return trayTR(lang, "External Power", "外接电源")
	default:
		return ""
	}
}

// formatTrayMenuLabels formats all bilingual tray menu rows and hover tooltip from sig.
func formatTrayMenuLabels(sig traySignature) trayMenuLabels {
	lang := sig.Language
	if lang != "zh-Hans" {
		lang = "en"
	}

	var status string
	var tooltip string
	if sig.Phase == bridge.PhaseReady {
		devLabel := formatTrayDeviceLabel(sig)
		if sig.VoiceStreaming {
			if sig.VoiceWarning != "" {
				status = trayTR(
					lang,
					fmt.Sprintf("Voice Streaming • %s (Timeout Soon)", devLabel),
					fmt.Sprintf("语音传输中 • %s（即将超时）", devLabel),
				)
				tooltip = trayTR(
					lang,
					"Xiaomi Remote — Voice Streaming (Timeout Soon)",
					"Xiaomi Remote — 语音传输中（即将超时）",
				)
			} else {
				status = trayTR(
					lang,
					fmt.Sprintf("Voice Streaming • %s", devLabel),
					fmt.Sprintf("语音传输中 • %s", devLabel),
				)
				tooltip = trayTR(
					lang,
					fmt.Sprintf("Xiaomi Remote — Voice Streaming (%s)", devLabel),
					fmt.Sprintf("Xiaomi Remote — 语音传输中（%s）", devLabel),
				)
			}
		} else {
			status = trayTR(
				lang,
				fmt.Sprintf("Connected • %s", devLabel),
				fmt.Sprintf("已连接 • %s", devLabel),
			)
			tooltip = trayTR(
				lang,
				fmt.Sprintf("Xiaomi Remote — Connected (%s)", devLabel),
				fmt.Sprintf("Xiaomi Remote — 已连接（%s）", devLabel),
			)
		}
	} else {
		phaseLabel := formatTrayPhaseLabel(lang, sig.Phase)
		status = phaseLabel
		tooltip = fmt.Sprintf("Xiaomi Remote — %s", phaseLabel)
	}

	var battery string
	if sig.Phase == bridge.PhaseReady && sig.BatteryLevel >= 0 {
		powerLabel := formatTrayPowerState(lang, sig.PowerState)
		if powerLabel != "" {
			battery = trayTR(
				lang,
				fmt.Sprintf("Battery: %d%% • %s", sig.BatteryLevel, powerLabel),
				fmt.Sprintf("电量: %d%% • %s", sig.BatteryLevel, powerLabel),
			)
		} else {
			battery = trayTR(
				lang,
				fmt.Sprintf("Battery: %d%%", sig.BatteryLevel),
				fmt.Sprintf("电量: %d%%", sig.BatteryLevel),
			)
		}
	}

	outName := strings.TrimSpace(sig.OutputDeviceName)
	if outName == "" {
		outName = trayTR(lang, "System Default", "系统默认")
	}
	audioOutput := trayTR(
		lang,
		fmt.Sprintf("Audio Output: %s (%d%%)", outName, sig.OutputVolumePercent),
		fmt.Sprintf("音频输出: %s (%d%%)", outName, sig.OutputVolumePercent),
	)

	var buttonMapping string
	if !sig.CustomMappingEnabled {
		buttonMapping = trayTR(lang, "Button Mapping: Disabled", "按键映射: 已关闭")
	} else {
		hasInput := sig.Permissions.InputMonitoring == "granted" || sig.HIDActive
		hasAccess := sig.Permissions.Accessibility == "granted"
		switch {
		case !hasInput && !hasAccess:
			buttonMapping = trayTR(
				lang,
				"Button Mapping: Needs Input Monitoring & Accessibility",
				"按键映射: 需输入监控与辅助功能权限",
			)
		case !hasInput:
			buttonMapping = trayTR(
				lang,
				"Button Mapping: Needs Input Monitoring Permission",
				"按键映射: 需输入监控权限",
			)
		case !hasAccess:
			buttonMapping = trayTR(
				lang,
				"Button Mapping: Needs Accessibility Permission",
				"按键映射: 需辅助功能权限",
			)
		default:
			buttonMapping = trayTR(lang, "Button Mapping: Enabled", "按键映射: 已启用")
		}
	}

	var checkUpdates string
	if ver := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(sig.AvailableVersion), "v"), "V"); ver != "" {
		checkUpdates = trayTR(
			lang,
			fmt.Sprintf("Update Available: v%s…", ver),
			fmt.Sprintf("有新版本 v%s…", ver),
		)
	} else {
		checkUpdates = trayTR(lang, "Check for Updates…", "检查更新…")
	}

	return trayMenuLabels{
		OpenWindow:    trayTR(lang, "Open Main Window…", "打开主窗口…"),
		Status:        status,
		Battery:       battery,
		AudioOutput:   audioOutput,
		ButtonMapping: buttonMapping,
		Reconnect:     trayTR(lang, "Reconnect Now", "立即重连"),
		Scan:          trayTR(lang, "Scan for Remotes", "扫描设备"),
		CheckUpdates:  checkUpdates,
		Quit:          trayTR(lang, "Quit Xiaomi Remote", "退出 Xiaomi Remote"),
		ToolTip:       tooltip,
	}
}

// trayUpdateHooks wires optional updater actions and change notifications into trayManager.
type trayUpdateHooks struct {
	availableVersion func() string
	checkForUpdates  func()
	onChange         func(func()) func()
}

// trayManager owns the native macOS menu bar item and throttles UI/NSMenu updates.
type trayManager struct {
	ctrl            *bridge.Controller
	tray            *mygo.Tray
	assets          trayIconAssets
	onOpenWindow    func()
	onQuit          func()
	onCheckUpdates  func()
	getAvailableVer func() string

	unsubCtrl    func()
	unsubLocale  func()
	unsubUpdates func()

	mu           sync.Mutex
	sysLocale    string
	availableVer string
	appliedSig   traySignature
	appliedIcon  trayIconState
	appliedText  string
	pendingSig   traySignature
	pendingText  string
	dirtySig     bool
	dirtyText    bool
	scheduled    bool
	stopped      bool
	destroyed    bool
}

func newTrayManager(ctrl *bridge.Controller, onOpenWindow, onQuit func(), updates *trayUpdateHooks) (*trayManager, error) {
	assets, err := buildTrayIconAssets()
	if err != nil {
		return nil, err
	}

	sysLocale := mygo.App.Locale()
	var (
		onCheckUpdates  func()
		getAvailableVer func() string
		availableVer    string
	)
	if updates != nil {
		onCheckUpdates = updates.checkForUpdates
		getAvailableVer = updates.availableVersion
		if getAvailableVer != nil {
			availableVer = strings.TrimSpace(getAvailableVer())
		}
	}

	initialSnap := ctrl.Snapshot()
	initialSig := traySignatureFromSnapshot(initialSnap, sysLocale)
	initialSig.AvailableVersion = availableVer
	initialIcon := trayIconStateFromSignature(initialSig)
	initialTitle := formatTrayTitle(initialSnap)
	initialLabels := formatTrayMenuLabels(initialSig)

	m := &trayManager{
		ctrl:            ctrl,
		assets:          assets,
		onOpenWindow:    onOpenWindow,
		onQuit:          onQuit,
		onCheckUpdates:  onCheckUpdates,
		getAvailableVer: getAvailableVer,
		sysLocale:       sysLocale,
		availableVer:    availableVer,
		appliedSig:      initialSig,
		appliedIcon:     initialIcon,
		appliedText:     initialTitle,
		pendingSig:      initialSig,
		pendingText:     initialTitle,
	}

	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "xiaomi-remote-status",
		Icon:           assets.statusBarPNG(initialIcon),
		IconIsTemplate: true,
		Title:          initialTitle,
		ToolTip:        initialLabels.ToolTip,
		Menu:           m.buildMenu(initialSig),
	})
	if err != nil {
		return nil, err
	}
	tray.SetAccessibilityLabel("Xiaomi Remote")
	m.tray = tray

	m.unsubCtrl = ctrl.Subscribe(m.handleSnapshot)
	m.unsubLocale = mygo.App.OnLocaleChanged(m.handleLocaleChange)
	if updates != nil && updates.onChange != nil {
		m.unsubUpdates = updates.onChange(m.handleUpdateChange)
	}
	return m, nil
}

func (m *trayManager) buildMenu(sig traySignature) *mygo.Menu {
	labels := formatTrayMenuLabels(sig)
	iconState := trayIconStateFromSignature(sig)

	items := []*mygo.MenuItem{
		{
			ID:    "open_window",
			Label: labels.OpenWindow,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if m.onOpenWindow != nil {
					m.onOpenWindow()
				}
			},
		},
		mygo.Separator(),
		{
			ID:       "status",
			Label:    labels.Status,
			Icon:     m.assets.menuIcon(iconState),
			Disabled: true,
		},
	}

	if labels.Battery != "" {
		items = append(items, &mygo.MenuItem{
			ID:       "battery",
			Label:    labels.Battery,
			Disabled: true,
		})
	}

	items = append(items,
		&mygo.MenuItem{
			ID:       "audio_output",
			Label:    labels.AudioOutput,
			Disabled: true,
		},
		&mygo.MenuItem{
			ID:       "button_mapping",
			Label:    labels.ButtonMapping,
			Disabled: true,
		},
		mygo.Separator(),
		&mygo.MenuItem{
			ID:    "reconnect",
			Label: labels.Reconnect,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if m.ctrl != nil {
					go m.ctrl.ReconnectNow()
				}
			},
		},
		&mygo.MenuItem{
			ID:    "scan",
			Label: labels.Scan,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if m.ctrl != nil {
					go m.ctrl.StartScan()
				}
			},
		},
		mygo.Separator(),
		&mygo.MenuItem{
			ID:    "check_updates",
			Label: labels.CheckUpdates,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if m.onCheckUpdates != nil {
					m.onCheckUpdates()
				}
			},
		},
		&mygo.MenuItem{
			ID:    "quit",
			Label: labels.Quit,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if m.onQuit != nil {
					m.onQuit()
				}
			},
		},
	)

	return mygo.NewMenu(items)
}

// handleSnapshot runs on bridge.Controller's broadcast goroutine.
// It never blocks on the main thread so it cannot deadlock with ctrl.Close().
func (m *trayManager) handleSnapshot(snap bridge.Snapshot) {
	m.mu.Lock()
	if m.stopped || m.destroyed {
		m.mu.Unlock()
		return
	}

	sig := traySignatureFromSnapshot(snap, m.sysLocale)
	sig.AvailableVersion = m.availableVer
	title := formatTrayTitle(snap)

	sigChanged := sig != m.pendingSig
	titleChanged := title != m.pendingText
	if !sigChanged && !titleChanged {
		m.mu.Unlock()
		return
	}

	if sigChanged {
		m.pendingSig = sig
		m.dirtySig = true
	}
	if titleChanged {
		m.pendingText = title
		m.dirtyText = true
	}

	if m.scheduled {
		m.mu.Unlock()
		return
	}
	m.scheduled = true
	m.mu.Unlock()

	go mygo.RunOnMain(m.applyPendingOnMain)
}

func (m *trayManager) handleLocaleChange(locale string) {
	m.mu.Lock()
	if m.stopped || m.destroyed {
		m.mu.Unlock()
		return
	}
	m.sysLocale = locale
	m.mu.Unlock()

	if m.ctrl != nil {
		m.handleSnapshot(m.ctrl.Snapshot())
	}
}

func (m *trayManager) handleUpdateChange() {
	var avail string
	if m.getAvailableVer != nil {
		avail = strings.TrimSpace(m.getAvailableVer())
	}

	m.mu.Lock()
	if m.stopped || m.destroyed || m.availableVer == avail {
		m.mu.Unlock()
		return
	}
	m.availableVer = avail
	ctrl := m.ctrl
	m.mu.Unlock()

	if ctrl != nil {
		m.handleSnapshot(ctrl.Snapshot())
	}
}

func (m *trayManager) applyPendingOnMain() {
	for {
		m.mu.Lock()
		if m.stopped || m.destroyed || (!m.dirtySig && !m.dirtyText) {
			m.scheduled = false
			m.mu.Unlock()
			return
		}
		sig := m.pendingSig
		title := m.pendingText
		updateSig := m.dirtySig && sig != m.appliedSig
		updateText := m.dirtyText && title != m.appliedText
		prevIcon := m.appliedIcon
		m.dirtySig = false
		m.dirtyText = false
		if updateSig {
			m.appliedSig = sig
			m.appliedIcon = trayIconStateFromSignature(sig)
		}
		if updateText {
			m.appliedText = title
		}
		tray := m.tray
		m.mu.Unlock()

		if tray == nil {
			continue
		}
		if updateSig {
			nextIcon := trayIconStateFromSignature(sig)
			if nextIcon != prevIcon {
				_ = tray.SetIcon(m.assets.statusBarPNG(nextIcon), true)
			}
			labels := formatTrayMenuLabels(sig)
			tray.SetToolTip(labels.ToolTip)
			tray.SetMenu(m.buildMenu(sig))
		}
		if updateText {
			tray.SetTitle(title)
		}
	}
}

// Stop unsubscribes from controller and locale events without yet destroying the native status item.
func (m *trayManager) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	unsubCtrl := m.unsubCtrl
	unsubLocale := m.unsubLocale
	unsubUpdates := m.unsubUpdates
	m.unsubCtrl = nil
	m.unsubLocale = nil
	m.unsubUpdates = nil
	m.mu.Unlock()

	if unsubCtrl != nil {
		unsubCtrl()
	}
	if unsubLocale != nil {
		unsubLocale()
	}
	if unsubUpdates != nil {
		unsubUpdates()
	}
}

// Destroy stops updates and removes the native status bar item.
func (m *trayManager) Destroy() {
	if m == nil {
		return
	}
	m.Stop()

	m.mu.Lock()
	if m.destroyed {
		m.mu.Unlock()
		return
	}
	m.destroyed = true
	tray := m.tray
	m.tray = nil
	m.mu.Unlock()

	if tray != nil {
		tray.Destroy()
	}
}
