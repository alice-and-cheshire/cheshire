// Package tracing sets up the hub's traces and OTLP logs and links them to the JSON log. Export
// is switched on only by the standard OTEL_EXPORTER_OTLP_ENDPOINT (both signals) or
// OTEL_EXPORTER_OTLP_{TRACES,LOGS}_ENDPOINT (one): without them the providers are no-op and the
// hub works as before, holding no connections or buffers. With them turn traces go to the OTLP
// collector (gRPC by default, http/protobuf per OTEL_EXPORTER_OTLP_PROTOCOL), and so do the turn
// log records (internal/turnlog), and every JSON log line of a turn carries trace_id and span_id:
// one click from a line in kubectl logs to the trace in Grafana.
package tracing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	lognoop "go.opentelemetry.io/otel/log/noop"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// LevelTrace is finer than DEBUG: every station frame, every TTS frame. It lives here and not in
// the hub because both the hub and its music use it, and copies of the level drifted apart.
const LevelTrace = slog.Level(-8)

// Config is what the process knows about itself.
type Config struct {
	// Service is service.name when OTEL_SERVICE_NAME is not set.
	Service string
	// Version is service.version: the image tag.
	Version string
	// Log receives export errors (collector unreachable and so on); nil means slog.Default().
	Log *slog.Logger
}

// Providers are the assembled providers. Logs is for the turn log: no-op without an endpoint.
type Providers struct {
	Traces trace.TracerProvider
	Logs   otellog.LoggerProvider
	// Enabled: anything is exported at all; TracesOn, LogsOn per signal.
	Enabled, TracesOn, LogsOn bool
	shutdown                  []func(context.Context) error
}

// Shutdown flushes the exporters' buffers.
func (p *Providers) Shutdown(ctx context.Context) error {
	var errs []error
	for _, fn := range p.shutdown {
		errs = append(errs, fn(ctx))
	}
	return errors.Join(errs...)
}

// Setup installs the global trace and log providers. The exporters read the endpoint, headers
// and timeouts from the standard OTEL_EXPORTER_OTLP_* themselves; this decides whether each
// signal is on and with which protocol. OTEL_SDK_DISABLED=true switches everything off.
func Setup(ctx context.Context, cfg Config) (*Providers, error) {
	p := &Providers{Traces: otel.GetTracerProvider(), Logs: lognoop.NewLoggerProvider()}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED")), "true") {
		return p, nil
	}
	traces, logs := signalOn("TRACES"), signalOn("LOGS")
	if !traces && !logs {
		return p, nil
	}
	traceProto, err := protocol("TRACES")
	if err != nil {
		return nil, err
	}
	logProto, err := protocol("LOGS")
	if err != nil {
		return nil, err
	}
	res, err := newResource(cfg)
	if err != nil {
		return nil, err
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	// Without its own handler the SDK writes every failed export to the standard log every few
	// seconds while the collector is down. Here: a WARN at most once a minute.
	otel.SetErrorHandler(newErrorHandler(log, time.Minute))
	if traces {
		var exp sdktrace.SpanExporter
		if traceProto == protoHTTP {
			exp, err = otlptracehttp.New(ctx)
		} else {
			exp, err = otlptracegrpc.New(ctx)
		}
		if err != nil {
			return nil, err
		}
		tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
		// ADK spans are not recorded: the agent describes model requests and tools (genai.go).
		p.Traces = WithoutADKSpans(tp)
		otel.SetTracerProvider(p.Traces)
		otel.SetTextMapPropagator(propagation.TraceContext{})
		p.shutdown = append(p.shutdown, tp.Shutdown)
	}
	if logs {
		var exp sdklog.Exporter
		if logProto == protoHTTP {
			exp, err = otlploghttp.New(ctx)
		} else {
			exp, err = otlploggrpc.New(ctx)
		}
		if err != nil {
			_ = p.Shutdown(ctx)
			return nil, err
		}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)), sdklog.WithResource(res))
		p.Logs = WithoutADKLogs(lp)
		global.SetLoggerProvider(p.Logs)
		p.shutdown = append(p.shutdown, lp.Shutdown)
	}
	p.Enabled = true
	p.TracesOn, p.LogsOn = traces, logs
	return p, nil
}

const (
	protoGRPC = "grpc"
	protoHTTP = "http/protobuf"
)

// signalOn reports whether the signal has an address: the shared OTEL_EXPORTER_OTLP_ENDPOINT or
// its own. When only one signal has its own, the other is off instead of sending to the SDK's
// default localhost:4317.
func signalOn(signal string) bool {
	return strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) != "" ||
		strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_"+signal+"_ENDPOINT")) != ""
}

// protocol reads OTEL_EXPORTER_OTLP_<SIGNAL>_PROTOCOL, then OTEL_EXPORTER_OTLP_PROTOCOL. The
// default is gRPC, not the specification's http/protobuf: the hub always sent gRPC to :4317, and
// deployed hubs must not silently switch to another port.
func protocol(signal string) (string, error) {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_" + signal + "_PROTOCOL", "OTEL_EXPORTER_OTLP_PROTOCOL"} {
		switch v := strings.TrimSpace(os.Getenv(key)); v {
		case "":
			continue
		case protoGRPC, protoHTTP:
			return v, nil
		default:
			return "", fmt.Errorf("%s=%q: want grpc or http/protobuf", key, v)
		}
	}
	return protoGRPC, nil
}

// errorHandler sends SDK errors (export failed, queue full) to the hub log: the first one right
// away, the following ones as one line with the number skipped, at most once per every.
type errorHandler struct {
	log   *slog.Logger
	every time.Duration
	now   func() time.Time

	mu         sync.Mutex
	last       time.Time
	suppressed int
}

func newErrorHandler(log *slog.Logger, every time.Duration) *errorHandler {
	return &errorHandler{log: log, every: every, now: time.Now}
}

func (h *errorHandler) Handle(err error) {
	h.mu.Lock()
	now := h.now()
	if !h.last.IsZero() && now.Sub(h.last) < h.every {
		h.suppressed++
		h.mu.Unlock()
		return
	}
	suppressed := h.suppressed
	h.last, h.suppressed = now, 0
	h.mu.Unlock()
	h.log.Warn("OTLP export failed (the hub keeps working; is the collector reachable?)",
		"err", err, "suppressed", suppressed)
}

// newResource sets service.name (OTEL_SERVICE_NAME wins) and service.version; the rest comes from
// OTEL_RESOURCE_ATTRIBUTES and the SDK.
func newResource(cfg Config) (*resource.Resource, error) {
	attrs := []attribute.KeyValue{attribute.String("service.version", cfg.Version)}
	if os.Getenv("OTEL_SERVICE_NAME") == "" {
		attrs = append(attrs, attribute.String("service.name", cfg.Service))
	}
	return resource.Merge(resource.Default(), resource.NewSchemaless(attrs...))
}

// NewLogHandler is a slog wrapper: a record made with the ctx of a live span gets trace_id and
// span_id. The turn logger is called with the turn ctx (InfoContext), everything else as before.
func NewLogHandler(inner slog.Handler) slog.Handler { return traceHandler{inner} }

type traceHandler struct{ inner slog.Handler }

func (h traceHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

func (h traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.inner.Handle(ctx, r)
}

func (h traceHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return traceHandler{h.inner.WithAttrs(a)}
}
func (h traceHandler) WithGroup(n string) slog.Handler { return traceHandler{h.inner.WithGroup(n)} }
