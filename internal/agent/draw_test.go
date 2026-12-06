package agent

import (
	"context"
	"errors"
	"iter"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// roundModel is a scripted model: the n-th request gets the n-th set of answer parts. The text of the parts
// also arrives as a stream, as with a real model.
type roundModel struct {
	mu       sync.Mutex
	rounds   [][]*genai.Part
	requests []*model.LLMRequest
}

func (m *roundModel) Name() string { return "round" }

func (m *roundModel) GenerateContent(_ context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.mu.Lock()
		n := len(m.requests)
		m.requests = append(m.requests, req)
		m.mu.Unlock()
		parts := []*genai.Part{{Text: "сценарий кончился"}}
		if n < len(m.rounds) {
			parts = m.rounds[n]
		}
		if stream {
			for _, p := range parts {
				if p.Text != "" && !yield(&model.LLMResponse{Content: genai.NewContentFromText(p.Text, genai.RoleModel), Partial: true}, nil) {
					return
				}
			}
		}
		yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: parts}, TurnComplete: true}, nil)
	}
}

func (m *roundModel) asked() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

func text(s string) *genai.Part { return &genai.Part{Text: s} }

func call(id, name string, args map[string]any) *genai.Part {
	return &genai.Part{FunctionCall: &genai.FunctionCall{ID: id, Name: name, Args: args}}
}

// drawCall is a draw call with this answer and two frames.
func drawCall(id, answer string) *genai.Part {
	return call(id, stationtools.DrawToolName, map[string]any{"answer": answer, "frames": []any{"f1 a1 b1", "d2 d3"}, "frame_ms": 200})
}

// shot is what reached the display.
type shot struct {
	show     *stationv1.DisplayShow
	lifetime time.Duration
}

type drawEnv struct {
	agent *Agent
	model *roundModel
	mu    sync.Mutex
	shots []shot
	fail  error
	other int // how many times the unrelated tool was called
}

func newDrawEnv(t *testing.T, rounds ...[]*genai.Part) *drawEnv {
	t.Helper()
	env := &drawEnv{model: &roundModel{rounds: rounds}}
	drawing := &stationtools.Drawing{Send: func(_ context.Context, show *stationv1.DisplayShow, lifetime time.Duration) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.shots = append(env.shots, shot{show, lifetime})
		return env.fail
	}}
	ts, err := stationtools.DisplayToolset(&stationtools.Display{}, drawing)
	if err != nil {
		t.Fatal(err)
	}
	other, err := functiontool.New(functiontool.Config{Name: "other", Description: "другое дело"},
		func(agent.Context, struct{}) (map[string]any, error) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.other++
			return map[string]any{"ok": true}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{
		Model: env.model, Location: time.UTC, Idle: time.Minute, DoneSound: true,
		Tools: []tool.Tool{other}, Toolsets: []tool.Toolset{ts},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.agent = a
	return env
}

func (e *drawEnv) ask(t *testing.T, q string) Response {
	t.Helper()
	resp, err := e.agent.Run(context.Background(), Request{ConversationID: "conv", Text: q, Display: true}, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// The main path: the answer in the draw parameter. The voice waits for the end of the turn, so a second model
// request would cost an extra second of silence, and live the model otherwise did exactly that, 8 times out of 8.
func TestDrawAnswerClosesTurn(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{drawCall("c1", "Вот улыбка.")})
	resp := env.ask(t, "нарисуй улыбку")
	if resp.Text != "Вот улыбка." {
		t.Fatalf("answer %q", resp.Text)
	}
	if env.model.asked() != 1 {
		t.Fatalf("%d model requests, want one", env.model.asked())
	}
	if !slices.Equal(resp.Tools, []string{stationtools.DrawToolName}) {
		t.Fatalf("tools %v", resp.Tools)
	}
	if len(env.shots) != 1 {
		t.Fatalf("%d drawings", len(env.shots))
	}
	got := env.shots[0]
	if got.lifetime != 0 {
		t.Fatalf("lifetime %v: without a request the drawing lives as long as the answer", got.lifetime)
	}
	if got.show.FrameMs != 200 || len(got.show.Frames) != 2 || !slices.Equal(got.show.Frames[0].Segments, []string{"f1", "a1", "b1"}) {
		t.Fatalf("drawing %v", got.show)
	}
}

// The sentence consumer hears the whole answer, although the model did not write it as text.
func TestDrawAnswerReachesSentences(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{drawCall("c1", "Первая фраза. Вторая фраза.")})
	var sentences []string
	resp, err := env.agent.Run(context.Background(), Request{ConversationID: "conv", Text: "q", Display: true}, func(s string) error {
		sentences = append(sentences, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sentences, []string{"Первая фраза.", "Вторая фраза."}) {
		t.Fatalf("sentences %q", sentences)
	}
	if resp.Timing.FirstSentence <= 0 {
		t.Fatalf("time to first sentence %v", resp.Timing.FirstSentence)
	}
}

// Without a stream (answer at once, onSentence nil) it works the same.
func TestDrawAnswerWithoutStream(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{drawCall("c1", "Вот.")})
	resp, err := env.agent.Run(context.Background(), Request{ConversationID: "conv", Text: "q", Display: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "Вот." || env.model.asked() != 1 {
		t.Fatalf("answer %q, %d requests", resp.Text, env.model.asked())
	}
}

// Text next to the call is not part of the answer, as with the other tools: the answer is where it was told to go.
func TestTextBesideDrawIsNotTheAnswer(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{text("Сейчас нарисую."), drawCall("c1", "Вот улыбка.")})
	var sentences []string
	resp, err := env.agent.Run(context.Background(), Request{ConversationID: "conv", Text: "q", Display: true}, func(s string) error {
		sentences = append(sentences, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "Вот улыбка." || env.model.asked() != 1 {
		t.Fatalf("answer %q, %d requests", resp.Text, env.model.asked())
	}
	if !slices.Contains(sentences, "Вот улыбка.") {
		t.Fatalf("the answer did not reach the sentence consumer: %q", sentences)
	}
}

// No answer in the call: nothing to tell the person yet, the model is asked again. Without the parameter
// the tool's schema itself rejects the call, and the model learns about the omission from the answer to it.
func TestDrawWithoutAnswerAsksModelAgain(t *testing.T) {
	cases := map[string]*genai.Part{
		"no parameter": call("c1", stationtools.DrawToolName, map[string]any{"frames": []any{"a1"}}),
		"empty":        call("c1", stationtools.DrawToolName, map[string]any{"answer": "", "frames": []any{"a1"}}),
		"spaces":       call("c1", stationtools.DrawToolName, map[string]any{"answer": "  ", "frames": []any{"a1"}}),
	}
	for name, first := range cases {
		t.Run(name, func(t *testing.T) {
			env := newDrawEnv(t, []*genai.Part{first}, []*genai.Part{text("Ответ после рисунка.")})
			resp := env.ask(t, "q")
			if resp.Text != "Ответ после рисунка." || env.model.asked() != 2 {
				t.Fatalf("answer %q, %d requests", resp.Text, env.model.asked())
			}
		})
	}
}

// Another tool next to the drawing: the real answer comes only after its result.
func TestDrawWithAnotherToolAsksModelAgain(t *testing.T) {
	env := newDrawEnv(t,
		[]*genai.Part{drawCall("c1", "Сейчас включу."), call("c2", "other", map[string]any{})},
		[]*genai.Part{text("Свет горит на кухне.")},
	)
	resp := env.ask(t, "q")
	if resp.Text != "Свет горит на кухне." {
		t.Fatalf("answer %q", resp.Text)
	}
	if env.model.asked() != 2 || env.other != 1 || len(env.shots) != 1 {
		t.Fatalf("%d requests, %d other calls, %d drawings", env.model.asked(), env.other, len(env.shots))
	}
}

// Another tool first, draw last, as the description asks: draw ends the turn.
func TestDrawAfterAnotherToolClosesTurn(t *testing.T) {
	env := newDrawEnv(t,
		[]*genai.Part{call("c1", "other", map[string]any{})},
		[]*genai.Part{drawCall("c2", "Вот анекдот про кота.")},
	)
	resp := env.ask(t, "q")
	if resp.Text != "Вот анекдот про кота." || env.model.asked() != 2 || env.other != 1 || len(env.shots) != 1 {
		t.Fatalf("answer %q, %d requests, %d other calls, %d drawings", resp.Text, env.model.asked(), env.other, len(env.shots))
	}
}

// Text next to an ordinary tool is not part of the answer, as before.
func TestTextBesideOtherToolIsNotAnAnswer(t *testing.T) {
	env := newDrawEnv(t,
		[]*genai.Part{text("Секунду."), call("c1", "other", map[string]any{})},
		[]*genai.Part{text("Свет горит на кухне.")},
	)
	if resp := env.ask(t, "q"); resp.Text != "Свет горит на кухне." {
		t.Fatalf("answer %q", resp.Text)
	}
}

// Two drawings in one message: one answer, it is not read twice.
func TestTwoDrawsCloseTurnWithOneAnswer(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{drawCall("c1", "Вот."), drawCall("c2", "И ещё.")})
	if resp := env.ask(t, "q"); resp.Text != "Вот." || env.model.asked() != 1 || len(env.shots) != 2 {
		t.Fatalf("answer %q, %d requests, %d drawings", resp.Text, env.model.asked(), len(env.shots))
	}
}

// A broken drawing does not cancel the answer: the person hears it, the model sees the error next turn.
func TestBadDrawKeepsAnswer(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{call("c1", stationtools.DrawToolName, map[string]any{"answer": "Вот.", "frames": []any{"что-то"}})})
	resp := env.ask(t, "q")
	if resp.Text != "Вот." || env.model.asked() != 1 {
		t.Fatalf("answer %q, %d requests", resp.Text, env.model.asked())
	}
	if len(env.shots) != 0 {
		t.Fatalf("sent to the display: %v", env.shots)
	}
}

// The station dropped off or the display is busy: still no reason to stay silent.
func TestFailedSendKeepsAnswer(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{drawCall("c1", "Вот.")})
	env.fail = errors.New("station unavailable")
	if resp := env.ask(t, "q"); resp.Text != "Вот." || env.model.asked() != 1 {
		t.Fatalf("answer %q, %d requests", resp.Text, env.model.asked())
	}
}

// The drawing is visible by itself: a sound is enough instead of a voice, as with other visible actions.
func TestDrawKeepsDoneSound(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{drawCall("c1", doneMarker)})
	resp := env.ask(t, "q")
	if !resp.Done || resp.Text != "" || len(env.shots) != 1 {
		t.Fatalf("answer %+v, %d drawings", resp, len(env.shots))
	}
}

// The next turn: the call stays in the history with its answer, and Claude accepts it. The model sees
// what it said and drew, and the API requires tool_result right after tool_use, at the start of the message.
func TestDrawHistoryIsValidForClaude(t *testing.T) {
	env := newDrawEnv(t, []*genai.Part{drawCall("c1", "Вот.")}, []*genai.Part{text("Второй ответ.")})
	env.ask(t, "нарисуй")
	env.ask(t, "спасибо")

	msgs := llm.ClaudeMessages(env.model.requests[1].Contents)
	if len(msgs) != 3 {
		t.Fatalf("%d messages: %+v", len(msgs), msgs)
	}
	assistant, user := msgs[1], msgs[2]
	if len(assistant.Content) != 1 || assistant.Content[0].OfToolUse == nil {
		t.Fatalf("model turn %+v", assistant.Content)
	}
	if len(user.Content) != 2 || user.Content[0].OfToolResult == nil || user.Content[1].OfText == nil {
		t.Fatalf("followed by %+v", user.Content)
	}
	if user.Content[0].OfToolResult.ToolUseID != assistant.Content[0].OfToolUse.ID {
		t.Fatal("the tool answer is not bound to the call")
	}
	if !strings.Contains(user.Content[1].OfText.Text, "спасибо") {
		t.Fatalf("human turn %q", user.Content[1].OfText.Text)
	}
}

// A station without a display gives the model nothing to draw on: otherwise it would describe things nobody can see.
func TestDisplayToolsNeedDisplay(t *testing.T) {
	for _, has := range []bool{true, false} {
		env := newDrawEnv(t, []*genai.Part{text("Ответ.")})
		if _, err := env.agent.Run(context.Background(), Request{ConversationID: "conv", Text: "q", Display: has}, nil); err != nil {
			t.Fatal(err)
		}
		tools := slices.Collect(maps.Keys(env.model.requests[0].Tools))
		for _, name := range []string{stationtools.DrawToolName, "display"} {
			if slices.Contains(tools, name) != has {
				t.Fatalf("display %v, tools %v", has, tools)
			}
		}
		if !slices.Contains(tools, "other") {
			t.Fatalf("the other tools are gone: %v", tools)
		}
	}
}

// Live, the model set the lifetime itself 7 times out of 8. It applies only if the person asked for it.
func TestSecondsNeedHumanRequest(t *testing.T) {
	cases := []struct {
		phrase, context string
		want            time.Duration
	}{
		{phrase: "нарисуй котика", want: 0},
		{phrase: "нарисуй сейчас котика", want: 0},
		{phrase: "нарисуй котика на минуту", want: 8 * time.Second},
		{phrase: "покажи котика подольше", want: 8 * time.Second},
		// The station's note is not the person's words.
		{phrase: "нарисуй котика", context: "Осадки через десять минут.", want: 0},
	}
	for _, c := range cases {
		t.Run(c.phrase+c.context, func(t *testing.T) {
			env := newDrawEnv(t, []*genai.Part{call("c1", stationtools.DrawToolName, map[string]any{"answer": "Вот.", "frames": []any{"a1"}, "seconds": 8})})
			if _, err := env.agent.Run(context.Background(), Request{ConversationID: "conv", Text: c.phrase, Context: c.context, Display: true}, nil); err != nil {
				t.Fatal(err)
			}
			if len(env.shots) != 1 || env.shots[0].lifetime != c.want {
				t.Fatalf("drawings %+v, want lifetime %v", env.shots, c.want)
			}
		})
	}
}
