package hub

import (
	"context"
	"iter"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"
)

// drawingModel — a model that answers everything it hears with a draw call: the answer is in its parameter.
type drawingModel struct {
	mu    sync.Mutex
	args  map[string]any
	tools [][]string
}

func (m *drawingModel) Name() string { return "drawing" }

func (m *drawingModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.mu.Lock()
		m.tools = append(m.tools, slices.Collect(maps.Keys(req.Tools)))
		parts := []*genai.Part{{Text: "Рисовать нечем."}}
		if _, ok := req.Tools["draw"]; ok {
			args := maps.Clone(m.args)
			args["answer"] = "Вот рисунок."
			parts = []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "call-draw", Name: "draw", Args: args}}}
		}
		m.mu.Unlock()
		yield(&model.LLMResponse{TurnComplete: true, Content: &genai.Content{Role: genai.RoleModel, Parts: parts}}, nil)
	}
}

func drawingEnv(t *testing.T, stt string, args map[string]any) *replyEnv {
	t.Helper()
	drawing := &stationtools.Drawing{}
	ts, err := stationtools.DisplayToolset(&stationtools.Display{}, drawing)
	if err != nil {
		t.Fatal(err)
	}
	if args == nil {
		args = map[string]any{"frames": []any{"a1 a2"}}
	}
	m := &drawingModel{args: args}
	tts := newFakeTTS(t)
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return stt, 0 }), tts.url, agent.Config{
		Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog(), Toolsets: []tool.Toolset{ts},
	})
	drawing.Send = env.h.turnRouter().Draw
	return env
}

func (s *recordingStation) drawings() (shows, ends []*stationv1.DisplayShow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, show := range s.shows {
		switch {
		case show.Expire:
			ends = append(ends, show)
		case len(show.Frames) > 0:
			shows = append(shows, show)
		}
	}
	return shows, ends
}

func (s *recordingStation) drawingEnds() []*stationv1.DisplayShow {
	_, ends := s.drawings()
	return ends
}

func waitDrawn(t *testing.T, env *replyEnv) *stationv1.DisplayShow {
	t.Helper()
	waitFor(t, "drawing on the speaker", func() bool {
		shows, _ := env.station.drawings()
		return len(shows) > 0
	})
	shows, _ := env.station.drawings()
	return shows[0]
}

// An ordinary turn: the drawing at the duration ceiling while the answer plays, and the end after it.
func TestDrawingLivesWithAnswer(t *testing.T) {
	env := drawingEnv(t, "Алиса, нарисуй что-нибудь.", nil)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	show := waitDrawn(t, env)
	if show.DurationMs != int32(drawingCeiling.Milliseconds()) {
		t.Fatalf("duration %d ms", show.DurationMs)
	}
	if ends := env.station.drawingEnds(); len(ends) != 0 {
		t.Fatalf("the drawing is turned off while the answer plays: %v", ends)
	}
	env.playbackFinished(t, false)
	waitFor(t, "drawing end", func() bool { return len(env.station.drawingEnds()) == 1 })
	end := env.station.drawingEnds()[0]
	// The answer was short: the drawing stays at least drawingAtLeast from the start.
	after := time.Duration(end.DurationMs) * time.Millisecond
	if after < drawingTail || after > drawingAtLeast {
		t.Fatalf("goes dark in %v", after)
	}
	if after < drawingAtLeast-2*time.Second {
		t.Fatalf("short answer: going dark in %v is too early", after)
	}
}

// A long answer: only the tail after it.
func TestDrawingAfterLongAnswerKeepsTail(t *testing.T) {
	env := drawingEnv(t, "Алиса, нарисуй что-нибудь.", nil)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	waitDrawn(t, env)
	sess := env.h.c.snapshotSession(testDevice)
	sess.drawnAt.Store(time.Now().Add(-time.Minute).UnixNano())
	env.playbackFinished(t, false)
	waitFor(t, "drawing end", func() bool { return len(env.station.drawingEnds()) == 1 })
	if got := env.station.drawingEnds()[0].DurationMs; got != int32(drawingTail.Milliseconds()) {
		t.Fatalf("goes dark in %d ms", got)
	}
}

// The person interrupted: the previous drawing is no use.
func TestNewTurnEndsDrawing(t *testing.T) {
	env := drawingEnv(t, "Алиса, нарисуй что-нибудь.", nil)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	waitDrawn(t, env)
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: 2, StreamId: 2}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "drawing end", func() bool { return len(env.station.drawingEnds()) == 1 })
	if got := env.station.drawingEnds()[0].DurationMs; got != 0 {
		t.Fatalf("goes dark in %d ms, want at once", got)
	}
}

// The stop word cut off the answer.
func TestInterruptedAnswerEndsDrawing(t *testing.T) {
	env := drawingEnv(t, "Алиса, нарисуй что-нибудь.", nil)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	waitDrawn(t, env)
	env.playbackFinished(t, true)
	waitFor(t, "drawing end", func() bool { return len(env.station.drawingEnds()) == 1 })
	if got := env.station.drawingEnds()[0].DurationMs; got != 0 {
		t.Fatalf("goes dark in %d ms, want at once", got)
	}
}

// The end comes once: a second event about the end of the answer must not turn off the next drawing.
func TestDrawingEndsOnce(t *testing.T) {
	env := drawingEnv(t, "Алиса, нарисуй что-нибудь.", nil)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	waitDrawn(t, env)
	env.playbackFinished(t, false)
	env.playbackFinished(t, false)
	waitFor(t, "drawing end", func() bool { return len(env.station.drawingEnds()) >= 1 })
	time.Sleep(50 * time.Millisecond)
	if n := len(env.station.drawingEnds()); n != 1 {
		t.Fatalf("%d drawing ends", n)
	}
}

// Asked to show it longer: neither the end of the answer nor a new turn affect the drawing.
func TestLongDrawingOutlivesAnswer(t *testing.T) {
	env := drawingEnv(t, "Алиса, нарисуй что-нибудь на минуту.", map[string]any{"frames": []any{"a1"}, "seconds": 60})
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if show := waitDrawn(t, env); show.DurationMs != 60_000 {
		t.Fatalf("duration %d ms", show.DurationMs)
	}
	env.playbackFinished(t, false)
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: 2, StreamId: 2}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if ends := env.station.drawingEnds(); len(ends) != 0 {
		t.Fatalf("the drawing was turned off: %v", ends)
	}
}

// The model set a duration the person did not ask for: the drawing still lives with the answer.
func TestUnaskedSecondsLiveWithAnswer(t *testing.T) {
	env := drawingEnv(t, "Алиса, нарисуй что-нибудь.", map[string]any{"frames": []any{"a1"}, "seconds": 8})
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if show := waitDrawn(t, env); show.DurationMs != int32(drawingCeiling.Milliseconds()) {
		t.Fatalf("duration %d ms", show.DurationMs)
	}
	env.playbackFinished(t, false)
	waitFor(t, "drawing end", func() bool { return len(env.station.drawingEnds()) == 1 })
}

// «Алиса, стоп» turns it off too.
func TestStopPhraseEndsLongDrawing(t *testing.T) {
	stt := "Алиса, нарисуй что-нибудь на минуту."
	var mu sync.Mutex
	drawing := &stationtools.Drawing{}
	ts, err := stationtools.DisplayToolset(&stationtools.Display{}, drawing)
	if err != nil {
		t.Fatal(err)
	}
	m := &drawingModel{args: map[string]any{"frames": []any{"a1"}, "seconds": 60}}
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) {
		mu.Lock()
		defer mu.Unlock()
		return stt, 0
	}), newFakeTTS(t).url, agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog(), Toolsets: []tool.Toolset{ts}})
	drawing.Send = env.h.turnRouter().Draw

	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	waitDrawn(t, env)
	mu.Lock()
	stt = "Алиса, стоп."
	mu.Unlock()
	env.speakTurn(t, 2)
	waitFor(t, "drawing end", func() bool { return len(env.station.drawingEnds()) == 1 })
	if got := env.station.drawingEnds()[0].DurationMs; got != 0 {
		t.Fatalf("goes dark in %d ms, want at once", got)
	}
}

// A turn without a drawing sends nothing extra to the display.
func TestAnswerWithoutDrawingSendsNoEnd(t *testing.T) {
	m := &scriptModel{reply: answering("Просто ответ.")}
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, привет.", 0 }), newFakeTTS(t).url, m)
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	env.playbackFinished(t, false)
	time.Sleep(50 * time.Millisecond)
	if ends := env.station.drawingEnds(); len(ends) != 0 {
		t.Fatalf("end of a drawing that does not exist: %v", ends)
	}
}

// The turn is already cancelled: nothing goes to the display, otherwise nobody would turn the drawing off.
func TestDrawInCancelledTurnIsDropped(t *testing.T) {
	env := drawingEnv(t, "Алиса, привет.", nil)
	sess := env.h.c.snapshotSession(testDevice)
	ctx, cancel := context.WithCancel(withTurnStation(context.Background(), sess))
	cancel()
	show := &stationv1.DisplayShow{Frames: []*stationv1.DisplayFrame{{Segments: []string{"a1"}}}}
	if err := env.h.turnRouter().Draw(ctx, show, 0); err == nil {
		t.Fatal("a cancelled turn's drawing was accepted")
	}
	if sess.drawnAt.Load() != 0 {
		t.Fatal("a cancelled turn left a drawing")
	}
	time.Sleep(50 * time.Millisecond)
	if shows, _ := env.station.drawings(); len(shows) != 0 {
		t.Fatalf("the drawing went to the speaker: %v", shows)
	}
}

// Outside a turn there is nowhere to draw: another speaker's display has nothing to do with the conversation.
func TestDrawOutsideTurn(t *testing.T) {
	env := drawingEnv(t, "Алиса, привет.", nil)
	if err := env.h.turnRouter().Draw(context.Background(), &stationv1.DisplayShow{}, 0); err == nil {
		t.Fatal("a drawing outside a turn was accepted")
	}
}

// A speaker without a display: the model has no tool, and a plain answer is enough.
func TestStationWithoutDisplayGetsNoDrawing(t *testing.T) {
	drawing := &stationtools.Drawing{}
	ts, err := stationtools.DisplayToolset(&stationtools.Display{}, drawing)
	if err != nil {
		t.Fatal(err)
	}
	m := &drawingModel{args: map[string]any{"frames": []any{"a1"}}}
	ag, err := agent.New(agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog(), Toolsets: []tool.Toolset{ts}})
	if err != nil {
		t.Fatal(err)
	}
	tts := newFakeTTS(t)
	h := newTestHub(discardLog(), Config{SpeachesURL: fakeSTT(t, func() (string, int) { return "Алиса, нарисуй что-нибудь.", 0 }), TTSURL: tts.url}, testRegistry(t))
	h.setAgent(ag)
	drawing.Send = h.turnRouter().Draw
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := &recordingStation{}
	cl := connectWithHello(t, ctx, addr, &stationv1.Hello{DeviceId: testDevice, BootId: "boot-1", FirmwareVersion: "test"}, st)
	waitFor(t, "station connected", func() bool { return h.c.snapshotSession(testDevice) != nil && cl.Connected() })
	env := &replyEnv{h: h, addr: addr, station: st, cl: cl, cancel: cancel}

	env.speakTurn(t, 1)
	waitFor(t, "last marker", st.hasLast)
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tools) != 1 || slices.Contains(m.tools[0], "draw") || slices.Contains(m.tools[0], "display") {
		t.Fatalf("model tools: %v", m.tools)
	}
	if shows, _ := st.drawings(); len(shows) != 0 {
		t.Fatalf("drawing on a speaker without a display: %v", shows)
	}
}
