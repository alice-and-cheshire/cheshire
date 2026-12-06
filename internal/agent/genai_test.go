package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
	"go.opentelemetry.io/otel/attribute"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
)

// claudeTurns is a Claude HTTP server that on each turn first calls fast, then answers with text.
func claudeTurns(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		i := n
		n++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if i%2 == 0 {
			_, _ = io.WriteString(w, `{"id":"m1","type":"message","role":"assistant","model":"claude-haiku-5-5",
				"content":[{"type":"tool_use","id":"toolu_`+string(rune('a'+i))+`","name":"fast","input":{"where":"зал"}}],
				"stop_reason":"tool_use","usage":{"input_tokens":50,"cache_creation_input_tokens":30,"output_tokens":5}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"m2","type":"message","role":"assistant","model":"claude-haiku-5-5",
			"content":[{"type":"text","text":"Готово."}],"stop_reason":"end_turn",
			"usage":{"input_tokens":60,"cache_read_input_tokens":40,"output_tokens":2}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func genaiAgent(t *testing.T, content bool, private ...string) *Agent {
	t.Helper()
	srv := claudeTurns(t)
	m := llm.NewClaude("key", "claude-haiku-5-5", "low", 5*time.Second, option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
	a, err := New(Config{Model: m, Tools: toolsForCalls(t), Idle: time.Minute, Location: time.UTC,
		PrivateTools: private, TraceContent: content})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// contentKeys are the attributes with the turn's texts: a personal turn must not have them.
var contentKeys = []string{"langfuse.observation.input", "langfuse.observation.output"}

// A model request is a "generation" in GenAI semantics: provider, model, tokens with cache and
// the texts of THIS turn (without the system prompt and without past turns).
func TestGenerationSpansCarryGenAIAttributesAndTurnContent(t *testing.T) {
	tt := newTracedTurn(t)
	a := genaiAgent(t, true)
	if _, err := a.Run(tt.ctx, Request{ConversationID: "station:1", Text: "прошлый вопрос"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(tt.ctx, Request{ConversationID: "station:1", Text: "сделай"}, nil); err != nil {
		t.Fatal(err)
	}
	calls, runs := tt.named("llm.call"), tt.named("agent.run")
	if len(calls) != 4 || len(runs) != 2 {
		t.Fatalf("llm.call %d agent.run %d", len(calls), len(runs))
	}
	first, second := spanAttrs(calls[2]), spanAttrs(calls[3]) // the second turn
	for _, a := range []map[string]string{flat(first), flat(second)} {
		if a["gen_ai.operation.name"] != "chat" || a["gen_ai.provider.name"] != "anthropic" || a["gen_ai.system"] != "anthropic" ||
			a["gen_ai.request.model"] != "claude-haiku-5-5" || a["gen_ai.response.model"] != "claude-haiku-5-5" ||
			a["langfuse.observation.type"] != "generation" || a["cheshire.private"] != "false" {
			t.Fatalf("generation attributes %v", a)
		}
	}
	if first["gen_ai.usage.input_tokens"].AsInt64() != 80 || first["gen_ai.usage.output_tokens"].AsInt64() != 5 ||
		first["gen_ai.usage.cache_creation.input_tokens"].AsInt64() != 30 ||
		second["gen_ai.usage.input_tokens"].AsInt64() != 100 || second["gen_ai.usage.cache_read.input_tokens"].AsInt64() != 40 {
		t.Fatalf("usage: %v / %v", first, second)
	}
	var in1, in2 []chatMessage
	if err := json.Unmarshal([]byte(first["langfuse.observation.input"].AsString()), &in1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(second["langfuse.observation.input"].AsString()), &in2); err != nil {
		t.Fatal(err)
	}
	// The turn's first request: only this turn's utterance, neither the system prompt nor the past turn.
	if len(in1) != 1 || in1[0].Role != "user" || in1[0].Content != "сделай" {
		t.Fatalf("input of the first call: %+v", in1)
	}
	// The second: the utterance, the tool call and its answer.
	if len(in2) != 3 || in2[1].Role != "assistant" || len(in2[1].ToolCalls) != 1 || in2[1].ToolCalls[0].Function.Name != "fast" ||
		in2[1].ToolCalls[0].Function.Arguments != `{"where":"зал"}` || in2[2].Role != "tool" || !strings.Contains(in2[2].Content, "зал") {
		t.Fatalf("input of the second call: %+v", in2)
	}
	var out1, out2 chatMessage
	_ = json.Unmarshal([]byte(first["langfuse.observation.output"].AsString()), &out1)
	_ = json.Unmarshal([]byte(second["langfuse.observation.output"].AsString()), &out2)
	if len(out1.ToolCalls) != 1 || out2.Role != "assistant" || out2.Content != "Готово." {
		t.Fatalf("outputs %+v %+v", out1, out2)
	}
	for _, s := range tt.named("tool fast") {
		ta := spanAttrs(s)
		if ta["gen_ai.tool.call.arguments"].AsString() != `{"where":"зал"}` || !strings.Contains(ta["gen_ai.tool.call.result"].AsString(), "зал") {
			t.Fatalf("tool content %v", ta)
		}
	}
	// ADK added none of its own generate_content/execute_tool/invoke_agent: a request is one generation,
	// right under agent.run.
	for _, s := range tt.spans() {
		for _, p := range []string{"generate_content", "execute_tool", "invoke_agent"} {
			if strings.HasPrefix(s.Name(), p) {
				t.Fatalf("ADK span %q in the trace", s.Name())
			}
		}
	}
	if calls[3].Parent().SpanID() != runs[1].SpanContext().SpanID() {
		t.Fatal("llm.call is not a direct child of agent.run")
	}
	// Both turns are one conversation: one Langfuse session.
	s1, s2 := spanAttrs(runs[0])["langfuse.session.id"].AsString(), spanAttrs(runs[1])["langfuse.session.id"].AsString()
	if s1 == "" || s1 != s2 {
		t.Fatalf("sessions %q %q", s1, s2)
	}
	// The model request ended before the turn: the span is ended retroactively, not at the end of the turn.
	if !calls[3].EndTime().Before(runs[1].EndTime()) && !calls[3].EndTime().Equal(runs[1].EndTime()) {
		t.Fatal("llm.call ends after agent.run")
	}
}

// A turn that called a personal tool, or was marked personal by the caller, has no texts in the trace,
// even in requests made before the call.
func TestPrivateTurnHasNoTextsInTrace(t *testing.T) {
	for name, run := range map[string]struct {
		private []string
		req     Request
	}{
		"private tool":   {private: []string{"fast"}, req: Request{ConversationID: "c", Text: "запомни, что я люблю чай"}},
		"caller says so": {req: Request{ConversationID: "c", Text: "что ты обо мне знаешь", Private: true}},
		"content off":    {req: Request{ConversationID: "c", Text: "сделай"}},
	} {
		t.Run(name, func(t *testing.T) {
			tt := newTracedTurn(t)
			a := genaiAgent(t, name != "content off", run.private...)
			if _, err := a.Run(tt.ctx, run.req, nil); err != nil {
				t.Fatal(err)
			}
			calls := tt.named("llm.call")
			if len(calls) != 2 {
				t.Fatalf("llm.call %d", len(calls))
			}
			for _, s := range tt.spans() {
				a := spanAttrs(s)
				for _, k := range contentKeys {
					if _, ok := a[attribute.Key(k)]; ok {
						t.Fatalf("%s carries %s: %v", s.Name(), k, a)
					}
				}
				for _, kv := range s.Attributes() {
					if v := kv.Value.Emit(); strings.Contains(v, "чай") || strings.Contains(v, "обо мне") {
						t.Fatalf("%s.%s carries the text: %q", s.Name(), kv.Key, v)
					}
				}
			}
			if name != "content off" && spanAttrs(calls[0])["cheshire.private"].AsBool() != true {
				t.Fatalf("private mark: %v", spanAttrs(calls[0]))
			}
			// A personal tool in a span has no content, as in the journal.
			if name == "private tool" {
				for _, s := range tt.named("tool fast") {
					if strings.Contains(spanAttrs(s)["cheshire.tool.args"].AsString(), "зал") {
						t.Fatalf("private tool args: %v", spanAttrs(s))
					}
				}
			}
		})
	}
}

func flat(a map[attribute.Key]attribute.Value) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[string(k)] = v.Emit()
	}
	return out
}
