package main

import (
	"errors"
	"log/slog"
	"math"
	"slices"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// nrEngine is an engine with the noise reducer: the AEC channel 0.1 (×5 = 0.5), channel 9 is 0.4.
func nrEngine(t *testing.T, mode nrMode, vqe *fakeVQE) (*engine, *tickBuffers, *stats.Collector) {
	t.Helper()
	st := stats.New(time.Now())
	e := testEngine(engineOptions{VQE: vqe, NoiseReducer: mode, Stats: st})
	b := e.newTickBuffers()
	b.chunks = 1
	return e, b, st
}

// Call mode only for the duration of a turn, switched at the start of a tick, before Process.
func TestNoiseReducerFollowsTurn(t *testing.T) {
	vqe := &fakeVQE{aec: 0.1, omni: 0.4}
	e, b, st := nrEngine(t, nrBlend, vqe)
	e.tick(b)
	if len(vqe.commModes()) != 0 || e.nr.turnUsed {
		t.Fatal("noise reducer outside a turn")
	}
	e.openWake("alisa")
	e.tick(b)
	e.tick(b)
	if !slices.Equal(vqe.commModes(), []yevil.CommMode{yevil.CommRegularCall}) || !e.nr.armed || !e.nr.turnUsed {
		t.Fatalf("modes %v", vqe.commModes())
	}
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	se := endings(drain(e.out))
	if len(se) != 1 || se[0].SpeechEnhancement != "blend" {
		t.Fatalf("SpeechEnded %v", se)
	}
	e.tick(b)
	if !slices.Equal(vqe.commModes(), []yevil.CommMode{yevil.CommRegularCall, yevil.CommNone}) || e.nr.armed {
		t.Fatalf("modes after the turn %v", vqe.commModes())
	}
	if s := st.Snapshot(); s.NrTurns != 1 || s.NrFailures != 0 {
		t.Fatalf("counters %v/%v", s.NrTurns, s.NrFailures)
	}
}

// Blend: AEC is delayed by 256 samples, the noise reducer is brought to the AEC level on speech.
func TestNoiseReducerBlendAndWet(t *testing.T) {
	for _, mode := range []nrMode{nrBlend, nrWet} {
		e, b, _ := nrEngine(t, mode, &fakeVQE{aec: 0.1, omni: 0.4})
		e.noiseFloor = 10
		e.openWake("alisa")
		e.tick(b)
		b.out.reset(e.vqe)
		_ = e.vqe.Process(b.mics, b.spk)
		speech := e.speechChannel(b, nil)
		up := e.nrUplink(b, speech)
		if len(up) != len(speech) {
			t.Fatalf("%s: length %d", mode, len(up))
		}
		// the second tick: the delay is already filled with speech, the gain converged to 0.5/0.4
		for _, v := range up {
			if math.Abs(float64(v)-0.5) > 1e-4 {
				t.Fatalf("%s: sample %v, want 0.5 (the AEC level ×5)", mode, v)
			}
		}
	}
	n := &noiseReducer{}
	first := n.align([]float32{1, 2, 3})
	if first[0] != 0 || len(first) != 3 {
		t.Fatalf("delay %v", first)
	}
}

// Errors of the communication mode or channel 9 turn the noise reducer off until a restart; the turn goes on.
func TestNoiseReducerFailures(t *testing.T) {
	vqe := &fakeVQE{aec: 0.1, omni: 0.4, modeErr: errors.New("vqe")}
	e, b, st := nrEngine(t, nrBlend, vqe)
	e.openWake("alisa")
	e.tick(b)
	e.tick(b)
	if !e.nr.failed || e.nr.armed || e.turn == nil || st.Snapshot().NrFailures != 1 || len(vqe.commModes()) != 1 {
		t.Fatalf("mode error: failed=%v armed=%v modes %v", e.nr.failed, e.nr.armed, vqe.commModes())
	}

	vqe = &fakeVQE{aec: 0.1} // no channel 9
	e, b, st = nrEngine(t, nrWet, vqe)
	e.openWake("alisa")
	e.tick(b)
	if !e.nr.failed || st.Snapshot().NrFailures != 1 {
		t.Fatal("no channel 9")
	}
	e.tick(b)
	if !slices.Equal(vqe.commModes(), []yevil.CommMode{yevil.CommRegularCall, yevil.CommNone}) {
		t.Fatalf("call mode not turned off: %v", vqe.commModes())
	}
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if se := endings(drain(e.out)); len(se) != 1 || se[0].SpeechEnhancement != "" {
		t.Fatalf("a turn without the noise reducer is marked: %v", se)
	}
}

// Noise-reduced ticks over budget or capture losses turn the noise reducer off.
func TestNoiseReducerBudget(t *testing.T) {
	e, _, st := nrEngine(t, nrBlend, &fakeVQE{aec: 0.1, omni: 0.4})
	e.nr.ticks.Add(20 * time.Millisecond)
	if avg := e.nrWindow(0, 32); avg != 20 || e.nr.failed {
		t.Fatalf("within budget: %v %v", avg, e.nr.failed)
	}
	e.nr.ticks.Add(30 * time.Millisecond)
	if e.nrWindow(0, 32); !e.nr.failed || st.Snapshot().NrFailures != 1 {
		t.Fatal("over budget")
	}
	e, _, _ = nrEngine(t, nrBlend, &fakeVQE{aec: 0.1, omni: 0.4})
	e.nr.ticks.Add(20 * time.Millisecond)
	if e.nrWindow(3, 32); !e.nr.failed {
		t.Fatal("capture losses")
	}
	// a window without turns does not judge
	e, _, _ = nrEngine(t, nrBlend, &fakeVQE{})
	if e.nrWindow(5, 32); e.nr.failed {
		t.Fatal("without turns")
	}
}

func TestNoiseReducerConfig(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	midi, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "midi"}), noFiles)
	mini, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "mini", "CHESHIRE_NR": "blend"}), noFiles)
	wet, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "midi", "CHESHIRE_NR": "wet"}), noFiles)
	junk, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "midi", "CHESHIRE_NR": "loud"}), noFiles)
	off, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "midi", "CHESHIRE_NR": "0"}), noFiles)
	if midi.NoiseReducer != nrBlend || mini.NoiseReducer != nrOff || wet.NoiseReducer != nrWet ||
		junk.NoiseReducer != nrBlend || off.NoiseReducer != nrOff {
		t.Fatalf("midi %s mini %s wet %s junk %s off %s", midi.NoiseReducer, mini.NoiseReducer, wet.NoiseReducer, junk.NoiseReducer, off.NoiseReducer)
	}
	all := func(string) bool { return true }
	if m, st := noiseReducerStatus(log, mini, true, all); m != nrOff || st.State != stationv1.ModelState_MODEL_STATE_DISABLED || st.Name != "noise-reducer" {
		t.Fatalf("Mini: %v", st)
	}
	if m, st := noiseReducerStatus(log, midi, true, noFiles); m != nrOff || st.State != stationv1.ModelState_MODEL_STATE_ABSENT {
		t.Fatalf("no model: %v", st)
	}
	if m, st := noiseReducerStatus(log, midi, false, all); m != nrOff || st.State != stationv1.ModelState_MODEL_STATE_FAILED {
		t.Fatalf("no symbol: %v", st)
	}
	if m, st := noiseReducerStatus(log, midi, true, all); m != nrBlend || st.State != stationv1.ModelState_MODEL_STATE_ACTIVE ||
		st.Detail != "blend /system/vendor/quasar/vqe_models/noise_reducer/model_call.nnet" {
		t.Fatalf("Midi: %v", st)
	}
}
