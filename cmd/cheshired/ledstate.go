// ledstate.go: the turn's state machine and what follows from it: the ring scene,
// StateChanged to the hub, the one-second pulse of timeouts.
package main

import (
	"context"
	"log/slog"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
)

// runLED runs the render loop and auto brightness from the light sensor (if there is one).
func (d *daemon) runLED(ctx context.Context) {
	if d.render == nil {
		return
	}
	if err := d.render.Start(ctx); err != nil {
		d.log.Warn("LED renderer", "err", err)
		return
	}
	if d.lightSensor == "" {
		return
	}
	ab := leds.NewAutoBrightness(d.lightSensor)
	_ = ab.Start(ctx, d.render.SetBrightness)
}

func (d *daemon) applyState(ev state.Event) {
	d.mu.Lock()
	before := d.sm.State()
	newState, changed := d.sm.Apply(ev)
	if changed && newState != state.Speaking {
		d.answerScene = nil // the colour lives for one answer, and an unspoken answer does not pass it on to the next one
	}
	d.mu.Unlock()
	if d.log.Enabled(context.Background(), slog.LevelDebug) {
		d.log.Debug("state", "event", ev.Kind.String(), "from", before.String(),
			"to", newState.String(), "changed", changed)
	}
	if changed {
		d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_State{State: &stationv1.StateChanged{State: stationState(newState)}}})
		// The ring is quieter while a turn is going on: a person says «Алиса, отложи» ("Alice, snooze"), the hub reads the label.
		d.ringer.SetDucked(duckRing(newState))
		d.sceneFor(newState)
	}
}

// duckRing reports whether to duck the ring in this state.
func duckRing(s state.State) bool {
	return s == state.Listening || s == state.Thinking || s == state.Speaking
}

// refreshScene redraws the ring from the current state: a ring started or ended,
// the "no connection" signal went out.
func (d *daemon) refreshScene() {
	d.mu.Lock()
	s := d.sm.State()
	d.mu.Unlock()
	d.sceneFor(s)
}

func (d *daemon) ledScene(l *stationv1.LedScene) {
	if d.render == nil {
		return
	}
	if l.ForAnswer {
		s, ok := leds.SceneByName(l.Scene)
		if !ok {
			d.log.Warn("LED: unknown answer scene", "name", l.Scene)
			return
		}
		d.mu.Lock()
		d.answerScene = s
		speaking := d.sm.State() == state.Speaking
		d.mu.Unlock()
		if speaking {
			d.render.SetScene(s)
		}
		return
	}
	// A name from the registry (presets and semantics), otherwise by the voice state.
	if s, ok := leds.SceneByName(l.Scene); ok {
		d.render.SetScene(s)
		d.log.Info("LED: scene set by directive", "name", l.Scene)
		return
	}
	d.sceneFor(d.sm.State())
}

func (d *daemon) sceneFor(s state.State) {
	if d.render == nil {
		return
	}
	d.render.SetScene(d.pickScene(s))
}

// pickScene returns the scene of a state. The ring's semantics (the owner's spec of 2026-10-25):
// waiting is dark; heard is lit; thinking spins; answering breathes, in this
// answer's colour; an error blinks red; music playing is the equalizer. Over the turn: a ring
// matters most, then "no connection" (an amber pulse; an error with the hub gone is also
// not the speaker's failure, red would lie here); microphone off is a dim red.
func (d *daemon) pickScene(s state.State) leds.Scene {
	if d.ringer.Ringing() {
		return leds.NewRingingScene(leds.Gold)
	}
	d.mu.Lock()
	offline := d.now().Before(d.offlineUntil)
	d.mu.Unlock()
	if offline || (s == state.Error && !d.up.Connected()) {
		return leds.NewOfflineScene()
	}
	switch s {
	case state.Listening:
		return leds.NewSteadyScene(leds.Cyan)
	case state.Thinking:
		return leds.NewThinkingScene(leds.Cyan)
	case state.Speaking:
		d.mu.Lock()
		answer := d.answerScene
		d.mu.Unlock()
		if answer != nil {
			return answer
		}
		return leds.NewSpeakingScene(leds.Cyan)
	case state.Error:
		return leds.NewErrorScene(leds.Red)
	case state.Muted:
		return leds.NewMutedScene()
	default:
		// idle: dark per the spec, or an ambient preset from
		// CHESHIRE_LED_SCENE (the speaker's start config knows what the owner wants)
		return d.idleScene
	}
}

// speakingOfflineLimit: when the hub is gone longer than this, the answer's last marker will not come. With headroom,
// so that what is in the speaker's buffer can finish playing.
const speakingOfflineLimit = 15 * time.Second

// runStateTicker is the state machine's one-second pulse: it closes stuck
// Thinking (the hub died mid-turn) and follow-up windows.
func (d *daemon) runStateTicker(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			d.tickState(now)
		}
	}
}

// tickState is one pulse. The machine's timeouts used to fire only on the hub's keepalive:
// the tick itself ran only while the deadline had NOT passed, so with a silent hub the ring spun
// "thinking" forever.
func (d *daemon) tickState(now time.Time) {
	connected := d.up.Connected()
	d.mu.Lock()
	want := d.sm.WantTick(now)
	current := d.sm.State()
	switch {
	case connected:
		d.offlineSince = time.Time{}
	case d.offlineSince.IsZero():
		d.offlineSince = now
	}
	offlineFor := now.Sub(d.offlineSince)
	// The "no connection" signal went out on this tick: the ring returns to the state.
	signalOver := !d.offlineUntil.IsZero() && !now.Before(d.offlineUntil)
	if signalOver {
		d.offlineUntil = time.Time{}
	}
	d.mu.Unlock()
	switch {
	case !connected && current == state.Thinking:
		// The hub disappeared while thinking: there will be no answer.
		d.log.Warn("hub disconnected during turn")
		d.signalOffline(now)
		d.applyState(state.Event{Kind: state.KindFaulted, At: now})
	case !connected && current == state.Speaking && offlineFor > speakingOfflineLimit:
		d.applyState(state.Event{Kind: state.KindPlaybackFinished, Interrupted: true, At: now})
	case want < 0:
		d.applyState(state.Event{Kind: state.KindTick, At: now})
	}
	if signalOver {
		d.refreshScene()
	}
}

func stationState(s state.State) stationv1.State {
	return stationv1.State(s)
}
