package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/audio/heal"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
)

// healEngine returns a Mini engine (4+2) with healing markers in a temporary directory.
func healEngine(t *testing.T) *engine {
	return &engine{healMon: heal.Monitor{MicsN: 4, SpkN: 2},
		healLim: &heal.Limiter{Path: filepath.Join(t.TempDir(), "pdm-heals")}}
}

// A dead carrier with LIVE microphones is not healed (the live test of
// 2026-10-26 15:15: a turn in the "BAD" phase gave real STT; the stock firmware skips channels 4-5,
// docs/mini1-led-registers.md). This is the main regression case:
// such probes used to restart audiod endlessly.
func TestHealNoTriggerOnCarrierDeadMicsAlive(t *testing.T) {
	e := healEngine(t)
	e.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	e.exitFn = func() { t.Fatal("live microphones are not healed") }

	// carrier 0, microphones in a quiet room (~8×10⁶): the BAD phase, but not deafness
	bad := []float64{8e6, 8e6, 8e6, 8e6, 0, 0, 0, 0}
	for i := 0; i < 10; i++ {
		e.healCheck(bad)
	}
}

// Deafness: the carrier is dead AND all microphones are ~zero (the mute slider,
// a dead PDM): after 2 probes while idle, a restart.
func TestHealTriggersOnDeafMics(t *testing.T) {
	var exited atomic.Bool
	e := healEngine(t)
	e.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	e.exitFn = func() { exited.Store(true) }

	deaf := []float64{1e3, 2e3, 1e3, 2e3, 0, 0, 0, 0}
	e.healCheck(deaf)
	if exited.Load() {
		t.Fatal("exit after the first deaf probe")
	}
	e.healCheck(deaf)
	if !exited.Load() {
		t.Fatal("2 deaf probes in a row while idle: it must restart")
	}
}

// GOOD phase (the carrier is alive): no exit needed, the counter is reset.
func TestHealNoTriggerOnCarrier(t *testing.T) {
	e := healEngine(t)
	e.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	e.exitFn = func() { t.Fatal("the GOOD phase must not restart") }
	good := []float64{8e7, 8e7, 8e7, 8e7, 4.8e8, 4.8e8, 0, 0}
	e.healCheck(good)
	e.healCheck(good)
	// GOOD after a deaf probe resets the counter too
	e.healCheck([]float64{1e3, 1e3, 1e3, 1e3, 0, 0, 0, 0})
	e.healCheck(good)
	e.healCheck(good)
}

// Not our layout (the slice is shorter than the reference channels): no healing.
func TestHealWrongLayout(t *testing.T) {
	e := healEngine(t)
	e.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	e.exitFn = func() { t.Fatal("a foreign layout must not heal") }
	e.healCheck([]float64{1e3, 1e3})
}

// A turn is active: self-healing is postponed (a turn in progress is not broken).
func TestHealDeferredDuringTurn(t *testing.T) {
	e := healEngine(t)
	e.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	e.exitFn = func() { t.Fatal("a restart is forbidden during a turn") }
	e.turn = turn.New(turn.Params{}) // a non-zero turn
	deaf := []float64{1e3, 1e3, 1e3, 1e3, 0, 0, 0, 0}
	e.healCheck(deaf)
	e.healCheck(deaf)
	e.healCheck(deaf)
}

// reopenFake is capture with a reopen counter.
type reopenFake struct{ reopened atomic.Int32 }

func (f *reopenFake) Read(pcm []int16) error          { return nil }
func (f *reopenFake) Reopen() error                   { f.reopened.Add(1); return nil }
func (f *reopenFake) WideRMS() ([]float64, []float64) { return nil, nil }

// Reopen mode: deafness is healed by reopening the PCM in-process, without
// a restart; wake and the spotter state are not lost.
func TestHealReopenMode(t *testing.T) {
	fake := &reopenFake{}
	e := healEngine(t)
	e.cap, e.healReopen = fake, true
	e.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	e.exitFn = func() { t.Fatal("reopen mode must not kill the process") }

	deaf := []float64{1e3, 1e3, 1e3, 1e3, 0, 0, 0, 0}
	e.healCheck(deaf)
	e.healCheck(deaf)
	if n := fake.reopened.Load(); n != 1 {
		t.Fatalf("%d reopens, want 1", n)
	}
	// a successful heal resets the counter: the next pair of probes gives one again
	e.healCheck(deaf)
	e.healCheck(deaf)
	if n := fake.reopened.Load(); n != 2 {
		t.Fatalf("%d reopens after the second wave, want 2", n)
	}
}
