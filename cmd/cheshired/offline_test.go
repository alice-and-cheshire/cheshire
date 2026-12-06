package main

import (
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
)

func TestHubUnreachableDecision(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name      string
		connected bool
		since     time.Time
		want      bool
	}{
		{"connected", true, now.Add(-time.Minute), false},
		{"break not noticed yet", false, time.Time{}, false},
		{"short break", false, now.Add(-time.Second), false},
		{"no hub", false, now.Add(-offlineGrace), true},
	}
	for _, c := range cases {
		if got := hubUnreachable(c.connected, c.since, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// offline: the hub has been gone longer than grace: the tick noticed the break three seconds ago.
func offline(d *daemon, hub *fakeHub) {
	hub.setOnline(false)
	d.tickState(time.Now().Add(-3 * time.Second))
}

// Called without a hub: the "no connection" signal right away, amber, the turn closed, not silence and red.
func TestWakeWithoutHubSignalsAtOnce(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	offline(d, hub)
	audioEvents{d}.Wake(&stationv1.WakeDetected{TurnId: 5, StreamId: 5})
	if len(aud.stopListn) != 1 || aud.stopListn[0] != 5 {
		t.Fatalf("turn not closed: %v", aud.stopListn)
	}
	if len(aud.plays) != 1 || aud.plays[0].Channel != stationv1.Channel_CHANNEL_ALERT || aud.frames == 0 {
		t.Fatalf("signal: %v, %d frames", aud.plays, aud.frames)
	}
	sameScene(t, d.pickScene(d.testState()), leds.NewOfflineScene(), "ring without a hub")
	// the turn is closed with a cancel: no red error
	audioEvents{d}.SpeechEnded(&stationv1.SpeechEnded{TurnId: 5, Reason: stationv1.EndReason_END_REASON_CANCELLED})
	if got := d.testState(); got != state.Idle {
		t.Fatalf("after the cancel %v", got)
	}
	// the button does the same
	audioEvents{d}.Listening(&stationv1.ListeningStarted{TurnId: 1 << 30, Reason: stationv1.ListenReason_LISTEN_REASON_BUTTON})
	if len(aud.stopListn) != 2 || len(aud.plays) != 2 {
		t.Fatal("a button turn without a hub")
	}
	// the pulse goes out by itself, the ring returns to idle
	d.mu.Lock()
	d.offlineUntil = time.Now().Add(-time.Millisecond)
	d.mu.Unlock()
	d.tickState(time.Now())
	if d.offlineUntil != (time.Time{}) {
		t.Fatal("the signal was not turned off by the tick")
	}
}

// A turn survives a short break: no signal, the turn goes on.
func TestShortOutageKeepsTurn(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	hub.setOnline(false)
	d.tickState(time.Now())
	audioEvents{d}.Wake(&stationv1.WakeDetected{TurnId: 5, StreamId: 5})
	if len(aud.stopListn) != 0 || len(aud.plays) != 0 || d.testState() != state.Listening {
		t.Fatalf("short break: stop %v, sounds %v, %v", aud.stopListn, aud.plays, d.testState())
	}
}

// An error because the hub is gone is amber, an audiod failure with the hub connected is red.
func TestErrorSceneDependsOnHub(t *testing.T) {
	d, hub, _ := testDaemonAudio(t)
	sameScene(t, d.pickScene(state.Error), leds.NewErrorScene(leds.Red), "failure with the hub connected")
	hub.setOnline(false)
	sameScene(t, d.pickScene(state.Error), leds.NewOfflineScene(), "error without a hub")
}

// Microphone off is a dim red, not the darkness of idle.
func TestMutedSceneVisible(t *testing.T) {
	d, _, _ := testDaemonAudio(t)
	d.setMute(true)
	if d.testState() != state.Muted {
		t.Fatal("not muted")
	}
	sameScene(t, d.pickScene(state.Muted), leds.NewMutedScene(), "mute")
}
