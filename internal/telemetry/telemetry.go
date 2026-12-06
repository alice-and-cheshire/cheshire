// Package telemetry holds Cheshire's metrics through OpenTelemetry. On the hub they are served in
// Prometheus format at /metrics; stations pass raw measurements in the existing Telemetry message,
// so they need no network OTel exporter.
//
// Files by what is measured: the turn (turn.go), Spotify (spotify.go), station telemetry
// (station.go), the hub's housekeeping: OTA, MQTT, HA, sessions (ops.go), and what the hub does by
// itself: synthesis fallback, self-check, "do not disturb", alarms, notifications, voices
// (features.go). The rule for all: attributes carry only low-cardinality names (registry station,
// route, reason, model, tool), never texts, IDs, URIs or raw errors.
package telemetry

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

// Metrics is the hub's set of low-cardinality instruments, by group: the turn (Turns), Spotify,
// stations (Stations), housekeeping (Ops) and what the hub does by itself (Features). A feature
// edits its own group, not this type. nil is allowed: tests and local runs without initialisation
// get the same groups over an empty MeterProvider and measure nothing.
type Metrics struct {
	provider metric.MeterProvider
	handler  http.Handler
	shutdown func(context.Context) error

	turns    Turns
	spotify  Spotify
	stations Stations
	ops      Ops
	features Features
}

// New creates a separate Prometheus registry: no global registerer is needed, and repeated runs in
// tests give no duplicate collectors.
func New(serviceName string) (*Metrics, error) {
	registry := prometheus.NewRegistry()
	exporter, err := otelprom.New(
		otelprom.WithRegisterer(registry),
		otelprom.WithNamespace("cheshire"),
	)
	if err != nil {
		return nil, err
	}
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		attribute.String("service.name", serviceName),
	))
	if err != nil {
		return nil, err
	}
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(exporter),
		sdkmetric.WithResource(res),
	)
	return build(provider, promhttp.HandlerFor(registry, promhttp.HandlerOpts{}), provider.Shutdown)
}

// off is the set over an empty MeterProvider: a nil *Metrics returns it.
var off = sync.OnceValue(func() *Metrics {
	m, err := build(noop.NewMeterProvider(), http.NotFoundHandler(), func(context.Context) error { return nil })
	if err != nil {
		panic("telemetry: no-op instruments: " + err.Error()) // an empty provider gives no errors
	}
	return m
})

// build creates the instruments of all groups on provider and the observable gauge callbacks.
func build(provider metric.MeterProvider, handler http.Handler, shutdown func(context.Context) error) (*Metrics, error) {
	m := &Metrics{provider: provider, handler: handler, shutdown: shutdown}
	meter := provider.Meter("github.com/alice-and-cheshire/cheshire/internal/telemetry")
	b := &builder{meter: meter}
	m.turns.init(b)
	m.spotify.init(b)
	m.stations.init(b, &m.turns)
	m.ops.init(b)
	m.features.init(b)
	if err := errors.Join(b.errs...); err != nil {
		return nil, err
	}
	if _, err := meter.RegisterCallback(m.stations.observe, m.stations.observables()...); err != nil {
		return nil, err
	}
	if _, err := meter.RegisterCallback(m.ops.observe, m.ops.observables()...); err != nil {
		return nil, err
	}
	return m, nil
}

// orOff returns m or, on nil, the empty set.
func (m *Metrics) orOff() *Metrics {
	if m == nil {
		return off()
	}
	return m
}

// Turns is the voice turn by stage (turn.go).
func (m *Metrics) Turns() *Turns { return &m.orOff().turns }

// Spotify is the music pump and the bridge processes (spotify.go).
func (m *Metrics) Spotify() *Spotify { return &m.orOff().spotify }

// Stations is the speakers' sessions and telemetry (station.go).
func (m *Metrics) Stations() *Stations { return &m.orOff().stations }

// Ops is the hub's housekeeping: OTA, MQTT, HA, sessions, announcements (ops.go).
func (m *Metrics) Ops() *Ops { return &m.orOff().ops }

// Features is what the hub does by itself, without the model (features.go).
func (m *Metrics) Features() *Features { return &m.orOff().features }

// Handler is the Prometheus endpoint for the hub's existing HTTP mux; on nil, 404.
func (m *Metrics) Handler() http.Handler { return m.orOff().handler }

// Shutdown flushes the last measurements and releases the reader.
func (m *Metrics) Shutdown(ctx context.Context) error { return m.orOff().shutdown(ctx) }

// builder collects instrument creation errors: one check at the end of New instead of
// errs = append(errs, err) after every line.
type builder struct {
	meter metric.Meter
	errs  []error
}

func (b *builder) counter(name, desc string, opts ...metric.Int64CounterOption) metric.Int64Counter {
	c, err := b.meter.Int64Counter(name, append([]metric.Int64CounterOption{metric.WithDescription(desc)}, opts...)...)
	b.errs = append(b.errs, err)
	return c
}

func (b *builder) histogram(name, desc, unit string, bounds ...float64) metric.Float64Histogram {
	h, err := b.meter.Float64Histogram(name, metric.WithDescription(desc), metric.WithUnit(unit),
		metric.WithExplicitBucketBoundaries(bounds...))
	b.errs = append(b.errs, err)
	return h
}

func (b *builder) gauge(name, desc, unit string) metric.Float64ObservableGauge {
	g, err := b.meter.Float64ObservableGauge(name, metric.WithDescription(desc), metric.WithUnit(unit))
	b.errs = append(b.errs, err)
	return g
}

func (b *builder) intGauge(name, desc, unit string) metric.Int64Gauge {
	g, err := b.meter.Int64Gauge(name, metric.WithDescription(desc), metric.WithUnit(unit))
	b.errs = append(b.errs, err)
	return g
}

// secondsBuckets for turn stages: from tens of milliseconds (RNNT, HA) to a minute (the model).
var secondsBuckets = []float64{0.05, 0.1, 0.2, 0.3, 0.5, 1, 2, 3, 5, 10, 30, 60}

func attrs(kv ...string) metric.MeasurementOption {
	a := make([]attribute.KeyValue, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		a = append(a, attribute.String(kv[i], kv[i+1]))
	}
	return metric.WithAttributes(a...)
}
