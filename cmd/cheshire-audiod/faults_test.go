package main

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/output"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
)

// Regression B6: a non-fatal failure every tick (~31/s) clogged the queue to cheshired.
func TestFaultsAreRateLimited(t *testing.T) {
	clock := time.Unix(1000, 0)
	st := stats.New(clock)
	e := testEngine(engineOptions{Stats: st})
	e.now = func() time.Time { return clock }
	for range 100 {
		e.fault("vqe", errNoChannel, false)
		clock = clock.Add(32 * time.Millisecond)
	}
	e.fault("spotter", errNoChannel, false) // another component: right away
	e.fault("vqe", errNoChannel, true)      // fatal: always
	clock = clock.Add(faultEvery)
	e.fault("vqe", errNoChannel, false)
	var texts []string
	for _, m := range drain(e.out) {
		if f := m.GetFault(); f != nil {
			texts = append(texts, f.Component+": "+f.Error)
		}
	}
	if len(texts) != 4 || !strings.Contains(texts[3], "suppressed 99") {
		t.Fatalf("failures %q", texts)
	}
	if st.Snapshot().Faults["vqe"] != 102 {
		t.Fatalf("each one goes to telemetry: %v", st.Snapshot().Faults)
	}
}

func TestEmitCountsDrops(t *testing.T) {
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Stats: st})
	for range outQueue + 5 {
		e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Frame{Frame: &stationv1.AudioFrame{}}})
	}
	if st.Snapshot().EmitDropped != 5 {
		t.Fatalf("%d lost", st.Snapshot().EmitDropped)
	}
}

// dispatch: ToAudio up to the engine and the output; turn commands go through the audio thread's queue.
func TestDispatch(t *testing.T) {
	e := testEngine(engineOptions{})
	p := output.New(output.Options{})
	p.SetEmitter(e.emit)
	for _, m := range []*devicev1.ToAudio{
		{Msg: &devicev1.ToAudio_Config{Config: &devicev1.AudioConfig{EndSilenceMs: 800}}},
		{Msg: &devicev1.ToAudio_Play{Play: &stationv1.PlayStream{StreamId: 5, Channel: stationv1.Channel_CHANNEL_MEDIA}}},
		{Msg: &devicev1.ToAudio_Frame{Frame: &stationv1.AudioFrame{StreamId: 5, Data: make([]byte, 96)}}},
		{Msg: &devicev1.ToAudio_Frame{Frame: &stationv1.AudioFrame{StreamId: 77, Data: []byte{1}}}},
		{Msg: &devicev1.ToAudio_Play{Play: &stationv1.PlayStream{StreamId: 5}}},
		{Msg: &devicev1.ToAudio_Volume{Volume: &devicev1.Volume{Level: 30}}},
		{Msg: &devicev1.ToAudio_Volume{Volume: &devicev1.Volume{Delta: 5}}},
		{Msg: &devicev1.ToAudio_Listen{Listen: &devicev1.Listen{TurnId: listenIDBase, StreamId: listenIDBase}}},
		{Msg: &devicev1.ToAudio_StopListening{StopListening: &devicev1.StopListening{TurnId: listenIDBase}}},
		{Msg: &devicev1.ToAudio_Mute{Mute: &devicev1.Mute{Muted: true}}},
		{Msg: &devicev1.ToAudio_Stop{Stop: &stationv1.StopStream{StreamId: 5}}},
	} {
		dispatch(m, e, p)
	}
	if p.Volume() != 35 || p.Playing() {
		t.Fatalf("volume %d, playing %v", p.Volume(), p.Playing())
	}
	e.applyControl()
	if e.cfg.EndSilenceMs != 800 || !e.muted || e.turn != nil {
		t.Fatal("turn commands did not reach the audio thread")
	}
	if ends := endings(drain(e.out)); len(ends) != 1 || ends[0].Reason != stationv1.EndReason_END_REASON_CANCELLED {
		t.Fatalf("StopListening without a reason is CANCELLED: %v", ends)
	}
	if waitBackoff(0) != time.Second || waitBackoff(10) != 5*time.Second {
		t.Fatal("backoff")
	}
}

// RNNT: off, no model, failed to load: none of them crashes the engine.
func TestBuildRNNTStatuses(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	cfg := profile(platformMidi)
	if r, st := buildRNNT(log, cfg, noFiles, noTFLite); r != nil || st.State != stationv1.ModelState_MODEL_STATE_DISABLED {
		t.Fatalf("off: %v", st)
	}
	cfg.RNNT = true
	if r, st := buildRNNT(log, cfg, noFiles, noTFLite); r != nil || st.State != stationv1.ModelState_MODEL_STATE_ABSENT {
		t.Fatalf("no model: %v", st)
	}
	// on a dev machine tflite is a stub: loading fails
	if r, st := buildRNNT(log, cfg, func(string) bool { return true }, noTFLite); r != nil || st.State != stationv1.ModelState_MODEL_STATE_FAILED || st.Detail == "" {
		t.Fatalf("failed to load: %v", st)
	}
}
