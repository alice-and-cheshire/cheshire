package agent

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// step is one scripted model answer: parts or an error.
type step struct {
	parts []*genai.Part
	err   error
}

// scriptModel is a scripted model with a name, effort and tokens in every answer.
type scriptModel struct {
	mu    sync.Mutex
	steps []step
	n     int
}

func (m *scriptModel) Name() string   { return "script-default" }
func (m *scriptModel) Effort() string { return "low" }

func (m *scriptModel) GenerateContent(context.Context, *model.LLMRequest, bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.mu.Lock()
		i := m.n
		m.n++
		m.mu.Unlock()
		if i >= len(m.steps) {
			yield(nil, errors.New("script is over"))
			return
		}
		s := m.steps[i]
		if s.err != nil {
			yield(nil, s.err)
			return
		}
		yield(&model.LLMResponse{
			Content: &genai.Content{Role: genai.RoleModel, Parts: s.parts}, TurnComplete: true,
			ModelVersion: "claude-haiku-5-5",
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount: 100, CachedContentTokenCount: 80, CandidatesTokenCount: 7,
			},
		}, nil)
	}
}

type pingArgs struct {
	Where string `json:"where,omitempty"`
}

// toolsForCalls are a fast tool, a slow one and one that reports a failure in an error field.
func toolsForCalls(t *testing.T) []tool.Tool {
	t.Helper()
	mk := func(name string, fn func(pingArgs) (map[string]any, error)) tool.Tool {
		tl, err := functiontool.New(functiontool.Config{Name: name, Description: name},
			func(_ adkagent.Context, a pingArgs) (map[string]any, error) { return fn(a) })
		if err != nil {
			t.Fatal(err)
		}
		return tl
	}
	return []tool.Tool{
		mk("fast", func(a pingArgs) (map[string]any, error) { return map[string]any{"ok": true, "where": a.Where}, nil }),
		mk("slow", func(pingArgs) (map[string]any, error) {
			time.Sleep(30 * time.Millisecond)
			return map[string]any{"ok": true}, nil
		}),
		mk("broken", func(pingArgs) (map[string]any, error) {
			return map[string]any{"ok": false, "error": "станция недоступна"}, nil
		}),
		mk("huge", func(pingArgs) (map[string]any, error) {
			return map[string]any{"text": strings.Repeat("ж", 5000)}, nil
		}),
	}
}

func callsAgent(t *testing.T, steps ...step) *Agent {
	t.Helper()
	a, err := New(Config{Model: &scriptModel{steps: steps}, Tools: toolsForCalls(t), Idle: time.Minute, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestResponseCalls(t *testing.T) {
	a := callsAgent(t,
		step{parts: []*genai.Part{
			call("c1", "slow", map[string]any{"where": "кухня"}),
			call("c2", "fast", map[string]any{"where": "спальня"}),
			call("c3", "broken", nil),
		}},
		step{parts: []*genai.Part{call("c4", "huge", nil)}},
		step{parts: []*genai.Part{text("Готово.")}},
	)
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "сделай"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Calls) != 4 || strings.Join(resp.Tools, ",") != "slow,fast,broken,huge" {
		t.Fatalf("calls %+v tools %v", resp.Calls, resp.Tools)
	}
	slow, fast, broken, huge := resp.Calls[0], resp.Calls[1], resp.Calls[2], resp.Calls[3]
	if slow.Name != "slow" || string(slow.Args) != `{"where":"кухня"}` || slow.Duration < 30*time.Millisecond || slow.Error != "" {
		t.Fatalf("slow %+v", slow)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(fast.Result), &res); err != nil || res["where"] != "спальня" {
		t.Fatalf("fast result %q", fast.Result)
	}
	if fast.Duration <= 0 || fast.Duration >= slow.Duration {
		t.Fatalf("each call has its own duration, even when they run together: fast %v slow %v", fast.Duration, slow.Duration)
	}
	if broken.Error != "станция недоступна" || string(broken.Args) != "{}" {
		t.Fatalf("broken %+v", broken)
	}
	if len(huge.Result) > callResultLimit || !utf8.ValidString(huge.Result) {
		t.Fatalf("huge result: %d bytes, valid utf-8 %v", len(huge.Result), utf8.ValidString(huge.Result))
	}
	if resp.Model != "claude-haiku-5-5" || resp.Effort != "low" || resp.Route != RouteLLM {
		t.Fatalf("model %q effort %q route %q", resp.Model, resp.Effort, resp.Route)
	}
	if resp.Usage != (Usage{Input: 300, Cached: 240, Output: 21}) {
		t.Fatalf("usage %+v", resp.Usage)
	}
}

// A failure on the second model request: the turn returns the error along with everything it managed,
// which is exactly when the turn journal needs the tokens and calls.
func TestRunErrorKeepsPartialResponse(t *testing.T) {
	boom := errors.New("claude: 529 overloaded")
	a := callsAgent(t,
		step{parts: []*genai.Part{call("c1", "fast", map[string]any{"where": "кухня"})}},
		step{err: boom},
	)
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "сделай"}, nil)
	if !errors.Is(err, boom) {
		t.Fatalf("error %v", err)
	}
	if resp.Text != "" || resp.Route != RouteLLM || len(resp.Calls) != 1 || resp.Calls[0].Result == "" ||
		resp.Usage.Input != 100 || resp.Timing.Total <= 0 || resp.Model != "claude-haiku-5-5" {
		t.Fatalf("partial response %+v", resp)
	}
}

// The sentence consumer failed (the station left): the turn is aborted, but what it managed is in the answer.
func TestSentenceErrorKeepsPartialResponse(t *testing.T) {
	a := callsAgent(t,
		step{parts: []*genai.Part{call("c1", "fast", nil)}},
		step{parts: []*genai.Part{text("Раз. Два.")}},
	)
	gone := errors.New("station gone")
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "q"}, func(string) error { return gone })
	if !errors.Is(err, gone) || len(resp.Calls) != 1 || resp.Timing.FirstSentence <= 0 {
		t.Fatalf("%+v %v", resp, err)
	}
}

// The model called a tool that does not exist: there were no callbacks, the journal takes ADK's answer.
func TestCallOfUnknownTool(t *testing.T) {
	a := callsAgent(t,
		step{parts: []*genai.Part{call("c1", "teleport", map[string]any{"to": "Марс"})}},
		step{parts: []*genai.Part{text("Не умею.")}},
	)
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "q"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Calls) != 1 || resp.Calls[0].Name != "teleport" || resp.Calls[0].Error == "" {
		t.Fatalf("calls %+v", resp.Calls)
	}
}

func TestTruncateBytes(t *testing.T) {
	if got := truncateBytes("жжж", 5); got != "жж" {
		t.Fatalf("%q", got)
	}
	if got := truncateBytes("abc", 5); got != "abc" {
		t.Fatalf("%q", got)
	}
	if r, e := describeResult(nil, errors.New("boom")); r != "" || e != "boom" {
		t.Fatalf("%q %q", r, e)
	}
}
