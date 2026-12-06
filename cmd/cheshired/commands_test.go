package main

import (
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/input"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
	"github.com/alice-and-cheshire/cheshire/internal/station/turnid"
)

func play(id uint32, ch stationv1.Channel) *stationv1.Command {
	return &stationv1.Command{CommandId: uint64(id), Kind: &stationv1.Command_Play{Play: &stationv1.PlayStream{StreamId: id, Channel: ch}}}
}

// audiod did not accept the stream: the hub learns that from Result, the ring does not "speak" into the void.
func TestPlayRejectedByAudiodIsReported(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	aud.playErr = errors.New("audiod not connected")
	d.Command(play(7, stationv1.Channel_CHANNEL_TTS))
	res := hub.results()
	if len(res) != 1 || res[0].Ok || res[0].Error == "" || res[0].CommandId != 7 {
		t.Fatalf("Result: %v", res)
	}
	if got := d.testState(); got != state.Idle {
		t.Fatalf("state after a rejected Play: %v", got)
	}
	d.Command(play(8, stationv1.Channel_CHANNEL_MEDIA))
	d.mu.Lock()
	_, tracked := d.mediaStreams[8]
	d.mu.Unlock()
	if tracked {
		t.Fatal("rejected music counts as playing")
	}
}

func TestPlayAcceptedIsOK(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	d.Command(play(3, stationv1.Channel_CHANNEL_TTS))
	if res := hub.results(); len(res) != 1 || !res[0].Ok {
		t.Fatalf("Result: %v", res)
	}
	if len(aud.plays) != 1 || d.testState() != state.Speaking {
		t.Fatalf("plays %d, state %v", len(aud.plays), d.testState())
	}
}

func TestUnknownCommandFails(t *testing.T) {
	d, hub := testDaemon(t)
	d.Command(&stationv1.Command{CommandId: 9})
	if res := hub.results(); len(res) != 1 || res[0].Ok {
		t.Fatalf("Result: %v", res)
	}
}

// cheshired's turns are in their own ID range, the stream follows the turn, the default window is 5 s.
func TestListenCommandUsesStationTurnSpace(t *testing.T) {
	d, _, aud := testDaemonAudio(t)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Listen{Listen: &stationv1.StartListening{
		Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
	}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Listen{Listen: &stationv1.StartListening{
		Reason: stationv1.ListenReason_LISTEN_REASON_HUB, Window: durationpb.New(8 * time.Second),
	}}})
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GesturePress})
	if len(aud.listens) != 3 {
		t.Fatalf("Listen: %v", aud.listens)
	}
	first, second, button := aud.listens[0], aud.listens[1], aud.listens[2]
	if first.windowMs != 5000 || second.windowMs != 8000 || button.windowMs != 0 {
		t.Fatalf("windows: %d %d %d", first.windowMs, second.windowMs, button.windowMs)
	}
	for i, l := range aud.listens {
		if !turnid.IsStation(l.turn) || l.stream != l.turn {
			t.Fatalf("turn %d: turn %d stream %d", i, l.turn, l.stream)
		}
	}
	if first.turn == second.turn || second.turn == button.turn {
		t.Fatal("turn IDs repeat")
	}
	if button.reason != stationv1.ListenReason_LISTEN_REASON_BUTTON {
		t.Fatalf("reason: %v", button.reason)
	}
}

func TestCommandsReachAudiod(t *testing.T) {
	d, _, aud := testDaemonAudio(t)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{Change: &stationv1.SetVolume_Level{Level: 30}}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{Change: &stationv1.SetVolume_Delta{Delta: -5}}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_SetMute{SetMute: &stationv1.SetMute{Muted: true}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Configure{Configure: &stationv1.StationConfig{}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_StopListening{StopListening: &stationv1.StopListening{TurnId: 4}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Stop{Stop: &stationv1.StopStream{StreamId: 2}}})
	if len(aud.volumes) != 1 || aud.volumes[0] != 30 || len(aud.deltas) != 1 || aud.deltas[0] != -5 {
		t.Fatalf("volume: %v %v", aud.volumes, aud.deltas)
	}
	if len(aud.mutes) != 1 || !aud.mutes[0] || d.testState() != state.Muted {
		t.Fatalf("mute: %v %v", aud.mutes, d.testState())
	}
	if aud.configs != 1 || len(aud.stopListn) != 1 || len(aud.stops) != 1 {
		t.Fatalf("configure %d, stop listening %v, stop %v", aud.configs, aud.stopListn, aud.stops)
	}
}

func TestRouteButton(t *testing.T) {
	cases := []struct {
		b    input.Button
		g    input.Gesture
		want buttonAction
	}{
		{input.ButtonMute, input.GesturePress, actToggleMute},
		{input.ButtonMute, input.GestureLong, actNone},
		{input.ButtonAction, input.GesturePress, actListen},
		{input.ButtonAction, input.GestureDouble, actStopAll},
		{input.ButtonAction, input.GestureLong, actNone},
		{input.ButtonVolumeUp, input.GesturePress, actVolumeUp},
		{input.ButtonVolumeDown, input.GesturePress, actVolumeDown},
		{input.ButtonVolumeUp, input.GestureLong, actNone},
		{input.ButtonTouch, input.GesturePress, actNone},
	}
	for _, c := range cases {
		if got := routeButton(input.Press{Button: c.b, Gesture: c.g}, false); got != c.want {
			t.Errorf("%s/%v: %v, want %v", c.b, c.g, got, c.want)
		}
	}
}

// Every press is visible to the hub, even without a local action; the volume buttons step by 10.
func TestButtonsActAndReport(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	d.onButton(input.Press{Button: input.ButtonVolumeUp, Gesture: input.GesturePress})
	d.onButton(input.Press{Button: input.ButtonVolumeDown, Gesture: input.GesturePress})
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GestureDouble})
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GestureLong})
	d.onButton(input.Press{Button: input.ButtonMute, Gesture: input.GesturePress})
	d.onButton(input.Press{Button: input.ButtonMute, Gesture: input.GesturePress})
	if len(aud.deltas) != 2 || aud.deltas[0] != 10 || aud.deltas[1] != -10 {
		t.Fatalf("volume: %v", aud.deltas)
	}
	if len(aud.stops) != 1 || aud.stops[0].StreamId != 0 {
		t.Fatalf("stop everything: %v", aud.stops)
	}
	if len(aud.mutes) != 2 || !aud.mutes[0] || aud.mutes[1] {
		t.Fatalf("mute there and back: %v", aud.mutes)
	}
	buttons := 0
	for _, ev := range hub.events() {
		if ev.GetButton() != nil {
			buttons++
		}
	}
	if buttons != 6 {
		t.Fatalf("%d button events", buttons)
	}
}

// «Алиса, стоп» ("Alice, stop") in silence: the hub sends StopStream for everything, audiod confirms nothing (there was nothing
// to stop), and still the ring leaves "thinking" right away, not after half a minute.
func TestStopAllEndsThinking(t *testing.T) {
	d, _, _ := testDaemonAudio(t)
	d.applyState(state.Event{Kind: state.KindWakeDetected, At: d.now()})
	d.applyState(state.Event{Kind: state.KindSpeechEnded, At: d.now()})
	if d.sm.State() != state.Thinking {
		t.Fatalf("before the stop %v, want Thinking", d.sm.State())
	}
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Stop{Stop: &stationv1.StopStream{}}})
	if d.sm.State() != state.Idle {
		t.Fatalf("after StopStream of everything %v, want Idle", d.sm.State())
	}
}
