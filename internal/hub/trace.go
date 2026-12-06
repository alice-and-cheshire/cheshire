// trace.go — the hub's spans. The provider is global (internal/tracing sets it in main): the agent
// creates its llm.call and tool spans under the turn span through the same provider, so the hub
// must put the turn span into the ctx that goes to the agent. Without OTEL_EXPORTER_OTLP_ENDPOINT
// the provider is a no-op, and all this costs nothing.
package hub

import (
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// TracerName — the hub's tracer name. The parts of the hub that main builds (the HA snapshot,
// internal/hub/inventory) write spans under it too: in traces they remain hub spans.
const TracerName = "github.com/alice-and-cheshire/cheshire/internal/hub"

// hubSpans — where the hub's spans come from: tests replace tp (tracetest), nil means the global provider.
type hubSpans struct{ tp trace.TracerProvider }

// tracer — the hub's tracer.
func (t *hubSpans) tracer() trace.Tracer {
	if t.tp != nil {
		return t.tp.Tracer(TracerName)
	}
	return otel.Tracer(TracerName)
}

func attrStation(name string) attribute.KeyValue { return attribute.String("cheshire.station", name) }

// spanError — a stage's error in the span: status Error and an exception event.
func spanError(span trace.Span, err error) {
	if err == nil {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
