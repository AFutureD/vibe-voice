package bridge

import (
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/modules/macos"
)

type bridgeFakeTimer struct {
	sched    *bridgeFakeScheduler
	deadline time.Time
	fn       func()
	stopped  bool
}

func (f *bridgeFakeTimer) Stop() bool {
	f.sched.mu.Lock()
	defer f.sched.mu.Unlock()
	if f.stopped {
		return false
	}
	f.stopped = true
	return true
}

type bridgeFakeScheduler struct {
	mu     sync.Mutex
	now    time.Time
	timers []*bridgeFakeTimer
}

func newBridgeFakeScheduler() *bridgeFakeScheduler {
	return &bridgeFakeScheduler{now: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)}
}

func (s *bridgeFakeScheduler) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

func (s *bridgeFakeScheduler) AfterFunc(d time.Duration, f func()) atvv.TimerHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	ft := &bridgeFakeTimer{sched: s, deadline: s.now.Add(d), fn: f}
	s.timers = append(s.timers, ft)
	return ft
}

func (s *bridgeFakeScheduler) Advance(d time.Duration) {
	s.mu.Lock()
	target := s.now.Add(d)
	s.mu.Unlock()

	for {
		s.mu.Lock()
		sort.SliceStable(s.timers, func(i, j int) bool {
			return s.timers[i].deadline.Before(s.timers[j].deadline)
		})
		var next *bridgeFakeTimer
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

func newAppSwitcherTestController(t *testing.T) (*Controller, *fakeBLEManager, *fakeMacOSHost, *bridgeFakeScheduler) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	mgr := newFakeBLEManager()
	host := newFakeMacOSHost()
	sched := newBridgeFakeScheduler()
	ctrl := NewController(mgr, host, st, Options{
		ScanWindow:             5 * time.Second,
		PermissionPollInterval: -1,
		Now:                    sched.Now,
		GestureScheduler:       sched,
	})
	ctrl.Start()
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().HIDActive }, "HID active")
	return ctrl, mgr, host, sched
}

// enterSelectingByHoldTV holds ButtonTV past the 320ms threshold and releases it, leaving the HUD open in selecting state.
func enterSelectingByHoldTV(t *testing.T, host *fakeMacOSHost, sched *bridgeFakeScheduler) {
	t.Helper()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(appSwitcherHoldToSelectDelay)
	host.emitHID()
}

func TestAppSwitcherShortTapInstantQuickSwitch(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	// Press TV -> enters pendingHold, does NOT open HUD yet (zero flicker).
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	if got := host.getAppSwitcherActions(); len(got) != 0 {
		t.Fatalf("on TV down (<320ms): actions = %v, want []", got)
	}

	// Still under 320ms -> still no HUD open.
	sched.Advance(appSwitcherHoldToSelectDelay - time.Millisecond)
	if got := host.getAppSwitcherActions(); len(got) != 0 {
		t.Fatalf("at 319ms while held: actions = %v, want []", got)
	}

	// Release TV before 320ms -> instant quick switch (open + confirm), zero lingering Command.
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "confirm"}) {
		t.Fatalf("on short TV release: actions = %v, want [open confirm]", got)
	}

	// Advancing time long past hold & safety timers emits nothing else.
	sched.Advance(20 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "confirm"}) {
		t.Fatalf("after 20s idle: actions = %v, want [open confirm]", got)
	}

	// Stats recorded once for this quick switch.
	snap := ctrl.Snapshot()
	if snap.Stats.TotalPresses != 1 || snap.Stats.ButtonCounts[atvv.ButtonTV] != 1 || snap.Stats.ActionCounts["app_switcher"] != 1 {
		t.Fatalf("unexpected stats after short tap: %+v", snap.Stats)
	}

	// Explicit HoldTrigger on TV bypasses fast-entry so short tap quick-switches and hold executes Hold.Action!
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.LongPressMs = 450
		m := s.ButtonMappings[atvv.ButtonTV]
		m.Hold = store.HoldConfig{Kind: atvv.HoldTrigger, Action: "lock_screen"}
		s.ButtonMappings[atvv.ButtonTV] = m
	})
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(80 * time.Millisecond)
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "confirm"}) {
		t.Fatalf("short tap with explicit HoldTrigger: actions = %v, want [open confirm]", got)
	}

	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(450 * time.Millisecond)
	host.emitHID()
	if got := host.getAppSwitcherActions(); len(got) != 0 {
		t.Fatalf("hold >= LongPressMs with HoldTrigger(lock_screen) must not open switcher, got %v", got)
	}
	foundLock := false
	for _, ev := range host.getEvents() {
		if ev.kind == "key_stroke" && ev.n == 12 {
			foundLock = true
		}
	}
	if !foundLock {
		t.Fatalf("expected HoldTrigger(lock_screen) to emit keyCode 12, got %+v", host.getEvents())
	}
}

func TestAppSwitcherHoldSelectReleaseKeepOpenDpadAndOKConfirmNoKeyLeak(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	// 1. Press and hold TV -> does NOT open before 320ms.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(appSwitcherHoldToSelectDelay - time.Millisecond)
	if got := host.getAppSwitcherActions(); len(got) != 0 {
		t.Fatalf("at 319ms: actions = %v, want []", got)
	}

	// 2. Cross 320ms -> enters selecting and calls open.
	sched.Advance(time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("at 320ms: actions = %v, want [open]", got)
	}

	// 3. Keeping TV held for 2s MUST NOT auto-scroll/repeat or time out.
	sched.Advance(2 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("while holding TV after open: actions = %v, want [open]", got)
	}

	// 4. Release TV -> MUST KEEP selecting open (NO confirm at 1.1s or 3s!).
	host.emitHID()
	sched.Advance(1100 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("at 1.1s after releasing TV: actions = %v, want [open]", got)
	}
	sched.Advance(2 * time.Second) // 3.1s total after release
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("at 3.1s after releasing TV: actions = %v, want [open]", got)
	}

	// 5. D-pad single taps navigate Right/Down (next) and Left/Up (prev).
	for _, btn := range []atvv.RemoteButton{atvv.ButtonRight, atvv.ButtonDown, atvv.ButtonLeft, atvv.ButtonUp} {
		sched.Advance(100 * time.Millisecond)
		host.emitHID(atvv.ButtonUsage(btn))
		sched.Advance(50 * time.Millisecond)
		host.emitHID()
	}
	wantNav := []string{"open", "next", "next", "prev", "prev"}
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, wantNav) {
		t.Fatalf("after D-pad taps: actions = %v, want %v", got, wantNav)
	}

	// 6. Holding Right for 750ms -> immediate next + repeats at 320ms, 500ms, 680ms (4 nexts).
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonRight))
	sched.Advance(750 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"next", "next", "next", "next"}) {
		t.Fatalf("holding Right for 750ms: actions = %v, want [next next next next]", got)
	}
	host.emitHID()

	// 7. Holding Left for 750ms -> immediate prev + repeats at 320ms, 500ms, 680ms (4 prevs).
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonLeft))
	sched.Advance(750 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"prev", "prev", "prev", "prev"}) {
		t.Fatalf("holding Left for 750ms: actions = %v, want [prev prev prev prev]", got)
	}
	host.emitHID()

	// 8. Press OK -> confirms immediately on key-down.
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"confirm"}) {
		t.Fatalf("on OK down: actions = %v, want [confirm]", got)
	}

	// Release OK and advance timers -> MUST NOT leak Return (keyCode 36)!
	sched.Advance(80 * time.Millisecond)
	host.emitHID()
	sched.Advance(20 * time.Second)

	for _, ev := range host.getEvents() {
		if ev.kind == "key_stroke" {
			t.Fatalf("OK release leaked a stray keystroke: %+v", host.getEvents())
		}
	}

	// Stats recorded exactly once for the whole hold-to-select session.
	snap := ctrl.Snapshot()
	if snap.Stats.TotalPresses != 1 || snap.Stats.ButtonCounts[atvv.ButtonTV] != 1 || snap.Stats.ActionCounts["app_switcher"] != 1 {
		t.Fatalf("unexpected stats after hold-select session: %+v", snap.Stats)
	}

	// 9. Subsequent normal OK tap emits Return (36).
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	sched.Advance(50 * time.Millisecond)
	host.emitHID()
	foundReturn := false
	for _, ev := range host.getEvents() {
		if ev.kind == "key_stroke" && ev.n == 36 {
			foundReturn = true
		}
	}
	if !foundReturn {
		t.Fatalf("expected normal OK tap after switcher exit to emit Return (36), got %+v", host.getEvents())
	}
}

func TestAppSwitcherBackAndPowerCancelNoKeyLeak(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	// 1. Hold TV -> release TV -> Back cancels without leaking Delete (51).
	enterSelectingByHoldTV(t, host, sched)
	host.emitHID(atvv.ButtonUsage(atvv.ButtonBack))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
		t.Fatalf("on Back down: actions = %v, want [open cancel]", got)
	}
	sched.Advance(60 * time.Millisecond)
	host.emitHID()
	sched.Advance(20 * time.Second)

	for _, ev := range host.getEvents() {
		if ev.kind == "key_stroke" {
			t.Fatalf("Back cancel leaked a stray keystroke: %+v", host.getEvents())
		}
	}

	// 2. Hold TV -> release TV -> Power cancels without leaking Esc (53).
	host.clearEvents()
	enterSelectingByHoldTV(t, host, sched)
	host.emitHID(atvv.ButtonUsage(atvv.ButtonPower))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
		t.Fatalf("on Power down: actions = %v, want [open cancel]", got)
	}
	sched.Advance(60 * time.Millisecond)
	host.emitHID()
	sched.Advance(20 * time.Second)

	for _, ev := range host.getEvents() {
		if ev.kind == "key_stroke" {
			t.Fatalf("Power cancel leaked a stray keystroke: %+v", host.getEvents())
		}
	}
}

func TestAppSwitcherPressTVAgainInSelectingStepsNextAndRepeats(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	enterSelectingByHoldTV(t, host, sched)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("after entering selecting: actions = %v, want [open]", got)
	}

	// Tap TV again -> steps next.
	sched.Advance(200 * time.Millisecond)
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(60 * time.Millisecond)
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next"}) {
		t.Fatalf("after tapping TV again: actions = %v, want [open next]", got)
	}

	// Hold TV again for 750ms -> immediate next + repeats at 320ms, 500ms, 680ms.
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(750 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"next", "next", "next", "next"}) {
		t.Fatalf("holding TV again in selecting: actions = %v, want [next next next next]", got)
	}
	host.emitHID()

	// Still in selecting after release; OK confirms.
	sched.Advance(3 * time.Second)
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"next", "next", "next", "next", "confirm"}) {
		t.Fatalf("confirm after TV repeat: actions = %v", got)
	}
}

func TestAppSwitcherSeamlessTwoHandedTransitionFromPendingHold(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	// 1. Press TV (<320ms) and press Right while TV is still held -> immediate open + next!
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(80 * time.Millisecond)
	if got := host.getAppSwitcherActions(); len(got) != 0 {
		t.Fatalf("before Right press: actions = %v, want []", got)
	}

	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV), atvv.ButtonUsage(atvv.ButtonRight))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next"}) {
		t.Fatalf("on two-handed TV+Right: actions = %v, want [open next]", got)
	}

	// Hold timer was cancelled, so crossing 320ms does NOT call open again (Right repeats at 320ms -> next).
	sched.Advance(320 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next", "next"}) {
		t.Fatalf("after 320ms holding Right: actions = %v, want [open next next]", got)
	}

	// Release Right and TV -> stays in selecting -> OK confirms.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	host.emitHID()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next", "next", "confirm"}) {
		t.Fatalf("after OK confirm: actions = %v, want [open next next confirm]", got)
	}

	// Stats recorded once.
	snap := ctrl.Snapshot()
	if snap.Stats.TotalPresses != 1 || snap.Stats.ActionCounts["app_switcher"] != 1 {
		t.Fatalf("expected 1 press for two-handed session, got %+v", snap.Stats)
	}

	// 2. Two-handed TV + Left -> immediate open + prev!
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(50 * time.Millisecond)
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV), atvv.ButtonUsage(atvv.ButtonLeft))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "prev"}) {
		t.Fatalf("on two-handed TV+Left: actions = %v, want [open prev]", got)
	}
	host.emitHID(atvv.ButtonUsage(atvv.ButtonBack))
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "prev", "cancel"}) {
		t.Fatalf("after Back cancel: actions = %v, want [open prev cancel]", got)
	}
}

func TestAppSwitcherSafetyTimeoutCancelAndOverlappingReleaseOrder(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	// 1. Hold TV past 320ms and keep holding TV for 20s (> 15s safety timeout) -> MUST NOT cancel while held.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(appSwitcherHoldToSelectDelay)
	sched.Advance(20 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("while TV stays held for 20s: actions = %v, want [open]", got)
	}

	// 2. While TV is still held, press Right -> steps next.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV), atvv.ButtonUsage(atvv.ButtonRight))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next"}) {
		t.Fatalf("on TV+Right: actions = %v, want [open next]", got)
	}

	// 3. Release Right FIRST while TV is still held -> repeat stops, safety timer MUST NOT arm yet.
	sched.Advance(80 * time.Millisecond)
	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	sched.Advance(20 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next"}) {
		t.Fatalf("while TV still held after releasing Right: actions = %v, want [open next]", got)
	}

	// 4. Release TV -> no nav/trigger button held -> 15s safety timer arms now!
	host.emitHID()
	sched.Advance(appSwitcherSafetyCancelTimeout - time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next"}) {
		t.Fatalf("at 14.999s idle: actions = %v, want [open next]", got)
	}

	// 5. Navigation resets the 15s safety timer cleanly.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonLeft))
	sched.Advance(50 * time.Millisecond)
	host.emitHID()
	sched.Advance(appSwitcherSafetyCancelTimeout - time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next", "prev"}) {
		t.Fatalf("at 14.999s after Left tap: actions = %v, want [open next prev]", got)
	}

	// 6. Crossing 15s idle -> calls cancel (NOT confirm) to release Command safely without switching apps.
	sched.Advance(2 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next", "prev", "cancel"}) {
		t.Fatalf("after 15s safety inactivity timeout: actions = %v, want [open next prev cancel]", got)
	}
}

func TestAppSwitcherFailSafeCleanupInPendingHoldAndSelecting(t *testing.T) {
	// 1. BLE Disconnect cancels BOTH pendingHold and selecting cleanly.
	t.Run("BLEDisconnect", func(t *testing.T) {
		// 1a. pendingHold: cancels hold timer without emitting host cancel.
		ctrl, mgr, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		dev := newFakeRC003Device("rc-sw-disc-1", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
		dev.onWrite = func(svc, ch string, data []byte, withResp bool) {
			if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
				dev.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
			}
		}
		mgr.devices[dev.id] = dev
		ctrl.Connect(dev.id)
		waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().Phase == PhaseReady }, "ready")

		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(100 * time.Millisecond)
		dev.simulateDisconnect()
		waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().ConnectedDevice == nil }, "disconnected")

		sched.Advance(time.Second)
		host.emitHID()
		if got := host.getAppSwitcherActions(); len(got) != 0 {
			t.Fatalf("disconnect during pendingHold should emit no host actions, got %v", got)
		}

		// 1b. selecting: calls cancel to release Command.
		ctrl2, mgr2, host2, sched2 := newAppSwitcherTestController(t)
		defer ctrl2.Close()

		dev2 := newFakeRC003Device("rc-sw-disc-2", "Xiaomi Bluetooth Remote 2 Pro", "RC003")
		dev2.onWrite = func(svc, ch string, data []byte, withResp bool) {
			if len(data) > 0 && data[0] == atvv.OpcodeGetCaps {
				dev2.emitNotify(atvv.ServiceATVV, atvv.CharControl, []byte{0x0B, 0x01, 0x00, 0x03, 0x03, 0x00, 0x78})
			}
		}
		mgr2.devices[dev2.id] = dev2
		ctrl2.Connect(dev2.id)
		waitForCondition(t, time.Second, func() bool { return ctrl2.Snapshot().Phase == PhaseReady }, "ready")

		enterSelectingByHoldTV(t, host2, sched2)
		dev2.simulateDisconnect()
		waitForCondition(t, time.Second, func() bool {
			return reflect.DeepEqual(host2.getAppSwitcherActions(), []string{"open", "cancel"})
		}, "cancel on BLE disconnect in selecting")
	})

	// 2. Disable CustomMappingEnabled cancels BOTH pendingHold and selecting.
	t.Run("DisableCustomMapping", func(t *testing.T) {
		ctrl, _, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		// pendingHold
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(100 * time.Millisecond)
		ctrl.UpdateSettings(func(s *store.Settings) { s.CustomMappingEnabled = false })
		sched.Advance(time.Second)
		host.emitHID()
		if got := host.getAppSwitcherActions(); len(got) != 0 {
			t.Fatalf("disabling custom mapping during pendingHold: got %v, want []", got)
		}

		// re-enable, then selecting
		ctrl.UpdateSettings(func(s *store.Settings) { s.CustomMappingEnabled = true })
		enterSelectingByHoldTV(t, host, sched)
		ctrl.UpdateSettings(func(s *store.Settings) { s.CustomMappingEnabled = false })
		if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
			t.Fatalf("disabling custom mapping during selecting: got %v, want [open cancel]", got)
		}
	})

	// 3. Close() cancels BOTH pendingHold and selecting.
	t.Run("Close", func(t *testing.T) {
		ctrl1, _, host1, sched1 := newAppSwitcherTestController(t)
		host1.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched1.Advance(100 * time.Millisecond)
		ctrl1.Close()
		sched1.Advance(time.Second)
		if got := host1.getAppSwitcherActions(); len(got) != 0 {
			t.Fatalf("Close() during pendingHold: got %v, want []", got)
		}

		ctrl2, _, host2, sched2 := newAppSwitcherTestController(t)
		enterSelectingByHoldTV(t, host2, sched2)
		ctrl2.Close()
		if got := host2.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
			t.Fatalf("Close() during selecting: got %v, want [open cancel]", got)
		}
	})

	// 4. RestoreDefaultMappings, ImportConfig, and Accessibility revocation cancel BOTH states.
	t.Run("RestoreImportAndAccessibilityRevoked", func(t *testing.T) {
		ctrl, _, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		// RestoreDefaultMappings in pendingHold & selecting
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(100 * time.Millisecond)
		ctrl.RestoreDefaultMappings()
		sched.Advance(time.Second)
		host.emitHID()
		if got := host.getAppSwitcherActions(); len(got) != 0 {
			t.Fatalf("RestoreDefaultMappings in pendingHold: got %v, want []", got)
		}

		enterSelectingByHoldTV(t, host, sched)
		ctrl.RestoreDefaultMappings()
		if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
			t.Fatalf("RestoreDefaultMappings in selecting: got %v, want [open cancel]", got)
		}

		// ImportConfig in pendingHold & selecting
		host.clearEvents()
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(100 * time.Millisecond)
		if _, err := ctrl.ImportConfig([]byte(`{"language":"en"}`)); err != nil {
			t.Fatalf("ImportConfig: %v", err)
		}
		sched.Advance(time.Second)
		host.emitHID()
		if got := host.getAppSwitcherActions(); len(got) != 0 {
			t.Fatalf("ImportConfig in pendingHold: got %v, want []", got)
		}

		enterSelectingByHoldTV(t, host, sched)
		if _, err := ctrl.ImportConfig([]byte(`{"language":"en"}`)); err != nil {
			t.Fatalf("ImportConfig: %v", err)
		}
		if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
			t.Fatalf("ImportConfig in selecting: got %v, want [open cancel]", got)
		}

		// Accessibility revoked in selecting
		host.clearEvents()
		enterSelectingByHoldTV(t, host, sched)
		host.setPermissions(macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "denied",
		})
		ctrl.RefreshPermissions()
		if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
			t.Fatalf("Accessibility revoked in selecting: got %v, want [open cancel]", got)
		}
	})

	// 5. Pressing Voice or an unrelated button (VolUp) cancels BOTH pendingHold and selecting cleanly.
	t.Run("VoiceAndUnrelatedButton", func(t *testing.T) {
		ctrl, _, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		// 5a. Voice during pendingHold cancels hold timer cleanly without emitting host actions.
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(100 * time.Millisecond)
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV), atvv.ButtonUsage(atvv.ButtonVoice))
		sched.Advance(time.Second)
		host.emitHID()
		if got := host.getAppSwitcherActions(); len(got) != 0 {
			t.Fatalf("Voice during pendingHold: got %v, want []", got)
		}

		// 5b. Unrelated button (VolUp) during pendingHold cancels pendingHold and executes volume_up.
		host.clearEvents()
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(100 * time.Millisecond)
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV), atvv.ButtonUsage(atvv.ButtonVolUp))
		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(time.Second)
		host.emitHID()

		if got := host.getAppSwitcherActions(); len(got) != 0 {
			t.Fatalf("VolUp during pendingHold should not open switcher, got %v", got)
		}
		foundVolUp := false
		for _, ev := range host.getEvents() {
			if ev.kind == "media" && ev.label == "volume_up" {
				foundVolUp = true
			}
		}
		if !foundVolUp {
			t.Fatalf("expected VolUp during pendingHold to emit volume_up, got %+v", host.getEvents())
		}

		// 5c. Voice during selecting cancels switcher cleanly.
		host.clearEvents()
		enterSelectingByHoldTV(t, host, sched)
		host.emitHID(atvv.ButtonUsage(atvv.ButtonVoice))
		if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
			t.Fatalf("Voice during selecting: got %v, want [open cancel]", got)
		}
		host.emitHID()

		// 5d. Unrelated button (VolUp) during selecting cancels switcher FIRST, then executes volume_up.
		host.clearEvents()
		enterSelectingByHoldTV(t, host, sched)
		host.emitHID(atvv.ButtonUsage(atvv.ButtonVolUp))
		host.emitHID()

		evs := host.getEvents()
		if len(evs) < 3 ||
			evs[0].kind != "app_switcher" || evs[0].label != "open" ||
			evs[1].kind != "app_switcher" || evs[1].label != "cancel" ||
			evs[2].kind != "media" || evs[2].label != "volume_up" {
			t.Fatalf("expected [open, cancel, volume_up] ordering, got %+v", evs)
		}
	})
}

func TestAppSwitcherGestureEntryFallback(t *testing.T) {
	ctrl, _, host, sched := newAppSwitcherTestController(t)
	defer ctrl.Close()

	// Map app_switcher to DoubleClick on ButtonMenu and HoldTrigger on ButtonHome.
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.DoubleClickMs = 200
		s.LongPressMs = 500
		mMenu := s.ButtonMappings[atvv.ButtonMenu]
		mMenu.DoubleClick = "app_switcher"
		s.ButtonMappings[atvv.ButtonMenu] = mMenu

		mHome := s.ButtonMappings[atvv.ButtonHome]
		mHome.Hold = store.HoldConfig{Kind: atvv.HoldTrigger, Action: "app_switcher"}
		s.ButtonMappings[atvv.ButtonHome] = mHome
	})

	// 1. Double-click ButtonMenu -> instant quick switch (open + confirm).
	host.emitHID(atvv.ButtonUsage(atvv.ButtonMenu))
	sched.Advance(40 * time.Millisecond)
	host.emitHID()
	sched.Advance(80 * time.Millisecond)
	host.emitHID(atvv.ButtonUsage(atvv.ButtonMenu))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "confirm"}) {
		t.Fatalf("on Menu double-click: actions = %v, want [open confirm]", got)
	}
	sched.Advance(40 * time.Millisecond)
	host.emitHID()
	sched.Advance(20 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "confirm"}) {
		t.Fatalf("after Menu double-click release: actions = %v, want [open confirm]", got)
	}

	// 2. Long-press ButtonHome -> enters selecting directly; releasing Home keeps HUD open until OK or 15s safety cancel.
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonHome))
	sched.Advance(500 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("on Home long-press: actions = %v, want [open]", got)
	}
	sched.Advance(50 * time.Millisecond)
	host.emitHID()

	// Stays open past 3s!
	sched.Advance(3 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("after releasing long-pressed Home (3s): actions = %v, want [open]", got)
	}

	// Navigate with Right, then confirm with OK.
	host.emitHID(atvv.ButtonUsage(atvv.ButtonRight))
	host.emitHID()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "next", "confirm"}) {
		t.Fatalf("long-press selecting + Right + OK: actions = %v, want [open next confirm]", got)
	}

	// 2b. Long-press ButtonHome -> release -> 15s safety inactivity timeout calls cancel.
	host.clearEvents()
	host.emitHID(atvv.ButtonUsage(atvv.ButtonHome))
	sched.Advance(500 * time.Millisecond)
	host.emitHID()
	sched.Advance(appSwitcherSafetyCancelTimeout + time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
		t.Fatalf("long-press selecting 15s safety cancel: actions = %v, want [open cancel]", got)
	}

	// 3. SingleClick="app_switcher" WITH DoubleClick also set -> waits DoubleClickDelay, then quick switch (open + confirm).
	host.clearEvents()
	ctrl.UpdateSettings(func(s *store.Settings) {
		mTV := s.ButtonMappings[atvv.ButtonTV]
		mTV.SingleClick = "app_switcher"
		mTV.DoubleClick = "mission_control"
		s.ButtonMappings[atvv.ButtonTV] = mTV
	})

	host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
	if got := host.getAppSwitcherActions(); len(got) != 0 {
		t.Fatalf("with DoubleClick also set, TV down should not fast-enter: got %v", got)
	}
	sched.Advance(40 * time.Millisecond)
	host.emitHID()
	if got := host.getAppSwitcherActions(); len(got) != 0 {
		t.Fatalf("before DoubleClickDelay expires, should not switch yet: got %v", got)
	}
	sched.Advance(200 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "confirm"}) {
		t.Fatalf("after DoubleClickDelay expires: actions = %v, want [open confirm]", got)
	}

	// 4. HoldKeep with app_switcher (immediate on Press -> enters selecting directly and stays open on Release).
	host.clearEvents()
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.ButtonMappings[atvv.ButtonHome] = store.ButtonMapping{
			SingleClick: "app_switcher",
			Hold:        store.HoldConfig{Kind: atvv.HoldKeep},
		}
	})
	host.emitHID(atvv.ButtonUsage(atvv.ButtonHome))
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("immediate HoldKeep(app_switcher) Press: actions = %v, want [open]", got)
	}
	sched.Advance(60 * time.Millisecond)
	host.emitHID()
	sched.Advance(2 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("immediate HoldKeep(app_switcher) Release must keep selecting, got %v", got)
	}
	host.emitHID(atvv.ButtonUsage(atvv.ButtonOK))
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "confirm"}) {
		t.Fatalf("OK confirm after HoldKeep(app_switcher): actions = %v, want [open confirm]", got)
	}

	// 5. Delayed HoldKeep with app_switcher (SingleClick=show_desktop, Hold={Kind: HoldKeep, Action: app_switcher}).
	host.clearEvents()
	ctrl.UpdateSettings(func(s *store.Settings) {
		s.LongPressMs = 500
		s.ButtonMappings[atvv.ButtonHome] = store.ButtonMapping{
			SingleClick: "show_desktop",
			Hold:        store.HoldConfig{Kind: atvv.HoldKeep, Action: "app_switcher"},
		}
	})
	host.emitHID(atvv.ButtonUsage(atvv.ButtonHome))
	sched.Advance(500 * time.Millisecond)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("delayed HoldKeep(app_switcher) at 500ms: actions = %v, want [open]", got)
	}
	host.emitHID()
	sched.Advance(2 * time.Second)
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open"}) {
		t.Fatalf("delayed HoldKeep(app_switcher) Release must keep selecting, got %v", got)
	}
	host.emitHID(atvv.ButtonUsage(atvv.ButtonBack))
	host.emitHID()
	if got := host.getAppSwitcherActions(); !reflect.DeepEqual(got, []string{"open", "cancel"}) {
		t.Fatalf("Back cancel after delayed HoldKeep(app_switcher): actions = %v, want [open cancel]", got)
	}
}

func TestAppSwitcherPermissionDeniedRollsBackAndRefreshes(t *testing.T) {
	// 1. Permission denied on short tap quick switch.
	t.Run("ShortTap", func(t *testing.T) {
		ctrl, _, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		host.mu.Lock()
		host.appSwitcherErr = macos.ErrPermissionDenied
		host.mu.Unlock()
		host.setPermissions(macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "denied",
		})

		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(50 * time.Millisecond)
		host.emitHID()

		waitForCondition(t, time.Second, func() bool {
			return ctrl.Snapshot().Permissions.Accessibility == "denied"
		}, "RefreshPermissions triggered after ErrPermissionDenied on short tap")

		snap := ctrl.Snapshot()
		if snap.Stats.TotalPresses != 0 {
			t.Fatalf("expected 0 presses recorded when AppSwitcherAction denied, got %+v", snap.Stats)
		}
	})

	// 2. Permission denied on hold-to-select (320ms timer).
	t.Run("HoldToSelect", func(t *testing.T) {
		ctrl, _, host, sched := newAppSwitcherTestController(t)
		defer ctrl.Close()

		host.mu.Lock()
		host.appSwitcherErr = macos.ErrPermissionDenied
		host.mu.Unlock()
		host.setPermissions(macos.PermissionStatus{
			Bluetooth:       "granted",
			InputMonitoring: "granted",
			Accessibility:   "denied",
		})

		host.emitHID(atvv.ButtonUsage(atvv.ButtonTV))
		sched.Advance(appSwitcherHoldToSelectDelay)
		host.emitHID()

		waitForCondition(t, time.Second, func() bool {
			return ctrl.Snapshot().Permissions.Accessibility == "denied"
		}, "RefreshPermissions triggered after ErrPermissionDenied on hold-to-select")

		snap := ctrl.Snapshot()
		if snap.Stats.TotalPresses != 0 {
			t.Fatalf("expected 0 presses recorded when hold-to-select denied, got %+v", snap.Stats)
		}
	})
}
