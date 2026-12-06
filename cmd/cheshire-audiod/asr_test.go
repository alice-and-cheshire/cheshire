package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
)

type fakeRNNT struct {
	mu         sync.Mutex
	resetCalls int
	samples    int
	flushed    string
	pushErr    error
	delay      time.Duration
}

func (f *fakeRNNT) PushPCM(pcm []int16) (string, error) {
	time.Sleep(f.delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pushErr != nil {
		return "", f.pushErr
	}
	f.samples += len(pcm)
	return "", nil
}
func (f *fakeRNNT) Flush() (string, error) { return f.flushed, nil }
func (f *fakeRNNT) Reset() {
	f.mu.Lock()
	f.resetCalls++
	f.mu.Unlock()
}

// asrEngine returns an engine with local ASR and a running ASR thread; a turn with speech.
func asrEngine(t *testing.T, asr *fakeRNNT, timeout time.Duration) (*engine, *stats.Collector) {
	t.Helper()
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Models: engineModels{rnnt: asr}, RNNTTimeout: timeout, Stats: st})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.asr.run(ctx)
	e.openWake("alisa")
	if _, _, err := e.turn.Period(make([]float32, 320), 10, e.clock(), e.enc); err != nil {
		t.Fatal(err)
	}
	return e, st
}

func TestTurnSendsLocalRNNTTranscript(t *testing.T) {
	asr := &fakeRNNT{flushed: "алиса который час", delay: 20 * time.Millisecond}
	e, st := asrEngine(t, asr, time.Second)
	began := time.Now()
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if time.Since(began) > 10*time.Millisecond {
		t.Fatal("B9: decoding on the audio thread")
	}
	msgs := waitFor(t, e.out, isSpeechEnded)
	se := endings(msgs)[0]
	if se.Transcript != "алиса который час" || se.RnntDecode.AsDuration() < 20*time.Millisecond {
		t.Fatalf("SpeechEnded %v", se)
	}
	asr.mu.Lock()
	defer asr.mu.Unlock()
	if asr.resetCalls != 1 || asr.samples != 320 {
		t.Fatalf("reset=%d samples=%d", asr.resetCalls, asr.samples)
	}
	if s := st.Snapshot(); s.RnntDecodes != 1 || s.RnntFailures != 0 || s.RnntLastMs < 20 {
		t.Fatalf("telemetry %v", s)
	}
}

func TestTurnRNNTErrorFallsBackToWhisper(t *testing.T) {
	e, st := asrEngine(t, &fakeRNNT{pushErr: errors.New("test")}, time.Second)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if se := endings(waitFor(t, e.out, isSpeechEnded))[0]; se.Transcript != "" {
		t.Fatalf("transcript=%q", se.Transcript)
	}
	if st.Snapshot().RnntFailures != 1 {
		t.Fatal("failure not counted")
	}
}

// A long decode does not hold the answer: on timeout SpeechEnded goes without a transcript.
func TestRNNTTimeoutFallsBackToWhisper(t *testing.T) {
	e, st := asrEngine(t, &fakeRNNT{flushed: "поздно", delay: 300 * time.Millisecond}, 20*time.Millisecond)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	se := endings(waitFor(t, e.out, isSpeechEnded))[0]
	if se.Transcript != "" || se.RnntDecode.AsDuration() != 20*time.Millisecond {
		t.Fatalf("SpeechEnded %v", se)
	}
	if st.Snapshot().RnntFailures != 1 {
		t.Fatal("a timeout is a failure")
	}
	// a second turn while the first is still decoding: a queue of one, the third goes to Whisper right away
	e.woke = false
	e.openWake("alisa")
	_, _, _ = e.turn.Period(make([]float32, 320), 10, e.clock(), e.enc)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	e.woke = false
	e.openWake("alisa")
	_, _, _ = e.turn.Period(make([]float32, 320), 10, e.clock(), e.enc)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if got := endings(waitFor(t, e.out, isSpeechEnded)); len(got) == 0 || got[0].Transcript != "" {
		t.Fatalf("busy ASR: %v", got)
	}
}

// A cancelled turn does not start ASR.
func TestCancelledTurnSkipsRNNT(t *testing.T) {
	asr := &fakeRNNT{flushed: "x"}
	e, _ := asrEngine(t, asr, time.Second)
	e.endTurn(stationv1.EndReason_END_REASON_CANCELLED, "cancelled")
	se := endings(drain(e.out))
	if len(se) != 1 || se[0].RnntDecode != nil {
		t.Fatalf("SpeechEnded %v", se)
	}
}
