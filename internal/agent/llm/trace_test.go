package llm

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

var (
	recorderOnce sync.Once
	recorder     *tracetest.SpanRecorder
)

// traced is the test's root span; its trace id separates this test's spans from others'
// (the provider is global, one per process).
func traced(t *testing.T) (context.Context, func() []sdktrace.ReadOnlySpan) {
	t.Helper()
	recorderOnce.Do(func() {
		recorder = tracetest.NewSpanRecorder()
		otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	})
	ctx, root := otel.Tracer("test").Start(context.Background(), t.Name())
	id := root.SpanContext().TraceID()
	return ctx, func() []sdktrace.ReadOnlySpan {
		var out []sdktrace.ReadOnlySpan
		for _, s := range recorder.Ended() {
			if s.SpanContext().TraceID() == id && s.Name() == "llm.call" {
				out = append(out, s)
			}
		}
		return out
	}
}

func attrs(s sdktrace.ReadOnlySpan) map[attribute.Key]attribute.Value {
	out := map[attribute.Key]attribute.Value{}
	for _, kv := range s.Attributes() {
		out[kv.Key] = kv.Value
	}
	return out
}

func TestClaudeCallSpan(t *testing.T) {
	ctx, spans := traced(t)
	m, _ := claudeServer(t, jsonReply(`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5",
		"content":[{"type":"text","text":"Да."}],"stop_reason":"end_turn",
		"usage":{"input_tokens":10,"cache_read_input_tokens":90,"output_tokens":5}}`))
	req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("q", genai.RoleUser)}}
	if _, err := collect(t, m.GenerateContent(ctx, req, false)); err != nil {
		t.Fatal(err)
	}
	got := spans()
	if len(got) != 1 {
		t.Fatalf("spans %d", len(got))
	}
	s := got[0]
	a := attrs(s)
	if a["gen_ai.system"].AsString() != "anthropic" || a["gen_ai.request.model"].AsString() != "claude-haiku-5-5" ||
		a["gen_ai.usage.input_tokens"].AsInt64() != 100 || a["gen_ai.usage.output_tokens"].AsInt64() != 5 ||
		a["cheshire.llm.cached_tokens"].AsInt64() != 90 || a["cheshire.llm.thinking_retry"].AsBool() ||
		a["cheshire.llm.effort"].AsString() != "low" || a["gen_ai.response.finish_reasons"].AsStringSlice()[0] != "end_turn" {
		t.Fatalf("attributes %v", a)
	}
	if s.SpanKind() != trace.SpanKindClient || s.Status().Code == codes.Error {
		t.Fatalf("kind %v status %v", s.SpanKind(), s.Status())
	}
}

// A signature rejection and a retry are one span with a retry mark; a failed retry is an error in the span.
func TestClaudeCallSpanThinkingRetry(t *testing.T) {
	ctx, spans := traced(t)
	m, _ := claudeServer(t, errorReply(400, signatureRejected),
		jsonReply(`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"Да."}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`),
		errorReply(400, signatureRejected), errorReply(400, signatureRejected))
	if _, err := collect(t, m.GenerateContent(ctx, thinkingTurn(), false)); err != nil {
		t.Fatal(err)
	}
	if _, err := collect(t, m.GenerateContent(ctx, thinkingTurn(), false)); err == nil {
		t.Fatal("the second retry must fail")
	}
	got := spans()
	if len(got) != 2 {
		t.Fatalf("spans %d", len(got))
	}
	for i, s := range got {
		if !attrs(s)["cheshire.llm.thinking_retry"].AsBool() {
			t.Fatalf("span %d: retry not marked", i)
		}
	}
	if got[0].Status().Code == codes.Error || got[1].Status().Code != codes.Error {
		t.Fatalf("status %v / %v", got[0].Status(), got[1].Status())
	}
}

func TestChatCallSpanStream(t *testing.T) {
	ctx, spans := traced(t)
	var sent chatRequest
	srv := sseServer(t, &sent, []string{
		`{"model":"m","choices":[{"delta":{"content":"Да."},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
		`[DONE]`,
	})
	defer srv.Close()
	m := NewChat("m", srv.URL, "key", srv.Client())
	if _, err := collect(t, m.GenerateContent(ctx, &model.LLMRequest{}, true)); err != nil {
		t.Fatal(err)
	}
	// A stream cut short by the consumer also ends the span.
	for _, err := range m.GenerateContent(ctx, &model.LLMRequest{}, true) {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	got := spans()
	if len(got) != 2 {
		t.Fatalf("spans %d", len(got))
	}
	a := attrs(got[0])
	if a["gen_ai.system"].AsString() != "openai" || a["gen_ai.usage.input_tokens"].AsInt64() != 10 || !a["cheshire.llm.stream"].AsBool() {
		t.Fatalf("attributes %v", a)
	}
	if !attrs(got[1])["cheshire.llm.cancelled"].AsBool() {
		t.Fatalf("stopped stream: %v", attrs(got[1]))
	}
}

func TestChatCallSpanError(t *testing.T) {
	ctx, spans := traced(t)
	srv := sseServer(t, &chatRequest{}, nil)
	srv.Close() // nobody there
	m := NewChat("m", srv.URL, "key", http.DefaultClient)
	if _, err := collect(t, m.GenerateContent(ctx, &model.LLMRequest{}, false)); err == nil {
		t.Fatal("no server: error")
	}
	got := spans()
	if len(got) != 1 || got[0].Status().Code != codes.Error || len(got[0].Events()) == 0 {
		t.Fatalf("spans %+v", got)
	}
}
