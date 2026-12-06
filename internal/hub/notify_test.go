package hub

import (
	"bytes"
	"context"
	"strings"
	"testing"

	hubv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/hub/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
)

// An HA notification: the notification sound, then the text, in one stream.
func TestNotifyWithChime(t *testing.T) {
	tts := newFakeTTS(t)
	env := newReplyEnv(t, "", tts.url, &scriptModel{reply: answering("ок")})
	env.h.say.notifyHA(context.Background(), "", hamqtt.Notification{Text: "Звонят в дверь.", Chime: true})
	waitFor(t, "notification", env.station.hasLast)
	got := env.station.played()
	if !bytes.HasPrefix(got, speechout.NotifyPCM) || len(got) != len(speechout.NotifyPCM)+3*960 || env.station.count(isPlay) != 1 {
		t.Fatalf("played %d bytes, PlayStream %d", len(got), env.station.count(isPlay))
	}
}

// expect_reply: after the phrase the speaker listens, and the reply goes to the agent with what it asked.
func TestAnnounceExpectReply(t *testing.T) {
	m := &scriptModel{reply: answering("Выключила.")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Да.", 0 }), tts.url, m)
	svc := NewService(env.h)
	done := make(chan error, 1)
	go func() {
		_, err := svc.Announce(context.Background(), &hubv1.AnnounceRequest{
			Target: &hubv1.Target{To: &hubv1.Target_All{All: true}}, Text: "Выключить свет в коридоре?", ExpectReply: true,
		})
		done <- err
	}()
	waitFor(t, "question played", env.station.hasLast)
	env.playbackFinished(t, false)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reply window", func() bool {
		return env.station.count(func(c *stationv1.Command) bool {
			return c.GetListen().GetReason() == stationv1.ListenReason_LISTEN_REASON_FOLLOWUP
		}) == 1
	})
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_Listening{Listening: &stationv1.ListeningStarted{
		TurnId: 5, StreamId: 5, Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
	}}})
	if err := env.cl.AudioFrame(&stationv1.AudioFrame{StreamId: 5, Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	env.endSpeech(t, 5)
	waitFor(t, "agent", func() bool { return len(m.said()) == 1 })
	if said := m.said()[0]; !strings.HasPrefix(said, "Да.") || !strings.Contains(said, "Выключить свет в коридоре?") {
		t.Fatalf("the agent got %q", said)
	}
}

// Do-not-disturb: the notification does not play, Announce answers FailedPrecondition.
func TestNotifyRespectsDND(t *testing.T) {
	tts := newFakeTTS(t)
	env := newReplyEnv(t, "", tts.url, &scriptModel{reply: answering("ок")})
	_ = env.h.quiet.DND.SetDND(context.Background(), testDevice, true, "test")
	env.h.say.notifyHA(context.Background(), testDevice, hamqtt.Notification{Text: "Стирка закончилась.", Chime: true})
	_, err := NewService(env.h).Announce(context.Background(), &hubv1.AnnounceRequest{
		Target: &hubv1.Target{To: &hubv1.Target_Room{Room: "bedroom"}}, Text: "Ужин готов.",
	})
	if err == nil || !strings.Contains(err.Error(), "failed_precondition") {
		t.Fatalf("Announce in do-not-disturb: %v", err)
	}
	if tts.spoken.Load() != 0 || len(env.station.played()) != 0 {
		t.Fatal("played in do-not-disturb")
	}
}
