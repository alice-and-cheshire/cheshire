package llm

// trace.go is the llm.call span for each model request. The same tracer provider as
// the whole process (global, set by the hub) and the same scope as the agent, so in the
// turn's trace model requests sit next to the tools. Attributes follow the
// OpenTelemetry GenAI semantics (gen_ai.*: Langfuse and others see a "generation" span with the model
// and tokens), plus the Langfuse observation type; our own carry the cheshire prefix.
//
// The span itself does not carry request and response texts: the turn may turn out personal after this
// request (the model calls the memory tool later). If the context has Generations (the agent puts
// them on the turn), the span is handed to them along with request and response: they decide about the
// texts and end the span when the turn is over. Without them the span ends at once, without texts.

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"google.golang.org/adk/v2/model"
)

// TracerName is the tracing scope of the agent and its models.
const TracerName = "github.com/alice-and-cheshire/cheshire/internal/agent"

// Providers in gen_ai.provider.name (and in the deprecated gen_ai.system).
const (
	systemAnthropic = "anthropic"
	systemOpenAI    = "openai"
)

// Generation is a model request handed to whoever will end its span: End is when the answer
// arrived (the span is ended retroactively, trace.WithTimestamp(End)).
type Generation struct {
	Span     trace.Span
	End      time.Time
	Request  *model.LLMRequest
	Response *model.LLMResponse
}

// Generations holds the turn's requests. Hold takes the span: ending it is the holder's job.
type Generations interface {
	Hold(g Generation)
}

type generationsKey struct{}

// WithGenerations hands model requests under ctx to g.
func WithGenerations(ctx context.Context, g Generations) context.Context {
	return context.WithValue(ctx, generationsKey{}, g)
}

func generationsFrom(ctx context.Context) Generations {
	g, _ := ctx.Value(generationsKey{}).(Generations)
	return g
}

// llmCall is one model request under a span.
type llmCall struct {
	span    trace.Span
	req     *model.LLMRequest
	hold    Generations
	retried bool
	// firstChunk is the first chunk of the stream (Langfuse: completion_start_time, time to first token).
	firstChunk time.Time
	// cacheWrite is how much input was written to the cache (Claude); 0 means not reported.
	cacheWrite int
}

// startCall opens the request's span. Fetching the provider every time instead of keeping
// the tracer in a package variable is cheap and fair to whoever sets the global
// provider after the import (hub, tests).
func startCall(ctx context.Context, system, modelName, effort string, stream bool, req *model.LLMRequest) (context.Context, *llmCall) {
	attrs := []attribute.KeyValue{
		attribute.String("gen_ai.operation.name", "chat"),
		attribute.String("gen_ai.provider.name", system),
		attribute.String("gen_ai.system", system),
		attribute.String("gen_ai.request.model", modelName),
		attribute.String("langfuse.observation.type", "generation"),
		attribute.String("cheshire.provider", system),
		attribute.Bool("cheshire.llm.stream", stream),
	}
	if effort != "" {
		attrs = append(attrs, attribute.String("cheshire.llm.effort", effort))
	}
	if req != nil && req.Config != nil && req.Config.MaxOutputTokens > 0 {
		attrs = append(attrs, attribute.Int("gen_ai.request.max_tokens", int(req.Config.MaxOutputTokens)))
	}
	ctx, span := otel.Tracer(TracerName).Start(ctx, "llm.call",
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	return ctx, &llmCall{span: span, req: req, hold: generationsFrom(ctx)}
}

// thinkingRetry: the API rejected the thinking signatures and the request was retried without them.
func (c *llmCall) thinkingRetry() { c.retried = true }

// chunk notes that a stream chunk arrived; the first one is remembered.
func (c *llmCall) chunk() {
	if c.firstChunk.IsZero() {
		c.firstChunk = time.Now()
	}
}

// end ends the span: tokens and the stop reason, the error. A cancel by the consumer
// (barge-in) is not a model failure: the span gets no error status, only a mark.
func (c *llmCall) end(resp *model.LLMResponse, stopReason string, err error) {
	s := c.span
	s.SetAttributes(attribute.Bool("cheshire.llm.thinking_retry", c.retried))
	if !c.firstChunk.IsZero() {
		s.SetAttributes(attribute.String("langfuse.observation.completion_start_time", c.firstChunk.UTC().Format(time.RFC3339Nano)))
	}
	if resp != nil {
		if resp.ModelVersion != "" {
			s.SetAttributes(attribute.String("gen_ai.response.model", resp.ModelVersion))
		}
		if u := resp.UsageMetadata; u != nil {
			// input_tokens includes the cache (read and written), as the GenAI semantics require;
			// Langfuse subtracts the cache from the input itself when computing the price.
			s.SetAttributes(
				attribute.Int("gen_ai.usage.input_tokens", int(u.PromptTokenCount)),
				attribute.Int("gen_ai.usage.output_tokens", int(u.CandidatesTokenCount)),
				attribute.Int("gen_ai.usage.cache_read.input_tokens", int(u.CachedContentTokenCount)),
				attribute.Int("cheshire.llm.cached_tokens", int(u.CachedContentTokenCount)),
			)
			if c.cacheWrite > 0 {
				s.SetAttributes(attribute.Int("gen_ai.usage.cache_creation.input_tokens", c.cacheWrite))
			}
		}
		if resp.ErrorCode != "" {
			s.SetStatus(codes.Error, resp.ErrorCode+": "+resp.ErrorMessage)
		}
	}
	if stopReason != "" {
		s.SetAttributes(attribute.StringSlice("gen_ai.response.finish_reasons", []string{stopReason}))
	}
	switch {
	case errors.Is(err, context.Canceled):
		s.SetAttributes(attribute.Bool("cheshire.llm.cancelled", true))
	case err != nil:
		s.RecordError(err)
		s.SetStatus(codes.Error, err.Error())
	}
	if c.hold != nil {
		c.hold.Hold(Generation{Span: s, End: time.Now(), Request: c.req, Response: resp})
		return
	}
	s.End()
}
