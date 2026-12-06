package main

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// guardEngine returns an engine with the watchdog, music playing, a manual clock.
func guardEngine(t *testing.T, vqe *fakeVQE) (*engine, *fakeSpotter, *fakeSpotter, *stats.Collector, *time.Time) {
	t.Helper()
	mic, ref := &fakeSpotter{}, &fakeSpotter{}
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Spotter: mic, SelfWake: ref, VQE: vqe, Playing: fakeMediaPlaying{}, Stats: st})
	clk := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return clk }
	return e, mic, ref, st, &clk
}

// tickGuard runs the tick steps that concern the word: the reference to the watchdog, events, the wait.
func tickGuard(e *engine, b *tickBuffers) {
	e.beginTick()
	_ = e.vqe.Process(b.mics, b.spk)
	b.out.reset(e.vqe)
	e.feedWakeSpotter(b)
	e.feedSelfWakeGuard(b)
	e.drainWakeSpotter()
	e.resolvePendingWake()
}

// A word the watchdog heard in the reference in the same tick does not open a turn.
func TestSelfWakeRejectsOwnPlayback(t *testing.T) {
	e, mic, ref, st, _ := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	ref.push(yevil.EventConfirmationNPU)
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	if ref.fedCount() != 1 || e.turn != nil || len(wakesOf(drain(e.out))) != 0 {
		t.Fatalf("watchdog fed %d, turn %v", ref.fedCount(), e.turn)
	}
	if r := st.Snapshot().WakeRejections["self_playback"]; r != 1 {
		t.Fatalf("%d rejections", r)
	}
	// the reference has the same number of channels as the microphone feed
	if got := len(ref.lastFed()); got != 512*len(stockFeed) {
		t.Fatalf("watchdog feed of %d samples", got)
	}
}

// The watchdog's first stage is not a word: on the Midi the NPU filters it out, and on a song it
// fires on syllables. A person's live «Алиса» next to it opens a turn.
func TestSelfWakeFirstStageHitDoesNotReject(t *testing.T) {
	e, mic, ref, st, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	ref.push(yevil.EventFirstStageHit)
	tickGuard(e, b)
	*clk = clk.Add(100 * time.Millisecond)
	mic.push(yevil.EventConfirmationNPU)
	ref.push(yevil.EventFirstStageHit)
	tickGuard(e, b)
	*clk = clk.Add(selfWakeHold)
	tickGuard(e, b)
	if e.turn == nil || st.Snapshot().WakeRejections["self_playback"] != 0 {
		t.Fatalf("the watchdog's first stage rejected a person: turn %v, %v", e.turn, st.Snapshot().WakeRejections)
	}
}

// The watchdog listens to the loopback it is told: on the Midi a song is on loopback 1 (ch5), while
// loopback 0 (ch4, ultrasound) is silent under music.
func TestSelfWakeConfiguredLoopback(t *testing.T) {
	mic, ref := &fakeSpotter{}, &fakeSpotter{}
	e := testEngine(engineOptions{Spotter: mic, SelfWake: ref, SelfWakeLoopback: 1,
		VQE: &fakeVQE{lb: 0.2, lbIdx: 1}, Playing: fakeMediaPlaying{}, Stats: stats.New(time.Now())})
	b := e.newTickBuffers()
	tickGuard(e, b)
	if e.selfWake.disabled || ref.fedCount() != 1 {
		t.Fatalf("loopback 1: disabled %v, fed %d", e.selfWake.disabled, ref.fedCount())
	}
	if cfg := profile(platformMidi); cfg.SelfWakeLoopback != 1 {
		t.Fatalf("Midi: loopback %d, need 1 (ch5)", cfg.SelfWakeLoopback)
	}
	if cfg := profile(platformMini); cfg.SelfWakeLoopback != 0 {
		t.Fatalf("Mini: loopback %d, need 0 (ch6)", cfg.SelfWakeLoopback)
	}
	cfg, err := loadConfig(slog.New(slog.DiscardHandler), func(k string) string {
		return map[string]string{"CHESHIRE_PLATFORM": "midi", "CHESHIRE_SELF_WAKE_LOOPBACK": "2"}[k]
	}, func(string) bool { return false })
	if err != nil || cfg.SelfWakeLoopback != 2 {
		t.Fatalf("env: %d, %v", cfg.SelfWakeLoopback, err)
	}
	if _, st := buildSelfWakeGuard(slog.New(slog.DiscardHandler), cfg, func() (spotterFace, error) { return &fakeSpotter{}, nil }); st.Detail != "alisa over loopback 2" {
		t.Fatalf("detail %q", st.Detail)
	}
}

// The watchdog confirmed the word later than the microphone, but within the wait: also rejected.
func TestSelfWakeLateGuardHit(t *testing.T) {
	e, mic, ref, st, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	if e.turn != nil || e.selfWake.pending == nil {
		t.Fatal("a word under music must wait for the watchdog")
	}
	*clk = clk.Add(100 * time.Millisecond)
	ref.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	if e.turn != nil || e.selfWake.pending != nil || st.Snapshot().WakeRejections["self_playback"] != 1 {
		t.Fatal("the watchdog's late word did not reject the turn")
	}
}

// The watchdog is silent: the turn opens after the wait, with the ID and score as usual.
func TestSelfWakeOpensAfterHold(t *testing.T) {
	e, mic, _, st, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	for e.turn == nil && clk.Sub(time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)) < time.Second {
		*clk = clk.Add(32 * time.Millisecond)
		tickGuard(e, b)
	}
	waited := clk.Sub(time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC))
	if e.turn == nil || waited < selfWakeHold || waited > selfWakeHold+32*time.Millisecond {
		t.Fatalf("turn %v after %v", e.turn, waited)
	}
	if w := wakesOf(drain(e.out)); len(w) != 1 || w[0].BargeIn != true || st.Snapshot().WakeRejections != nil {
		t.Fatalf("wake %v", w)
	}
}

// An old word of the watchdog (beyond the window) does not get in the way of a person's new «Алиса».
func TestSelfWakeOldGuardHitIgnored(t *testing.T) {
	e, mic, ref, _, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	ref.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	*clk = clk.Add(2 * time.Second)
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	*clk = clk.Add(selfWakeHold)
	tickGuard(e, b)
	if e.turn == nil {
		t.Fatal("the person did not wake the speaker")
	}
}

// Without music the watchdog is not fed and does not delay the turn; without a reference it turns off.
func TestSelfWakeIdleAndNoLoopback(t *testing.T) {
	mic, ref := &fakeSpotter{}, &fakeSpotter{}
	e := testEngine(engineOptions{Spotter: mic, SelfWake: ref, VQE: &fakeVQE{lb: 0.2}})
	b := e.newTickBuffers()
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	if ref.fedCount() != 0 || e.turn == nil {
		t.Fatalf("silence: watchdog fed %d, turn %v", ref.fedCount(), e.turn)
	}

	e, mic, ref, st, clk := guardEngine(t, &fakeVQE{})
	b = e.newTickBuffers()
	tickGuard(e, b)
	if !e.selfWake.disabled || st.Snapshot().Faults["self-wake guard"] != 1 {
		t.Fatal("without a reference the watchdog must turn off")
	}
	mic.push(yevil.EventConfirmationNPU)
	*clk = clk.Add(32 * time.Millisecond)
	tickGuard(e, b)
	if e.turn == nil || ref.fedCount() != 0 {
		t.Fatal("a disabled watchdog delayed the turn")
	}
}

// Mute during the wait: the word is forgotten.
func TestSelfWakePendingDroppedOnMute(t *testing.T) {
	e, mic, _, _, clk := guardEngine(t, &fakeVQE{lb: 0.2})
	b := e.newTickBuffers()
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	e.muted = true
	*clk = clk.Add(time.Second)
	e.resolvePendingWake()
	if e.turn != nil || e.selfWake.pending != nil {
		t.Fatal("a turn after mute")
	}
}

func TestBuildSelfWakeGuard(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	cfg := profile(platformMidi)
	if !cfg.SelfWakeGuard || !cfg.CAScore {
		t.Fatal("Midi: on by default")
	}
	if sp, st := buildSelfWakeGuard(log, cfg, func() (spotterFace, error) { return &fakeSpotter{}, nil }); sp == nil ||
		st.State != stationv1.ModelState_MODEL_STATE_ACTIVE || st.Name != "self-wake-guard" {
		t.Fatalf("on: %v", st)
	}
	if sp, st := buildSelfWakeGuard(log, cfg, func() (spotterFace, error) { return nil, errors.New("conf") }); sp != nil ||
		st.State != stationv1.ModelState_MODEL_STATE_FAILED {
		t.Fatalf("failure: %v", st)
	}
	cfg.SelfWakeGuard = false
	if sp, st := buildSelfWakeGuard(log, cfg, nil); sp != nil || st.State != stationv1.ModelState_MODEL_STATE_DISABLED {
		t.Fatalf("off: %v", st)
	}
}

type fakeTTSPlaying struct{}

func (fakeTTSPlaying) Sounding() (bool, bool) { return true, true }
func (fakeTTSPlaying) SetListening(bool)      {}

// «Алиса» over an answer interrupts it: the spotter listens during speech too, the watchdog filters out
// «Алиса» from the loudspeaker, and the answer goes silent right away. Without the watchdog the spotter is deaf during speech.
func TestWakeInterruptsOwnSpeech(t *testing.T) {
	mic, ref := &fakeSpotter{}, &fakeSpotter{}
	stopper := &fakeStopper{playing: true}
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Spotter: mic, SelfWake: ref, VQE: &fakeVQE{lb: 0.2}, Playing: fakeTTSPlaying{},
		Stopper: stopper, Stats: st})
	clk := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return clk }
	b := e.newTickBuffers()

	// our own «Алиса» in the answer is not a turn
	ref.push(yevil.EventConfirmationNPU)
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	if mic.fedCount() != 1 || e.turn != nil || stopper.speech.Load() != 0 {
		t.Fatalf("own word: spotter fed %d, turn %v", mic.fedCount(), e.turn)
	}

	// a person said «Алиса» over the answer
	clk = clk.Add(time.Second)
	mic.push(yevil.EventConfirmationNPU)
	tickGuard(e, b)
	clk = clk.Add(selfWakeHold)
	tickGuard(e, b)
	if e.turn == nil || stopper.speech.Load() != 1 {
		t.Fatalf("interruption: turn %v, %d speech stops", e.turn, stopper.speech.Load())
	}
	var barge bool
	for _, w := range wakesOf(drain(e.out)) {
		barge = barge || w.BargeIn
	}
	if !barge {
		t.Fatal("the hub must learn that the answer was interrupted")
	}

	// without the watchdog, as before
	mic2 := &fakeSpotter{}
	e2 := testEngine(engineOptions{Spotter: mic2, VQE: &fakeVQE{lb: 0.2}, Playing: fakeTTSPlaying{}})
	b2 := e2.newTickBuffers()
	tickGuard(e2, b2)
	if mic2.fedCount() != 0 {
		t.Fatal("without the watchdog the spotter was fed during speech")
	}
}
