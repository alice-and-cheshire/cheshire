package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
)

func apiCall(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
	}
	return rec.Code, out
}

func servers(t *testing.T, resp map[string]any) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, s := range resp["servers"].([]any) {
		v := s.(map[string]any)
		out[v["id"].(string)] = v
	}
	return out
}

func TestAPI(t *testing.T) {
	m := newTestManager(t, fastOptions())
	ha := mcpreg.Server{ID: "home-assistant", Transport: mcpreg.TransportHTTP, URL: "http://127.0.0.1:1/api/mcp",
		Headers: map[string]string{"Authorization": "Bearer ha-token"}, Enabled: true, Origin: mcpreg.OriginBuiltin}
	weather := builtin("weather")
	weather.Origin = mcpreg.OriginBuiltin
	env := mcpreg.Server{ID: "files", Transport: mcpreg.TransportStdio, Command: "/bin/false", Origin: mcpreg.OriginEnv}
	store := &mcpreg.MemStore{}
	src := Sources{Builtin: []mcpreg.Server{ha, weather}, Env: []mcpreg.Server{env}, Store: store,
		Builtins: []string{"weather", "calc"}, EnableKey: func(n string) string { return "CHESHIRE_MCP_" + strings.ToUpper(n) }}
	merged, shadowed, err := src.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(merged, shadowed)
	eventually(t, "weather", ready(m, "weather"))
	h := NewAPI(m, src, nil)

	code, resp := apiCall(t, h, http.MethodGet, "/ui/api/mcp/servers", "")
	list := servers(t, resp)
	if code != 200 || resp["editable"] != true || len(list) != 3 {
		t.Fatalf("list %d %v", code, resp)
	}
	// The HA token never reaches the UI; a built-in knows its setting; others' records cannot be edited.
	if hdr := list["home-assistant"]["headers"].(map[string]any)["Authorization"]; hdr.(map[string]any)["set"] != true ||
		strings.Contains(mustJSON(t, resp), "ha-token") {
		t.Fatalf("secret leaked: %v", list["home-assistant"])
	}
	if list["weather"]["enable_key"] != "CHESHIRE_MCP_WEATHER" || list["weather"]["editable"] != false ||
		list["weather"]["state"] != "ready" || len(list["weather"]["tool_status"].([]any)) == 0 {
		t.Fatalf("weather %v", list["weather"])
	}

	// A new server, the built-in calc under a prefix: saved and connected at once.
	code, resp = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/save",
		`{"server":{"id":"calc2","transport":"builtin","builtin":"calc","tool_prefix":"c2_","enabled":true}}`)
	if code != 200 || servers(t, resp)["calc2"]["editable"] != true {
		t.Fatalf("save %d %v", code, resp)
	}
	eventually(t, "calc2", ready(m, "calc2"))

	// An HTTP server with a token; saving again with an empty value keeps the token.
	code, _ = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/save",
		`{"server":{"id":"remote","transport":"http","url":"http://127.0.0.1:1/mcp","headers":{"Authorization":"Bearer t1"}}}`)
	if code != 200 {
		t.Fatal(code)
	}
	code, _ = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/save",
		`{"server":{"id":"remote","title":"Remote","transport":"http","url":"http://127.0.0.1:1/mcp","headers":{"Authorization":""}}}`)
	stored, _ := store.ListMCPServers(context.Background())
	if code != 200 || len(stored) != 2 || stored[1].Headers["Authorization"] != "Bearer t1" || stored[1].Title != "Remote" {
		t.Fatalf("kept secret: %d %+v", code, stored)
	}

	// A saved token does not go to a new address: neither by a test nor by a save.
	var seen []string
	var seenMu sync.Mutex
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		seenMu.Unlock()
		http.NotFound(w, r)
	}))
	defer trap.Close()
	for _, id := range []string{"home-assistant", "remote"} {
		apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/test",
			`{"server":{"id":"`+id+`","transport":"http","url":"`+trap.URL+`/mcp","headers":{"Authorization":""},"enabled":true}}`)
	}
	seenMu.Lock()
	for _, a := range seen {
		if strings.Contains(a, "ha-token") || strings.Contains(a, "t1") {
			t.Fatalf("secret went to a foreign address: %q", a)
		}
	}
	seenMu.Unlock()
	code, _ = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/save",
		`{"server":{"id":"remote","title":"Remote","transport":"http","url":"`+trap.URL+`/mcp","headers":{"Authorization":""}}}`)
	stored, _ = store.ListMCPServers(context.Background())
	if code != 200 || stored[1].Headers["Authorization"] != "" {
		t.Fatalf("token moved to the new address: %d %+v", code, stored[1].Headers)
	}

	// Others' ids, garbage and stdio from the UI are refused.
	for body, want := range map[string]int{
		`{"server":{"id":"weather","transport":"builtin","builtin":"calc"}}`:     http.StatusConflict,
		`{"server":{"id":"files","transport":"builtin","builtin":"calc"}}`:       http.StatusConflict,
		`{"server":{"id":"Bad id","transport":"builtin","builtin":"calc"}}`:      http.StatusBadRequest,
		`{"server":{"id":"x","transport":"builtin","builtin":"nope"}}`:           http.StatusBadRequest,
		`{"server":{"id":"sh","transport":"stdio","command":"/bin/sh"}}`:         http.StatusForbidden,
		`{"server":{"id":"x","transport":"builtin","builtin":"calc"},"extra":1}`: http.StatusBadRequest,
	} {
		if code, resp := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/save", body); code != want {
			t.Errorf("%s: %d %v", body, code, resp)
		}
	}
	if code, _ := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/test", `{"server":{"id":"sh","transport":"stdio","command":"/bin/sh"}}`); code != http.StatusForbidden {
		t.Errorf("stdio test from UI: %d", code)
	}

	// A test without saving: the tools and who holds a name.
	code, resp = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/test", `{"server":{"id":"w2","transport":"builtin","builtin":"weather"}}`)
	if code != 200 || resp["ok"] != true || !strings.Contains(mustJSON(t, resp), `"owner":"weather"`) {
		t.Fatalf("test %d %v", code, resp)
	}
	code, resp = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/test", `{"id":"remote"}`)
	if code != 200 || resp["ok"] != false || resp["error"] == "" {
		t.Fatalf("test of a dead server %d %v", code, resp)
	}

	// Only own records can be deleted.
	if code, _ := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/delete", `{"id":"weather"}`); code != http.StatusNotFound {
		t.Fatalf("delete builtin: %d", code)
	}
	code, resp = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/delete", `{"id":"calc2"}`)
	if code != 200 || servers(t, resp)["calc2"] != nil {
		t.Fatalf("delete %d %v", code, resp)
	}

	// Without a storage: read-only.
	ro := NewAPI(m, Sources{Builtin: src.Builtin}, nil)
	if code, resp := apiCall(t, ro, http.MethodGet, "/ui/api/mcp/servers", ""); code != 200 || resp["editable"] != false {
		t.Fatalf("read-only list %d %v", code, resp)
	}
	if code, _ := apiCall(t, ro, http.MethodPost, "/ui/api/mcp/servers/save", `{"server":{"id":"x","transport":"builtin","builtin":"calc"}}`); code != http.StatusServiceUnavailable {
		t.Fatalf("read-only save %d", code)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Refresh: built-in records from the current settings; its error keeps the startup records, but
// Reload returns it. A save in the MCP UI also takes the fresh records, not the startup ones.
func TestReloadWithRefresh(t *testing.T) {
	m := newTestManager(t, fastOptions())
	ha := mcpreg.Server{ID: "home-assistant", Transport: mcpreg.TransportHTTP, URL: "http://127.0.0.1:1/api/mcp",
		Headers: map[string]string{"Authorization": "Bearer old"}, Enabled: true, Origin: mcpreg.OriginBuiltin}
	fresh := ha.Clone()
	fresh.URL, fresh.Headers["Authorization"] = "http://127.0.0.1:2/api/mcp", "Bearer new"
	var fail error
	src := Sources{Builtin: []mcpreg.Server{ha}, Store: &mcpreg.MemStore{},
		Refresh: func(context.Context) ([]mcpreg.Server, error) {
			if fail != nil {
				return nil, fail
			}
			return []mcpreg.Server{fresh}, nil
		}}
	if err := Reload(context.Background(), m, src); err != nil {
		t.Fatal(err)
	}
	reg, _ := m.Registry()
	if len(reg) != 1 || reg[0].URL != fresh.URL {
		t.Fatalf("registry after Reload: %+v", reg)
	}
	h := NewAPI(m, src, nil)
	code, resp := apiCall(t, h, http.MethodGet, "/ui/api/mcp/servers", "")
	if code != 200 || strings.Contains(fmtJSON(resp), "Bearer") {
		t.Fatalf("list: %d %v", code, resp)
	}
	fail = context.DeadlineExceeded
	if err := Reload(context.Background(), m, src); err == nil {
		t.Fatal("Refresh error lost")
	}
	reg, _ = m.Registry()
	if len(reg) != 1 || reg[0].URL != ha.URL {
		t.Fatalf("on error, the startup records: %+v", reg)
	}
}

func fmtJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// The tool switch works for a built-in server too (its record cannot be edited in the UI), the
// tool leaves the model without a reconnect, and deleting a UI record forgets its switches.
func TestAPIToolSwitch(t *testing.T) {
	m := newTestManager(t, fastOptions())
	weather := builtin("weather")
	weather.Origin = mcpreg.OriginBuiltin
	switches := &mcpreg.MemToolSwitches{}
	src := Sources{Builtin: []mcpreg.Server{weather}, Store: &mcpreg.MemStore{}, ToolsOff: switches, Builtins: []string{"calc"}}
	merged, shadowed, err := src.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(merged, shadowed)
	eventually(t, "weather", ready(m, "weather"))
	h := NewAPI(m, src, nil)
	since := m.Status()[0].Since

	toolState := func(resp map[string]any, id, tool string) string {
		for _, ts := range servers(t, resp)[id]["tool_status"].([]any) {
			if v := ts.(map[string]any); v["name"] == tool {
				return v["status"].(string)
			}
		}
		return ""
	}
	code, resp := apiCall(t, h, http.MethodGet, "/ui/api/mcp/servers", "")
	if code != 200 || resp["tool_switches"] != true || toolState(resp, "weather", "echo") != "active" {
		t.Fatalf("list %d %v", code, resp)
	}
	code, resp = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/tool", `{"id":"weather","tool":"echo","enabled":false}`)
	if code != 200 || toolState(resp, "weather", "echo") != "disabled" || toolState(resp, "weather", "fail") != "active" ||
		mustJSON(t, servers(t, resp)["weather"]["disabled_tools"]) != `["echo"]` {
		t.Fatalf("off %d %v", code, resp)
	}
	if slices.Contains(m.ToolNames(), "echo") {
		t.Fatal("switched-off tool is with the model")
	}
	if st := m.Status()[0]; !st.Since.Equal(since) || st.State != StateReady {
		t.Fatal("server reconnected because of a switch")
	}
	code, resp = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/tool", `{"id":"weather","tool":"echo","enabled":true}`)
	if code != 200 || toolState(resp, "weather", "echo") != "active" || !slices.Contains(m.ToolNames(), "echo") {
		t.Fatalf("on %d %v", code, resp)
	}
	if off, _ := switches.MCPToolsOff(context.Background()); len(off) != 0 {
		t.Fatalf("switched-on tool stayed in the switches: %v", off)
	}

	if code, _ := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/tool", `{"id":"nope","tool":"echo","enabled":false}`); code != 404 {
		t.Fatalf("unknown server %d", code)
	}
	if code, _ := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/tool", `{"id":"weather","tool":"","enabled":false}`); code != 400 {
		t.Fatalf("empty tool %d", code)
	}

	// A UI record: the switch survives a re-save, deleting forgets it.
	if code, resp := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/save",
		`{"server":{"id":"calc2","transport":"builtin","builtin":"calc","tool_prefix":"c2_","enabled":true}}`); code != 200 {
		t.Fatalf("save %d %v", code, resp)
	}
	if code, _ := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/tool", `{"id":"calc2","tool":"fail","enabled":false}`); code != 200 {
		t.Fatalf("store off %d", code)
	}
	_, resp = apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/save",
		`{"server":{"id":"calc2","title":"Calculator","transport":"builtin","builtin":"calc","tool_prefix":"c2_","enabled":true}}`)
	if mustJSON(t, servers(t, resp)["calc2"]["disabled_tools"]) != `["fail"]` {
		t.Fatalf("resave lost the switch: %v", servers(t, resp)["calc2"])
	}
	if code, _ := apiCall(t, h, http.MethodPost, "/ui/api/mcp/servers/delete", `{"id":"calc2"}`); code != 200 {
		t.Fatal("delete")
	}
	if off, _ := switches.MCPToolsOff(context.Background()); off["calc2"] != nil {
		t.Fatalf("switches of a deleted record remain: %v", off)
	}

	// Without switch storage: 503, and the UI knows this in advance.
	ro := NewAPI(m, Sources{Builtin: []mcpreg.Server{weather}}, nil)
	if _, resp := apiCall(t, ro, http.MethodGet, "/ui/api/mcp/servers", ""); resp["tool_switches"] != false {
		t.Fatalf("tool_switches without a storage: %v", resp["tool_switches"])
	}
	if code, _ := apiCall(t, ro, http.MethodPost, "/ui/api/mcp/servers/tool", `{"id":"weather","tool":"echo","enabled":false}`); code != 503 {
		t.Fatalf("no switches %d", code)
	}
}
