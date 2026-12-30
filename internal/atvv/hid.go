package atvv

import (
	"encoding/binary"
	"sync"
	"time"
)

// RemoteButton identifies a physical button on Xiaomi RC001 / RC003 remotes.
type RemoteButton string

const (
	ButtonPower   RemoteButton = "power"
	ButtonUp      RemoteButton = "up"
	ButtonDown    RemoteButton = "down"
	ButtonLeft    RemoteButton = "left"
	ButtonRight   RemoteButton = "right"
	ButtonOK      RemoteButton = "ok"
	ButtonBack    RemoteButton = "back"
	ButtonHome    RemoteButton = "home"
	ButtonMenu    RemoteButton = "menu"
	ButtonTV      RemoteButton = "tv"
	ButtonVolUp   RemoteButton = "vol_up"
	ButtonVolDown RemoteButton = "vol_down"
	ButtonVoice   RemoteButton = "voice"
)

// AllOrdinaryButtons returns the 12 ordinary (non-Voice) remote buttons in canonical order.
func AllOrdinaryButtons() []RemoteButton {
	return []RemoteButton{
		ButtonPower,
		ButtonUp,
		ButtonDown,
		ButtonLeft,
		ButtonRight,
		ButtonOK,
		ButtonBack,
		ButtonHome,
		ButtonMenu,
		ButtonTV,
		ButtonVolUp,
		ButtonVolDown,
	}
}

var buttonToUsage = map[RemoteButton]uint16{
	ButtonPower:   0x0066,
	ButtonUp:      0x0052,
	ButtonDown:    0x0051,
	ButtonLeft:    0x0050,
	ButtonRight:   0x004F,
	ButtonOK:      0x0028,
	ButtonBack:    0x00F1,
	ButtonHome:    0x004A,
	ButtonMenu:    0x0065,
	ButtonTV:      0x0035,
	ButtonVolUp:   0x0080,
	ButtonVolDown: 0x0081,
	ButtonVoice:   0x003E,
}

var usageToButton = map[uint16]RemoteButton{
	0x0066: ButtonPower,
	0x0052: ButtonUp,
	0x0051: ButtonDown,
	0x0050: ButtonLeft,
	0x004F: ButtonRight,
	0x0028: ButtonOK,
	0x00F1: ButtonBack,
	0x004A: ButtonHome,
	0x0065: ButtonMenu,
	0x0035: ButtonTV,
	0x0080: ButtonVolUp,
	0x0081: ButtonVolDown,
	0x003E: ButtonVoice,
	0x000C: ButtonVoice,
}

// ButtonUsage returns the primary HID usage code for a RemoteButton.
func ButtonUsage(btn RemoteButton) uint16 {
	return buttonToUsage[btn]
}

// UsageToButton maps a 16-bit HID usage code to a RemoteButton.
func UsageToButton(usage uint16) (RemoteButton, bool) {
	btn, ok := usageToButton[usage]
	return btn, ok
}

// ParseHIDReport parses a raw Xiaomi HID input report (reportID == 1).
// Accepts either a 6-byte payload (3 x little-endian uint16 usage codes) or
// a 7-byte payload prefixed with 0x01.
func ParseHIDReport(reportID int, data []byte) ([]RemoteButton, bool) {
	if reportID != 1 {
		return nil, false
	}
	payload := data
	if len(payload) == 7 && payload[0] == 0x01 {
		payload = payload[1:]
	}
	if len(payload) != 6 {
		return nil, false
	}

	var buttons []RemoteButton
	seen := make(map[RemoteButton]struct{}, 3)
	for i := 0; i < 6; i += 2 {
		usage := binary.LittleEndian.Uint16(payload[i : i+2])
		if usage == 0 {
			continue
		}
		btn, ok := UsageToButton(usage)
		if !ok {
			continue
		}
		if _, dup := seen[btn]; dup {
			continue
		}
		seen[btn] = struct{}{}
		buttons = append(buttons, btn)
	}
	return buttons, true
}

// GestureKind identifies a recognized button gesture event.
type GestureKind string

const (
	GestureSingleClick GestureKind = "single_click"
	GestureDoubleClick GestureKind = "double_click"
	GestureHoldTrigger GestureKind = "hold_trigger"
	GestureHoldStart   GestureKind = "hold_start"
	GestureHoldEnd     GestureKind = "hold_end"
)

// HoldKind controls how a held button behaves.
type HoldKind string

const (
	HoldNone         HoldKind = "none"
	HoldRepeatSingle HoldKind = "repeat_single"
	HoldTrigger      HoldKind = "trigger"
	HoldKeep         HoldKind = "hold_key"
)

// IsValidHoldKind reports whether k is a supported HoldKind.
func IsValidHoldKind(k HoldKind) bool {
	switch k {
	case HoldNone, HoldRepeatSingle, HoldTrigger, HoldKeep:
		return true
	default:
		return false
	}
}

// GestureEvent is emitted by GestureRecognizer when a button gesture completes or repeats.
type GestureEvent struct {
	Button RemoteButton
	Kind   GestureKind
	Repeat bool
}

// TimerHandle represents a cancellable scheduled callback.
type TimerHandle interface {
	Stop() bool
}

// Scheduler abstracts time and timers for deterministic testing.
type Scheduler interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) TimerHandle
}

// RealScheduler implements Scheduler using the Go standard library time package.
type RealScheduler struct{}

func (RealScheduler) Now() time.Time { return time.Now() }

func (RealScheduler) AfterFunc(d time.Duration, f func()) TimerHandle {
	return time.AfterFunc(d, f)
}

// GestureConfig configures timing thresholds and per-button capabilities for GestureRecognizer.
type GestureConfig struct {
	DoubleClickDelay     time.Duration // Clamped [50ms, 500ms], default 300ms
	LongPressDelay       time.Duration // Clamped [300ms, 1000ms], default 550ms
	RepeatInterval       time.Duration // Default 100ms
	HoldKindFor          func(RemoteButton) HoldKind
	HoldRepeatFor        func(RemoteButton) bool // true => HoldTrigger repeats while held
	HoldKeepImmediateFor func(RemoteButton) bool // true => HoldKeep starts on Press instead of after LongPressDelay
	HasDoubleClick       func(RemoteButton) bool
}

func normalizeGestureConfig(cfg GestureConfig) GestureConfig {
	if cfg.DoubleClickDelay == 0 {
		cfg.DoubleClickDelay = 300 * time.Millisecond
	}
	if cfg.DoubleClickDelay < 50*time.Millisecond {
		cfg.DoubleClickDelay = 50 * time.Millisecond
	} else if cfg.DoubleClickDelay > 500*time.Millisecond {
		cfg.DoubleClickDelay = 500 * time.Millisecond
	}

	if cfg.LongPressDelay == 0 {
		cfg.LongPressDelay = 550 * time.Millisecond
	}
	if cfg.LongPressDelay < 300*time.Millisecond {
		cfg.LongPressDelay = 300 * time.Millisecond
	} else if cfg.LongPressDelay > 1000*time.Millisecond {
		cfg.LongPressDelay = 1000 * time.Millisecond
	}

	if cfg.RepeatInterval <= 0 {
		cfg.RepeatInterval = 100 * time.Millisecond
	}
	return cfg
}

type buttonState struct {
	pressed           bool
	holdActive        bool
	longOrRepeatFired bool
	awaitingDouble    bool
	pressGen          uint64
	longTimer         TimerHandle
	repeatTimer       TimerHandle
	doubleClickTimer  TimerHandle
}

// GestureRecognizer converts raw button press/release transitions into
// SingleClick, DoubleClick, HoldTrigger, Repeat, and HoldStart/HoldEnd events.
type GestureRecognizer struct {
	mu      sync.Mutex
	cfg     GestureConfig
	sched   Scheduler
	onEvent func(GestureEvent)
	states  map[RemoteButton]*buttonState
	held    map[RemoteButton]bool
}

// NewGestureRecognizer creates a GestureRecognizer. If sched is nil, RealScheduler is used.
func NewGestureRecognizer(cfg GestureConfig, sched Scheduler, onEvent func(GestureEvent)) *GestureRecognizer {
	if sched == nil {
		sched = RealScheduler{}
	}
	return &GestureRecognizer{
		cfg:     normalizeGestureConfig(cfg),
		sched:   sched,
		onEvent: onEvent,
		states:  make(map[RemoteButton]*buttonState),
		held:    make(map[RemoteButton]bool),
	}
}

// UpdateConfig replaces the recognizer's timing and button-mode configuration.
func (g *GestureRecognizer) UpdateConfig(cfg GestureConfig) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = normalizeGestureConfig(cfg)
}

// HandleButtons reconciles a full snapshot of currently pressed buttons into Press/Release transitions.
func (g *GestureRecognizer) HandleButtons(pressed []RemoteButton) {
	next := make(map[RemoteButton]bool, len(pressed))
	for _, b := range pressed {
		next[b] = true
	}

	var toRelease []RemoteButton
	var toPress []RemoteButton

	g.mu.Lock()
	for b := range g.held {
		if !next[b] {
			toRelease = append(toRelease, b)
		}
	}
	for _, b := range pressed {
		if !g.held[b] {
			toPress = append(toPress, b)
		}
	}
	g.mu.Unlock()

	for _, b := range toRelease {
		g.Release(b)
	}
	for _, b := range toPress {
		g.Press(b)
	}
}

// Press records a physical button down transition.
func (g *GestureRecognizer) Press(btn RemoteButton) {
	var immediate []GestureEvent

	g.mu.Lock()
	st := g.stateForLocked(btn)
	if st.pressed {
		g.mu.Unlock()
		return
	}
	st.pressed = true
	g.held[btn] = true
	st.pressGen++
	gen := st.pressGen
	st.longOrRepeatFired = false

	kind := g.holdKindLocked(btn)
	hasDouble := g.hasDoubleClickLocked(btn)

	if kind == HoldKeep && g.holdKeepImmediateLocked(btn) {
		stopTimer(&st.doubleClickTimer)
		st.awaitingDouble = false
		st.holdActive = true
		immediate = append(immediate, GestureEvent{Button: btn, Kind: GestureHoldStart})
		g.mu.Unlock()
		g.emit(immediate)
		return
	}

	// If a second press arrives while waiting for a double-click, complete DoubleClick immediately.
	if st.awaitingDouble {
		stopTimer(&st.doubleClickTimer)
		st.awaitingDouble = false
		st.longOrRepeatFired = true // Prevent release from re-triggering single click.
		immediate = append(immediate, GestureEvent{Button: btn, Kind: GestureDoubleClick})
		g.mu.Unlock()
		g.emit(immediate)
		return
	}

	switch kind {
	case HoldRepeatSingle:
		if !hasDouble {
			// Emit the first click immediately and repeat after LongPressDelay.
			immediate = append(immediate, GestureEvent{Button: btn, Kind: GestureSingleClick})
			st.longOrRepeatFired = true
		}
		delay := g.cfg.LongPressDelay
		st.longTimer = g.sched.AfterFunc(delay, func() {
			g.onLongOrRepeatTimer(btn, gen, HoldRepeatSingle)
		})

	case HoldTrigger:
		delay := g.cfg.LongPressDelay
		st.longTimer = g.sched.AfterFunc(delay, func() {
			g.onLongOrRepeatTimer(btn, gen, HoldTrigger)
		})

	case HoldKeep:
		// Delayed HoldKeep (HoldKeepImmediateFor returned false).
		delay := g.cfg.LongPressDelay
		st.longTimer = g.sched.AfterFunc(delay, func() {
			g.onLongOrRepeatTimer(btn, gen, HoldKeep)
		})

	default: // HoldNone
		// Nothing to arm on Press; handled on Release.
	}

	g.mu.Unlock()
	g.emit(immediate)
}

// Release records a physical button up transition.
func (g *GestureRecognizer) Release(btn RemoteButton) {
	var immediate []GestureEvent

	g.mu.Lock()
	st := g.stateForLocked(btn)
	if !st.pressed {
		g.mu.Unlock()
		return
	}
	st.pressed = false
	delete(g.held, btn)
	stopTimer(&st.longTimer)
	stopTimer(&st.repeatTimer)

	if st.holdActive {
		st.holdActive = false
		immediate = append(immediate, GestureEvent{Button: btn, Kind: GestureHoldEnd})
		g.mu.Unlock()
		g.emit(immediate)
		return
	}

	if st.longOrRepeatFired {
		g.mu.Unlock()
		return
	}

	if g.hasDoubleClickLocked(btn) {
		st.awaitingDouble = true
		gen := st.pressGen
		delay := g.cfg.DoubleClickDelay
		st.doubleClickTimer = g.sched.AfterFunc(delay, func() {
			g.onDoubleClickExpired(btn, gen)
		})
	} else {
		immediate = append(immediate, GestureEvent{Button: btn, Kind: GestureSingleClick})
	}

	g.mu.Unlock()
	g.emit(immediate)
}

// Reset cancels all pending timers and releases any held buttons cleanly.
func (g *GestureRecognizer) Reset() {
	var ends []GestureEvent
	g.mu.Lock()
	for btn, st := range g.states {
		stopTimer(&st.longTimer)
		stopTimer(&st.repeatTimer)
		stopTimer(&st.doubleClickTimer)
		if st.holdActive {
			ends = append(ends, GestureEvent{Button: btn, Kind: GestureHoldEnd})
		}
		st.pressed = false
		st.holdActive = false
		st.longOrRepeatFired = false
		st.awaitingDouble = false
		st.pressGen++
	}
	clear(g.held)
	g.mu.Unlock()
	g.emit(ends)
}

func (g *GestureRecognizer) onLongOrRepeatTimer(btn RemoteButton, gen uint64, kind HoldKind) {
	var ev GestureEvent
	shouldEmit := false

	g.mu.Lock()
	st := g.states[btn]
	if st == nil || !st.pressed || st.pressGen != gen {
		g.mu.Unlock()
		return
	}
	st.longTimer = nil
	st.longOrRepeatFired = true

	switch kind {
	case HoldRepeatSingle:
		ev = GestureEvent{Button: btn, Kind: GestureSingleClick, Repeat: true}
		shouldEmit = true
		g.scheduleRepeatLocked(btn, st, gen, GestureSingleClick)

	case HoldTrigger:
		ev = GestureEvent{Button: btn, Kind: GestureHoldTrigger}
		shouldEmit = true
		if g.holdRepeatLocked(btn) {
			g.scheduleRepeatLocked(btn, st, gen, GestureHoldTrigger)
		}

	case HoldKeep:
		st.holdActive = true
		ev = GestureEvent{Button: btn, Kind: GestureHoldStart}
		shouldEmit = true
	}
	g.mu.Unlock()

	if shouldEmit {
		g.emit([]GestureEvent{ev})
	}
}

func (g *GestureRecognizer) scheduleRepeatLocked(btn RemoteButton, st *buttonState, gen uint64, kind GestureKind) {
	interval := g.cfg.RepeatInterval
	st.repeatTimer = g.sched.AfterFunc(interval, func() {
		g.mu.Lock()
		cur := g.states[btn]
		if cur == nil || !cur.pressed || cur.pressGen != gen {
			g.mu.Unlock()
			return
		}
		g.scheduleRepeatLocked(btn, cur, gen, kind)
		g.mu.Unlock()

		g.emit([]GestureEvent{{Button: btn, Kind: kind, Repeat: true}})
	})
}

func (g *GestureRecognizer) onDoubleClickExpired(btn RemoteButton, gen uint64) {
	g.mu.Lock()
	st := g.states[btn]
	if st == nil || !st.awaitingDouble || st.pressGen != gen {
		g.mu.Unlock()
		return
	}
	st.awaitingDouble = false
	st.doubleClickTimer = nil
	g.mu.Unlock()

	g.emit([]GestureEvent{{Button: btn, Kind: GestureSingleClick}})
}

func (g *GestureRecognizer) stateForLocked(btn RemoteButton) *buttonState {
	st := g.states[btn]
	if st == nil {
		st = &buttonState{}
		g.states[btn] = st
	}
	return st
}

func (g *GestureRecognizer) holdKindLocked(btn RemoteButton) HoldKind {
	if g.cfg.HoldKindFor == nil {
		return HoldNone
	}
	k := g.cfg.HoldKindFor(btn)
	if !IsValidHoldKind(k) {
		return HoldNone
	}
	return k
}

func (g *GestureRecognizer) holdRepeatLocked(btn RemoteButton) bool {
	if g.cfg.HoldRepeatFor == nil {
		return false
	}
	return g.cfg.HoldRepeatFor(btn)
}

func (g *GestureRecognizer) holdKeepImmediateLocked(btn RemoteButton) bool {
	if g.cfg.HoldKeepImmediateFor == nil {
		return false
	}
	return g.cfg.HoldKeepImmediateFor(btn)
}

func (g *GestureRecognizer) hasDoubleClickLocked(btn RemoteButton) bool {
	if g.cfg.HasDoubleClick == nil {
		return false
	}
	return g.cfg.HasDoubleClick(btn)
}

func (g *GestureRecognizer) emit(events []GestureEvent) {
	if g.onEvent == nil || len(events) == 0 {
		return
	}
	for _, ev := range events {
		g.onEvent(ev)
	}
}

func stopTimer(h *TimerHandle) {
	if *h != nil {
		(*h).Stop()
		*h = nil
	}
}
