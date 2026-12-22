package main

// build.go — builds the hub from state: providers, HA, updates, music, quiet, the tool
// target, tools, the agent and the hub itself (docs/architecture.md §8). What main then
// starts and mounts on the mux comes back in hubBuild.

import (
	"context"
	"log/slog"

	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/hub/inventory"
	"github.com/alice-and-cheshire/cheshire/internal/hub/music"
	"github.com/alice-and-cheshire/cheshire/internal/hub/pairing"
	"github.com/alice-and-cheshire/cheshire/internal/hub/reporting"
	"github.com/alice-and-cheshire/cheshire/internal/hub/updates"
	"github.com/alice-and-cheshire/cheshire/internal/store/reportstore"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
	"github.com/alice-and-cheshire/cheshire/internal/tracing"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	otelglobal "go.opentelemetry.io/otel"
)

// hubBuild — the hub and what main starts after it and mounts on the mux.
type hubBuild struct {
	h        *hub.Hub
	router   *hub.TurnRouter
	prov     providerSet
	home     *hass.Client
	inv      *inventory.Inventory
	upd      *updates.Updates
	spotAuth *music.Auth
	spot     *music.Spotify
	silence  *stationQuiet
	tw       toolWiring
	reports  *reporting.Service
}

// buildError — the build failed: the log line, main's exit code and the cause.
type buildError struct {
	msg  string
	code int
	err  error
}

// buildHub — the hub from settings cfg (providers add their addresses and models to it) over
// state st. An error carries the exit code, as in main before; tools are not closed on it, as
// before (os.Exit does not run defers).
func buildHub(ctx context.Context, log *slog.Logger, cfg *hub.Config, st *state, metrics *telemetry.Metrics,
	otel *tracing.Providers) (*hubBuild, *buildError) {
	// Model, recognition and synthesis.
	prov, err := openProviders(ctx, log, st.Settings)
	if err != nil {
		return nil, &buildError{"providers not configured", 2, err}
	}
	// Hub dependencies (hub.Deps): storage, speech, metrics, turn journal; HA and music below.
	deps := hub.Deps{
		Stations: st.stations,
		People:   st.held.People(),
		Metrics:  metrics,
		// The turn journal goes to the hub's database (the UI reads it from there) and as an OTLP record to whoever collects it.
		TurnSink: turnlog.NewEmitter(otel.Logs),
		Turns:    st.turns,
		Recorder: st.turns,
	}
	prov.hubConfig(cfg, &deps)
	// Stations without a token are paired from the UI: a code on the clock and in the synthesised voice.
	deps.Pairing = pairing.New(log, st.pairs, deps.TTS, st.auth.TrustedProxies())

	acfg, err := agent.ConfigFrom(log, st.Settings)
	if err != nil {
		return nil, &buildError{"agent not configured", 2, err}
	}
	acfg.Model = prov.LLM
	acfg.TraceContent = cfg.TraceContent
	// One HA client for everything: prompt and tools.
	var home *hass.Client
	if ha, _ := hass.ConfigFrom(st.Settings); ha.Token != "" {
		home = acfg.Home
	}
	// Snapshot of HA devices for the prompt: it starts taking them after the hub listens (below).
	inv := inventory.New(home, log, inventory.Observer(otelglobal.Tracer(hub.TracerName), metrics.Ops().RecordInventoryRefresh))
	deps.Devices = inv
	// Update distribution: polling the manifest starts after the hub listens (below).
	upd := updates.New(log, metrics, otelglobal.Tracer(hub.TracerName))
	deps.Updates = upd
	deps.Location = acfg.Location
	// Music is built before the hub (the hub gets it in Deps); the hub hands it the stations after the build.
	spotAuth, spot := newSpotify(log, *cfg, st.held, st.auth.Admin, metrics)
	if spot != nil {
		deps.Music = spot
	}

	// Station quiet: the hub builds it over its sessions (quiet.go).
	silence := quietOf(log, *cfg, deps)
	deps.Quiet = silence.build

	// The agent's tool target comes before the agent and the hub, with stations, schedules, quiet,
	// speech and people from the same dependencies: tools are registered in the agent config,
	// hub.New gets the agent, and the hub takes the stations from the target (hub.TurnRouter).
	router := hub.NewTurnRouter(log, *cfg, deps)
	deps.Router = router
	spotTools := spotifyTools(log, spot)
	// Complaints by voice (report_problem) and from a turn page become GitHub issues of the project.
	rep := reporting.New(reporting.Deps{Log: log, Store: reportstore.New(st.store), Settings: st.Settings, LLM: prov.LLM,
		Stations: st.stations, Users: st.store, Devices: inv, Turn: router,
		TTS: prov.info.TTS.Provider + " " + prov.info.TTS.Model, Meter: metrics.Meter(reporting.TracerName),
		UserAgent: "cheshire-hub/" + cfg.Version})

	acfg.DoneSound = true // the speaker confirms a simple completed action with a sound
	acfg.Moods = true     // the model picks the ring colour for the reply
	acfg.Home = home
	// Where the home is (zone.home): «ближайший магазин» without asking for an address.
	acfg.HomePlace = inv.Home
	// Agent tools: speakers, hub, Spotify and integrations (tools.go).
	tw, err := wireTools(ctx, log, toolDeps{settings: st.Settings, cfg: *cfg, deps: deps, home: home, describe: inv.Describe, router: router, extra: spotTools, mcpStore: st.mcp, reports: rep}, &acfg)
	if err != nil {
		return nil, &buildError{"failed to wire agent tools", 2, err}
	}
	// Editing HASS_URL or HASS_TOKEN on the integrations page reconnects the HA MCP server right away.
	if st.admin != nil && tw.Reload != nil {
		st.admin.OnIntegrationsSaved(integrationsHook(tw.Reload))
	}
	ag, err := agent.New(acfg)
	if err != nil {
		return nil, &buildError{"failed to build agent", 2, err}
	}
	deps.Agent = ag

	h := hub.New(log, *cfg, deps)
	return &hubBuild{h: h, router: router, prov: prov, home: home, inv: inv, upd: upd, spotAuth: spotAuth, spot: spot,
		silence: silence, tw: tw, reports: rep}, nil
}
