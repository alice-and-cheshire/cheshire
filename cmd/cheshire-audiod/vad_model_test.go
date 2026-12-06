package main

import (
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// openTurn opens a turn on the engine; heard means a command sounded after it (RMS VAD
// heard it), as live before the end-of-phrase models.
func openTurn(t *testing.T, e *engine, heard bool) *turn.Turn {
	t.Helper()
	at := time.Unix(100, 0)
	e.turn = turn.New(turn.Params{ID: 7, StreamID: 7, Now: at, Config: e.cfg, Floor: 9, Sink: e.emitFrame})
	loud := make([]float32, 512)
	for i := range loud {
		loud[i] = 400.0 / 32767
	}
	for i := 0; heard && !e.turn.CommandHeard(); i++ {
		if i > 50 {
			t.Fatal("the command was not heard")
		}
		at = at.Add(32 * time.Millisecond)
		_, _, _ = e.turn.Period(loud, 9, at, e.enc)
	}
	drain(e.out)
	return e.turn
}

func TestModelVADEndsOnlyCommandWithSpeech(t *testing.T) {
	for _, tc := range []struct {
		name         string
		commandHeard bool
		wantClosed   bool
	}{
		{"wake without command", false, false},
		{"command heard", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp := &fakeSpotter{phrase: vadPhraseFinished}
			sp.push(yevil.EventConfirmationFirstStage)
			st := stats.New(time.Now())
			e := testEngine(engineOptions{Models: engineModels{vad: sp}, Stats: st})
			tr := openTurn(t, e, tc.commandHeard)
			e.feedModelVAD([]float32{1, 2, 3})
			if tr.Closed() != tc.wantClosed {
				t.Fatalf("closed = %v, want %v", tr.Closed(), tc.wantClosed)
			}
			if sp.fedCount() != 1 {
				t.Fatal("the model did not get a period")
			}
			if tc.wantClosed && (endings(drain(e.out))[0].Detector != "neural_vad" || st.Snapshot().TurnEnds["neural_vad"] != 1) {
				t.Fatal("the end detector is neural_vad")
			}
		})
	}
}

func TestModelVADSkipsIdleAndTTS(t *testing.T) {
	for _, tc := range []struct {
		name string
		turn bool
		tts  bool
	}{
		{"idle", false, false},
		{"TTS", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp := &fakeSpotter{}
			e := testEngine(engineOptions{Models: engineModels{vad: sp}})
			if tc.turn {
				openTurn(t, e, false)
			}
			e.sound.tts = tc.tts
			e.feedModelVAD([]float32{1})
			if sp.fedCount() != 0 {
				t.Fatal("the model must not run in idle or under our own TTS")
			}
		})
	}
}

// A pause inside a phrase does not close the turn: the model's "end of speech" waits for vadHangover, and a new
// start of speech in this window cancels it (the live case: «запомни мой голос, | меня зовут…»).
func TestModelVADHangoverWaitsForPause(t *testing.T) {
	sp := &fakeSpotter{}
	e := testEngine(engineOptions{Models: engineModels{vad: sp}, Stats: stats.New(time.Now()), VADHangover: 600 * time.Millisecond})
	now := time.Unix(200, 0)
	e.now = func() time.Time { return now }
	tr := openTurn(t, e, true)
	feed := func(phrase int, ev bool, after time.Duration) {
		now = now.Add(after)
		sp.phrase = phrase
		if ev {
			sp.push(yevil.EventConfirmationFirstStage)
		}
		e.feedModelVAD([]float32{1, 2, 3})
	}
	feed(vadPhraseFinished, true, 0) // the pause after the comma
	if tr.Closed() {
		t.Fatal("the turn closed right on the \"end of speech\"")
	}
	feed(vadPhraseStarted, true, 300*time.Millisecond) // they finish saying the name
	feed(0, false, 400*time.Millisecond)               // 700 ms since the first pause
	if tr.Closed() {
		t.Fatal("new speech did not cancel the end of the phrase")
	}
	feed(vadPhraseFinished, true, 500*time.Millisecond) // the real end
	feed(0, false, 300*time.Millisecond)
	if tr.Closed() {
		t.Fatal("closed before the delay")
	}
	feed(0, false, 400*time.Millisecond)
	if !tr.Closed() {
		t.Fatal("silence longer than the delay did not close the turn")
	}
}
