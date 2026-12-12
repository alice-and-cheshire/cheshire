// cheshire-hub — the server side: station sessions, the turn
// (STT speaches → agent → TTS qwen3-tts-ru), Announce for HA.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	// Time zone tables are embedded: the image has no zoneinfo, and the alarm tools
	// compute time in the home's zone (HOME_TIMEZONE).
	_ "time/tzdata"

	hubv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/hub/v1/hubv1connect"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/hub/stationsui"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
	"github.com/alice-and-cheshire/cheshire/internal/tracing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"golang.org/x/net/http2/h2c"
)

// version — the image version (-ldflags "-X main.version=…"); CHESHIRE_HUB_VERSION takes precedence.
var version = "dev"

func main() {
	// cheshire-hub user …, import … and settings … — subcommands against the same database (usercmd.go).
	if handled, code := subcommand(os.Args[1:]); handled {
		os.Exit(code)
	}
	// The build order and the points where storage, providers and integrations plug in:
	// docs/architecture.md §8: state.go (STORE), providers.go (PROVIDERS), tools.go (MCP).
	boot := settings.BootstrapFrom(settings.Env)
	if boot.Version == "" {
		boot.Version = version
	}
	level := logging.ParseLevel(boot.LogLevel)
	// Log lines with a turn's ctx carry trace_id/span_id (internal/tracing).
	log := slog.New(tracing.NewLogHandler(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Hub state and UI login: for now the environment, files on the volume and an open UI.
	st, err := openState(ctx, log, boot)
	if err != nil {
		log.Error("failed to open hub state", "err", err)
		os.Exit(1)
	}
	defer shutdown(log, "state", st.Close)

	cfg, err := hub.ConfigFrom(st.Settings, hubChecks...)
	if err != nil {
		log.Error("bad hub configuration", "err", err)
		os.Exit(2)
	}
	if cfg.Version == "" {
		cfg.Version = boot.Version
	}
	// Turn texts in the trace (Langfuse): the standard GenAI variable, off by default.
	cfg.TraceContent = tracing.CaptureContent()
	log.Info("cheshire-hub starting", "version", cfg.Version,
		"log_level", logging.ParseLevel(settings.Raw(st.Settings, "CHESHIRE_LOG_LEVEL")).String())

	// Turn traces and journal records go to OTLP, only if OTEL_EXPORTER_OTLP_ENDPOINT is set.
	otel, err := tracing.Setup(ctx, tracing.Config{Service: "cheshire-hub", Version: cfg.Version, Log: log})
	if err != nil {
		log.Error("failed to initialize OTLP export", "err", err)
		os.Exit(1)
	}
	defer shutdown(log, "otlp", otel.Shutdown)
	log.Info("OTLP export", "enabled", otel.Enabled, "traces", otel.TracesOn, "turn_journal", otel.LogsOn)

	metrics, err := telemetry.New("cheshire-hub")
	if err != nil {
		log.Error("failed to initialize OTel metrics", "err", err)
		os.Exit(1)
	}
	defer shutdown(log, "metrics", metrics.Shutdown)

	b, berr := buildHub(ctx, log, &cfg, st, metrics, otel)
	if berr != nil {
		log.Error(berr.msg, "err", berr.err)
		os.Exit(berr.code)
	}
	defer shutdown(log, "tools", b.tw.Close)
	h := b.h
	go st.turns.RunRetention(ctx, cfg.TurnRetention, time.Hour, func(n int64, err error) {
		if err != nil {
			log.Warn("turn journal cleanup failed", "err", err)
			return
		}
		log.Info("turn journal cleanup", "deleted", n, "retention", cfg.TurnRetention.String())
	})
	startSpotify(ctx, log, b.spotAuth, b.spot, musicStations{reg: st.stations, hub: h, router: b.router})

	mux := hubMux(log, st, b, metrics)

	srv := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: h2c.NewHandler(hub.WithStreamControl(mux), hub.NewHTTP2Server()),
	}
	go func() {
		log.Info("hub listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http", "err", err)
			os.Exit(1)
		}
	}()

	// Everything that goes over the network starts after the hub listens: stations connect at once,
	// and HA, MinIO and the broker catch up in the background (before, 15 s of the manifest and an
	// endless MQTT Wait kept the port closed, and stations piled up reconnects).
	b.inv.Start(ctx)
	h.StartMQTT(ctx, cfg.MQTT)
	if b.home != nil {
		h.StartHADevices(ctx, b.home)
	}
	b.upd.Start(ctx, cfg.ManifestURL, h.UpdateSessions)
	h.StartSelfTest(ctx, cfg.SelfTestEvery)
	b.silence.Start(ctx)

	<-ctx.Done()
	// Station sessions are outside Shutdown's view (h2c takes them over) and will not close:
	// we do not wait for them, stations reconnect to the new pod.
	shutdown(log, "http", srv.Shutdown)
}

// hubMux — the hub's routes: station and hub services (connect), /metrics, the UI with music,
// Spotify login and the routes of storage, providers and the MCP registry.
func hubMux(log *slog.Logger, st *state, b *hubBuild, metrics *telemetry.Metrics) *http.ServeMux {
	h, spot := b.h, b.spot
	server := connect.NewServer()
	stationv1connect.RegisterStationServiceHandler(server, h)
	hubv1connect.RegisterHubServiceHandler(server, st.guardHub(hub.NewService(h)))

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithGRPC(), hub.StationReadLimit())
	mux.Handle("/metrics", metrics.Handler())
	ui := h.UI()
	if spot != nil {
		ui.Music = spotifyStatus{spot}
	}
	mux.Handle("/", st.Protect(uiapi.Handler(log, metrics, ui)))
	// Problem reports read the turn journal, station logs, versions and names through the UI's ports.
	b.reports.Attach(ui.Read, ui.Voices)
	b.reports.Mount(mux, st.Protect)
	b.spotAuth.Mount(mux)
	spot.MountUI(mux, st.Protect, httpjson.Guard)
	// Station registry: any token change drops a session that came in with the old one.
	stationsui.New(log, st.stations, st.pairs, stationsui.NewSessions(func(id string) stationsui.Link { return h.Link(id) })).
		Mount(mux, st.Protect, httpjson.Guard)
	for _, mount := range []routes{st.Routes, b.prov.Routes, b.tw.Routes} {
		if mount != nil {
			mount(mux, st.Protect)
		}
	}
	return mux
}

// routes — routes a subsystem mounts on the hub's mux; protect — the UI login
// (state.Protect), wrapping everything that is not for stations and not /metrics.
type routes func(mux *http.ServeMux, protect func(http.Handler) http.Handler)

// shutdown — a stop with a ceiling: the pod must not hang in Terminating because of the exporter.
func shutdown(log *slog.Logger, what string, fn func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := fn(ctx); err != nil {
		log.Warn("shutdown", "what", what, "err", err)
	}
}
