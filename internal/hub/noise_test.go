package hub

import (
	"context"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

func uiSession(h *Hub) (*stationSession, *uiRecordingDownlink) {
	down := &uiRecordingDownlink{}
	st := h.c.reg.Get(testDevice)
	sess := &stationSession{st: st, stream: down, since: time.Now()}
	h.c.attach(sess, &stationv1.Hello{})
	return sess, down
}

func TestNoiseStartsAndStops(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	sess, down := uiSession(h)
	if err := h.quiet.Noise.StartNoise(context.Background(), sess.st, sess.send, "pink"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "warm-up and real pace", func() bool { return down.mediaFrames() > 15+3 /* warm-up is 15 frames */ })
	var play *stationv1.PlayStream
	down.mu.Lock()
	for _, c := range down.commands {
		if p := c.GetPlay(); p != nil {
			play = p
		}
	}
	down.mu.Unlock()
	if play == nil || play.GetChannel() != stationv1.Channel_CHANNEL_MEDIA || play.GetFormat().GetSampleRate() != 48000 {
		t.Fatalf("PlayStream: %v", play)
	}
	if h.quiet.Noise.NoiseColor(testDevice) != "pink" {
		t.Fatal("colour")
	}
	// The speaker took the stream down (the stop word): the noise is over.
	h.quiet.Noise.NoiseFinished(testDevice, play.GetStreamId())
	waitFor(t, "noise stopped", func() bool { return h.quiet.Noise.NoiseColor(testDevice) == "" })

	_ = h.quiet.Noise.StartNoise(context.Background(), sess.st, sess.send, "brown")
	h.turn.stopEverything(sess)
	waitFor(t, "\"stop\" stops the noise", func() bool { return h.quiet.Noise.NoiseColor(testDevice) == "" })
}

func TestSleepTimerFadesAndStops(t *testing.T) {
	var paused []string
	h := newTestHubWith(discardLog(), Config{}, Deps{Stations: testRegistry(t),
		Music: &fakeMusic{voiceCmd: func(device, cmd string) { paused = append(paused, cmd) }}})
	sess, down := uiSession(h)
	h.c.setVolume(testDevice, 40, false)
	_ = h.quiet.Noise.StartNoise(context.Background(), sess.st, sess.send, "white")
	at := h.quiet.Sleep.SetSleepTimer(context.Background(), sess.st, 300*time.Millisecond)
	if time.Until(at) <= 0 || h.quiet.Sleep.SleepTimerAt(testDevice) != at {
		t.Fatalf("timer: %v", at)
	}
	waitFor(t, "timer fired", func() bool {
		return h.quiet.Sleep.SleepTimerAt(testDevice).IsZero() && h.quiet.Noise.NoiseColor(testDevice) == ""
	})
	waitFor(t, "volume restored", func() bool {
		v := volumes(down)
		return len(v) == 15+1 /* 15 fade steps and the restore */ && v[len(v)-1] == 40
	})
	v := volumes(down)
	if v[0] >= 40 || v[15-1] != 0 {
		t.Fatalf("fade: %v", v)
	}
	if down.count(func(c *stationv1.Command) bool {
		return c.GetStop() != nil && c.GetStop().GetChannel() == stationv1.Channel_CHANNEL_MEDIA
	}) < 2 || len(paused) != 1 {
		t.Fatalf("MEDIA not stopped or Spotify not paused: %v", paused)
	}

	// A cancelled timer touches nothing.
	h.quiet.Sleep.SetSleepTimer(context.Background(), sess.st, time.Hour)
	h.quiet.Sleep.SetSleepTimer(context.Background(), sess.st, 0)
	if !h.quiet.Sleep.SleepTimerAt(testDevice).IsZero() {
		t.Fatal("timer not cancelled")
	}
}

func TestSleepAndNoiseTools(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	sess, _ := uiSession(h)
	ctx := withTurnStation(context.Background(), sess)
	tools := h.turnRouter()
	if err := tools.Noise(ctx, "white", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	if h.quiet.Noise.NoiseColor(testDevice) != "white" || tools.SleepTimerStatus(ctx).IsZero() {
		t.Fatal("noise with a timer")
	}
	if err := tools.Noise(ctx, "", 0); err != nil || h.quiet.Noise.NoiseColor(testDevice) != "" {
		t.Fatalf("noise stop: %v", err)
	}
	if err := tools.Noise(ctx, "", 0); err == nil {
		t.Fatal("stopping silence gave no error")
	}
	if _, err := tools.SleepTimer(ctx, 0); err != nil || !tools.SleepTimerStatus(ctx).IsZero() {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := tools.SleepTimer(context.Background(), time.Minute); err == nil {
		t.Fatal("outside a turn")
	}
}
