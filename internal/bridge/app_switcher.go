package bridge

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/modules/macos"
)

const (
	appSwitcherHoldToSelectDelay   = 320 * time.Millisecond
	appSwitcherRepeatInitialDelay  = 320 * time.Millisecond
	appSwitcherRepeatInterval      = 180 * time.Millisecond
	appSwitcherSafetyCancelTimeout = 15 * time.Second
)

type appSwitcherState int

const (
	appSwitcherIdle appSwitcherState = iota
	appSwitcherPendingHold
	appSwitcherSelecting
)

type appSwitcherSession struct {
	mu          sync.Mutex
	host        macos.Host
	sched       atvv.Scheduler
	onActivated func(btn atvv.RemoteButton)
	onHostError func(action string, err error)

	state         appSwitcherState
	gen           uint64
	repeatGen     uint64
	triggerButton atvv.RemoteButton
	heldButton    atvv.RemoteButton
	heldDir       string
	holdTimer     atvv.TimerHandle
	safetyTimer   atvv.TimerHandle
	repeatTimer   atvv.TimerHandle

	prevOrdinary map[atvv.RemoteButton]bool
	prevVoice    bool
	suppressed   map[atvv.RemoteButton]bool
}

func newAppSwitcherSession(
	host macos.Host,
	sched atvv.Scheduler,
	onActivated func(atvv.RemoteButton),
	onHostError func(string, error),
) *appSwitcherSession {
	if sched == nil {
		sched = atvv.RealScheduler{}
	}
	return &appSwitcherSession{
		host:         host,
		sched:        sched,
		onActivated:  onActivated,
		onHostError:  onHostError,
		prevOrdinary: make(map[atvv.RemoteButton]bool),
		suppressed:   make(map[atvv.RemoteButton]bool),
	}
}

func isFastAppSwitcherMapping(m store.ButtonMapping) bool {
	if m.SingleClick != "app_switcher" {
		return false
	}
	hasDouble := m.DoubleClick != "" && m.DoubleClick != "none"
	hasHold := m.Hold.Kind != "" && m.Hold.Kind != atvv.HoldNone
	return !hasDouble && !hasHold
}

// handleHID intercepts raw HID button transitions for the 3-state App Switcher machine
// (idle -> pendingHold -> selecting).
// When forward is true, the caller should pass forwarded to GestureRecognizer.HandleButtons.
func (s *appSwitcherSession) handleHID(
	ordinary []atvv.RemoteButton,
	voicePressed bool,
	mappings map[atvv.RemoteButton]store.ButtonMapping,
) (forwarded []atvv.RemoteButton, forward bool, resetGestures bool) {
	var errAction string
	var errVal error

	s.mu.Lock()
	curSet := make(map[atvv.RemoteButton]bool, len(ordinary))
	newlyPressed := make([]atvv.RemoteButton, 0, len(ordinary))
	for _, b := range ordinary {
		curSet[b] = true
		if !s.prevOrdinary[b] {
			newlyPressed = append(newlyPressed, b)
		}
	}
	voiceJustPressed := voicePressed && !s.prevVoice
	s.prevOrdinary = curSet
	s.prevVoice = voicePressed

	for b := range s.suppressed {
		if !curSet[b] {
			delete(s.suppressed, b)
		}
	}

	switch s.state {
	case appSwitcherPendingHold:
		if voiceJustPressed {
			s.stopTimersLocked()
			s.state = appSwitcherIdle
			s.gen++
			s.repeatGen++
			for b := range curSet {
				s.suppressed[b] = true
			}
			s.mu.Unlock()
			return nil, false, false
		}

		if !curSet[s.triggerButton] {
			// Trigger released before hold threshold: instant quick switch (open + confirm).
			s.stopTimersLocked()
			s.state = appSwitcherIdle
			s.gen++
			s.repeatGen++
			trigBtn := s.triggerButton
			errAction, errVal = s.quickSwitchLocked()
			var filtered []atvv.RemoteButton
			shouldForward := false
			if len(newlyPressed) > 0 {
				filtered = s.filterSuppressedLocked(ordinary)
				shouldForward = len(filtered) > 0
			}
			s.mu.Unlock()
			if errVal != nil {
				s.notifyError(errAction, errVal)
			} else {
				s.notifyActivated(trigBtn)
			}
			return filtered, shouldForward, false
		}

		for _, b := range newlyPressed {
			if s.suppressed[b] {
				continue
			}
			switch b {
			case atvv.ButtonRight, atvv.ButtonDown:
				// Seamless two-handed transition: open HUD immediately and step next.
				s.stopTimersLocked()
				s.state = appSwitcherSelecting
				s.gen++
				s.repeatGen++
				trigBtn := s.triggerButton
				if err := s.callHostLocked("open"); err != nil {
					s.state = appSwitcherIdle
					s.gen++
					for cb := range curSet {
						s.suppressed[cb] = true
					}
					s.mu.Unlock()
					s.notifyError("open", err)
					return nil, false, false
				}
				errVal = s.stepHeldLocked(b, "next", curSet)
				s.mu.Unlock()
				if errVal != nil {
					s.notifyError("next", errVal)
				} else {
					s.notifyActivated(trigBtn)
				}
				return nil, false, false

			case atvv.ButtonLeft, atvv.ButtonUp:
				// Seamless two-handed transition: open HUD immediately and step prev.
				s.stopTimersLocked()
				s.state = appSwitcherSelecting
				s.gen++
				s.repeatGen++
				trigBtn := s.triggerButton
				if err := s.callHostLocked("open"); err != nil {
					s.state = appSwitcherIdle
					s.gen++
					for cb := range curSet {
						s.suppressed[cb] = true
					}
					s.mu.Unlock()
					s.notifyError("open", err)
					return nil, false, false
				}
				errVal = s.stepHeldLocked(b, "prev", curSet)
				s.mu.Unlock()
				if errVal != nil {
					s.notifyError("prev", errVal)
				} else {
					s.notifyActivated(trigBtn)
				}
				return nil, false, false

			default:
				// Unrelated button pressed during pendingHold: cancel pending hold cleanly,
				// suppress previously held buttons, and let the new button pass through.
				newSet := make(map[atvv.RemoteButton]bool, len(newlyPressed))
				for _, nb := range newlyPressed {
					newSet[nb] = true
				}
				s.stopTimersLocked()
				s.state = appSwitcherIdle
				s.gen++
				s.repeatGen++
				for cb := range curSet {
					if !newSet[cb] {
						s.suppressed[cb] = true
					}
				}
				filtered := s.filterSuppressedLocked(ordinary)
				s.mu.Unlock()
				return filtered, true, false
			}
		}

		s.mu.Unlock()
		return nil, false, false

	case appSwitcherSelecting:
		if voiceJustPressed {
			errAction = "cancel"
			errVal = s.exitLocked("cancel", curSet)
			s.mu.Unlock()
			s.notifyError(errAction, errVal)
			return nil, false, false
		}

		for _, b := range newlyPressed {
			if s.suppressed[b] {
				continue
			}
			switch {
			case b == s.triggerButton:
				errAction = "next"
				errVal = s.stepHeldLocked(b, "next", curSet)
				s.mu.Unlock()
				s.notifyError(errAction, errVal)
				return nil, false, false

			case b == atvv.ButtonOK:
				errAction = "confirm"
				errVal = s.exitLocked("confirm", curSet)
				s.mu.Unlock()
				s.notifyError(errAction, errVal)
				return nil, false, false

			case b == atvv.ButtonBack || b == atvv.ButtonPower:
				errAction = "cancel"
				errVal = s.exitLocked("cancel", curSet)
				s.mu.Unlock()
				s.notifyError(errAction, errVal)
				return nil, false, false

			case b == atvv.ButtonRight || b == atvv.ButtonDown:
				errAction = "next"
				errVal = s.stepHeldLocked(b, "next", curSet)
				s.mu.Unlock()
				s.notifyError(errAction, errVal)
				return nil, false, false

			case b == atvv.ButtonLeft || b == atvv.ButtonUp:
				errAction = "prev"
				errVal = s.stepHeldLocked(b, "prev", curSet)
				s.mu.Unlock()
				s.notifyError(errAction, errVal)
				return nil, false, false

			default:
				// Unrelated button pressed while switcher is open: cancel switcher cleanly first,
				// suppress any previously held switcher buttons, and let the new button pass through.
				newSet := make(map[atvv.RemoteButton]bool, len(newlyPressed))
				for _, nb := range newlyPressed {
					newSet[nb] = true
				}
				toSuppress := make(map[atvv.RemoteButton]bool)
				for cb := range curSet {
					if !newSet[cb] {
						toSuppress[cb] = true
					}
				}
				errAction = "cancel"
				errVal = s.exitLocked("cancel", toSuppress)
				filtered := s.filterSuppressedLocked(ordinary)
				s.mu.Unlock()
				s.notifyError(errAction, errVal)
				return filtered, true, false
			}
		}

		// No new button pressed; check if the held navigation/trigger button was released.
		if s.heldButton != "" && !curSet[s.heldButton] {
			s.heldButton = ""
			s.heldDir = ""
			s.repeatGen++
			stopAtvvTimer(&s.repeatTimer)
		}
		// Keep selecting active on release; arm the 15s safety inactivity cancel timer once no nav/trigger key is held.
		if s.heldButton == "" && s.safetyTimer == nil && !s.anyNavButtonHeldLocked(curSet) {
			s.armSafetyTimerLocked()
		}
		s.mu.Unlock()
		return nil, false, false
	}

	// Switcher is idle: check for fast-entry trigger button press.
	for _, b := range newlyPressed {
		if s.suppressed[b] {
			continue
		}
		if isFastAppSwitcherMapping(mappings[b]) {
			s.stopTimersLocked()
			s.state = appSwitcherPendingHold
			s.gen++
			s.repeatGen++
			s.triggerButton = b
			s.heldButton = ""
			s.heldDir = ""
			s.armHoldTimerLocked()
			s.mu.Unlock()
			return nil, false, true
		}
	}

	filtered := s.filterSuppressedLocked(ordinary)
	s.mu.Unlock()
	return filtered, true, false
}

// openFromGesture activates the App Switcher when triggered via DoubleClick, HoldTrigger,
// HoldStart, or SingleClick on a button that also has DoubleClick/Hold mappings.
func (s *appSwitcherSession) openFromGesture(btn atvv.RemoteButton, kind atvv.GestureKind) (resetGestures bool, errAction string, err error) {
	s.mu.Lock()
	if s.state == appSwitcherSelecting {
		s.stopTimersLocked()
		if err := s.callHostLocked("next"); err != nil {
			s.abortAfterStepErrorLocked(err, s.prevOrdinary)
			s.mu.Unlock()
			return false, "next", err
		}
		if s.prevOrdinary[btn] {
			s.heldButton = btn
			s.heldDir = "next"
			s.repeatGen++
			s.armRepeatTimerLocked(appSwitcherRepeatInitialDelay, "next")
		} else {
			s.heldButton = ""
			s.heldDir = ""
			s.armSafetyTimerLocked()
		}
		s.mu.Unlock()
		return false, "", nil
	}

	// Cancel any stale pendingHold defensively before starting gesture entry.
	s.stopTimersLocked()
	s.gen++
	s.repeatGen++
	s.heldButton = ""
	s.heldDir = ""

	if kind == atvv.GestureHoldTrigger || kind == atvv.GestureHoldStart {
		// HoldTrigger / HoldStart enters selecting mode directly and stays open until OK / Back / 15s safety cancel.
		s.state = appSwitcherSelecting
		s.triggerButton = btn
		if err := s.callHostLocked("open"); err != nil {
			s.state = appSwitcherIdle
			s.gen++
			s.mu.Unlock()
			return false, "open", err
		}
		if !s.anyNavButtonHeldLocked(s.prevOrdinary) {
			s.armSafetyTimerLocked()
		}
		s.mu.Unlock()
		return true, "", nil
	}

	// SingleClick / DoubleClick performs instant quick switch (open + confirm).
	s.state = appSwitcherIdle
	errAction, err = s.quickSwitchLocked()
	s.mu.Unlock()
	return false, errAction, err
}

// cancel immediately cancels any pending hold or active App Switcher session and guarantees ⌘ release.
func (s *appSwitcherSession) cancel() error {
	s.mu.Lock()
	switch s.state {
	case appSwitcherIdle:
		s.mu.Unlock()
		return nil
	case appSwitcherPendingHold:
		s.stopTimersLocked()
		s.state = appSwitcherIdle
		s.gen++
		s.repeatGen++
		s.heldButton = ""
		s.heldDir = ""
		for b := range s.prevOrdinary {
			s.suppressed[b] = true
		}
		s.mu.Unlock()
		return nil
	case appSwitcherSelecting:
		err := s.exitLocked("cancel", s.prevOrdinary)
		s.mu.Unlock()
		return err
	default:
		s.mu.Unlock()
		return nil
	}
}

func (s *appSwitcherSession) clearTracking() {
	s.mu.Lock()
	clear(s.prevOrdinary)
	s.prevVoice = false
	clear(s.suppressed)
	s.mu.Unlock()
}

func (s *appSwitcherSession) quickSwitchLocked() (string, error) {
	if err := s.callHostLocked("open"); err != nil {
		return "open", err
	}
	if err := s.callHostLocked("confirm"); err != nil {
		return "confirm", err
	}
	return "", nil
}

func (s *appSwitcherSession) stepHeldLocked(
	btn atvv.RemoteButton,
	dir string,
	curSet map[atvv.RemoteButton]bool,
) error {
	stopAtvvTimer(&s.safetyTimer)
	stopAtvvTimer(&s.repeatTimer)
	s.heldButton = btn
	s.heldDir = dir
	s.repeatGen++

	if err := s.callHostLocked(dir); err != nil {
		s.abortAfterStepErrorLocked(err, curSet)
		return err
	}
	s.armRepeatTimerLocked(appSwitcherRepeatInitialDelay, dir)
	return nil
}

func (s *appSwitcherSession) exitLocked(action string, suppressSet map[atvv.RemoteButton]bool) error {
	s.stopTimersLocked()
	s.state = appSwitcherIdle
	s.gen++
	s.repeatGen++
	s.heldButton = ""
	s.heldDir = ""
	for b := range suppressSet {
		s.suppressed[b] = true
	}
	return s.callHostLocked(action)
}

func (s *appSwitcherSession) abortAfterStepErrorLocked(err error, suppressSet map[atvv.RemoteButton]bool) {
	s.stopTimersLocked()
	s.state = appSwitcherIdle
	s.gen++
	s.repeatGen++
	s.heldButton = ""
	s.heldDir = ""
	for b := range suppressSet {
		s.suppressed[b] = true
	}
	if !errors.Is(err, macos.ErrPermissionDenied) {
		_ = s.callHostLocked("cancel")
	}
}

func (s *appSwitcherSession) armHoldTimerLocked() {
	stopAtvvTimer(&s.holdTimer)
	gen := s.gen
	s.holdTimer = s.sched.AfterFunc(appSwitcherHoldToSelectDelay, func() {
		s.onHoldTimeout(gen)
	})
}

func (s *appSwitcherSession) armSafetyTimerLocked() {
	stopAtvvTimer(&s.safetyTimer)
	gen := s.gen
	s.safetyTimer = s.sched.AfterFunc(appSwitcherSafetyCancelTimeout, func() {
		s.onSafetyTimeout(gen)
	})
}

func (s *appSwitcherSession) armRepeatTimerLocked(delay time.Duration, dir string) {
	stopAtvvTimer(&s.repeatTimer)
	gen := s.gen
	repeatGen := s.repeatGen
	s.repeatTimer = s.sched.AfterFunc(delay, func() {
		s.onRepeatTick(gen, repeatGen, dir)
	})
}

func (s *appSwitcherSession) onHoldTimeout(gen uint64) {
	s.mu.Lock()
	if s.state != appSwitcherPendingHold || s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.holdTimer = nil
	trigBtn := s.triggerButton
	if !s.prevOrdinary[trigBtn] {
		s.state = appSwitcherIdle
		s.gen++
		s.mu.Unlock()
		return
	}

	s.state = appSwitcherSelecting
	s.gen++
	s.repeatGen++
	s.heldButton = ""
	s.heldDir = ""

	if err := s.callHostLocked("open"); err != nil {
		s.state = appSwitcherIdle
		s.gen++
		for b := range s.prevOrdinary {
			s.suppressed[b] = true
		}
		s.mu.Unlock()
		s.notifyError("open", err)
		return
	}
	// Trigger stays held after opening: do not auto-scroll/repeat; wait for release or nav keys.
	s.mu.Unlock()
	s.notifyActivated(trigBtn)
}

func (s *appSwitcherSession) onSafetyTimeout(gen uint64) {
	s.mu.Lock()
	if s.state != appSwitcherSelecting || s.gen != gen {
		s.mu.Unlock()
		return
	}
	err := s.exitLocked("cancel", s.prevOrdinary)
	s.mu.Unlock()
	s.notifyError("cancel", err)
}

func (s *appSwitcherSession) onRepeatTick(gen, repeatGen uint64, dir string) {
	s.mu.Lock()
	if s.state != appSwitcherSelecting || s.gen != gen || s.repeatGen != repeatGen || s.heldButton == "" {
		s.mu.Unlock()
		return
	}
	if err := s.callHostLocked(dir); err != nil {
		s.abortAfterStepErrorLocked(err, s.prevOrdinary)
		s.mu.Unlock()
		s.notifyError(dir, err)
		return
	}
	s.armRepeatTimerLocked(appSwitcherRepeatInterval, dir)
	s.mu.Unlock()
}

func (s *appSwitcherSession) anyNavButtonHeldLocked(curSet map[atvv.RemoteButton]bool) bool {
	if s.triggerButton != "" && curSet[s.triggerButton] {
		return true
	}
	return curSet[atvv.ButtonRight] || curSet[atvv.ButtonDown] || curSet[atvv.ButtonLeft] || curSet[atvv.ButtonUp]
}

func (s *appSwitcherSession) filterSuppressedLocked(ordinary []atvv.RemoteButton) []atvv.RemoteButton {
	filtered := make([]atvv.RemoteButton, 0, len(ordinary))
	for _, b := range ordinary {
		if !s.suppressed[b] {
			filtered = append(filtered, b)
		}
	}
	return filtered
}

func (s *appSwitcherSession) stopTimersLocked() {
	stopAtvvTimer(&s.holdTimer)
	stopAtvvTimer(&s.safetyTimer)
	stopAtvvTimer(&s.repeatTimer)
}

func (s *appSwitcherSession) callHostLocked(action string) error {
	if s.host == nil {
		return nil
	}
	return s.host.AppSwitcherAction(action)
}

func (s *appSwitcherSession) notifyActivated(btn atvv.RemoteButton) {
	if btn != "" && s.onActivated != nil {
		s.onActivated(btn)
	}
}

func (s *appSwitcherSession) notifyError(action string, err error) {
	if err != nil && s.onHostError != nil {
		s.onHostError(action, err)
	}
}

func stopAtvvTimer(h *atvv.TimerHandle) {
	if *h != nil {
		(*h).Stop()
		*h = nil
	}
}

func (c *Controller) onAppSwitcherHostError(action string, err error) {
	if errors.Is(err, macos.ErrPermissionDenied) {
		c.logWarn("hid", fmt.Sprintf("Action app_switcher (%s) blocked: Accessibility permission denied (%v)", action, err))
		c.RefreshPermissions()
		return
	}
	c.logWarn("hid", fmt.Sprintf("Action app_switcher (%s) failed: %v", action, err))
}

func (c *Controller) cancelAppSwitcher() {
	if c.appSwitcher == nil {
		return
	}
	if err := c.appSwitcher.cancel(); err != nil {
		c.logWarn("hid", fmt.Sprintf("App switcher cancel failed: %v", err))
	}
}

func (c *Controller) recordButtonPressStat(btn atvv.RemoteButton, presetID string) {
	if c.store == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	if stats, err := c.store.RecordButtonPress(btn, presetID, c.opts.Now()); err == nil {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		c.snap.Stats = stats
		snap, subs := c.prepareBroadcastLocked()
		c.mu.Unlock()
		broadcast(snap, subs)
	}
}
