package state

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"
)

// TestApplyCharacterisation runs every event through every starting
// state of the machine and compares the log of resulting states with a hash taken from
// the previous implementation of apply: splitting apply into parts must not change a single
// transition. Plus explicit checks of the Tick timeouts that the other
// tests do not reach.
func TestApplyCharacterisation(t *testing.T) {
	cfg := Config{ListenGiveUp: 15 * time.Second, ThinkGiveUp: 30 * time.Second, ErrorGiveUp: 10 * time.Second}
	phases := []State{Idle, Listening, Thinking, Speaking, Error}
	ats := []time.Time{{}, t0.Add(5 * time.Second), t0.Add(20 * time.Second), t0.Add(40 * time.Second)}
	kinds := []Kind{KindNone, KindWakeDetected, KindListeningStarted, KindSpeechEnded, KindPlayStarted,
		KindPlaybackFinished, KindMuteChanged, KindFaulted, KindTick, Kind(99)}

	h := sha256.New()
	n := 0
	for _, phase := range phases {
		for _, muted := range []bool{false, true} {
			for _, k := range kinds {
				for _, turn := range []uint32{0, 7, 8} {
					for _, at := range ats {
						for flags := range 8 {
							m := &Machine{cfg: cfg, phase: phase, muted: muted, turn: 7,
								listenSince: t0, thinkSince: t0, errorSince: t0}
							ev := Event{Kind: k, TurnID: turn, At: at,
								NoSpeech: flags&1 != 0, Muted: flags&2 != 0, Interrupted: flags&4 != 0}
							s, changed := m.Apply(ev)
							fmt.Fprintf(h, "%v %v %v|%+v|%v %v %+v\n", phase, muted, ev, s, changed, m.Muted(), *m)
							n++
						}
					}
				}
			}
		}
	}
	const want = "8a1a84f066889ae66076fa322dcec1f2f1e14c88635e99515320af9409297d20"
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != want {
		t.Fatalf("log of %d transitions changed: %s, wanted %s", n, got, want)
	}

	for _, tc := range []struct {
		phase State
		at    time.Time
		want  State
	}{
		{Error, t0.Add(5 * time.Second), Error},
		{Error, t0.Add(11 * time.Second), Idle},
		{Error, time.Time{}, Error},
		{Thinking, t0.Add(20 * time.Second), Thinking},
		{Thinking, t0.Add(31 * time.Second), Idle},
		{Thinking, time.Time{}, Thinking},
		{Listening, t0.Add(10 * time.Second), Listening},
		{Listening, t0.Add(16 * time.Second), Idle},
		{Listening, time.Time{}, Listening},
		{Speaking, t0.Add(time.Hour), Speaking},
	} {
		m := &Machine{cfg: cfg, phase: tc.phase, turn: 3, listenSince: t0, thinkSince: t0, errorSince: t0}
		if s, _ := m.Apply(tick(tc.at)); s != tc.want {
			t.Errorf("tick %v in %v: %v, wanted %v", tc.at, tc.phase, s, tc.want)
		}
		if tc.want == Idle && m.turn != 0 {
			t.Errorf("timeout %v must close the turn, turn=%d", tc.phase, m.turn)
		}
	}
}
