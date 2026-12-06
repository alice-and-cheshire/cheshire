package update

import (
	"testing"
	"time"
)

var trialStart = time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)

func at(d time.Duration) time.Time { return trialStart.Add(d) }

// Healthy for a minute in a row: confirmed.
func TestTrialConfirmsAfterContinuousHealth(t *testing.T) {
	tr := NewTrial(trialStart, 0, 0)
	for s := time.Duration(0); s < ConfirmAfter; s += 5 * time.Second {
		if v := tr.Observe(at(s), true); v != Pending {
			t.Fatalf("at %v: %v", s, v)
		}
	}
	if v := tr.Observe(at(ConfirmAfter), true); v != Confirm {
		t.Fatalf("after a minute: %v", v)
	}
	if v := tr.Observe(at(ConfirmTimeout), false); v != Pending {
		t.Fatalf("after the decision: %v", v)
	}
}

// A break in health resets the count; missing the deadline means a rollback.
func TestTrialRollsBackWhenFlapping(t *testing.T) {
	tr := NewTrial(trialStart, time.Minute, 5*time.Minute)
	for s := time.Duration(0); s < 5*time.Minute; s += 5 * time.Second {
		healthy := (s/(30*time.Second))%2 == 0 // half a minute alive, half a minute not
		if v := tr.Observe(at(s), healthy); v != Pending {
			t.Fatalf("at %v: %v", s, v)
		}
	}
	if v := tr.Observe(at(5*time.Minute), true); v != Rollback {
		t.Fatalf("at the deadline: %v", v)
	}
}

// Health that starts late but lasts until the deadline is a confirmation, not a rollback.
func TestTrialConfirmsAtTimeoutBoundary(t *testing.T) {
	tr := NewTrial(trialStart, time.Minute, 5*time.Minute)
	tr.Observe(at(4*time.Minute), true)
	if v := tr.Observe(at(5*time.Minute), true); v != Confirm {
		t.Fatalf("%v", v)
	}
}

func TestVerdictString(t *testing.T) {
	if Pending.String() != "pending" || Confirm.String() != "confirm" || Rollback.String() != "rollback" {
		t.Fatal("names")
	}
}

func TestLastRollback(t *testing.T) {
	u := &Updater{BinDir: t.TempDir()}
	if _, _, ok := u.LastRollback(); ok {
		t.Fatal("no rollback happened")
	}
	if err := u.writeJSON(rejectedFile, rejectedState{Version: "v7", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if v, _, ok := u.LastRollback(); !ok || v != "v7" {
		t.Fatalf("%q %v", v, ok)
	}
	if err := u.writeJSON(rejectedFile, rejectedState{Version: "v6", At: time.Now().Add(-rejectFor)}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := u.LastRollback(); ok {
		t.Fatal("old rollback")
	}
}
