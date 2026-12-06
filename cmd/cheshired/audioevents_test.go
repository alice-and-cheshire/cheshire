package main

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
)

// Each event to the hub carries its own moment: otherwise one resent after a reconnect looks new.
func TestEventsCarryTimestamp(t *testing.T) {
	d, hub := testDaemon(t)
	at := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return at }
	ev := audioEvents{d}
	ev.Wake(&stationv1.WakeDetected{TurnId: 1})
	ev.VoiceCommand(&stationv1.VoiceCommand{Command: "next"})
	events := hub.events()
	if len(events) == 0 {
		t.Fatal("no events")
	}
	for _, e := range events {
		if !e.GetAt().AsTime().Equal(at) {
			t.Fatalf("event %T without a time: %v", e.Kind, e.GetAt())
		}
	}
}

// A false wake is a wake word turn closed without speech; button turns do not count.
func TestFalseWakesCounted(t *testing.T) {
	d, hub := testDaemon(t)
	ev := audioEvents{d}
	ev.Wake(&stationv1.WakeDetected{TurnId: 5})
	se := &stationv1.SpeechEnded{TurnId: 5, Reason: stationv1.EndReason_END_REASON_NO_SPEECH,
		Detector: "no_speech", Duration: durationpb.New(3 * time.Second), Frames: 150}
	ev.SpeechEnded(se)
	ev.Listening(&stationv1.ListeningStarted{TurnId: 1 << 30})
	ev.SpeechEnded(&stationv1.SpeechEnded{TurnId: 1 << 30, Reason: stationv1.EndReason_END_REASON_NO_SPEECH})
	ev.Wake(&stationv1.WakeDetected{TurnId: 6})
	ev.SpeechEnded(&stationv1.SpeechEnded{TurnId: 6, Reason: stationv1.EndReason_END_REASON_SILENCE})
	d.mu.Lock()
	n := d.falseWakes
	d.mu.Unlock()
	if n != 1 {
		t.Fatalf("false wakes %d", n)
	}
	// audiod's diagnostics go to the hub unchanged.
	for _, e := range hub.events() {
		if got := e.GetSpeechEnded(); got != nil && got.TurnId == 5 {
			if !proto.Equal(got, se) {
				t.Fatalf("SpeechEnded changed: %v", got)
			}
			return
		}
	}
	t.Fatal("SpeechEnded not sent")
}

func TestUplinkFrameReachesHub(t *testing.T) {
	d, hub := testDaemon(t)
	audioEvents{d}.UplinkFrame(&stationv1.AudioFrame{StreamId: 2, Data: []byte{1}})
	sent := hub.snapshot()
	if len(sent) != 1 || sent[0].GetAudio().GetStreamId() != 2 {
		t.Fatalf("sent %v", sent)
	}
}

func TestFaultShowsError(t *testing.T) {
	d, _ := testDaemon(t)
	audioEvents{d}.Fault(&devicev1.Fault{Component: "alsa"})
	if got := d.testState(); got != state.Error {
		t.Fatalf("state: %v", got)
	}
}

// A new audiod does not know about mute: it learns it again on connect.
func TestAudiodReconnectRestoresMute(t *testing.T) {
	d, _, aud := testDaemonAudio(t)
	audioEvents{d}.Connected()
	if len(aud.mutes) != 0 {
		t.Fatalf("nothing to send without mute: %v", aud.mutes)
	}
	d.setMute(true)
	audioEvents{d}.Connected()
	if len(aud.mutes) != 2 || !aud.mutes[1] {
		t.Fatalf("mute not restored: %v", aud.mutes)
	}
}

// Volume: the event to the hub carries mute too, the display reacts only on a change.
func TestVolumeChangedDedupAndMuted(t *testing.T) {
	d, hub := testDaemon(t)
	d.setMute(true)
	audioEvents{d}.VolumeChanged(&stationv1.VolumeChanged{Level: 40})
	if d.clock.Showing().GetText() != "40" {
		t.Fatalf("display: %v", d.clock.Showing())
	}
	d.clock.Display(&stationv1.DisplayShow{Text: "x"})
	audioEvents{d}.VolumeChanged(&stationv1.VolumeChanged{Level: 40}) // a repeat after a reconnect
	if d.clock.Showing().GetText() != "x" {
		t.Fatal("a repeat of the same level poked the display")
	}
	var vols []*stationv1.VolumeChanged
	for _, e := range hub.events() {
		if v := e.GetVolume(); v != nil {
			vols = append(vols, v)
		}
	}
	if len(vols) != 2 || !vols[0].Muted || vols[0].Level != 40 {
		t.Fatalf("volume events: %v", vols)
	}
}

func TestAudioStatsFreshness(t *testing.T) {
	d, _, aud := testDaemonAudio(t)
	t0 := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return t0 }
	if d.freshAudioStats(t0) != nil {
		t.Fatal("there were no statistics yet")
	}
	audioEvents{d}.Stats(&stationv1.AudioStats{Xruns: 3})
	if s := d.freshAudioStats(t0.Add(30 * time.Second)); s.GetXruns() != 3 {
		t.Fatalf("fresh snapshot: %v", s)
	}
	if d.freshAudioStats(t0.Add(61*time.Second)) != nil {
		t.Fatal("a minute-old snapshot went to telemetry")
	}
	aud.offline = true
	if d.freshAudioStats(t0) != nil {
		t.Fatal("a snapshot of a disconnected audiod went to telemetry")
	}
}

func TestReadyRemembered(t *testing.T) {
	d, _ := testDaemon(t)
	audioEvents{d}.Ready(&devicev1.Ready{WakeWords: []string{"alisa", "yandex"}})
	if got := d.wakeWords(); len(got) != 2 || got[1] != "yandex" {
		t.Fatalf("words: %v", got)
	}
}
