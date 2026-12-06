package agent

// trace.go is the turn's trace: the agent.run span (a child of what came in the context: the hub
// opens the turn's span), under it local_intent, llm.call for each model request
// (internal/agent/llm) and "tool <name>" for each tool. The provider is global: the hub
// sets it, there is neither SDK nor exporter here; without a provider spans cost nothing.

import (
	"context"
	"encoding/json"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
	"github.com/alice-and-cheshire/cheshire/internal/hass"
)

// tracer is the agent's tracer. Taken from the global provider for every span, so
// a provider set after the package import (hub, tests) is always picked up.
func tracer() trace.Tracer { return otel.Tracer(llm.TracerName) }

// startRunSpan opens the turn's span. For Langfuse it is an "agent" observation; model requests
// under it are "generation" (llm.call), tools are "tool".
func startRunSpan(ctx context.Context, req Request) (context.Context, trace.Span) {
	return tracer().Start(ctx, "agent.run", trace.WithAttributes(
		attribute.String("langfuse.observation.type", "agent"),
		attribute.String("cheshire.conversation_id", req.ConversationID),
		attribute.String("cheshire.room", req.Room),
		attribute.Bool("cheshire.local_intents_first", req.LocalIntentsFirst),
		attribute.Bool("cheshire.display", req.Display),
	))
}

// endRunSpan ends the turn's span with the outcome: route, model, tokens, tools. The turn's tokens go
// under cheshire.*, not gen_ai.usage.*: llm.call already carries them, and Langfuse would count them
// twice.
func endRunSpan(span trace.Span, resp Response, err error) {
	span.SetAttributes(
		attribute.String("cheshire.route", string(resp.Route)),
		attribute.Int("cheshire.usage.input_tokens", resp.Usage.Input),
		attribute.Int("cheshire.usage.output_tokens", resp.Usage.Output),
		attribute.Int("cheshire.llm.cached_tokens", resp.Usage.Cached),
		attribute.StringSlice("cheshire.tools", resp.Tools),
		attribute.Bool("cheshire.done", resp.Done),
		attribute.Bool("cheshire.expect_followup", resp.ExpectFollowup),
	)
	if resp.Model != "" {
		span.SetAttributes(attribute.String("cheshire.llm.model", resp.Model))
	}
	if resp.Effort != "" {
		span.SetAttributes(attribute.String("cheshire.llm.effort", resp.Effort))
	}
	failSpan(span, err)
	span.End()
}

// failSpan marks an error. A cancel (barge-in, «хватит», a new question to the skill) is not
// a failure: the person changed their mind, the span stays without an error status, with a mark.
func failSpan(span trace.Span, err error) {
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		span.SetAttributes(attribute.Bool("cheshire.cancelled", true))
	default:
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
}

// startLocalIntentSpan is an attempt to answer with an HA local intent.
func startLocalIntentSpan(ctx context.Context) (context.Context, trace.Span) {
	return tracer().Start(ctx, "local_intent", trace.WithSpanKind(trace.SpanKindClient))
}

func endLocalIntentSpan(span trace.Span, res hass.ConversationResult, err error) {
	span.SetAttributes(
		attribute.Bool("cheshire.local_intent.handled", err == nil && res.Handled),
		attribute.String("cheshire.local_intent.response_type", res.ResponseType),
		attribute.String("cheshire.local_intent.code", res.Code),
	)
	failSpan(span, err)
	span.End()
}

// startToolSpan is a tool call; endToolSpan from afterTool ends it. args are already without
// content for personal tools (calls.go). content also puts the same arguments and answer
// into gen_ai.tool.call.arguments/result: Langfuse shows them as input and output.
func startToolSpan(ctx context.Context, name, callID string, args json.RawMessage, content bool) trace.Span {
	a := truncateBytes(string(args), callResultLimit)
	attrs := []attribute.KeyValue{
		attribute.String("gen_ai.operation.name", "execute_tool"),
		attribute.String("gen_ai.tool.name", name),
		attribute.String("gen_ai.tool.call.id", callID),
		attribute.String("langfuse.observation.type", "tool"),
		attribute.String("cheshire.tool.args", a),
	}
	if content {
		attrs = append(attrs, attribute.String("gen_ai.tool.call.arguments", a))
	}
	_, span := tracer().Start(ctx, "tool "+name, trace.WithAttributes(attrs...))
	return span
}

func endToolSpan(span trace.Span, call ToolCall, content bool) {
	span.SetAttributes(attribute.String("cheshire.tool.result", call.Result))
	if content {
		span.SetAttributes(attribute.String("gen_ai.tool.call.result", call.Result))
	}
	if call.Error != "" {
		span.SetStatus(codes.Error, call.Error)
	}
	span.End()
}
