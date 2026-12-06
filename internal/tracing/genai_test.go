package tracing

import (
	"context"
	"testing"

	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// ADK spans are not recorded, and the agent span under them sits right under the parent: no gaps
// in the tree and no second generation for the same request.
func TestWithoutADKSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := WithoutADKSpans(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	ctx, run := tp.Tracer("agent").Start(context.Background(), "agent.run")
	adkCtx, adk := tp.Tracer(ADKScope).Start(ctx, "generate_content claude")
	_, call := tp.Tracer("agent").Start(adkCtx, "llm.call")
	call.End()
	adk.End() // ADK closes its span; the parent does not end with it
	if !run.IsRecording() {
		t.Fatal("ADK closed the parent span")
	}
	run.End()
	ended := rec.Ended()
	if len(ended) != 2 || ended[0].Name() != "llm.call" || ended[1].Name() != "agent.run" {
		t.Fatalf("spans: %v", ended)
	}
	if ended[0].Parent().SpanID() != ended[1].SpanContext().SpanID() {
		t.Fatal("llm.call is not under agent.run")
	}
	if !adk.SpanContext().Equal(run.SpanContext()) || adk.IsRecording() {
		t.Fatal("ADK span must carry the parent's context")
	}
}

type countExporter struct{ n int }

func (c *countExporter) Export(_ context.Context, recs []sdklog.Record) error {
	c.n += len(recs)
	return nil
}
func (c *countExporter) Shutdown(context.Context) error   { return nil }
func (c *countExporter) ForceFlush(context.Context) error { return nil }

func TestWithoutADKLogs(t *testing.T) {
	exp := &countExporter{}
	lp := WithoutADKLogs(sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exp))))
	var r otellog.Record
	r.SetEventName("gen_ai.user.message")
	lp.Logger(ADKScope).Emit(context.Background(), r)
	lp.Logger("cheshire/hub/turns").Emit(context.Background(), r)
	if exp.n != 1 {
		t.Fatalf("%d records, want only the turn log", exp.n)
	}
}

func TestCaptureContent(t *testing.T) {
	for v, want := range map[string]bool{"": false, "false": false, "EVENT_ONLY": false, "true": true, "1": true,
		"span_only": true, "SPAN_AND_EVENT": true} {
		t.Setenv(CaptureContentEnv, v)
		if CaptureContent() != want {
			t.Fatalf("%q: %v", v, !want)
		}
	}
}
