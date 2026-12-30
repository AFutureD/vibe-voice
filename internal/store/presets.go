// Package store provides persistent local JSON settings, action preset catalogs,
// usage statistics, and 16 kHz mono WAV recording storage.
package store

import (
	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/modules/macos"
)

// ActionKind classifies how an ActionPreset is executed via macos.Host.
type ActionKind string

const (
	ActionNone        ActionKind = "none"
	ActionKeyStroke   ActionKind = "key_stroke"
	ActionMediaKey    ActionKind = "media_key"
	ActionMouseMove   ActionKind = "mouse_move"
	ActionMouseClick  ActionKind = "mouse_click"
	ActionScroll      ActionKind = "scroll"
	ActionAppSwitcher ActionKind = "app_switcher"
)

// ActionCategory groups presets in the Button Mapping editor UI.
const (
	CategoryNone        = "none"
	CategoryBasic       = "basic"
	CategoryNavigation  = "navigation"
	CategorySystemMedia = "system_media"
	CategoryMouse       = "mouse"
)

// MouseDelta describes a relative cursor movement in screen points.
type MouseDelta struct {
	DX int `json:"dx"`
	DY int `json:"dy"`
}

// ScrollDelta describes a scroll wheel delta.
type ScrollDelta struct {
	DY int `json:"dy"`
}

// ActionPreset defines a built-in mappable remote action with bilingual labels and execution metadata.
type ActionPreset struct {
	ID          string           `json:"id"`
	Category    string           `json:"category"`
	LabelEN     string           `json:"label_en"`
	LabelZH     string           `json:"label_zh"`
	Badge       string           `json:"badge"`
	Kind        ActionKind       `json:"kind"`
	KeyStroke   *macos.KeyStroke `json:"key_stroke,omitempty"`
	MediaKey    string           `json:"media_key,omitempty"`
	MouseDelta  *MouseDelta      `json:"mouse_delta,omitempty"`
	ScrollDelta *ScrollDelta     `json:"scroll_delta,omitempty"`
	Click       bool             `json:"click,omitempty"`
}

// SupportsHoldKeep reports whether this action supports continuous hold-key execution
// (GestureHoldStart on press/hold, GestureHoldEnd on release).
func (p ActionPreset) SupportsHoldKeep() bool {
	switch p.Kind {
	case ActionKeyStroke, ActionMouseClick, ActionAppSwitcher:
		return true
	default:
		return false
	}
}

func ks(code int, cmd, shift, alt, ctrl, fn bool) *macos.KeyStroke {
	return &macos.KeyStroke{
		KeyCode: code,
		Cmd:     cmd,
		Shift:   shift,
		Alt:     alt,
		Ctrl:    ctrl,
		Fn:      fn,
	}
}

var actionPresets = []ActionPreset{
	// None
	{ID: "none", Category: CategoryNone, LabelEN: "Disabled", LabelZH: "无动作", Badge: "—", Kind: ActionNone},

	// Basic Keys
	{ID: "esc", Category: CategoryBasic, LabelEN: "Escape", LabelZH: "Esc 退出", Badge: "⎋", Kind: ActionKeyStroke, KeyStroke: ks(53, false, false, false, false, false)},
	{ID: "return", Category: CategoryBasic, LabelEN: "Return", LabelZH: "回车确认", Badge: "↩", Kind: ActionKeyStroke, KeyStroke: ks(36, false, false, false, false, false)},
	{ID: "cmd_return", Category: CategoryBasic, LabelEN: "Command + Return", LabelZH: "⌘回车发送", Badge: "⌘↩", Kind: ActionKeyStroke, KeyStroke: ks(36, true, false, false, false, false)},
	{ID: "shift_return", Category: CategoryBasic, LabelEN: "Shift + Return", LabelZH: "⇧回车换行", Badge: "⇧↩", Kind: ActionKeyStroke, KeyStroke: ks(36, false, true, false, false, false)},
	{ID: "delete", Category: CategoryBasic, LabelEN: "Delete / Backspace", LabelZH: "退格删除", Badge: "⌫", Kind: ActionKeyStroke, KeyStroke: ks(51, false, false, false, false, false)},
	{ID: "space", Category: CategoryBasic, LabelEN: "Space", LabelZH: "空格", Badge: "␣", Kind: ActionKeyStroke, KeyStroke: ks(49, false, false, false, false, false)},
	{ID: "tab", Category: CategoryBasic, LabelEN: "Tab", LabelZH: "Tab 切换", Badge: "⇥", Kind: ActionKeyStroke, KeyStroke: ks(48, false, false, false, false, false)},
	{ID: "arrow_up", Category: CategoryBasic, LabelEN: "Arrow Up", LabelZH: "方向键上", Badge: "↑", Kind: ActionKeyStroke, KeyStroke: ks(126, false, false, false, false, false)},
	{ID: "arrow_down", Category: CategoryBasic, LabelEN: "Arrow Down", LabelZH: "方向键下", Badge: "↓", Kind: ActionKeyStroke, KeyStroke: ks(125, false, false, false, false, false)},
	{ID: "arrow_left", Category: CategoryBasic, LabelEN: "Arrow Left", LabelZH: "方向键左", Badge: "←", Kind: ActionKeyStroke, KeyStroke: ks(123, false, false, false, false, false)},
	{ID: "arrow_right", Category: CategoryBasic, LabelEN: "Arrow Right", LabelZH: "方向键右", Badge: "→", Kind: ActionKeyStroke, KeyStroke: ks(124, false, false, false, false, false)},
	{ID: "copy", Category: CategoryBasic, LabelEN: "Copy", LabelZH: "复制", Badge: "⌘C", Kind: ActionKeyStroke, KeyStroke: ks(8, true, false, false, false, false)},
	{ID: "paste", Category: CategoryBasic, LabelEN: "Paste", LabelZH: "粘贴", Badge: "⌘V", Kind: ActionKeyStroke, KeyStroke: ks(9, true, false, false, false, false)},
	{ID: "cut", Category: CategoryBasic, LabelEN: "Cut", LabelZH: "剪切", Badge: "⌘X", Kind: ActionKeyStroke, KeyStroke: ks(7, true, false, false, false, false)},
	{ID: "select_all", Category: CategoryBasic, LabelEN: "Select All", LabelZH: "全选", Badge: "⌘A", Kind: ActionKeyStroke, KeyStroke: ks(0, true, false, false, false, false)},
	{ID: "undo", Category: CategoryBasic, LabelEN: "Undo", LabelZH: "撤销", Badge: "⌘Z", Kind: ActionKeyStroke, KeyStroke: ks(6, true, false, false, false, false)},
	{ID: "redo", Category: CategoryBasic, LabelEN: "Redo", LabelZH: "重做", Badge: "⇧⌘Z", Kind: ActionKeyStroke, KeyStroke: ks(6, true, true, false, false, false)},
	{ID: "find", Category: CategoryBasic, LabelEN: "Find", LabelZH: "查找", Badge: "⌘F", Kind: ActionKeyStroke, KeyStroke: ks(3, true, false, false, false, false)},
	{ID: "save", Category: CategoryBasic, LabelEN: "Save", LabelZH: "保存", Badge: "⌘S", Kind: ActionKeyStroke, KeyStroke: ks(1, true, false, false, false, false)},
	{ID: "close_tab", Category: CategoryBasic, LabelEN: "Close Tab / Window", LabelZH: "关闭标签", Badge: "⌘W", Kind: ActionKeyStroke, KeyStroke: ks(13, true, false, false, false, false)},
	{ID: "new_tab", Category: CategoryBasic, LabelEN: "New Tab", LabelZH: "新建标签", Badge: "⌘T", Kind: ActionKeyStroke, KeyStroke: ks(17, true, false, false, false, false)},
	{ID: "fullscreen", Category: CategoryBasic, LabelEN: "Toggle Fullscreen", LabelZH: "切换全屏", Badge: "⌃⌘F", Kind: ActionKeyStroke, KeyStroke: ks(3, true, false, false, true, false)},

	// Navigation & Scroll
	{ID: "scroll_up", Category: CategoryNavigation, LabelEN: "Scroll Up", LabelZH: "向上滚动", Badge: "⇞↑", Kind: ActionScroll, ScrollDelta: &ScrollDelta{DY: 4}},
	{ID: "scroll_down", Category: CategoryNavigation, LabelEN: "Scroll Down", LabelZH: "向下滚动", Badge: "⇟↓", Kind: ActionScroll, ScrollDelta: &ScrollDelta{DY: -4}},
	{ID: "page_up", Category: CategoryNavigation, LabelEN: "Page Up", LabelZH: "上一页", Badge: "⇞", Kind: ActionKeyStroke, KeyStroke: ks(116, false, false, false, false, false)},
	{ID: "page_down", Category: CategoryNavigation, LabelEN: "Page Down", LabelZH: "下一页", Badge: "⇟", Kind: ActionKeyStroke, KeyStroke: ks(121, false, false, false, false, false)},
	{ID: "scroll_top", Category: CategoryNavigation, LabelEN: "Scroll to Top", LabelZH: "回到顶部", Badge: "⌘↑", Kind: ActionKeyStroke, KeyStroke: ks(126, true, false, false, false, false)},
	{ID: "scroll_bottom", Category: CategoryNavigation, LabelEN: "Scroll to Bottom", LabelZH: "滚到底部", Badge: "⌘↓", Kind: ActionKeyStroke, KeyStroke: ks(125, true, false, false, false, false)},
	{ID: "prev_tab", Category: CategoryNavigation, LabelEN: "Previous Tab", LabelZH: "上一个标签", Badge: "⇧⌘[", Kind: ActionKeyStroke, KeyStroke: ks(33, true, true, false, false, false)},
	{ID: "next_tab", Category: CategoryNavigation, LabelEN: "Next Tab", LabelZH: "下一个标签", Badge: "⇧⌘]", Kind: ActionKeyStroke, KeyStroke: ks(30, true, true, false, false, false)},

	// System & Media
	{ID: "show_desktop", Category: CategorySystemMedia, LabelEN: "Show Desktop", LabelZH: "显示桌面", Badge: "Fn F11", Kind: ActionKeyStroke, KeyStroke: ks(103, false, false, false, false, true)},
	{ID: "context_menu", Category: CategorySystemMedia, LabelEN: "Context Menu", LabelZH: "右键菜单", Badge: "☰", Kind: ActionKeyStroke, KeyStroke: ks(110, false, false, false, false, false)},
	{ID: "app_switcher", Category: CategorySystemMedia, LabelEN: "App Switcher", LabelZH: "切换应用", Badge: "⌘⇥", Kind: ActionAppSwitcher},
	{ID: "mission_control", Category: CategorySystemMedia, LabelEN: "Mission Control", LabelZH: "调度中心", Badge: "⌃↑", Kind: ActionKeyStroke, KeyStroke: ks(126, false, false, false, true, false)},
	{ID: "space_left", Category: CategorySystemMedia, LabelEN: "Previous Space", LabelZH: "左侧桌面", Badge: "⌃←", Kind: ActionKeyStroke, KeyStroke: ks(123, false, false, false, true, false)},
	{ID: "space_right", Category: CategorySystemMedia, LabelEN: "Next Space", LabelZH: "右侧桌面", Badge: "⌃→", Kind: ActionKeyStroke, KeyStroke: ks(124, false, false, false, true, false)},
	{ID: "lock_screen", Category: CategorySystemMedia, LabelEN: "Lock Screen", LabelZH: "锁定屏幕", Badge: "⌃⌘Q", Kind: ActionKeyStroke, KeyStroke: ks(12, true, false, false, true, false)},
	{ID: "screenshot", Category: CategorySystemMedia, LabelEN: "Screenshot Area", LabelZH: "区域截图", Badge: "⇧⌘4", Kind: ActionKeyStroke, KeyStroke: ks(21, true, true, false, false, false)},
	{ID: "volume_up", Category: CategorySystemMedia, LabelEN: "Volume Up", LabelZH: "增大音量", Badge: "🔊", Kind: ActionMediaKey, MediaKey: "volume_up"},
	{ID: "volume_down", Category: CategorySystemMedia, LabelEN: "Volume Down", LabelZH: "减小音量", Badge: "🔉", Kind: ActionMediaKey, MediaKey: "volume_down"},
	{ID: "volume_mute", Category: CategorySystemMedia, LabelEN: "Mute Volume", LabelZH: "静音", Badge: "🔇", Kind: ActionMediaKey, MediaKey: "mute"},
	{ID: "play_pause", Category: CategorySystemMedia, LabelEN: "Play / Pause", LabelZH: "播放/暂停", Badge: "⏯", Kind: ActionMediaKey, MediaKey: "play_pause"},
	{ID: "next_track", Category: CategorySystemMedia, LabelEN: "Next Track", LabelZH: "下一曲", Badge: "⏭", Kind: ActionMediaKey, MediaKey: "next"},
	{ID: "prev_track", Category: CategorySystemMedia, LabelEN: "Previous Track", LabelZH: "上一曲", Badge: "⏮", Kind: ActionMediaKey, MediaKey: "previous"},

	// Mouse Controls
	{ID: "mouse_up", Category: CategoryMouse, LabelEN: "Move Mouse Up", LabelZH: "光标上移", Badge: "🖱↑", Kind: ActionMouseMove, MouseDelta: &MouseDelta{DX: 0, DY: -24}},
	{ID: "mouse_down", Category: CategoryMouse, LabelEN: "Move Mouse Down", LabelZH: "光标下移", Badge: "🖱↓", Kind: ActionMouseMove, MouseDelta: &MouseDelta{DX: 0, DY: 24}},
	{ID: "mouse_left", Category: CategoryMouse, LabelEN: "Move Mouse Left", LabelZH: "光标左移", Badge: "🖱←", Kind: ActionMouseMove, MouseDelta: &MouseDelta{DX: -24, DY: 0}},
	{ID: "mouse_right", Category: CategoryMouse, LabelEN: "Move Mouse Right", LabelZH: "光标右移", Badge: "🖱→", Kind: ActionMouseMove, MouseDelta: &MouseDelta{DX: 24, DY: 0}},
	{ID: "mouse_click", Category: CategoryMouse, LabelEN: "Mouse Left Click", LabelZH: "鼠标左键", Badge: "🖱●", Kind: ActionMouseClick, Click: true},
}

var presetIndex = func() map[string]ActionPreset {
	m := make(map[string]ActionPreset, len(actionPresets))
	for _, p := range actionPresets {
		m[p.ID] = p
	}
	return m
}()

// AllActionPresets returns a copy of the built-in ActionPreset catalog.
func AllActionPresets() []ActionPreset {
	out := make([]ActionPreset, len(actionPresets))
	for i, p := range actionPresets {
		out[i] = clonePreset(p)
	}
	return out
}

// FindActionPreset returns the preset with the given ID.
func FindActionPreset(id string) (ActionPreset, bool) {
	p, ok := presetIndex[id]
	if !ok {
		return ActionPreset{}, false
	}
	return clonePreset(p), true
}

func clonePreset(p ActionPreset) ActionPreset {
	if p.KeyStroke != nil {
		cp := *p.KeyStroke
		p.KeyStroke = &cp
	}
	if p.MouseDelta != nil {
		cp := *p.MouseDelta
		p.MouseDelta = &cp
	}
	if p.ScrollDelta != nil {
		cp := *p.ScrollDelta
		p.ScrollDelta = &cp
	}
	return p
}

// DefaultButtonMappings returns the authentic default button mappings for all 12 ordinary buttons.
func DefaultButtonMappings() map[atvv.RemoteButton]ButtonMapping {
	return map[atvv.RemoteButton]ButtonMapping{
		atvv.ButtonPower:   {SingleClick: "esc", Hold: HoldConfig{Kind: atvv.HoldNone}},
		atvv.ButtonUp:      {SingleClick: "arrow_up", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}},
		atvv.ButtonDown:    {SingleClick: "arrow_down", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}},
		atvv.ButtonLeft:    {SingleClick: "arrow_left", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}},
		atvv.ButtonRight:   {SingleClick: "arrow_right", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}},
		atvv.ButtonOK:      {SingleClick: "return", Hold: HoldConfig{Kind: atvv.HoldNone}},
		atvv.ButtonBack:    {SingleClick: "delete", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}},
		atvv.ButtonHome:    {SingleClick: "show_desktop", Hold: HoldConfig{Kind: atvv.HoldNone}},
		atvv.ButtonMenu:    {SingleClick: "context_menu", Hold: HoldConfig{Kind: atvv.HoldNone}},
		atvv.ButtonTV:      {SingleClick: "app_switcher", Hold: HoldConfig{Kind: atvv.HoldNone}},
		atvv.ButtonVolUp:   {SingleClick: "volume_up", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}},
		atvv.ButtonVolDown: {SingleClick: "volume_down", Hold: HoldConfig{Kind: atvv.HoldRepeatSingle}},
	}
}
