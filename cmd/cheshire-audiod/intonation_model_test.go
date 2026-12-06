package main

import (
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

func TestIntonationEndsOnlyHeardCommand(t *testing.T) {
	sp := &fakeSpotter{}
	sp.push(yevil.EventConfirmationFirstStage)
	e := testEngine(engineOptions{Models: engineModels{intonation: sp}})
	tr := openTurn(t, e, true)
	e.feedIntonationModels([]float32{1.0 / 32767, 2.0 / 32767}, []float32{3.0 / 32767, 4.0 / 32767}, []float32{5.0 / 32767, 6.0 / 32767})
	if !tr.Closed() {
		t.Fatal("intonation did not end the turn after a confirmed command")
	}
	if got := sp.lastFed(); len(got) != 4 || got[0] != 1 || got[1] != 3 || got[2] != 2 || got[3] != 4 {
		t.Fatalf("wrong two-channel feed: %v", got)
	}
	if endings(drain(e.out))[0].Detector != "intonation" {
		t.Fatal("the end detector is intonation")
	}
}

func TestIntonationIgnoredWithoutCommand(t *testing.T) {
	sp := &fakeSpotter{}
	sp.push(yevil.EventConfirmationFirstStage)
	e := testEngine(engineOptions{Models: engineModels{intonation: sp}})
	tr := openTurn(t, e, false)
	e.feedIntonationModels([]float32{1}, []float32{2}, nil)
	if tr.Closed() {
		t.Fatal("a lone «Алиса» was closed by intonation")
	}
}

// A person started talking over the answer: only speech is turned off, the music is left alone.
func TestIntonationInterruptionStopsOnlySpeech(t *testing.T) {
	sp := &fakeSpotter{}
	sp.push(yevil.EventConfirmationFirstStage)
	stopper := &fakeStopper{playing: true}
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Stopper: stopper, Stats: st, Models: engineModels{interruption: sp}})
	e.sound.tts = true
	e.feedIntonationModels([]float32{1}, []float32{2}, []float32{100})
	if stopper.speech.Load() != 1 || stopper.all.Load() != 0 {
		t.Fatalf("StopSpeech %d, StopSpeechAndMedia %d", stopper.speech.Load(), stopper.all.Load())
	}
	if st.Snapshot().Interruptions != 1 {
		t.Fatal("the interruption was not counted")
	}
}
