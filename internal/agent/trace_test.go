package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genai"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/tracing"
)

var (
	recorderOnce sync.Once
	recorder     *tracetest.SpanRecorder
)

// tracedTurn is the test's root span (like the hub's turn span) and the spans of its trace. The provider
// is global and one per process, so the trace id separates the tests' spans.
type tracedTurn struct {
	ctx  context.Context
	root trace.SpanContext
}

func newTracedTurn(t *testing.T) *tracedTurn {
	t.Helper()
	recorderOnce.Do(func() {
		recorder = tracetest.NewSpanRecorder()
		// As in the hub (tracing.Setup): ADK spans are muted, the agent describes the requests.
		otel.SetTracerProvider(tracing.WithoutADKSpans(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))))
	})
	ctx, root := otel.Tracer("test").Start(context.Background(), t.Name())
	t.Cleanup(func() { root.End() })
	return &tracedTurn{ctx: ctx, root: root.SpanContext()}
}

func (tt *tracedTurn) spans() []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, s := range recorder.Ended() {
		if s.SpanContext().TraceID() == tt.root.TraceID() {
			out = append(out, s)
		}
	}
	return out
}

func (tt *tracedTurn) named(name string) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, s := range tt.spans() {
		if s.Name() == name {
			out = append(out, s)
		}
	}
	return out
}

// under reports that span lies under ancestor (through any ADK spans in between).
func (tt *tracedTurn) under(s sdktrace.ReadOnlySpan, ancestor trace.SpanID) bool {
	byID := map[trace.SpanID]sdktrace.ReadOnlySpan{}
	for _, x := range tt.spans() {
		byID[x.SpanContext().SpanID()] = x
	}
	for p := s.Parent().SpanID(); p.IsValid(); {
		if p == ancestor {
			return true
		}
		next, ok := byID[p]
		if !ok {
			return false
		}
		p = next.Parent().SpanID()
	}
	return false
}

func spanAttrs(s sdktrace.ReadOnlySpan) map[attribute.Key]attribute.Value {
	out := map[attribute.Key]attribute.Value{}
	for _, kv := range s.Attributes() {
		out[kv.Key] = kv.Value
	}
	return out
}

func TestRunSpans(t *testing.T) {
	tt := newTracedTurn(t)
	a := callsAgent(t,
		step{parts: []*genai.Part{call("c1", "fast", map[string]any{"where": "кухня"}), call("c2", "broken", nil)}},
		step{parts: []*genai.Part{text("Готово.")}},
	)
	if _, err := a.Run(tt.ctx, Request{ConversationID: "station:1", Text: "сделай", Room: "Кухня"}, nil); err != nil {
		t.Fatal(err)
	}
	runs := tt.named("agent.run")
	if len(runs) != 1 || runs[0].Parent().SpanID() != tt.root.SpanID() {
		t.Fatalf("agent.run must be a child of the caller's span: %v", runs)
	}
	run := runs[0]
	ra := spanAttrs(run)
	if ra["cheshire.route"].AsString() != "llm" || ra["cheshire.llm.model"].AsString() != "claude-haiku-5-5" ||
		ra["cheshire.usage.input_tokens"].AsInt64() != 200 || ra["cheshire.conversation_id"].AsString() != "station:1" ||
		ra["langfuse.observation.type"].AsString() != "agent" || !strings.HasPrefix(ra["langfuse.session.id"].AsString(), "station:1/") ||
		strings.Join(ra["cheshire.tools"].AsStringSlice(), ",") != "fast,broken" || run.Status().Code == codes.Error {
		t.Fatalf("agent.run attributes %v status %v", ra, run.Status())
	}
	fast, broken := tt.named("tool fast"), tt.named("tool broken")
	if len(fast) != 1 || len(broken) != 1 {
		t.Fatalf("tool spans: fast %d broken %d", len(fast), len(broken))
	}
	fa := spanAttrs(fast[0])
	if _, ok := fa["gen_ai.tool.call.arguments"]; ok {
		t.Fatalf("tool content without TraceContent: %v", fa)
	}
	if fa["cheshire.tool.args"].AsString() != `{"where":"кухня"}` || fa["langfuse.observation.type"].AsString() != "tool" || !strings.Contains(fa["cheshire.tool.result"].AsString(), "кухня") ||
		fa["gen_ai.tool.call.id"].AsString() != "c1" || fast[0].Status().Code == codes.Error {
		t.Fatalf("tool fast %v %v", fa, fast[0].Status())
	}
	if broken[0].Status().Code != codes.Error || broken[0].Status().Description != "станция недоступна" {
		t.Fatalf("tool broken status %v", broken[0].Status())
	}
	for _, s := range append(fast, broken...) {
		if !tt.under(s, run.SpanContext().SpanID()) {
			t.Fatalf("%s is not under agent.run", s.Name())
		}
	}
}

// A model failure is an error in the turn's span; a cancel is not: the person changed their mind, that is no failure.
func TestRunSpanErrorAndCancel(t *testing.T) {
	tt := newTracedTurn(t)
	boom := errors.New("overloaded")
	a := callsAgent(t, step{err: boom})
	if _, err := a.Run(tt.ctx, Request{ConversationID: "c", Text: "q"}, nil); !errors.Is(err, boom) {
		t.Fatalf("error %v", err)
	}
	ctx, cancel := context.WithCancel(tt.ctx)
	cancel()
	b := callsAgent(t, step{parts: []*genai.Part{text("Да.")}})
	_, _ = b.Run(ctx, Request{ConversationID: "c", Text: "q"}, nil)
	runs := tt.named("agent.run")
	if len(runs) != 2 {
		t.Fatalf("runs %d", len(runs))
	}
	if runs[0].Status().Code != codes.Error || len(runs[0].Events()) == 0 {
		t.Fatalf("failed turn: %v", runs[0].Status())
	}
	if runs[1].Status().Code == codes.Error {
		t.Fatalf("a cancelled turn is not an error: %v %v", runs[1].Status(), spanAttrs(runs[1]))
	}
}

func TestLocalIntentSpan(t *testing.T) {
	tt := newTracedTurn(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":{"speech":"Включила."}},"response_type":"action_done"}}`))
	}))
	defer srv.Close()
	a := newTestAgent(t, &fakeModel{final: "x"}, &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()})
	resp, err := a.Run(tt.ctx, Request{ConversationID: "c", Text: "включи свет", LocalIntentsFirst: true}, nil)
	if err != nil || resp.Route != RouteLocalIntent {
		t.Fatalf("%+v %v", resp, err)
	}
	li, runs := tt.named("local_intent"), tt.named("agent.run")
	if len(li) != 1 || len(runs) != 1 || li[0].Parent().SpanID() != runs[0].SpanContext().SpanID() {
		t.Fatalf("local_intent %v under agent.run %v", li, runs)
	}
	if a := spanAttrs(li[0]); !a["cheshire.local_intent.handled"].AsBool() || a["cheshire.local_intent.response_type"].AsString() != "action_done" {
		t.Fatalf("attributes %v", a)
	}
	if len(tt.named("llm.call")) != 0 {
		t.Fatal("HA answered: no model call")
	}
}

// With the real Claude adapter every model request is an llm.call under agent.run.
func TestLLMCallSpansUnderRun(t *testing.T) {
	tt := newTracedTurn(t)
	replies := []string{
		`{"id":"m1","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"tool_use","id":"toolu_1","name":"fast","input":{"where":"зал"}}],"stop_reason":"tool_use","usage":{"input_tokens":50,"output_tokens":5}}`,
		`{"id":"m2","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"Готово."}],"stop_reason":"end_turn","usage":{"input_tokens":60,"cache_read_input_tokens":40,"output_tokens":2}}`,
	}
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if _, ok := body["temperature"]; ok {
			t.Error("temperature reached Claude")
		}
		mu.Lock()
		i := n
		n++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, replies[min(i, len(replies)-1)])
	}))
	defer srv.Close()
	m := llm.NewClaude("key", "claude-haiku-5-5", "low", 5*time.Second, option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
	a, err := New(Config{Model: m, Tools: toolsForCalls(t), Idle: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.Run(tt.ctx, Request{ConversationID: "c", Text: "сделай"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "Готово." || resp.Effort != "low" || resp.Usage.Input != 150 || resp.Usage.Cached != 40 {
		t.Fatalf("response %+v", resp)
	}
	calls, runs := tt.named("llm.call"), tt.named("agent.run")
	if len(calls) != 2 || len(runs) != 1 {
		t.Fatalf("llm.call %d agent.run %d", len(calls), len(runs))
	}
	for _, c := range calls {
		if !tt.under(c, runs[0].SpanContext().SpanID()) {
			t.Fatal("llm.call is not under agent.run")
		}
	}
	if spanAttrs(calls[1])["cheshire.llm.cached_tokens"].AsInt64() != 40 {
		t.Fatalf("second call %v", spanAttrs(calls[1]))
	}
}
