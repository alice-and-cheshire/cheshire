// self_wake.go: «Алиса» from our own loudspeaker: in a song, on the radio, in a video's sound.
//
// Our own speech (TTS) is under the watchdog too: the wake spotter used to get no feed at all during it, and
// an answer could not be interrupted with «Алиса», only with «стоп» ("stop") (2026-12-03, the owner asked for it). AEC
// does not cut music out of the feed completely, and a word from a track got confirmed, while counter-activation
// does not see this (the reference is not among its features). The watchdog is a second spotter of the same
// «Алиса» model, fed the reference: what the speaker itself plays (the VQE
// loopback output, with the same number of channels as the microphone feed). If it heard the word close in
// time to the microphone's, the word came from the loudspeaker, and the turn does not open.
//
// Which loopback depends on the speaker: VQE returns the reference in the order of capture channels. On the Midi
// the reference is ch4..7, and ch4 is the ultrasound channel, silent with ordinary music; a song
// lives on ch5 = loopback 1 (docs/hardware.md). On the Mini the reference is ch6-7, loopback 0.
//
// The reference and the microphones go through one VQE tick, but the spotters confirm a word each
// at its own pace: so a word heard by the microphone during music waits
// selfWakeHold in case the watchdog confirms it right after. Without music there is no delay: the watchdog
// is not fed then. The preroll (1.5 s) survives the wait without losses.
package main

import (
	"fmt"
	"log/slog"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

const (
	// selfWakeWindow is how much earlier than the microphone word the watchdog may have heard its own.
	selfWakeWindow = 400 * time.Millisecond
	// selfWakeHold is how long a word under music waits for the watchdog after itself.
	selfWakeHold = 250 * time.Millisecond
	// rejectSelfPlayback is the reason in AudioStats.wake_rejections.
	rejectSelfPlayback = "self_playback"
)

// selfWakeGuard is the watchdog and its state; all of it on the audio thread.
type selfWakeGuard struct {
	sp spotterFace
	// loopback is the index of the VQE reference channel (audiodConfig.SelfWakeLoopback).
	loopback int
	feed     []int16
	outs     [][]float32
	lastHit  time.Time
	pending  *pendingWake
	disabled bool
}

// pendingWake is a word waiting for the watchdog.
type pendingWake struct {
	word string
	ca   *float32
	at   time.Time
}

func newSelfWakeGuard(sp spotterFace, feedChannels, loopback int) *selfWakeGuard {
	return &selfWakeGuard{sp: sp, loopback: loopback, feed: make([]int16, 512*max(feedChannels, 1)), outs: make([][]float32, max(feedChannels, 1))}
}

// guarding reports whether the watchdog works in this tick: it exists, is alive, and the speaker plays something (music or
// its own answer).
func (e *engine) guarding() bool {
	g := e.selfWake
	return g != nil && !g.disabled && e.sound.any
}

// feedSelfWakeGuard feeds this tick's reference to the watchdog and reads its events.
func (e *engine) feedSelfWakeGuard(b *tickBuffers) {
	if !e.guarding() {
		return
	}
	g := e.selfWake
	lb, err := b.out.get(yevil.OutputLoopback, g.loopback)
	if err != nil || len(lb) == 0 {
		g.disabled = true
		e.log.Warn("self-wake guard: no loopback channel, guard off", "loopback", g.loopback, "err", err)
		e.stats.Fault("self-wake guard")
		return
	}
	for i := range g.outs {
		g.outs[i] = lb
	}
	pcm, ok := dsp.Interleave(g.outs, g.feed)
	if !ok {
		g.disabled = true
		e.log.Warn("self-wake guard: loopback does not fit the feed, guard off", "samples", len(lb))
		e.stats.Fault("self-wake guard")
		return
	}
	if _, err := g.sp.Submit(pcm); err != nil {
		e.fault("self-wake guard", err, false)
		return
	}
	if err := drainSpotter(g.sp, func(ev yevil.Event) bool {
		// Only a confirmed word. The Midi's first stage (EVENT_1ST_STAGE_HIT) is what
		// the NPU filters out: on a song it fires on syllables, and each such firing
		// would mute a person's live «Алиса» for 650 ms around it.
		if ev.IsConfirmedActivation() {
			g.lastHit = e.clock()
			e.log.Debug("self-wake guard: wake word in own playback", "event", ev.String())
		}
		return false
	}); err != nil {
		e.fault("self-wake guard", err, false)
	}
}

// wakeHeard: the microphone confirmed «Алиса»: open a turn, reject, or wait for the watchdog.
func (e *engine) wakeHeard(word string, ca *float32) {
	if !e.guarding() {
		e.openWakeScored(word, ca)
		return
	}
	now := e.clock()
	if e.heardInPlayback(now) {
		e.rejectWake(word, now, ca)
		return
	}
	e.selfWake.pending = &pendingWake{word: word, ca: ca, at: now}
}

// heardInPlayback reports whether the watchdog heard the word no earlier than selfWakeWindow before at.
func (e *engine) heardInPlayback(at time.Time) bool {
	hit := e.selfWake.lastHit
	return !hit.IsZero() && !hit.Before(at.Add(-selfWakeWindow))
}

// resolvePendingWake runs every tick: a word waiting for the watchdog is rejected or opened.
func (e *engine) resolvePendingWake() {
	g := e.selfWake
	if g == nil || g.pending == nil {
		return
	}
	p := g.pending
	if e.muted {
		g.pending = nil
		return
	}
	if e.heardInPlayback(p.at) {
		g.pending = nil
		e.rejectWake(p.word, p.at, p.ca)
		return
	}
	if e.clock().Sub(p.at) >= selfWakeHold {
		g.pending = nil
		e.openWakeScored(p.word, p.ca)
	}
}

func (e *engine) rejectWake(word string, at time.Time, ca *float32) {
	e.stats.WakeRejected(rejectSelfPlayback)
	guardMs := at.Sub(e.selfWake.lastHit).Milliseconds()
	e.log.Info("wake word rejected: heard in own playback", "word", word, "guard_hit_ms", guardMs)
	e.noteSelfPlayback(at, ca, guardMs)
}

// buildSelfWakeGuard returns the watchdog if it is on. A failure is not fatal: without it a word from
// the loudspeaker opens a turn, as before.
func buildSelfWakeGuard(log *slog.Logger, cfg audiodConfig, open func() (spotterFace, error)) (spotterFace, *stationv1.ModelStatus) {
	st := &stationv1.ModelStatus{Name: "self-wake-guard", Family: familyCounteractivation,
		Detail: fmt.Sprintf("alisa over loopback %d", cfg.SelfWakeLoopback)}
	if !cfg.SelfWakeGuard {
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "CHESHIRE_SELF_WAKE_GUARD=0"
		return nil, st
	}
	sp, err := open()
	if err != nil {
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_FAILED, err.Error()
		log.Warn("self-wake guard failed to load, own playback can wake the station", "err", err)
		return nil, st
	}
	st.State = stationv1.ModelState_MODEL_STATE_ACTIVE
	log.Info("self-wake guard ready")
	return sp, st
}
