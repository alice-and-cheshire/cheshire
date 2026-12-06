package tracing

// genai.go: the process's GenAI telemetry. The agent describes the models and tools of a turn
// with its own spans (internal/agent: agent.run, llm.call, "tool <name>"; OpenTelemetry GenAI
// semantics and Langfuse attributes). ADK, which the agent is built on, sends its own spans to
// the same global provider (scope gcp.vertex.agent: invoke_agent, generate_content,
// execute_tool) plus gen_ai.* OTLP logs: the same model requests a second time (in Langfuse every
// request would become two generations and the cost would double), and execute_tool carries the
// full arguments and results of private tools, bypassing the turn log rules. So the ADK scope is
// muted here: its spans are not recorded, and the context under them stays the parent's, so the
// agent's spans inside sit right under agent.run with no gaps in the tree.

import (
	"context"
	"os"
	"strings"

	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/embedded"
	lognoop "go.opentelemetry.io/otel/log/noop"
	"go.opentelemetry.io/otel/trace"
	traceembedded "go.opentelemetry.io/otel/trace/embedded"
)

// ADKScope is the name of ADK's tracer and logger.
const ADKScope = "gcp.vertex.agent"

// CaptureContentEnv is the standard OpenTelemetry variable: whether to record model message texts.
const CaptureContentEnv = "OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT"

// CaptureContent reports whether turn texts go into spans (input and output of model requests,
// tool arguments and results, the utterance and reply on the turn span):
// OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT = true, 1, SPAN_ONLY or SPAN_AND_EVENT. Off
// by default, as the GenAI semantics require. Private turns are not affected: their texts are
// never in a trace.
func CaptureContent() bool {
	switch strings.ToUpper(strings.TrimSpace(os.Getenv(CaptureContentEnv))) {
	case "TRUE", "1", "SPAN_ONLY", "SPAN_AND_EVENT":
		return true
	}
	return false
}

// WithoutADKSpans returns a provider whose ADK tracer records nothing and leaves the context alone.
func WithoutADKSpans(tp trace.TracerProvider) trace.TracerProvider {
	return quietTracerProvider{TracerProvider: tp}
}

type quietTracerProvider struct {
	trace.TracerProvider
}

func (p quietTracerProvider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	if name == ADKScope {
		return passThroughTracer{}
	}
	return p.TracerProvider.Tracer(name, opts...)
}

// passThroughTracer gives a non-recording span with the parent's context: End and ADK's
// attributes go nowhere, and the ctx it passes on is the parent's ctx as is.
type passThroughTracer struct {
	traceembedded.Tracer
}

func (passThroughTracer) Start(ctx context.Context, _ string, _ ...trace.SpanStartOption) (context.Context, trace.Span) {
	parent := trace.SpanContextFromContext(ctx)
	return ctx, trace.SpanFromContext(trace.ContextWithSpanContext(context.Background(), parent))
}

// WithoutADKLogs returns a logger provider whose ADK logger is silent: its gen_ai.* records
// carry no texts ("<elided>") and are only noise next to the turn log, and with the content
// variable on they would also carry the texts of private turns.
func WithoutADKLogs(lp otellog.LoggerProvider) otellog.LoggerProvider {
	return quietLoggerProvider{inner: lp}
}

type quietLoggerProvider struct {
	embedded.LoggerProvider
	inner otellog.LoggerProvider
}

func (p quietLoggerProvider) Logger(name string, opts ...otellog.LoggerOption) otellog.Logger {
	if name == ADKScope {
		return lognoop.NewLoggerProvider().Logger(name)
	}
	return p.inner.Logger(name, opts...)
}
