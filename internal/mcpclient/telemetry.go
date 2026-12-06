package mcpclient

// telemetry.go: a mcp.call span for every call (under the agent's "tool <name>" span) and the
// metrics hub.mcp.calls{server, tool, outcome}, hub.mcp.servers{state}. No arguments, results or
// error texts: names only (docs/architecture.md §9).

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// TracerName is the instrumentation library of the mcp.call spans.
const TracerName = "github.com/alice-and-cheshire/cheshire/internal/mcpclient"

// Call outcomes (the outcome attribute).
const (
	outcomeOK          = "ok"
	outcomeToolError   = "tool_error"  // the server answered isError
	outcomeError       = "error"       // protocol or connection
	outcomeTimeout     = "timeout"     // did not fit in timeout_ms
	outcomeUnavailable = "unavailable" // the server is not connected
)

type telemetry struct {
	calls metric.Int64Counter
}

func newTelemetry(meter metric.Meter, states func() map[State]int64) *telemetry {
	t := &telemetry{}
	if meter == nil {
		return t
	}
	t.calls, _ = meter.Int64Counter("hub.mcp.calls", metric.WithDescription("MCP tool calls by server, tool and outcome"))
	gauge, err := meter.Int64ObservableGauge("hub.mcp.servers", metric.WithDescription("Enabled MCP servers by connection state"))
	if err == nil {
		_, _ = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
			counts := states()
			for _, s := range []State{StateConnecting, StateReady, StateFailing} {
				o.ObserveInt64(gauge, counts[s], metric.WithAttributes(attribute.String("state", string(s))))
			}
			return nil
		}, gauge)
	}
	return t
}

type callSpan struct {
	t      *telemetry
	ctx    context.Context
	span   trace.Span
	server string
	tool   string
}

func (t *telemetry) start(ctx context.Context, server, tool string) callSpan {
	ctx, span := otel.Tracer(TracerName).Start(ctx, "mcp.call", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("cheshire.mcp.server", server), attribute.String("cheshire.mcp.tool", tool)))
	return callSpan{t: t, ctx: ctx, span: span, server: server, tool: tool}
}

func (c callSpan) end(outcome string, err error) {
	c.span.SetAttributes(attribute.String("cheshire.mcp.outcome", outcome))
	if err != nil && outcome != outcomeToolError {
		// The error text goes only into the span status, as with "tool <name>"; it never reaches the metrics.
		c.span.SetStatus(codes.Error, outcome)
	}
	c.span.End()
	if c.t.calls != nil {
		c.t.calls.Add(context.WithoutCancel(c.ctx), 1, metric.WithAttributes(attribute.String("server", c.server),
			attribute.String("tool", c.tool), attribute.String("outcome", outcome)))
	}
}

// stateCounts counts the enabled servers in each state.
func (m *Manager) stateCounts() map[State]int64 {
	m.mu.Lock()
	conns := make([]*conn, 0, len(m.conns))
	for _, c := range m.conns {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	out := map[State]int64{}
	for _, c := range conns {
		c.mu.Lock()
		out[c.state]++
		c.mu.Unlock()
	}
	return out
}
