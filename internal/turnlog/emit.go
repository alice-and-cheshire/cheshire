package turnlog

import (
	"context"
	"encoding/json"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
)

// Scope and EventName let the OTLP collector route turn log records to its own storage (do not change them).
const (
	Scope     = "cheshire/hub/turns"
	EventName = "cheshire.turn"
)

// Emitter writes a turn as an OTLP log record. TraceId/SpanId come from ctx: emit with the turn span's ctx.
type Emitter struct {
	logger otellog.Logger
}

// NewEmitter returns an emitter on top of a logger provider (no-op without an OTLP endpoint).
func NewEmitter(lp otellog.LoggerProvider) *Emitter {
	return &Emitter{logger: lp.Logger(Scope)}
}

// Emit writes one record: the body is the Turn as JSON, the attributes are for filters in the log backend.
func (e *Emitter) Emit(ctx context.Context, t Turn) {
	if e == nil {
		return
	}
	body, err := json.Marshal(t)
	if err != nil {
		return
	}
	var rec otellog.Record
	rec.SetTimestamp(t.At)
	rec.SetObservedTimestamp(time.Now())
	rec.SetEventName(EventName)
	rec.SetSeverity(otellog.SeverityInfo)
	rec.SetSeverityText("INFO")
	rec.SetBody(attribute.StringValue(string(body)))
	rec.AddAttributes(
		attribute.String("cheshire.turn.id", t.ID),
		attribute.String("cheshire.station", t.Station),
		attribute.String("cheshire.route", t.Route),
	)
	e.logger.Emit(ctx, rec)
}
