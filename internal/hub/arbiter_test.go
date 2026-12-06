package hub

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/station/session"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"google.golang.org/adk/v2/model"
)

const (
	nearDevice = "NEARSTATION"
	farDevice  = "FARSTATION"
)

// twoStations — a real hub and two real stations; only whisper, TTS and the model are fake.
type twoStations struct {
	h         *Hub
	near, far *recordingStation
	nearCl    *session.Client
	farCl     *session.Client
}

func newTwoStations(t *testing.T, sttURL, ttsURL string, m model.LLM) *twoStations {
	t.Helper()
	ag, err := agent.New(agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog()})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := stations.ParseRegistry(nearDevice + ":Кабинет:office:" + testToken + ";" + farDevice + ":Спальня:bedroom:" + testToken)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHub(discardLog(), Config{SpeachesURL: sttURL, TTSURL: ttsURL}, reg)
	h.setAgent(ag)
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	env := &twoStations{h: h, near: &recordingStation{}, far: &recordingStation{}}
	env.nearCl = connectStationAs(t, ctx, addr, nearDevice, env.near)
	env.farCl = connectStationAs(t, ctx, addr, farDevice, env.far)
	waitFor(t, "both stations connected", func() bool {
		return h.c.snapshotSession(nearDevice) != nil && env.nearCl.Connected() &&
			h.c.snapshotSession(farDevice) != nil && env.farCl.Connected()
	})
	return env
}

// wake — the word on a speaker: the event and a burst of preroll, as on a live one: silence, then the word.
func wake(t *testing.T, cl *session.Client, turn, level uint32) {
	t.Helper()
	if err := cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: turn, StreamId: turn}}}); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		rms := uint32(5)
		if i >= 20 {
			rms = level
		}
		if err := cl.AudioFrame(&stationv1.AudioFrame{StreamId: turn, Data: []byte{1, 2, 3}, VadRms: rms}); err != nil {
			t.Fatal(err)
		}
	}
}

func speechEnded(t *testing.T, cl *session.Client, turn uint32, reason stationv1.EndReason) {
	t.Helper()
	if err := cl.Event(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{TurnId: turn, Reason: reason}}}); err != nil {
		t.Fatal(err)
	}
}

func isCancelTurn(c *stationv1.Command) bool {
	s, ok := c.Kind.(*stationv1.Command_StopListening)
	return ok && s.StopListening.Reason == stationv1.EndReason_END_REASON_CANCELLED
}

// A live case on 2026-11-06: two speakers heard «Алиса, включи свет на кухне», both answered, and
// both called the model. The levels and order are the same as in the journal: the far one heard the word first.
func TestOnePhraseOneStationAnswers(t *testing.T) {
	m := &scriptModel{reply: answering("Включила свет на кухне.")}
	tts := newFakeTTS(t)
	env := newTwoStations(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет на кухне.", 0 }), tts.url, m)

	wake(t, env.farCl, 4, 159)
	wake(t, env.nearCl, 2, 1065)
	waitFor(t, "the far speaker closes the turn", func() bool { return env.far.count(isCancelTurn) == 1 })
	if n := env.near.count(isCancelTurn); n != 0 {
		t.Fatalf("the near one's turn was closed %d times", n)
	}

	// A live speaker answers CANCELLED with the end of the turn; the near one finishes the phrase.
	speechEnded(t, env.farCl, 4, stationv1.EndReason_END_REASON_CANCELLED)
	speechEnded(t, env.nearCl, 2, stationv1.EndReason_END_REASON_SILENCE)
	waitFor(t, "the near one's answer", env.near.hasLast)
	waitFor(t, "the far one's ring turned off", func() bool { return env.far.count(isStopTTS) == 1 })

	if got := m.said(); len(got) != 1 {
		t.Fatalf("the model was called %d times: %q", len(got), got)
	}
	if tts.spoken.Load() != 1 {
		t.Fatalf("%d syntheses, want one", tts.spoken.Load())
	}
	if env.far.count(isPlay) != 0 || env.far.hasLast() {
		t.Fatal("the far speaker spoke")
	}
}

// The hub's command may cross paths with silence: the far one closed the turn itself, and it still must not answer.
func TestLoserClosedBySilenceStaysQuiet(t *testing.T) {
	m := &scriptModel{reply: answering("Ответ.")}
	tts := newFakeTTS(t)
	env := newTwoStations(t, fakeSTT(t, func() (string, int) { return "Алиса, какая столица Франции?", 0 }), tts.url, m)

	wake(t, env.nearCl, 1, 800)
	wake(t, env.farCl, 1, 100)
	waitFor(t, "the far speaker closes the turn", func() bool { return env.far.count(isCancelTurn) == 1 })
	speechEnded(t, env.farCl, 1, stationv1.EndReason_END_REASON_SILENCE)
	waitFor(t, "the far one's ring turned off", func() bool { return env.far.count(isStopTTS) == 1 })
	speechEnded(t, env.nearCl, 1, stationv1.EndReason_END_REASON_SILENCE)
	waitFor(t, "the near one's answer", env.near.hasLast)
	if got := m.said(); len(got) != 1 {
		t.Fatalf("the model was called %d times: %q", len(got), got)
	}
}

// The turn has already closed and waits for the model when the decision arrives (a network
// hiccup): the answer is withdrawn, and the speaker is not left spinning "thinking".
func TestLoserLosesRunningReply(t *testing.T) {
	first := make(chan struct{})
	var cancelled atomic.Bool
	m := &scriptModel{reply: func(ctx context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			close(first)
			<-ctx.Done()
			cancelled.Store(true)
			return nil, ctx.Err()
		}
		return say("Ответ."), nil
	}}
	tts := newFakeTTS(t)
	env := newTwoStations(t, fakeSTT(t, func() (string, int) { return "Алиса, какая столица Франции?", 0 }), tts.url, m)

	wake(t, env.farCl, 1, 100)
	speechEnded(t, env.farCl, 1, stationv1.EndReason_END_REASON_SILENCE)
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("the far speaker did not reach the model")
	}
	wake(t, env.nearCl, 1, 800)
	waitFor(t, "the far one's answer withdrawn", cancelled.Load)
	waitFor(t, "the far one's ring turned off", func() bool { return env.far.count(isStopTTS) == 1 })
	if env.far.count(isCancelTurn) != 0 {
		t.Fatal("a close was sent to a closed turn")
	}
	speechEnded(t, env.nearCl, 1, stationv1.EndReason_END_REASON_SILENCE)
	waitFor(t, "the near one's answer", env.near.hasLast)
	if env.far.count(isPlay) != 0 {
		t.Fatal("the far speaker spoke")
	}
}

// Two words further apart than the window are two different phrases: nothing to dispute.
func TestWakesFarApartAreTwoPhrases(t *testing.T) {
	m := &scriptModel{reply: answering("Ответ.")}
	tts := newFakeTTS(t)
	env := newTwoStations(t, fakeSTT(t, func() (string, int) { return "Алиса, какая столица Франции?", 0 }), tts.url, m)
	env.h.loop.arb.mu.Lock()
	env.h.loop.arb.window = 0
	env.h.loop.arb.mu.Unlock()

	wake(t, env.farCl, 1, 100)
	time.Sleep(5 * time.Millisecond)
	wake(t, env.nearCl, 1, 800)
	time.Sleep(wakeRoundSettle + 200*time.Millisecond) // a decision would have arrived by now
	if env.far.count(isCancelTurn)+env.near.count(isCancelTurn) != 0 {
		t.Fatal("a turn was closed for different phrases")
	}
	speechEnded(t, env.farCl, 1, stationv1.EndReason_END_REASON_SILENCE)
	speechEnded(t, env.nearCl, 1, stationv1.EndReason_END_REASON_SILENCE)
	waitFor(t, "the far one's answer", env.far.hasLast)
	waitFor(t, "the near one's answer", env.near.hasLast)
}

// --- the dispute itself, without the network ---

type arbTestEntrant struct {
	level atomic.Uint32
	lost  atomic.Int32
}

func (e *arbTestEntrant) entrant(device string, at time.Time) wakeEntrant {
	return wakeEntrant{device: device, at: at, level: e.level.Load, lose: func() { e.lost.Add(1) }}
}

func newTestArbiter() *wakeArbiter {
	a := newWakeArbiter(discardLog())
	a.settle = 10 * time.Millisecond
	return a
}

// A single wake waits for nothing and closes nobody: that is how an ordinary turn goes.
func TestArbiterLoneWakeIsLeftAlone(t *testing.T) {
	a := newTestArbiter()
	e := &arbTestEntrant{}
	a.enter(e.entrant("A", time.Now()))
	time.Sleep(50 * time.Millisecond)
	if e.lost.Load() != 0 {
		t.Fatal("the only speaker was closed")
	}
	if a.round.timer != nil {
		t.Fatal("a single wake started a decision")
	}
}

func TestArbiterTieKeepsFirst(t *testing.T) {
	a := newTestArbiter()
	first, second := &arbTestEntrant{}, &arbTestEntrant{}
	first.level.Store(300)
	second.level.Store(300)
	now := time.Now()
	a.enter(first.entrant("A", now))
	a.enter(second.entrant("B", now.Add(100*time.Millisecond)))
	waitFor(t, "the second one lost", func() bool { return second.lost.Load() == 1 })
	if first.lost.Load() != 0 {
		t.Fatal("on a tie the first one was closed")
	}
}

// A speaker came late to the decision but within the window: it disputes with the winner and may take the phrase.
func TestArbiterLateStationStillCompetes(t *testing.T) {
	a := newTestArbiter()
	quiet, louder, loudest := &arbTestEntrant{}, &arbTestEntrant{}, &arbTestEntrant{}
	quiet.level.Store(100)
	louder.level.Store(500)
	loudest.level.Store(900)
	now := time.Now()
	a.enter(quiet.entrant("A", now))
	a.enter(louder.entrant("B", now.Add(100*time.Millisecond)))
	waitFor(t, "first decision", func() bool { return quiet.lost.Load() == 1 })
	a.enter(loudest.entrant("C", now.Add(500*time.Millisecond)))
	waitFor(t, "second decision", func() bool { return louder.lost.Load() == 1 })
	if quiet.lost.Load() != 1 || loudest.lost.Load() != 0 {
		t.Fatalf("closed: A %d times, C %d times", quiet.lost.Load(), loudest.lost.Load())
	}
}

// «Алиса, Алиса»: a new turn of the same speaker replaces its old one, there is nobody to dispute with.
func TestArbiterSameStationDoesNotCompete(t *testing.T) {
	a := newTestArbiter()
	old, fresh := &arbTestEntrant{}, &arbTestEntrant{}
	now := time.Now()
	a.enter(old.entrant("A", now))
	a.enter(fresh.entrant("A", now.Add(100*time.Millisecond)))
	time.Sleep(50 * time.Millisecond)
	if old.lost.Load() != 0 || fresh.lost.Load() != 0 {
		t.Fatalf("the speaker lost to itself: %d, %d", old.lost.Load(), fresh.lost.Load())
	}
}

func caOf(v float32) *float32 { return &v }

// When everyone has a counter-activation score, it decides, not the raw level (a Mini's is higher
// at the same closeness); if someone lacks it, the old way, by level.
func TestArbiterPrefersCounteractivation(t *testing.T) {
	a := newTestArbiter()
	mini, midi := &arbTestEntrant{}, &arbTestEntrant{}
	mini.level.Store(1200) // the Mini is louder by itself
	midi.level.Store(600)
	now := time.Now()
	em, ed := mini.entrant("mini", now), midi.entrant("midi", now.Add(50*time.Millisecond))
	em.ca, ed.ca = caOf(8.1), caOf(9.4) // but the voice is closer to the Midi
	a.enter(em)
	a.enter(ed)
	waitFor(t, "the Mini lost", func() bool { return mini.lost.Load() == 1 })
	if midi.lost.Load() != 0 {
		t.Fatal("score picked the wrong speaker")
	}

	a = newTestArbiter()
	mini, midi = &arbTestEntrant{}, &arbTestEntrant{}
	mini.level.Store(1200)
	midi.level.Store(600)
	em, ed = mini.entrant("mini", now), midi.entrant("midi", now.Add(50*time.Millisecond))
	ed.ca = caOf(9.4) // the Mini's old firmware sends no score
	a.enter(em)
	a.enter(ed)
	waitFor(t, "the Midi lost by level", func() bool { return midi.lost.Load() == 1 })
	if mini.lost.Load() != 0 {
		t.Fatal("score must not decide unless everyone has one")
	}
}

// Levels differing several times over: loudness matters more than score. A speaker that itself
// played the phrase must not take the turn from the one that heard the person (a live case on 2026-11-29).
func TestArbiterLevelBeatsScoreWhenFarLouder(t *testing.T) {
	a := newTestArbiter()
	mini, midi := &arbTestEntrant{}, &arbTestEntrant{}
	mini.level.Store(1189)
	midi.level.Store(212)
	now := time.Now()
	em, ed := mini.entrant("mini", now), midi.entrant("midi", now.Add(10*time.Millisecond))
	em.ca, ed.ca = caOf(6.59), caOf(7.03)
	a.enter(em)
	a.enter(ed)
	waitFor(t, "the Midi lost by level", func() bool { return midi.lost.Load() == 1 })
	if mini.lost.Load() != 0 {
		t.Fatal("score decided at a fivefold level difference")
	}
}
