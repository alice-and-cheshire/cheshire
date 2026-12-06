package main

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/mcpserver"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// fakeHA — Home Assistant with /api/mcp: GetLiveContext, HassTurnOn and HassStartTimer (which the
// agent must not see). Remembers what was turned on.
type fakeHA struct {
	mu     sync.Mutex
	turned []string
}

type haArgs struct {
	Name string `json:"name,omitempty"`
}

func (f *fakeHA) server() *httptest.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "home-assistant", Version: "test"}, nil)
	s.AddTool(&mcp.Tool{Name: "GetLiveContext", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"live":"ok"}`}}}, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "HassTurnOn"}, func(_ context.Context, _ *mcp.CallToolRequest, a haArgs) (*mcp.CallToolResult, any, error) {
		f.mu.Lock()
		f.turned = append(f.turned, a.Name)
		f.mu.Unlock()
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"success":true}`}}}, nil, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "HassStartTimer"}, func(context.Context, *mcp.CallToolRequest, haArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{}, nil, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true})
	mux := http.NewServeMux()
	mux.Handle("/api/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ha-token" {
			http.Error(w, "401", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet {
			// As in HA: no GET stream.
			http.Error(w, "no SSE", http.StatusMethodNotAllowed)
			return
		}
		h.ServeHTTP(w, r)
	}))
	return httptest.NewServer(mux)
}

func (f *fakeHA) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.turned)
}

// scripted — a model that calls the given tools on the first request and says «Готово» to the
// tool responses. Remembers which tools it was offered.
type scripted struct {
	mu      sync.Mutex
	calls   []*genai.FunctionCall
	offered [][]string
}

func (s *scripted) Name() string { return "scripted" }

func (s *scripted) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	var names []string
	for name := range req.Tools {
		names = append(names, name)
	}
	slices.Sort(names)
	s.mu.Lock()
	s.offered = append(s.offered, names)
	s.mu.Unlock()
	last := req.Contents[len(req.Contents)-1]
	answered := slices.ContainsFunc(last.Parts, func(p *genai.Part) bool { return p.FunctionResponse != nil })
	return func(yield func(*model.LLMResponse, error) bool) {
		if answered {
			yield(&model.LLMResponse{Content: genai.NewContentFromText("Готово.", genai.RoleModel), TurnComplete: true}, nil)
			return
		}
		content := &genai.Content{Role: genai.RoleModel}
		for _, fc := range s.calls {
			content.Parts = append(content.Parts, &genai.Part{FunctionCall: fc})
		}
		yield(&model.LLMResponse{Content: content, TurnComplete: true}, nil)
	}
}

func (s *scripted) lastOffered() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offered[len(s.offered)-1]
}

// The hub builds all the tools: its own in process, the built-in calculator and HA over MCP. The
// model sees the same names as before the registry, child mode closes home security on HA's tools,
// and the turn journal records MCP calls the same way as its own.
func TestWireToolsEndToEnd(t *testing.T) {
	ha := &fakeHA{}
	haSrv := ha.server()
	defer haSrv.Close()
	src := settings.Map{"ANTHROPIC_API_KEY": "test", "HASS_URL": haSrv.URL, "HASS_TOKEN": "ha-token",
		"CHESHIRE_BERLIN_TRANSPORT": "true", "WEATHER_CITY": "Берлин"} // the switch of a removed server switches nothing on
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	acfg, err := agent.ConfigFrom(log, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(acfg.Toolsets) != 0 {
		t.Fatalf("ConfigFrom builds toolsets: %d (HA comes from the MCP registry)", len(acfg.Toolsets))
	}
	hubSrc := settings.Layered(src, settings.Map{"SPEACHES_URL": "http://stt.example.lan", "TTS_URL": "ws://tts.example.lan",
		"CHESHIRE_STATIONS": "STATION-1:Кухня:kitchen:tok"})
	cfg, err := hub.ConfigFrom(hubSrc)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := stations.ParseRegistry(settings.Raw(hubSrc, "CHESHIRE_STATIONS"))
	if err != nil {
		t.Fatal(err)
	}
	prov, err := openProviders(context.Background(), log, hubSrc)
	if err != nil {
		t.Fatal(err)
	}
	deps := hub.Deps{Stations: reg, Location: time.UTC}
	prov.hubConfig(&cfg, &deps)
	cfg.VoiceDir, cfg.PhraseDir = t.TempDir(), t.TempDir()
	deps.Quiet = quietOf(log, cfg, deps).build
	router := hub.NewTurnRouter(log, cfg, deps)
	deps.Router = router

	m := &scripted{}
	acfg.Model, acfg.Location = m, time.UTC
	tw, err := wireTools(context.Background(), log, toolDeps{settings: src, cfg: cfg, deps: deps, home: acfg.Home, router: router}, &acfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tw.Close(context.Background()) }()
	if acfg.Instruction == nil || !strings.Contains(acfg.Instruction(time.Now(), ""), "Берлин") {
		t.Fatal("the prompt names the home city")
	}
	// MCP servers come up in the background, each on its own: wait for all the needed ones by name,
	// not by count (otherwise a turn could start before HA registered its tools).
	mcpTools := acfg.Toolsets[len(acfg.Toolsets)-1]
	fromMCP := []string{"calc", "HassTurnOn", "GetLiveContext"}
	deadline := time.Now().Add(10 * time.Second)
	for {
		tools, _ := mcpTools.Tools(nil)
		var names []string
		for _, tool := range tools {
			names = append(names, tool.Name())
		}
		if !slices.ContainsFunc(fromMCP, func(n string) bool { return !slices.Contains(names, n) }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("MCP tools: %v, want all of %v", names, fromMCP)
		}
		time.Sleep(10 * time.Millisecond)
	}
	ag, err := agent.New(acfg)
	if err != nil {
		t.Fatal(err)
	}
	// As in main: the hub comes after the agent; it gets the agent and takes the stations from the tool target.
	deps.Agent = ag
	hub.New(log, cfg, deps)

	m.calls = []*genai.FunctionCall{
		{ID: "c1", Name: "calc", Args: map[string]any{"action": "eval", "expr": "2+2"}},
		{ID: "c2", Name: "HassTurnOn", Args: map[string]any{"name": "Торшер"}},
	}
	resp, err := ag.Run(context.Background(), agent.Request{ConversationID: "kitchen", Text: "сколько будет два плюс два и включи торшер"},
		func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	offered := m.lastOffered()
	for _, want := range []string{"calc", "HassTurnOn", "GetLiveContext",
		"timer", "alarm", "volume", "home_control", "device_alias"} {
		if !slices.Contains(offered, want) {
			t.Errorf("model was not offered %s: %v", want, offered)
		}
	}
	// Weather, rates, to-do lists, transport, events and jokes are external servers (docs/mcp.md).
	for _, never := range []string{"HassStartTimer", "get_weather", "currency", "todo", "transport", "berlin_events", "anekdot"} {
		if slices.Contains(offered, never) {
			t.Errorf("model was offered %s", never)
		}
	}
	if len(resp.Calls) != 2 || resp.Calls[0].Name != "calc" || !strings.Contains(resp.Calls[0].Result, `"text":"4"`) ||
		resp.Calls[1].Name != "HassTurnOn" || !strings.Contains(resp.Calls[1].Result, "success") {
		t.Fatalf("journal: %+v", resp.Calls)
	}
	if got := ha.calls(); !slices.Equal(got, []string{"Торшер"}) {
		t.Fatalf("HA calls %v", got)
	}

	// A child's turn: home security does not go to HA, the model reads the refusal.
	m.calls = []*genai.FunctionCall{{ID: "c3", Name: "HassTurnOn", Args: map[string]any{"name": "lock.front_door"}}}
	resp, err = ag.Run(context.Background(), agent.Request{ConversationID: "kids", Text: "открой замок", Child: true},
		func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := ha.calls(); len(got) != 1 || len(resp.Calls) != 1 || resp.Calls[0].Error == "" {
		t.Fatalf("child guard: HA %v, calls %+v", got, resp.Calls)
	}

	// The registry is in the UI, for admins, JSON POST only.
	mux := http.NewServeMux()
	tw.Routes(mux, func(next http.Handler) http.Handler { return next })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui/api/mcp/servers", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a user: %d", rec.Code)
	}
	mux = http.NewServeMux()
	tw.Routes(mux, auth.Open)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui/api/mcp/servers", nil))
	var list struct {
		Servers []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != 200 || len(list.Servers) != 2 ||
		list.Servers[0].ID != "home-assistant" || list.Servers[0].State != "ready" || strings.Contains(rec.Body.String(), "ha-token") {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ui/api/mcp/servers/delete", strings.NewReader(`{"id":"x"}`)))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form POST passed the guard: %d", rec.Code)
	}
}

// fakeCurrent — a source with "current" settings that differ from the start ones.
type fakeCurrent struct {
	settings.Source
	now settings.Map
}

func (f fakeCurrent) CurrentSettings(context.Context) (settings.Source, error) { return f.now, nil }

// An edit of HASS_* on the integrations page: the HA registry entry follows the current settings,
// the other built-in ones stay as at start; other keys do not touch the registry.
func TestHomeRefreshAndHook(t *testing.T) {
	start := settings.Map{"HASS_URL": "http://ha.example.lan:8123", "HASS_TOKEN": "old"}
	startRegs, err := mcpserver.Registrations(start)
	if err != nil {
		t.Fatal(err)
	}
	if homeRefresh(start, startRegs) != nil {
		t.Fatal("refresh without current settings")
	}
	src := fakeCurrent{Source: start, now: settings.Map{"HASS_URL": "http://ha2.example.lan:8123", "HASS_TOKEN": "new",
		"CHESHIRE_MCP_CALC": "false"}}
	fresh, err := homeRefresh(src, startRegs)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ha *mcpreg.Server
	for i, s := range fresh {
		if s.ID == mcpserver.HomeAssistantID {
			ha = &fresh[i]
		}
		if s.ID == "calc" && !s.Enabled {
			t.Fatal("a built-in server switched without a restart")
		}
	}
	if ha == nil || ha.URL != "http://ha2.example.lan:8123/api/mcp" || ha.Headers["Authorization"] != "Bearer new" || len(fresh) != len(startRegs) {
		t.Fatalf("HA: %+v", ha)
	}
	// Token removed: no HA entry.
	src.now = settings.Map{}
	fresh, _ = homeRefresh(src, startRegs)(context.Background())
	for _, s := range fresh {
		if s.ID == mcpserver.HomeAssistantID {
			t.Fatal("HA without a token")
		}
	}

	calls := 0
	hook := integrationsHook(func(context.Context) error { calls++; return nil })
	if applied, err := hook(context.Background(), []string{"SPOTIFY_CLIENT_ID"}); err != nil || applied != nil || calls != 0 {
		t.Fatal(applied, err, calls)
	}
	if applied, err := hook(context.Background(), []string{"HASS_TOKEN"}); err != nil || len(applied) != 1 || calls != 1 {
		t.Fatal(applied, err, calls)
	}
}
