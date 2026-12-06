package hub

import (
	"bytes"
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"google.golang.org/adk/v2/model"
)

const deadTTS = "ws://127.0.0.1:1/none"

// played — everything that played on the live stream, in order.
func (s *recordingStation) played() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []byte
	for _, f := range s.frames {
		if f.StreamId == speechout.StreamID {
			out = append(out, f.Data...)
		}
	}
	return out
}

// Synthesis is down: the command is still done, and instead of silence there is the error sound and the last marker.
func TestTTSDownStillRunsToolsAndPlaysEarcon(t *testing.T) {
	var ran atomic.Int32
	ctl := &stationtools.TimerCommander{Send: func(context.Context, *stationv1.Command) error {
		ran.Add(1)
		return nil
	}}
	timerTool, err := ctl.Tool()
	if err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{reply: func(_ context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			return callTool("timer", map[string]any{"action": "set", "seconds": 60}), nil
		}
		return say("Поставила."), nil
	}}
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, таймер на минуту", 0 }), deadTTS, m, timerTool)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if ran.Load() != 1 {
		t.Fatalf("the tool ran %d times", ran.Load())
	}
	if !bytes.Equal(env.station.played(), speechout.ErrorPCM) {
		t.Fatalf("played %d bytes, the error sound is %d", len(env.station.played()), len(speechout.ErrorPCM))
	}
	if env.station.count(isPlay) != 1 {
		t.Fatalf("PlayStream: %d", env.station.count(isPlay))
	}
	rec := lastTurn(t, env.h)
	if rec.Fallback != speechout.FallbackEarcon || rec.Outcome != "error" {
		t.Fatalf("journal: fallback %q outcome %q", rec.Fallback, rec.Outcome)
	}
}

// Recognition is down: the error sound at once, then a phrase about the failure.
func TestSTTFailureLeadsWithErrorEarcon(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "", http.StatusBadGateway }), tts.url, m)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	got := env.station.played()
	if !bytes.HasPrefix(got, speechout.ErrorPCM) || len(got) != len(speechout.ErrorPCM)+3*960 {
		t.Fatalf("played %d bytes: error sound %d + synthesis %d", len(got), len(speechout.ErrorPCM), 3*960)
	}
	if env.station.count(isPlay) != 1 {
		t.Fatalf("PlayStream: %d (a second one would reset the buffer)", env.station.count(isPlay))
	}
}

// lastTurn — the latest turn journal record.
func lastTurn(t *testing.T, h *Hub) turnlog.Turn {
	t.Helper()
	var list []turnlog.Turn
	waitFor(t, "turn record", func() bool {
		list, _ = h.turn.turns.memory.List(context.Background(), turnlog.Query{Limit: 1})
		return len(list) == 1
	})
	rec, err := h.turn.turns.memory.Get(context.Background(), list[0].ID)
	if err != nil || rec == nil {
		t.Fatalf("turn record: %v", err)
	}
	return *rec
}
