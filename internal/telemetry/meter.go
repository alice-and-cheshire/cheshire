package telemetry

// meter.go: a Meter for subsystems with their own instruments (the MCP client, internal/mcpclient):
// the same provider and the same /metrics, but the instruments live next to their code.

import (
	"go.opentelemetry.io/otel/metric"
)

// Meter returns a named Meter of the hub's provider; on nil, an empty one (measures nothing).
func (m *Metrics) Meter(name string) metric.Meter { return m.orOff().provider.Meter(name) }
