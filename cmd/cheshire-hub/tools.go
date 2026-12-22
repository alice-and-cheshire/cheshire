package main

// tools.go — the hub agent's tools. A file of the MCP branch (docs/architecture.md §5, §8).
//
// Everything that addresses the turn's station or the hub's state stays in process as ADK tools:
// timers, alarms, volume, display, intercom, do-not-disturb, memory, Spotify, aliases and
// home_control, web search (from agent.ConfigFrom). The rest are MCP servers of the registry
// (internal/mcpclient): the built-in in-memory calculator (internal/mcpserver), Home Assistant over
// its /api/mcp (devices and to-do lists), CHESHIRE_MCP_SERVERS and the ones added in the UI
// (weather, exchange rates, transport and the rest, docs/mcp.md).

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/agent/hometools"
	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"
	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/mcpclient"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/mcpserver"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/store/admin"
	"github.com/alice-and-cheshire/cheshire/internal/turnmeta"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/tool"
)

// toolDeps — what the tools are built from.
type toolDeps struct {
	settings settings.Source
	cfg      hub.Config
	// deps — the hub's dependencies: the same home time zone and metrics for the tools.
	deps hub.Deps
	// home — the HA client (the same as the prompt's); nil if HASS_TOKEN is not set.
	home *hass.Client
	// describe — an entity's name and room from the HA snapshot (inventory.Describe): home_control
	// names the rooms and the lamps it could not switch.
	describe func(entityID string) (name, area string)
	// router — the tool target: the turn's station and the hub's tool ports (hub.NewTurnRouter);
	// the hub, built after the agent, takes the stations from it.
	router *hub.TurnRouter
	// extra — tools built earlier (Spotify).
	extra []tool.Tool
	// reports — the port of report_problem (internal/hub/reporting); nil answers «хаб недоступен».
	reports hubtools.Reports
	// mcpStore — MCP servers added in the UI (the store, docs/architecture.md §4); nil means the
	// registry is only the built-in ones and CHESHIRE_MCP_SERVERS, read-only in the UI.
	mcpStore mcpreg.Store
}

// toolWiring — what the tools need from main after the build.
type toolWiring struct {
	// Routes — its own routes (the MCP server registry in the UI); nil if none.
	Routes routes
	// Close — stops the clients and server processes.
	Close func(context.Context) error
	// Reload — rebuilds the MCP registry from current settings: the Home Assistant entry after an
	// edit of HASS_URL or HASS_TOKEN on the integrations page (integrationsHook).
	Reload func(context.Context) error
}

// wireTools adds the hub agent's tools and toolsets to acfg.
func wireTools(ctx context.Context, log *slog.Logger, d toolDeps, acfg *agent.Config) (toolWiring, error) {
	// The home time zone: the tools name and understand time in it (the hub's pod lives in UTC);
	// without it, the process's zone.
	home := d.deps.Location
	if home == nil {
		home = time.Local
	}
	// Tools the hub executes: intercom, do-not-disturb, sleep timer, noise, memory, complaints (internal/hub/hubtools).
	ports := d.router.HubTools()
	ports.Reports = d.reports
	own, err := hubtools.Tools(ports, home)
	if err != nil {
		log.Warn("hub tools unavailable", "err", err)
	}
	tools, toolsets := agentTools(log, d.router, d.home, d.describe, home, append(d.extra, own...)...)
	acfg.Tools = append(acfg.Tools, tools...)
	// Memory about a person goes to the journal and the log without text (agent/privacy.go).
	acfg.PrivateTools = append(acfg.PrivateTools, hubtools.PrivateTools...)
	acfg.MemoryTool = hubtools.MemoryTool
	acfg.Toolsets = append(acfg.Toolsets, toolsets...)
	// Automations and scripts by voice: only with HA, offered while CHESHIRE_HA_AUTOMATIONS is on.
	if ts, err := haAutomations(log, d); err != nil {
		log.Warn("agent tool unavailable", "tool", "ha_automation", "err", err)
	} else if d.home != nil {
		acfg.Toolsets = append(acfg.Toolsets, ts)
	}

	src, err := mcpSources(d)
	if err != nil {
		return toolWiring{}, err
	}
	src.Refresh = homeRefresh(d.settings, src.Builtin)
	deps := mcpserver.Deps{
		Log:     log,
		Now:     func() time.Time { return time.Now().In(home) },
		Version: d.cfg.Version,
	}
	reserved, err := reservedNames(acfg)
	if err != nil {
		return toolWiring{}, err
	}
	m := mcpclient.New(mcpclient.Options{
		Log:         log,
		Builtin:     func(name string) (*mcp.Server, error) { return mcpserver.New(name, deps) },
		TurnMeta:    turnMeta(d.router, d.deps.Location),
		SpanContext: agent.ToolSpanContext,
		Reserved:    reserved,
		Filter:      homeAssistantFilter,
		Meter:       d.deps.Metrics.Meter(mcpclient.TracerName),
		Version:     d.cfg.Version,
	})
	merged, shadowed, err := src.Load(ctx)
	if err != nil {
		// The store did not answer: the built-in ones and the environment still work.
		log.Warn("MCP servers from the store unavailable", "err", err)
	}
	m.Apply(merged, shadowed)
	acfg.Toolsets = append(acfg.Toolsets, m.Toolset())
	acfg.PrivateTools = append(acfg.PrivateTools, m.PrivateTools()...)
	// The prompt names the home city; weather, rates and the rest come from external servers, if connected.
	acfg.Instruction = agent.HomeInstruction(d.cfg.HomeCity)
	logRegistry(log, merged)

	api := mcpclient.NewAPI(m, src, log)
	return toolWiring{
		Routes: func(mux *http.ServeMux, protect func(http.Handler) http.Handler) {
			mux.Handle("/ui/api/mcp/", protect(httpjson.Guard(auth.Require(auth.RoleAdmin, api))))
		},
		Close:  m.Close,
		Reload: func(ctx context.Context) error { return mcpclient.Reload(ctx, m, src) },
	}, nil
}

// currentSettings — a source that can return the current settings (the environment over the
// database now, not at start): stateSource, providers.SettingsReader.
type currentSettings interface {
	CurrentSettings(ctx context.Context) (settings.Source, error)
}

// homeRefresh — the built-in registry entries for Sources.Refresh: the Home Assistant entry from
// the current HASS_URL and HASS_TOKEN, the rest as at start (their dependencies — the HA client,
// weather, coordinates — are built at start, and a server switched on without them would not work
// until a restart). nil means the settings are start-only.
func homeRefresh(src settings.Source, start []mcpreg.Server) func(context.Context) ([]mcpreg.Server, error) {
	cur, ok := src.(currentSettings)
	if !ok {
		return nil
	}
	return func(ctx context.Context) ([]mcpreg.Server, error) {
		now, err := cur.CurrentSettings(ctx)
		if err != nil {
			return nil, err
		}
		fresh, err := mcpserver.Registrations(now)
		if err != nil {
			return nil, err
		}
		return withHome(start, fresh), nil
	}
}

// withHome — the built-in entries from start, but the Home Assistant entry from fresh (or none if
// the token was removed).
func withHome(start, fresh []mcpreg.Server) []mcpreg.Server {
	var out []mcpreg.Server
	for _, s := range fresh {
		if s.ID == mcpserver.HomeAssistantID {
			out = append(out, s)
		}
	}
	for _, s := range start {
		if s.ID != mcpserver.HomeAssistantID {
			out = append(out, s)
		}
	}
	return out
}

// integrationsHook — what the integrations page applies without a restart: an edit of HASS_URL or
// HASS_TOKEN reconnects the Home Assistant MCP server. The rest (devices in the prompt,
// home_control, MQTT, Spotify) is built at start and waits for a restart.
func integrationsHook(reload func(context.Context) error) admin.IntegrationsHook {
	return func(ctx context.Context, changed []string) ([]string, error) {
		if !slices.ContainsFunc(changed, func(k string) bool { return k == settings.HassURL || k == settings.HassToken }) {
			return nil, nil
		}
		if err := reload(ctx); err != nil {
			return nil, err
		}
		return []string{mcpserver.HomeAssistantID}, nil
	}
}

// mcpSources — where the registry comes from: built-in ones by settings, CHESHIRE_MCP_SERVERS, the store.
func mcpSources(d toolDeps) (mcpclient.Sources, error) {
	builtin, err := mcpserver.Registrations(d.settings)
	if err != nil {
		return mcpclient.Sources{}, err
	}
	env, err := mcpreg.ParseList(settings.Raw(d.settings, "CHESHIRE_MCP_SERVERS"), mcpreg.OriginEnv)
	if err != nil {
		return mcpclient.Sources{}, err
	}
	stdio, err := settings.Bool(d.settings, "CHESHIRE_MCP_UI_STDIO", false)
	if err != nil {
		return mcpclient.Sources{}, err
	}
	var names []string
	for _, b := range mcpserver.List() {
		names = append(names, b.Name)
	}
	// Tool switches live where the UI entries do: the store can do both.
	switches, _ := d.mcpStore.(mcpreg.ToolSwitches)
	return mcpclient.Sources{
		Builtin: builtin, Env: env, Store: d.mcpStore, ToolsOff: switches, Builtins: names, AllowStdio: stdio,
		EnableKey: func(name string) string { key, _ := mcpserver.EnableKey(name); return key },
	}, nil
}

// homeAssistantFilter — the agent does not see the Assist satellite tools of the HA MCP server,
// as before, when the hub took HA as a toolset from agent.ConfigFrom.
func homeAssistantFilter(s mcpreg.Server, tool string) bool {
	if s.ID == mcpserver.HomeAssistantID && s.Origin == mcpreg.OriginBuiltin {
		return agent.HomeTool(tool)
	}
	return true
}

// haAutomations — ha_automation (hometools/automation.go): offered only while CHESHIRE_HA_AUTOMATIONS
// is on, read on every turn. Whether the home has voice profiles is read from their store when a
// draft is made: an unknown voice may not write automations then.
func haAutomations(log *slog.Logger, d toolDeps) (tool.Toolset, error) {
	meta := turnMeta(d.router, d.deps.Location)
	return (&hometools.Automations{Home: d.home, Known: d.router.KnownDevice, Profiles: d.deps.People.OrFiles(d.cfg.VoiceDir, log).HasVoices,
		Enabled: func() bool { on, _ := settings.Bool(d.settings, settings.HAAutomations, false); return on },
		Turn: func(ctx context.Context) (string, string, bool) {
			m := meta(ctx)
			return m.DeviceID, m.PersonID, m.Child
		}}).Toolset()
}

// reservedNames — names the hub executes itself: an MCP server cannot override them (otherwise
// ADK would fail the turn because of two tools with the same name).
func reservedNames(acfg *agent.Config) ([]string, error) {
	var names []string
	for _, t := range acfg.Tools {
		names = append(names, t.Name())
	}
	// The display is a toolset that offers its tools only to a speaker with a screen: the names
	// are taken from the tools themselves.
	text, err := (&stationtools.Display{}).Tool()
	if err != nil {
		return nil, err
	}
	draw, err := (&stationtools.Drawing{}).Tool()
	if err != nil {
		return nil, err
	}
	names = append(names, text.Name(), draw.Name())
	slices.Sort(names)
	return slices.Compact(names), nil
}

func logRegistry(log *slog.Logger, registry []mcpreg.Server) {
	var on, off []string
	for _, s := range registry {
		if s.Enabled {
			on = append(on, s.ID)
		} else {
			off = append(off, s.ID)
		}
	}
	log.Info("MCP servers", "enabled", on, "disabled", off)
}

// agentTools — the hub agent's tools that it executes itself. Every callback for the turn's
// station is a method of tt, built before the agent (hub.NewTurnRouter): a forgotten assignment no
// longer yields a tool that silently does nothing. home nil means no HA (no HASS_TOKEN): aliases
// and home_control are not registered. loc — the home time zone: the model names schedule times in it.
func agentTools(log *slog.Logger, tt *hub.TurnRouter, home *hass.Client, describe func(string) (string, string), loc *time.Location, extra ...tool.Tool) ([]tool.Tool, []tool.Toolset) {
	var tools []tool.Tool
	var toolsets []tool.Toolset
	add := func(name string, t tool.Tool, err error) {
		if err != nil {
			log.Warn("agent tool unavailable", "tool", name, "err", err)
			return
		}
		tools = append(tools, t)
	}

	// The station display: offered to the model only where there is one (Request.Display).
	if ts, err := stationtools.DisplayToolset(&stationtools.Display{Send: tt.Display}, &stationtools.Drawing{Send: tt.Draw}); err == nil {
		toolsets = append(toolsets, ts)
	} else {
		log.Warn("agent tool unavailable", "tool", "display", "err", err)
	}
	// Timer, stopwatch, alarm, reminders: commands to the turn's station, lists from the schedule
	// mirror (timers.go; ringing also by TimerFired), stop and snooze of a ringing one go through
	// AlarmControl (alarms.go); the hub announces the firings itself.
	// People — whose they are: the hub remembers what a recognised voice set for that person (owners.go).
	people := stationtools.People{Owners: tt.ScheduleOwners, Speaker: tt.TurnSpeaker}
	t, err := (&stationtools.TimerCommander{Send: tt.Command, List: tt.Timers, Control: tt.AlarmControl, People: people, Location: loc}).Tool()
	add("timer", t, err)
	t, err = (&stationtools.StopwatchCommander{Send: tt.Command}).Tool()
	add("stopwatch", t, err)
	t, err = (&stationtools.AlarmCommander{Send: tt.Command, List: tt.Timers, Control: tt.AlarmControl, People: people, Location: loc}).Tool()
	add("alarm", t, err)
	t, err = (&stationtools.ReminderCommander{Send: tt.Command, List: tt.Timers, People: people, Location: loc}).Tool()
	add("reminder", t, err)
	// Volume of the turn's speaker: the speaker shows the level, HA learns it from an event.
	t, err = (&stationtools.VolumeCommander{Send: tt.Command}).Tool()
	add("volume", t, err)

	if home != nil {
		// Aliases («назови торшер ночником») and lights by entity_id from the prompt's device list:
		// after a change the list is refreshed at once, the next turn already sees the new name.
		t, err = (&hometools.AliasCommander{Home: home, Known: tt.KnownDevice, Refresh: tt.RefreshInventory}).Tool()
		add("device_alias", t, err)
		t, err = (&hometools.Control{Home: home, Known: tt.KnownDevice, Refresh: tt.RefreshInventory, Describe: describe}).Tool()
		add("home_control", t, err)
	}
	return append(tools, extra...), toolsets
}

// turnMeta — the turn of ctx (for the MCP client, internal/turnmeta): the turn's station and person
// from the tool router, the home time zone; empty outside a turn. The person is only one recognised by voice.
func turnMeta(tt *hub.TurnRouter, loc *time.Location) func(context.Context) turnmeta.Turn {
	return func(ctx context.Context) turnmeta.Turn {
		id, name, child := tt.TurnPerson(ctx)
		return turnMetaOf(tt.TurnStation(ctx), id, name, child, loc)
	}
}

// turnMetaOf — the turn context of station st (nil — outside a turn) and person personID.
func turnMetaOf(st *stations.Station, personID, person string, child bool, loc *time.Location) turnmeta.Turn {
	var t turnmeta.Turn
	if st != nil {
		t.DeviceID, t.Station, t.Room = st.DeviceID, st.DisplayName(), st.Room
	}
	t.PersonID, t.Person, t.Child = personID, person, child
	if t.Empty() {
		return t
	}
	if loc != nil {
		t.TimeZone = loc.String()
	}
	// Voice, prompt and recognition are Russian only for now.
	t.Language = "ru"
	return t
}
