package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// A timer that fires in the middle of an answer plays after it: before, two syntheses went into one
// stream mixed together.
func TestTimerDuringAnswerWaitsForIt(t *testing.T) {
	m := &scriptModel{reply: answering("Длинный ответ.")}
	tts := newFakeTTS(t)
	tts.hold = make(chan struct{})
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, расскажи сказку", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	waitFor(t, "the answer is being synthesised", func() bool { return tts.spoken.Load() == 1 })
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_TimerFired{TimerFired: &stationv1.TimerFired{Kind: "timer", Label: "чай"}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if tts.spoken.Load() != 1 {
		t.Fatal("the announcement started synthesis over the answer")
	}
	close(tts.hold)
	waitFor(t, "the answer's last", env.station.hasLast)
	time.Sleep(50 * time.Millisecond)
	if n := strings.Count(strings.Join(env.station.sequence(), " "), "play"); n != 1 {
		t.Fatalf("the announcement did not wait for the sound to end: %v", env.station.sequence())
	}
	env.playbackFinished(t, false) // the speaker finished playing the answer
	waitFor(t, "announcement", func() bool { return strings.Count(strings.Join(env.station.sequence(), " "), "last") == 2 })
	seq := strings.Join(env.station.sequence(), " ")
	first, second := seq[:strings.Index(seq, "last")+4], seq[strings.Index(seq, "last")+4:]
	if strings.Count(first, "play") != 1 || !strings.HasPrefix(strings.TrimSpace(second), "play") {
		t.Fatalf("frames mixed: %s", seq)
	}
}

// Announce goes to stations in parallel and with a ceiling; no stations means NotFound.
func TestAnnounceAllParallel(t *testing.T) {
	tts := newFakeTTS(t)
	env := newReplyEnv(t, "", tts.url, &scriptModel{reply: answering("ок")})
	names, errs := env.h.say.announceAll(context.Background(), env.h.c.onlineInOrder(), "announce", announcement{text: "Ужин готов"})
	if err := errors.Join(errs...); err != nil || len(names) != 1 || names[0] != "Спальня" {
		t.Fatalf("announce: %v %v", names, err)
	}
	waitFor(t, "phrase on the station", env.station.hasLast)

	// synthesis is down: an error, not a hang
	h := newTestHub(discardLog(), Config{TTSURL: "ws://127.0.0.1:1/none"}, testRegistry(t))
	sess := &stationSession{st: h.c.reg.List()[0], stream: &uiRecordingDownlink{}}
	names, errs = h.say.announceAll(context.Background(), []*stationSession{sess}, "announce", announcement{text: "текст"})
	if len(names) != 0 || errors.Join(errs...) == nil {
		t.Fatalf("failed synthesis: %v %v", names, errs)
	}
}
