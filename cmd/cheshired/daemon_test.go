package main

import (
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
)

// testDaemon returns a daemon without hardware; on a dev machine there are simply no LEDs.
func testDaemon(t *testing.T) (*daemon, *fakeHub) {
	t.Helper()
	d, hub, _ := testDaemonAudio(t)
	return d, hub
}

// testDaemonAudio is the same plus a fake audiod, to see what was sent to it.
func testDaemonAudio(t *testing.T) (*daemon, *fakeHub, *fakeAudio) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	aud := &fakeAudio{}
	d := newDaemon(daemonConfig{log: log, device: "dev", room: "room", aud: aud, bootID: "boot"})
	hub := &fakeHub{online: true}
	d.SetSession(hub)
	return d, hub, aud
}

func (d *daemon) testState() state.State {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sm.State()
}

func thinking(d *daemon, at time.Time) {
	d.applyState(state.Event{Kind: state.KindWakeDetected, TurnID: 1, At: at})
	d.applyState(state.Event{Kind: state.KindSpeechEnded, TurnID: 1, At: at})
}

// The deadline passed: the tick must reach the machine, not only while the deadline has not passed. Timeouts
// used to fire only on a repeated Welcome from the hub.
func TestThinkingGivesUpWithoutHubHelp(t *testing.T) {
	d, _ := testDaemon(t)
	t0 := time.Now()
	thinking(d, t0)
	d.tickState(t0.Add(time.Second))
	if got := d.testState(); got != state.Thinking {
		t.Fatalf("too early: %v", got)
	}
	d.tickState(t0.Add(31 * time.Second))
	if got := d.testState(); got != state.Idle {
		t.Fatalf("after the timeout: %v", got)
	}
}

func TestErrorGivesUp(t *testing.T) {
	d, _ := testDaemon(t)
	t0 := time.Now()
	d.applyState(state.Event{Kind: state.KindFaulted, At: t0})
	d.tickState(t0.Add(11 * time.Second))
	if got := d.testState(); got != state.Idle {
		t.Fatalf("red ring forever: %v", got)
	}
}

// The hub disappeared while thinking: an error right away, not "thinking" until the timeout.
func TestHubLostWhileThinking(t *testing.T) {
	d, hub := testDaemon(t)
	t0 := time.Now()
	thinking(d, t0)
	hub.setOnline(false)
	d.tickState(t0.Add(time.Second))
	if got := d.testState(); got != state.Error {
		t.Fatalf("state: %v", got)
	}
}

// The hub disappeared mid-answer: what is in the buffer finishes playing, then the ring calms down.
func TestHubLostWhileSpeaking(t *testing.T) {
	d, hub := testDaemon(t)
	t0 := time.Now()
	thinking(d, t0)
	d.applyState(state.Event{Kind: state.KindPlayStarted, At: t0})
	hub.setOnline(false)
	d.tickState(t0.Add(time.Second))
	if got := d.testState(); got != state.Speaking {
		t.Fatalf("too early: %v", got)
	}
	d.tickState(t0.Add(time.Second + speakingOfflineLimit + time.Second))
	if got := d.testState(); got != state.Idle {
		t.Fatalf("the ring \"speaks\" forever: %v", got)
	}
}

// A new hub session knows nothing about the old turn: the ring must not wait for it.
func TestWelcomeClosesOrphanTurn(t *testing.T) {
	d, _ := testDaemon(t)
	thinking(d, time.Now())
	d.Welcome(&stationv1.Welcome{})
	if got := d.testState(); got != state.Idle {
		t.Fatalf("the old session's turn is not closed: %v", got)
	}
}

// The turn was resent, so an answer will come: "thinking" stays.
func TestWelcomeKeepsReplayedTurn(t *testing.T) {
	d, hub := testDaemon(t)
	hub.setOnline(false)
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: 1}}})
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{TurnId: 1}}})
	thinking(d, time.Now())
	hub.setOnline(true)
	d.Welcome(&stationv1.Welcome{})
	if got := d.testState(); got != state.Thinking {
		t.Fatalf("state: %v", got)
	}
}

// A timer that fired leaves the hub's list, while ringing it stays there with ringing:
// the hub answers "which timers?" from the list, and "stop" in HA sees what is ringing.
func TestFiredTimerLeavesHubList(t *testing.T) {
	d, hub := testDaemon(t)
	d.timerFired(timers.Record{ID: "t1", Kind: "timer", Label: "паста"})

	var fired, listed bool
	for _, m := range hub.snapshot() {
		switch ev := m.GetEvent().GetKind().(type) {
		case *stationv1.Event_TimerFired:
			fired = ev.TimerFired.GetRinging()
		case *stationv1.Event_Timers:
			listed = true
			if l := ev.Timers.GetTimers(); len(l) != 1 || !l[0].Ringing || l[0].Id != "t1" {
				t.Fatalf("in the list %v", l)
			}
		}
	}
	d.ringer.Stop("", "button")
	if l := lastListed(hub); len(l) != 0 {
		t.Fatalf("in the list after the ring %v", l)
	}
	if !fired || !listed {
		t.Fatalf("event %v, list %v", fired, listed)
	}
}

// A restart after an update waits for the end of the conversation: on 2026-11-06 it cut off the Mini's first answer.
func TestUpdateRestartWaitsForQuiet(t *testing.T) {
	d, _ := testDaemon(t)
	now := time.Now()
	d.applyState(state.Event{Kind: state.KindWakeDetected, TurnID: 1, At: now})
	done := make(chan struct{})
	go func() {
		d.waitQuiet(time.Minute, time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("the restart did not wait for the end of the turn")
	case <-time.After(30 * time.Millisecond):
	}
	d.applyState(state.Event{Kind: state.KindSpeechEnded, TurnID: 1, NoSpeech: true, At: now})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the turn ended, but the restart still waits")
	}
}

func TestUpdateRestartDoesNotWaitForever(t *testing.T) {
	d, _ := testDaemon(t)
	d.applyState(state.Event{Kind: state.KindWakeDetected, TurnID: 1, At: time.Now()})
	start := time.Now()
	d.waitQuiet(20*time.Millisecond, time.Millisecond)
	if time.Since(start) > 2*time.Second {
		t.Fatal("the wait is not bounded")
	}
}

// Music is not a turn: the speaker does not "speak", the idle ring shows the equalizer, and the end of a track does not
// close an answer in progress.
func TestMusicIsNotSpeech(t *testing.T) {
	d, _ := testDaemon(t)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Play{Play: &stationv1.PlayStream{StreamId: 3000, Channel: stationv1.Channel_CHANNEL_MEDIA}}})
	if got := d.testState(); got != state.Idle {
		t.Fatalf("music: %v", got)
	}
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Play{Play: &stationv1.PlayStream{StreamId: 1000, Channel: stationv1.Channel_CHANNEL_TTS}}})
	if got := d.testState(); got != state.Speaking {
		t.Fatalf("speech: %v", got)
	}
	audioEvents{d}.PlaybackFinished(&stationv1.PlaybackFinished{StreamId: 3000})
	if got := d.testState(); got != state.Speaking {
		t.Fatalf("the end of music closed the answer: %v", got)
	}
	audioEvents{d}.PlaybackFinished(&stationv1.PlaybackFinished{StreamId: 1000})
	if got := d.testState(); got != state.Idle {
		t.Fatalf("end of speech: %v", got)
	}
}

type nullRing struct{}

func (nullRing) Show([]leds.RGB) error { return nil }

func sameFrame(a, b leds.Scene, at time.Duration) bool {
	fa, _ := a.Frame(at)
	fb, _ := b.Frame(at)
	return slices.Equal(fa, fb)
}

func answerLight(name string) *stationv1.Command {
	return &stationv1.Command{Kind: &stationv1.Command_Leds{Leds: &stationv1.LedScene{Scene: name, ForAnswer: true}}}
}

// The colour applies when the speaker starts talking and lives for one answer.
func TestAnswerLightLivesOneAnswer(t *testing.T) {
	d, _ := testDaemon(t)
	d.render = leds.NewRenderer(nullRing{}, 0)
	joy, _ := leds.SceneByName("joy")
	usual := leds.NewSpeakingScene(leds.Cyan)
	at := 300 * time.Millisecond
	t0 := time.Now()

	thinking(d, t0)
	d.Command(answerLight("joy"))
	if got := d.testState(); got != state.Thinking {
		t.Fatalf("the colour changed the state: %v", got)
	}
	d.applyState(state.Event{Kind: state.KindPlayStarted, At: t0})
	if !sameFrame(d.pickScene(state.Speaking), joy, at) {
		t.Fatal("the answer goes in the usual colour")
	}
	d.applyState(state.Event{Kind: state.KindPlaybackFinished, At: t0})
	d.applyState(state.Event{Kind: state.KindPlayStarted, At: t0})
	if !sameFrame(d.pickScene(state.Speaking), usual, at) {
		t.Fatal("the colour carried over to the next answer")
	}
}

// The answer was cancelled before it started playing: the colour must not go to the next one.
func TestCancelledAnswerDropsLight(t *testing.T) {
	d, _ := testDaemon(t)
	d.render = leds.NewRenderer(nullRing{}, 0)
	usual := leds.NewSpeakingScene(leds.Cyan)
	t0 := time.Now()
	thinking(d, t0)
	d.Command(answerLight("joy"))
	d.applyState(state.Event{Kind: state.KindWakeDetected, TurnID: 2, At: t0}) // interrupted
	if !sameFrame(d.pickScene(state.Speaking), usual, time.Second) {
		t.Fatal("the colour of the cancelled answer stayed")
	}
}

func TestUnknownAnswerLightIgnored(t *testing.T) {
	d, _ := testDaemon(t)
	d.render = leds.NewRenderer(nullRing{}, 0)
	d.Command(answerLight("no such scene"))
	if !sameFrame(d.pickScene(state.Speaking), leds.NewSpeakingScene(leds.Cyan), time.Second) {
		t.Fatal("an unknown scene changed something")
	}
}

// Levels from audiod reach the idle scene.
func TestLevelsDriveIdleScene(t *testing.T) {
	d, _ := testDaemon(t)
	if frame, _ := d.pickScene(state.Idle).Frame(0); frame[0] != 0 {
		t.Fatalf("idle without music: %06x", frame[0])
	}
	bands := make([]byte, 12)
	bands[0] = 255
	audioEvents{d}.Levels(bands)
	if frame, _ := d.pickScene(state.Idle).Frame(0); frame[0] == 0 {
		t.Fatal("the levels did not reach the ring")
	}
}

// An audiod failure while muted does not make the button turn the microphone on: Faulted used to overwrite mute, and
// the next mute press "turned off" a microphone that was already off.
func TestMuteToggleAfterFault(t *testing.T) {
	d, _ := testDaemon(t)
	d.setMute(true)
	d.applyState(state.Event{Kind: state.KindFaulted, At: time.Now()})
	d.toggleMute()
	d.mu.Lock()
	muted := d.sm.Muted()
	d.mu.Unlock()
	if muted {
		t.Fatal("the mute button did not turn the microphone on after a failure")
	}
}

func TestUpdateStateDefaultsToIdle(t *testing.T) {
	d, _ := testDaemon(t)
	if d.updateState() != updateIdle {
		t.Fatalf("%q", d.updateState())
	}
	d.setUpdateState(updateTrial)
	if d.updateState() != updateTrial {
		t.Fatalf("%q", d.updateState())
	}
}
