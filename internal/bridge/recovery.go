package bridge

import "time"

// RecoveryBudget enforces bounded automatic BLE recovery episodes:
//   - max 3 attempts per 60-second episode
//   - max 6 attempts per rolling 10-minute (600s) window
//   - exponential backoff (3s -> 10s -> 20s -> 40s -> 60s cap)
//   - 60-second cached-target bypass cooldown after a failed cached-target connect
type RecoveryBudget struct {
	now func() time.Time

	episodeWindow     time.Duration
	rollingWindow     time.Duration
	maxPerEpisode     int
	maxPerRolling     int
	cachedCooldown    time.Duration
	baseDelay         time.Duration
	maxDelay          time.Duration

	episodeStart        time.Time
	episodeAttempts     int
	rollingAttemptTimes []time.Time
	consecutiveFailures int
	bypassCachedUntil   time.Time
}

// NewRecoveryBudget creates a RecoveryBudget with the specification's default limits.
func NewRecoveryBudget(now func() time.Time) *RecoveryBudget {
	if now == nil {
		now = time.Now
	}
	return &RecoveryBudget{
		now:            now,
		episodeWindow:  60 * time.Second,
		rollingWindow:  10 * time.Minute,
		maxPerEpisode:  3,
		maxPerRolling:  6,
		cachedCooldown: 60 * time.Second,
		baseDelay:      3 * time.Second,
		maxDelay:       60 * time.Second,
	}
}

// NextDelay returns whether another automatic recovery attempt is permitted right now
// and the backoff delay to wait before starting it.
func (r *RecoveryBudget) NextDelay() (time.Duration, bool) {
	now := r.now()
	r.pruneRolling(now)

	if len(r.rollingAttemptTimes) >= r.maxPerRolling {
		return 0, false
	}
	if !r.episodeStart.IsZero() && now.Sub(r.episodeStart) <= r.episodeWindow {
		if r.episodeAttempts >= r.maxPerEpisode {
			return 0, false
		}
	}

	delay := r.backoffDelay()
	return delay, true
}

// RecordAttempt records that a recovery attempt has been initiated.
func (r *RecoveryBudget) RecordAttempt() {
	now := r.now()
	r.pruneRolling(now)
	if r.episodeStart.IsZero() || now.Sub(r.episodeStart) > r.episodeWindow {
		r.episodeStart = now
		r.episodeAttempts = 0
	}
	r.episodeAttempts++
	r.rollingAttemptTimes = append(r.rollingAttemptTimes, now)
}

// RecordFailure records a failed attempt, updating exponential backoff and optional cached-target cooldown.
func (r *RecoveryBudget) RecordFailure(bypassCachedTarget bool) {
	r.consecutiveFailures++
	if bypassCachedTarget {
		r.bypassCachedUntil = r.now().Add(r.cachedCooldown)
	}
}

// RecordReady resets episode/failure counters after reaching Ready.
func (r *RecoveryBudget) RecordReady() {
	r.episodeStart = time.Time{}
	r.episodeAttempts = 0
	r.consecutiveFailures = 0
	r.bypassCachedUntil = time.Time{}
}

// ResetManual clears episode exhaustion for a user-initiated ReconnectNow().
func (r *RecoveryBudget) ResetManual() {
	r.episodeStart = time.Time{}
	r.episodeAttempts = 0
	r.consecutiveFailures = 0
}

// BypassCachedTarget reports whether cached-target retrieval should be skipped temporarily.
func (r *RecoveryBudget) BypassCachedTarget() bool {
	if r.bypassCachedUntil.IsZero() {
		return false
	}
	return r.now().Before(r.bypassCachedUntil)
}

func (r *RecoveryBudget) pruneRolling(now time.Time) {
	cutoff := now.Add(-r.rollingWindow)
	keep := r.rollingAttemptTimes[:0]
	for _, ts := range r.rollingAttemptTimes {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	r.rollingAttemptTimes = keep
}

func (r *RecoveryBudget) backoffDelay() time.Duration {
	switch r.consecutiveFailures {
	case 0:
		return 100 * time.Millisecond
	case 1:
		return r.baseDelay // 3s
	case 2:
		return 10 * time.Second
	default:
		d := 10 * time.Second
		for i := 2; i < r.consecutiveFailures; i++ {
			d *= 2
			if d >= r.maxDelay {
				return r.maxDelay
			}
		}
		if d > r.maxDelay {
			return r.maxDelay
		}
		return d
	}
}
