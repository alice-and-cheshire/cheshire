package main

import (
	"errors"
	"math"
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// caSpotter is the «Алиса» spotter with a counter-activation score.
type caSpotter struct {
	fakeSpotter
	score float32
	err   error
	asked []string
}

func (c *caSpotter) CounteractivationScore(model string) (float32, error) {
	c.asked = append(c.asked, model)
	return c.score, c.err
}

func wakesOf(msgs []*devicev1.FromAudio) []*stationv1.WakeDetected {
	var out []*stationv1.WakeDetected
	for _, m := range msgs {
		if w := m.GetWake(); w != nil {
			out = append(out, w)
		}
	}
	return out
}

// The counter-activation score is read right after confirmation and goes into WakeDetected.
func TestWakeCarriesCounteractivationScore(t *testing.T) {
	sp := &caSpotter{score: 9.27}
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Spotter: sp, CAScore: true, Stats: st})
	sp.push(yevil.EventConfirmationNPU)
	e.drainWakeSpotter()
	w := wakesOf(drain(e.out))
	if len(w) != 1 || w[0].CaScore == nil || *w[0].CaScore != 9.27 || len(sp.asked) != 1 || sp.asked[0] != "client_fallback" {
		t.Fatalf("wake %v, asked %v", w, sp.asked)
	}
	if s := st.Snapshot(); s.CaScores != 1 || s.CaLastScore != 9.27 {
		t.Fatalf("counters %v %v", s.CaScores, s.CaLastScore)
	}
}

// An error, NaN or the flag turned off: WakeDetected without the field, the turn opens as before.
func TestWakeWithoutCounteractivationScore(t *testing.T) {
	for name, tc := range map[string]struct {
		sp *caSpotter
		on bool
	}{
		"error":    {&caSpotter{err: errors.New("No spotter triggered")}, true},
		"nan":      {&caSpotter{score: float32(math.NaN())}, true},
		"disabled": {&caSpotter{score: 5}, false},
	} {
		st := stats.New(time.Now())
		e := testEngine(engineOptions{Spotter: tc.sp, CAScore: tc.on, Stats: st})
		tc.sp.push(yevil.EventConfirmationNPU)
		e.drainWakeSpotter()
		w := wakesOf(drain(e.out))
		if len(w) != 1 || w[0].CaScore != nil || e.turn == nil {
			t.Fatalf("%s: wake %v", name, w)
		}
		if failures := st.Snapshot().CaFailures; (name != "disabled") != (failures == 1) {
			t.Fatalf("%s: ca_failures %d", name, failures)
		}
	}
}

// A score that answers every word with an error stops being read: each library
// error is an unfreed spotter_error.
func TestCounteractivationOffAfterFailures(t *testing.T) {
	sp := &caSpotter{err: errors.New("no such model")}
	e := testEngine(engineOptions{Spotter: sp, CAScore: true, Stats: stats.New(time.Now())})
	for range caMaxFailures + 3 {
		sp.push(yevil.EventConfirmationNPU)
		e.drainWakeSpotter()
		e.turn = nil
	}
	if len(sp.asked) != caMaxFailures || e.caScore {
		t.Fatalf("asked %d times, caScore %v", len(sp.asked), e.caScore)
	}
	// a success between errors resets the count
	sp = &caSpotter{}
	e = testEngine(engineOptions{Spotter: sp, CAScore: true, Stats: stats.New(time.Now())})
	for i := range 2 * caMaxFailures {
		sp.err = nil
		if i%2 == 0 {
			sp.err = errors.New("flaky")
		}
		sp.push(yevil.EventConfirmationNPU)
		e.drainWakeSpotter()
		e.turn = nil
	}
	if !e.caScore {
		t.Fatal("intermittent errors turned the score off")
	}
}

// The score is read only when ACTIVE: ABSENT and FAILED make no library calls at all.
func TestCAReadable(t *testing.T) {
	for state, want := range map[stationv1.ModelState]bool{
		stationv1.ModelState_MODEL_STATE_ACTIVE:   true,
		stationv1.ModelState_MODEL_STATE_ABSENT:   false,
		stationv1.ModelState_MODEL_STATE_FAILED:   false,
		stationv1.ModelState_MODEL_STATE_DISABLED: false,
	} {
		if got := caReadable(&stationv1.ModelStatus{State: state}); got != want {
			t.Fatalf("%v: %v", state, got)
		}
	}
	absent := caStatus(true, &spotterAdapter{s: nil})
	if caReadable(absent) {
		t.Fatalf("adapter without a spotter: %v", absent)
	}
}

func TestCAStatus(t *testing.T) {
	if st := caStatus(false, nil); st.State != stationv1.ModelState_MODEL_STATE_DISABLED || st.Family != "counteractivation" {
		t.Fatalf("off: %v", st)
	}
	if st := caStatus(true, &fakeSpotter{}); st.State != stationv1.ModelState_MODEL_STATE_FAILED {
		t.Fatalf("not yevil: %v", st)
	}
}
