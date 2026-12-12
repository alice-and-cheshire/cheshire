package reporting

// telemetry.go: the report.build span (writer.go) and the counter of reports by source and outcome:
// hub.reports{source=voice|ui, outcome=draft|sent|failed|not_configured|rate_limited|error}.
// Never a text.

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// TracerName is the instrumentation library of the report.build span and the counter.
const TracerName = "github.com/alice-and-cheshire/cheshire/internal/hub/reporting"

type telemetry struct {
	reports metric.Int64Counter
}

func newTelemetry(m metric.Meter) *telemetry {
	t := &telemetry{}
	if m != nil {
		t.reports, _ = m.Int64Counter("hub.reports", metric.WithDescription("Problem reports by source and outcome"))
	}
	return t
}

func (t *telemetry) count(ctx context.Context, source, outcome string) {
	if t == nil || t.reports == nil {
		return
	}
	t.reports.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.String("source", source),
		attribute.String("outcome", outcome)))
}
