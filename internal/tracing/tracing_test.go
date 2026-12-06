package tracing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestLogHandlerAddsTraceIDs(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(slog.NewJSONHandler(&buf, nil)))
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(tracetest.NewInMemoryExporter()))
	ctx, span := tp.Tracer("t").Start(context.Background(), "turn")
	log.InfoContext(ctx, "turn")
	span.End()
	log.Info("outside")

	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	var in, out map[string]any
	if err := json.Unmarshal(lines[0], &in); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(lines[1], &out); err != nil {
		t.Fatal(err)
	}
	if in["trace_id"] != span.SpanContext().TraceID().String() || in["span_id"] == nil {
		t.Fatalf("turn line without trace_id: %v", in)
	}
	if _, ok := out["trace_id"]; ok {
		t.Fatalf("trace_id without a span: %v", out)
	}
}

func TestSetupWithoutEndpointIsNoop(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	p, err := Setup(context.Background(), Config{Service: "cheshire-hub", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Enabled {
		t.Fatal("export on without an endpoint")
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSetupWithEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	p, err := Setup(context.Background(), Config{Service: "cheshire-hub", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Enabled {
		t.Fatal("export not on")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100_000_000)
	defer cancel()
	_ = p.Shutdown(ctx) // no collector: the flush error is expected
}

func clearOTLPEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"OTEL_SDK_DISABLED", "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL"} {
		t.Setenv(k, "")
	}
}

func quickShutdown(p *Providers) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_ = p.Shutdown(ctx) // no collector: the flush error is expected
}

// An address for traces only does not turn on the turn log: otherwise the SDK would send it to
// localhost:4317 and spew errors.
func TestSetupPerSignal(t *testing.T) {
	clearOTLPEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:1")
	p, err := Setup(context.Background(), Config{Service: "cheshire-hub", Log: discard()})
	if err != nil {
		t.Fatal(err)
	}
	defer quickShutdown(p)
	if !p.Enabled || !p.TracesOn || p.LogsOn {
		t.Fatalf("enabled=%v traces=%v logs=%v", p.Enabled, p.TracesOn, p.LogsOn)
	}

	clearOTLPEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	p2, err := Setup(context.Background(), Config{Service: "cheshire-hub", Log: discard()})
	if err != nil {
		t.Fatal(err)
	}
	defer quickShutdown(p2)
	if p2.TracesOn || !p2.LogsOn {
		t.Fatalf("traces=%v logs=%v", p2.TracesOn, p2.LogsOn)
	}
}

func TestSetupProtocolAndDisabled(t *testing.T) {
	clearOTLPEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/json")
	if _, err := Setup(context.Background(), Config{Service: "cheshire-hub", Log: discard()}); err == nil ||
		!strings.Contains(err.Error(), "OTEL_EXPORTER_OTLP_PROTOCOL") {
		t.Fatalf("unknown protocol: %v", err)
	}
	// The signal's own protocol wins over the shared one.
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL", "http/protobuf")
	p, err := Setup(context.Background(), Config{Service: "cheshire-hub", Log: discard()})
	if err != nil {
		t.Fatal(err)
	}
	quickShutdown(p)

	t.Setenv("OTEL_SDK_DISABLED", "true")
	p, err = Setup(context.Background(), Config{Service: "cheshire-hub", Log: discard()})
	if err != nil || p.Enabled {
		t.Fatalf("OTEL_SDK_DISABLED: %v %v", p.Enabled, err)
	}
}

// Collector down: one WARN line a minute with the number skipped, not a line for every failed
// export.
func TestErrorHandlerRateLimits(t *testing.T) {
	var buf bytes.Buffer
	h := newErrorHandler(slog.New(slog.NewJSONHandler(&buf, nil)), time.Minute)
	now := time.Unix(0, 0)
	h.now = func() time.Time { return now }
	for range 5 {
		h.Handle(errors.New("export timeout"))
		now = now.Add(10 * time.Second)
	}
	now = now.Add(time.Minute)
	h.Handle(errors.New("export timeout"))
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines: %s", len(lines), buf.String())
	}
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &last); err != nil {
		t.Fatal(err)
	}
	if last["level"] != "WARN" || last["suppressed"] != float64(4) {
		t.Fatalf("%v", last)
	}
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
