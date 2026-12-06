// trial.go: when a new version counts as working (design §4.7): the hub is on the line and
// audiod is alive without a break for ConfirmAfter, all within ConfirmTimeout from the start of
// the trial. The decision is separate from the clock and from how health is checked: Observe
// gets a moment and a "healthy or not" answer, so tests check the deadlines without waiting.
package update

import "time"

// Verdict is the outcome of an observation.
type Verdict int

const (
	Pending  Verdict = iota // still watching
	Confirm                 // ran long enough: confirm
	Rollback                // ran out of time: roll back
)

func (v Verdict) String() string {
	switch v {
	case Confirm:
		return "confirm"
	case Rollback:
		return "rollback"
	default:
		return "pending"
	}
}

// Trial is the trial of one version.
type Trial struct {
	start        time.Time
	confirmAfter time.Duration
	timeout      time.Duration
	healthySince time.Time
	done         bool
}

// NewTrial starts a trial at start; zeros mean ConfirmAfter and ConfirmTimeout.
func NewTrial(start time.Time, confirmAfter, timeout time.Duration) *Trial {
	if confirmAfter <= 0 {
		confirmAfter = ConfirmAfter
	}
	if timeout <= 0 {
		timeout = ConfirmTimeout
	}
	return &Trial{start: start, confirmAfter: confirmAfter, timeout: timeout}
}

// Observe takes the next health sample. A break in health restarts the count:
// a version whose audiod crashes every half minute must not be confirmed. After
// Confirm or Rollback the decision does not change.
func (t *Trial) Observe(now time.Time, healthy bool) Verdict {
	if t.done {
		return Pending
	}
	if healthy {
		if t.healthySince.IsZero() {
			t.healthySince = now
		}
		if now.Sub(t.healthySince) >= t.confirmAfter {
			t.done = true
			return Confirm
		}
	} else {
		t.healthySince = time.Time{}
	}
	if now.Sub(t.start) >= t.timeout {
		t.done = true
		return Rollback
	}
	return Pending
}

// LastRollback tells which version was rolled back recently (and when): after a rollback the restarted
// cheshired reports rolled_back to the hub, not idle.
func (u *Updater) LastRollback() (version string, at time.Time, ok bool) {
	st, ok := u.readRejected()
	if !ok || time.Since(st.At) >= rejectFor {
		return "", time.Time{}, false
	}
	return st.Version, st.At, true
}
