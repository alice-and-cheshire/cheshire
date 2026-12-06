// arbiter.go — one speaker per phrase.
//
// Speakers in different rooms hear the same «Алиса», and the hub handled their turns separately:
// both answered «включи свет на кухне», and both called the model with the tool (a live case on
// 2026-11-06). The light survives that, but a timer would be set twice.
//
// The dispute is decided by the loudness of the wake word itself. It is in the preroll, whose frames
// arrive in a burst right after the wake, so the answer is known before the person finishes
// speaking. The losing speaker closes its turn without recognition and its ring goes dark. A
// decision at the end of the phrase would make every answer wait for the slowest speaker.
//
// When every speaker in the dispute has sent WakeDetected.ca_score, that decides: it is the local
// counter-activation of the stock library (client_fallback), the loudness and closeness of the
// voice from features of the word itself, with a correction for the speaker type that Yandex tuned
// precisely for disputes between speakers of different models (Midi +0.871, Mini 0). Otherwise,
// the raw levels. Gain differs between models (a voice up close: Mini about 1000-1750, Midi
// 500-750), but distance and the room matter more: on 2026-11-06 a Mini next to the person gave
// 1065, and a Midi in another room 159.
// But the score compares only close cases: when levels differ by caLevelRatio times or more,
// loudness decides. On 2026-11-29 a Midi that had itself played the phrase took the turn from a
// Mini nearby on score 7.03 vs 6.59 at levels 212 and 1189, and recognised the echo of its own
// speech. The gain difference between models (about 2x) stays under the threshold.
// The journal line shows both the levels and the score of each dispute: if the wrong speaker is
// picked, tune the correction from it.
package hub

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
)

// caLevelRatio — how many times louder a speaker must be for loudness to decide the dispute
// instead of the counter-activation score.
const caLevelRatio = 4

const (
	// wakeRoundWindow — how much later than the first a wake of the same phrase may arrive. Live
	// pairs on 2026-11-06 were 0.10 and 0.25 s apart. A speaker closes its turn only after 1.5 s of
	// silence, so by the time of the decision the first one's turn is still open.
	wakeRoundWindow = 1200 * time.Millisecond
	// wakeRoundSettle — how long to wait for its preroll after the last wake. The speaker sends it
	// right after the event; this is a margin for Wi-Fi.
	wakeRoundSettle = 300 * time.Millisecond
)

// wakeEntrant — a turn opened by the wake word and claiming the phrase. A turn without the word (a
// button, a follow-up window) is addressed to its own speaker and disputes with nobody.
type wakeEntrant struct {
	device string
	at     time.Time
	level  func() uint32 // the turn's loudness so far
	ca     *float32      // the word's counter-activation; nil if the speaker did not send it
	lose   func()        // another speaker took the phrase
}

// wakeRound — wakes that arrived within the window. After the decision the winner stays in it: a
// speaker that came late to the decision disputes with it.
type wakeRound struct {
	opened  time.Time
	entries []wakeEntrant
	timer   *time.Timer
}

// wakeArbiter — shared by all stations: the only place where their turns meet.
type wakeArbiter struct {
	log            *slog.Logger
	window, settle time.Duration

	mu    sync.Mutex
	round *wakeRound
}

func newWakeArbiter(log *slog.Logger) *wakeArbiter {
	return &wakeArbiter{log: log, window: wakeRoundWindow, settle: wakeRoundSettle}
}

// enter — a wake on a speaker. A single wake affects nothing and delays nothing: the turn goes on
// as usual, and a decision is needed only if a second one arrives.
func (a *wakeArbiter) enter(e wakeEntrant) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.round
	if r == nil || e.at.Sub(r.opened) > a.window {
		a.round = &wakeRound{opened: e.at, entries: []wakeEntrant{e}}
		return
	}
	// The same speaker heard the word again: its new turn replaced the old one.
	r.entries = slices.DeleteFunc(r.entries, func(o wakeEntrant) bool { return o.device == e.device })
	r.entries = append(r.entries, e)
	if len(r.entries) < 2 {
		return
	}
	if r.timer != nil {
		r.timer.Stop()
	}
	r.timer = time.AfterFunc(a.settle, func() { a.decide(r) })
}

func (a *wakeArbiter) decide(r *wakeRound) {
	a.mu.Lock()
	entries := r.entries
	if len(entries) < 2 {
		a.mu.Unlock()
		return
	}
	best, levels, byCA := pickResponder(entries)
	r.entries = []wakeEntrant{entries[best]}
	a.mu.Unlock()

	for i, e := range entries {
		if i != best {
			e.lose()
		}
	}
	by := "level"
	if byCA {
		by = "counteractivation"
	}
	a.log.Info("one phrase on multiple stations", "responder", entries[best].device, "by", by,
		"levels", roundReport(entries, levels),
		"gap_ms", entries[len(entries)-1].at.Sub(entries[0].at).Milliseconds())
}

// pickResponder — who answers: by counter-activation if everyone has it and the levels are close
// (caLevelRatio), otherwise by loudness. On a tie the first stays: its ring lit up earlier.
// levels — each participant's loudness.
func pickResponder(entries []wakeEntrant) (best int, levels []uint32, byCA bool) {
	levels = make([]uint32, len(entries))
	byCA = true
	for i, e := range entries {
		levels[i] = e.level()
		byCA = byCA && e.ca != nil
	}
	if byCA {
		lo, hi := slices.Min(levels), slices.Max(levels)
		byCA = float64(hi) < caLevelRatio*float64(max(lo, 1))
	}
	for i := range entries {
		if byCA && *entries[i].ca > *entries[best].ca || !byCA && levels[i] > levels[best] {
			best = i
		}
	}
	return best, levels, byCA
}

// roundReport — the dispute's participants for the log: "station=level[/caN]".
func roundReport(entries []wakeEntrant, levels []uint32) string {
	report := make([]string, len(entries))
	for i, e := range entries {
		report[i] = fmt.Sprintf("%s=%d", e.device, levels[i])
		if e.ca != nil {
			report[i] += fmt.Sprintf("/ca%.2f", *e.ca)
		}
	}
	return strings.Join(report, " ")
}
