package hub

import (
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// pauseCounter — a fakeMusic that counts Spotify pauses (stopEverything's "pause").
func pauseCounter() (*fakeMusic, *atomic.Int32) {
	var paused atomic.Int32
	return &fakeMusic{voiceCmd: func(_ string, cmd string) {
		if cmd == "pause" {
			paused.Add(1)
		}
	}}, &paused
}

// Issue #7: music plays, a timer rings, «Алиса, стоп» silences the timer only: AlarmControl STOP,
// no StopStream for everything, no Spotify pause. The second «стоп», with nothing ringing, stops
// the music as before.
func TestStopWhileRingingKeepsMusic(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	music, paused := pauseCounter()
	env := newReplyEnvMusic(t, fakeSTT(t, func() (string, int) { return "Алиса, стоп.", 0 }), newFakeTTS(t).url, m, music)
	env.fire(t, &stationv1.TimerFired{TimerId: "t1", Kind: "timer", Ringing: true})
	waitFor(t, "ring noticed", func() bool { return env.h.sched.rings.any(testDevice) })

	env.speakTurn(t, 1)
	waitFor(t, "AlarmControl STOP", func() bool {
		return env.station.count(isAlarmControl(stationv1.AlarmAction_ALARM_ACTION_STOP)) == 1
	})
	if rec := lastTurn(t, env.h); rec.Route != routeAlarmStop {
		t.Fatalf("route %q", rec.Route)
	}
	time.Sleep(50 * time.Millisecond)
	if env.station.count(isStopAll) != 0 || paused.Load() != 0 {
		t.Fatalf("stop during a ring stopped the music: %d StopStream(all), %d pauses", env.station.count(isStopAll), paused.Load())
	}
	if m.said() != nil {
		t.Fatalf("model called: %v", m.said())
	}

	// The station reports the ring over; the next «стоп» is about the music.
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_AlarmStopped{AlarmStopped: &stationv1.AlarmStopped{
		TimerId: "t1", Kind: "timer", By: "voice",
	}}})
	waitFor(t, "ring cleared", func() bool { return !env.h.sched.rings.any(testDevice) })
	env.speakTurn(t, 2)
	waitFor(t, "StopStream for everything", func() bool { return env.station.count(isStopAll) == 1 })
	waitFor(t, "Spotify pause", func() bool { return paused.Load() == 1 })
	if env.station.count(isAlarmControl(stationv1.AlarmAction_ALARM_ACTION_STOP)) != 1 {
		t.Fatal("a second AlarmControl with nothing ringing")
	}
}

// A bare «выключи» while something rings is about the ring, not the music.
func TestBareTurnOffWhileRinging(t *testing.T) {
	music, paused := pauseCounter()
	env := newReplyEnvMusic(t, fakeSTT(t, func() (string, int) { return "Алиса, выключи.", 0 }), newFakeTTS(t).url,
		&scriptModel{reply: answering("не должно прозвучать")}, music)
	env.fire(t, &stationv1.TimerFired{TimerId: "r1", Kind: "reminder", Ringing: true})
	waitFor(t, "ring noticed", func() bool { return env.h.sched.rings.any(testDevice) })
	env.speakTurn(t, 1)
	waitFor(t, "AlarmControl STOP", func() bool {
		return env.station.count(isAlarmControl(stationv1.AlarmAction_ALARM_ACTION_STOP)) == 1
	})
	time.Sleep(50 * time.Millisecond)
	if env.station.count(isStopAll) != 0 || paused.Load() != 0 {
		t.Fatal("«выключи» during a ring stopped the music")
	}
}

// The station stopped its ring by the stop word itself (stop_ring): the hub leaves music, noise
// and the sleep timer alone.
func TestVoiceStopRingKeepsMusic(t *testing.T) {
	music, paused := pauseCounter()
	env := newReplyEnvMusic(t, fakeSTT(t, func() (string, int) { return "", 0 }), newFakeTTS(t).url,
		&scriptModel{reply: answering("не должно прозвучать")}, music)
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{Command: "stop_ring", Phrase: "стоп"}}})
	// A later plain stop is the barrier: once it is handled, stop_ring has been too.
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{Command: "stop", Phrase: "стоп"}}})
	waitFor(t, "StopStream for everything", func() bool { return env.station.count(isStopAll) == 1 })
	waitFor(t, "Spotify pause", func() bool { return paused.Load() == 1 })
	time.Sleep(50 * time.Millisecond)
	if env.station.count(isStopAll) != 1 || paused.Load() != 1 {
		t.Fatalf("stop_ring stopped the music too: %d StopStream(all), %d pauses", env.station.count(isStopAll), paused.Load())
	}
}

func TestAsksAlarmOffBare(t *testing.T) {
	for _, s := range []string{"выключи", "Выключите!", "останови его", "выключи таймер пожалуйста"} {
		if !asksAlarmOff(s) {
			t.Errorf("%q is not «turn the ring off»", s)
		}
	}
	for _, s := range []string{"выключи свет", "выключи музыку"} {
		if asksAlarmOff(s) {
			t.Errorf("%q taken for the ring", s)
		}
	}
}
