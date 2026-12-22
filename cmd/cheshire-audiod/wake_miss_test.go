package main

import (
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// tickMiss is tickGuard plus the miss step, as in tick.
func tickMiss(e *engine, b *tickBuffers) {
	tickGuard(e, b)
	e.settleWakeMiss(b)
}

func missesOf(msgs []*devicev1.FromAudio) []*devicev1.WakeMiss {
	var out []*devicev1.WakeMiss
	for _, m := range msgs {
		if w := m.GetWakeMiss(); w != nil {
			out = append(out, w)
		}
	}
	return out
}

// The verifier refused «Алиса» under music: a near miss, counted and reported right away.
func TestWakeMissVerifierRejection(t *testing.T) {
	e, mic, _, _, _ := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	mic.push(yevil.EventFirstStageHit, yevil.EventNeedMoreDataSecond, yevil.EventRejectionNPU)
	tickMiss(e, b)
	m := missesOf(drain(e.out))
	if len(m) != 1 || m[0].Kind != missNearMiss || m[0].Event != "EVENT_REJECTION_2ND_STAGE" || m[0].Word != "alisa" {
		t.Fatalf("misses %v", m)
	}
	if len(m[0].VqeOutRms) != 3 || m[0].Suppressed != 0 || m[0].CaScore != nil {
		t.Fatalf("miss %v", m[0])
	}
	if e.diag.nearMiss != 1 || e.diag.wakeMedia != 0 || e.turn != nil {
		t.Fatalf("near %d, wake_media %d", e.diag.nearMiss, e.diag.wakeMedia)
	}
}

// A first stage the verifier confirms a tick later is a wake, not a miss.
func TestWakeMissConfirmedIsNoMiss(t *testing.T) {
	e, mic, _, _, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	mic.push(yevil.EventFirstStageHit)
	tickMiss(e, b)
	*clk = clk.Add(200 * time.Millisecond)
	mic.push(yevil.EventConfirmationNPU)
	tickMiss(e, b)
	*clk = clk.Add(2 * nearMissSettle)
	tickMiss(e, b)
	if m := missesOf(drain(e.out)); len(m) != 0 || e.diag.nearMiss != 0 || e.diag.wakeMedia != 1 {
		t.Fatalf("misses %v, near %d, wake_media %d", m, e.diag.nearMiss, e.diag.wakeMedia)
	}
	if e.turn == nil {
		t.Fatal("the confirmed word opened no turn")
	}
}

// A first stage left without a verdict becomes a miss after nearMissSettle, with the furthest stage.
func TestWakeMissStageWithoutVerdict(t *testing.T) {
	e, mic, _, _, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	mic.push(yevil.EventSubhit, yevil.EventFirstStageHit, yevil.EventSubhit)
	tickMiss(e, b)
	if m := missesOf(drain(e.out)); len(m) != 0 {
		t.Fatalf("reported before the verdict could come: %v", m)
	}
	*clk = clk.Add(nearMissSettle)
	tickMiss(e, b)
	if m := missesOf(drain(e.out)); len(m) != 1 || m[0].Event != "EVENT_1ST_STAGE_HIT" || e.diag.nearMiss != 1 {
		t.Fatalf("misses %v, near %d", m, e.diag.nearMiss)
	}
}

// At most one report per wakeMissEvery; the next one says how many were held back. All are counted.
func TestWakeMissRateLimited(t *testing.T) {
	e, mic, _, _, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	for range 3 {
		mic.push(yevil.EventRejectionNPU)
		tickMiss(e, b)
		*clk = clk.Add(time.Second)
	}
	if m := missesOf(drain(e.out)); len(m) != 1 || e.diag.nearMiss != 3 {
		t.Fatalf("%d reports, near %d", len(m), e.diag.nearMiss)
	}
	*clk = clk.Add(wakeMissEvery)
	mic.push(yevil.EventRejectionNPU)
	tickMiss(e, b)
	if m := missesOf(drain(e.out)); len(m) != 1 || m[0].Suppressed != 2 {
		t.Fatalf("misses %v", m)
	}
}

// Only under music: in silence and during the speaker's own answer the stages are not misses.
func TestWakeMissOnlyUnderMedia(t *testing.T) {
	for name, p := range map[string]playingFace{"idle": &fakePlaying{}, "tts": &fakePlaying{on: true}} {
		mic := &fakeSpotter{}
		e := testEngine(engineOptions{Spotter: mic, SelfWake: &fakeSpotter{}, VQE: &fakeVQE{lb: 0.2}, Playing: p, Stats: stats.New(time.Now())})
		b := e.newTickBuffers()
		mic.push(yevil.EventFirstStageHit, yevil.EventRejectionNPU)
		tickMiss(e, b)
		if m := missesOf(drain(e.out)); len(m) != 0 || e.diag.nearMiss != 0 {
			t.Fatalf("%s: misses %v", name, m)
		}
	}
}

// A word the guard took for the loudspeaker's own is reported too, with its score and timing.
func TestWakeMissSelfPlayback(t *testing.T) {
	e, mic, ref, _, _ := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	ref.push(yevil.EventConfirmationNPU)
	mic.push(yevil.EventConfirmationNPU)
	tickMiss(e, b)
	m := missesOf(drain(e.out))
	if len(m) != 1 || m[0].Kind != missSelfPlayback || m[0].Event != "CONFIRMED" || e.diag.wakeMedia != 1 || e.diag.nearMiss != 0 {
		t.Fatalf("misses %v, wake_media %d", m, e.diag.wakeMedia)
	}
}

// The audio thread: the miss step allocates nothing, idle or with a stage waiting for its verdict.
func TestWakeMissNoAllocations(t *testing.T) {
	e, _, _, _, _ := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	e.beginTick()
	if n := testing.AllocsPerRun(100, func() { e.settleWakeMiss(b) }); n != 0 {
		t.Fatalf("idle: %v allocations per tick", n)
	}
	e.noteWakeStage(yevil.EventFirstStageHit)
	if n := testing.AllocsPerRun(100, func() {
		e.noteWakeStage(yevil.EventSubhit)
		e.settleWakeMiss(b)
	}); n != 0 {
		t.Fatalf("pending: %v allocations per tick", n)
	}
}
