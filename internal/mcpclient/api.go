package mcpclient

// api.go: the MCP server registry in the UI (docs/architecture.md §5.7, docs/ui-api.md): the list
// with state and tools, save, delete, test. Only what was added in the UI (the storage) can be
// edited; built-ins and CHESHIRE_MCP_SERVERS are visible but cannot be changed. Changes apply at
// once: the manager reconnects only the servers they touch.
//
// Secrets (env and header values) are never sent out: {"set": true} goes in place of the value.
// On save an empty value means "keep the previous one".
//
// Login and role are checked outside (tools.go: protect, httpjson.Guard, auth.Require).
//
// Error texts in the responses are shown verbatim in the web UI, so they stay Russian.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
)

// Sources are where the registry comes from (docs/architecture.md §5.5): built-ins and the
// environment are computed at startup, the storage is read on every change.
type Sources struct {
	Builtin []mcpreg.Server
	// Refresh recomputes the built-in records from the current settings (the Home Assistant MCP
	// server after HASS_URL or HASS_TOKEN is edited on the integrations page); nil or an error
	// means Builtin.
	Refresh func(ctx context.Context) ([]mcpreg.Server, error)
	Env     []mcpreg.Server
	// Store holds the records from the UI; nil means no storage, the registry is read-only.
	Store mcpreg.Store
	// Builtins are the names of built-in servers that can be added once more (with another prefix).
	Builtins []string
	// EnableKey says which setting turns a built-in server on (a hint for the UI).
	EnableKey func(name string) string
	// ToolsOff holds the tools switched off in the UI (Server.DisabledTools) for any server,
	// built-ins included; nil means tools cannot be switched off.
	ToolsOff mcpreg.ToolSwitches
	// AllowStdio: whether stdio servers can be added in the UI. Such a server is a command the hub
	// runs on its own machine, so it is off by default: whoever gets into the UI must not get a shell.
	AllowStdio bool
}

// Load returns the registry: built-ins, environment, storage; a repeated id from a lower place is dropped.
func (s Sources) Load(ctx context.Context) (merged, shadowed []mcpreg.Server, err error) {
	builtin, _ := s.builtin(ctx)
	var stored []mcpreg.Server
	if s.Store != nil {
		stored, err = s.Store.ListMCPServers(ctx)
		for i := range stored {
			stored[i].Origin = mcpreg.OriginStore
		}
	}
	merged, shadowed = mcpreg.Merge(builtin, s.Env, stored)
	if s.ToolsOff != nil {
		off, oerr := s.ToolsOff.MCPToolsOff(ctx)
		err = errors.Join(err, oerr)
		for _, list := range [][]mcpreg.Server{merged, shadowed} {
			for i := range list {
				list[i].DisabledTools = slices.Clone(off[list[i].ID])
			}
		}
	}
	return merged, shadowed, err
}

// builtin returns the built-in records: fresh ones from Refresh, or, if it failed, those from
// startup (the error goes to the caller that wants to show it: Reload).
func (s Sources) builtin(ctx context.Context) ([]mcpreg.Server, error) {
	if s.Refresh == nil {
		return s.Builtin, nil
	}
	fresh, err := s.Refresh(ctx)
	if err != nil {
		return s.Builtin, err
	}
	return fresh, nil
}

// Reload loads the registry from the sources into the manager again (settings edited outside the
// MCP page). A source error does not stop the rest from applying, as at startup, but is returned.
func Reload(ctx context.Context, m *Manager, src Sources) error {
	_, rerr := src.builtin(ctx)
	merged, shadowed, err := src.Load(ctx)
	m.Apply(merged, shadowed)
	return errors.Join(rerr, err)
}

// NewAPI returns the handler of /ui/api/mcp/servers*.
func NewAPI(m *Manager, src Sources, log *slog.Logger) http.Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	a := &api{m: m, src: src, log: log}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ui/api/mcp/servers", a.list)
	mux.HandleFunc("POST /ui/api/mcp/servers/save", a.save)
	mux.HandleFunc("POST /ui/api/mcp/servers/delete", a.delete)
	mux.HandleFunc("POST /ui/api/mcp/servers/test", a.test)
	mux.HandleFunc("POST /ui/api/mcp/servers/tool", a.tool)
	return mux
}

type api struct {
	m   *Manager
	src Sources
	log *slog.Logger
	mu  sync.Mutex // registry edits one at a time
}

// secret is a value that is not shown.
type secret struct {
	Set bool `json:"set"`
}

// serverView is a record with its state for the UI.
type serverView struct {
	ID              string            `json:"id"`
	Title           string            `json:"title,omitempty"`
	Transport       mcpreg.Transport  `json:"transport"`
	Builtin         string            `json:"builtin,omitempty"`
	Command         string            `json:"command,omitempty"`
	Args            []string          `json:"args,omitempty"`
	Env             map[string]secret `json:"env,omitempty"`
	URL             string            `json:"url,omitempty"`
	Headers         map[string]secret `json:"headers,omitempty"`
	DisableSSE      bool              `json:"disable_sse,omitempty"`
	Enabled         bool              `json:"enabled"`
	Tools           []string          `json:"tools,omitempty"`
	ToolPrefix      string            `json:"tool_prefix,omitempty"`
	PrivateTools    []string          `json:"private_tools,omitempty"`
	SendTurnContext bool              `json:"send_turn_context,omitempty"`
	SharePerson     bool              `json:"share_person,omitempty"`
	TimeoutMS       int               `json:"timeout_ms,omitempty"`
	// ArgDefaults: arguments a tool gets when the model leaves them out (not secrets).
	ArgDefaults map[string]map[string]any `json:"arg_defaults,omitempty"`
	Origin      mcpreg.Origin             `json:"origin"`
	// DisabledTools are the tools switched off in the UI (visible even while the server is down).
	DisabledTools []string `json:"disabled_tools,omitempty"`

	// Editable: the record is from the storage and can be edited and deleted.
	Editable bool `json:"editable"`
	// EnableKey: for a built-in, the setting that turns it on.
	EnableKey string     `json:"enable_key,omitempty"`
	Shadowed  bool       `json:"shadowed,omitempty"`
	State     State      `json:"state"`
	Error     string     `json:"error,omitempty"`
	Since     *time.Time `json:"since,omitempty"`
	ListedAt  *time.Time `json:"listed_at,omitempty"`
	// ToolStatus lists the server's tools and why each one is or is not with the model.
	ToolStatus []ToolStatus `json:"tool_status"`
}

type listResponse struct {
	// Editable: there is a storage, so servers can be added.
	Editable bool         `json:"editable"`
	Servers  []serverView `json:"servers"`
	Builtins []string     `json:"builtins"`
	// Active are the tool names the model has now.
	Active []string `json:"active"`
	// ToolSwitches: tools can be switched off one by one (POST …/servers/tool).
	ToolSwitches bool `json:"tool_switches"`
}

func masked(m map[string]string) map[string]secret {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]secret, len(m))
	for k, v := range m {
		out[k] = secret{Set: v != ""}
	}
	return out
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (a *api) view(st ServerStatus) serverView {
	s := st.Server
	v := serverView{ID: s.ID, Title: s.Title, Transport: s.Transport, Builtin: s.Builtin, Command: s.Command,
		Args: s.Args, Env: masked(s.Env), URL: s.URL, Headers: masked(s.Headers), DisableSSE: s.DisableSSE,
		Enabled: s.Enabled, Tools: s.Tools, ToolPrefix: s.ToolPrefix, PrivateTools: s.PrivateTools,
		SendTurnContext: s.SendTurnContext, SharePerson: s.SharePerson, TimeoutMS: s.TimeoutMS, ArgDefaults: s.ArgDefaults, Origin: s.Origin,
		DisabledTools: s.DisabledTools,
		Editable:      s.Origin == mcpreg.OriginStore && a.src.Store != nil, Shadowed: st.Shadowed, State: st.State,
		Error: st.Error, Since: timePtr(st.Since), ListedAt: timePtr(st.Listed), ToolStatus: st.Tools}
	if v.ToolStatus == nil {
		v.ToolStatus = []ToolStatus{}
	}
	if s.Origin == mcpreg.OriginBuiltin && s.Transport == mcpreg.TransportBuiltin && a.src.EnableKey != nil {
		v.EnableKey = a.src.EnableKey(s.Builtin)
	}
	return v
}

func (a *api) list(w http.ResponseWriter, _ *http.Request) {
	httpjson.Write(w, http.StatusOK, a.snapshot())
}

func (a *api) snapshot() listResponse {
	resp := listResponse{Editable: a.src.Store != nil, Servers: []serverView{}, Builtins: a.src.Builtins,
		Active: a.m.ToolNames(), ToolSwitches: a.src.ToolsOff != nil}
	for _, st := range a.m.Status() {
		resp.Servers = append(resp.Servers, a.view(st))
	}
	if resp.Builtins == nil {
		resp.Builtins = []string{}
	}
	if resp.Active == nil {
		resp.Active = []string{}
	}
	return resp
}

type serverBody struct {
	Server mcpreg.Server `json:"server"`
}

type idBody struct {
	ID string `json:"id"`
}

// errReadOnly: without a storage the registry is edited only through the environment.
// UI text: "read-only registry: the hub has no storage, servers are set in CHESHIRE_MCP_SERVERS".
var errReadOnly = errors.New("реестр только для чтения: у хаба нет хранилища, серверы задаются в CHESHIRE_MCP_SERVERS")

func (a *api) save(w http.ResponseWriter, r *http.Request) {
	var body serverBody
	if !httpjson.ReadWith(w, r, &body, maxBody, badBody) {
		return
	}
	if a.src.Store == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, errReadOnly.Error())
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := body.Server
	s.Origin = ""
	registry, _ := a.m.Registry()
	for _, old := range registry {
		if old.ID != s.ID {
			continue
		}
		if old.Origin != mcpreg.OriginStore {
			httpjson.Error(w, http.StatusConflict, fmt.Sprintf("id %q занят записью из %s", s.ID, old.Origin))
			return
		}
		s = s.KeepSecrets(old)
	}
	if err := a.check(s, true); err != nil {
		httpjson.Error(w, httpStatus(err), err.Error())
		return
	}
	if err := a.src.Store.PutMCPServer(r.Context(), s); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.log.Info("mcp server saved", "mcp_server", s.ID, "transport", s.Transport, "enabled", s.Enabled)
	a.reload(w, r)
}

func (a *api) delete(w http.ResponseWriter, r *http.Request) {
	var body idBody
	if !httpjson.ReadWith(w, r, &body, maxBody, badBody) {
		return
	}
	if a.src.Store == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, errReadOnly.Error())
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	err := a.src.Store.DeleteMCPServer(r.Context(), body.ID)
	switch {
	case errors.Is(err, mcpreg.ErrNotFound):
		httpjson.Error(w, http.StatusNotFound, "нет такого сервера в UI: "+body.ID)
		return
	case err != nil:
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Switched-off tools of a deleted record must not pass to a new one with the same id.
	if a.src.ToolsOff != nil {
		if err := a.src.ToolsOff.SetMCPToolsOff(r.Context(), body.ID, nil); err != nil {
			a.log.Warn("mcp server deleted, its tool switches stay", "mcp_server", body.ID, "err", err)
		}
	}
	a.log.Info("mcp server deleted", "mcp_server", body.ID)
	a.reload(w, r)
}

// errNoSwitches: without a storage tools cannot be switched off.
// UI text: "tools cannot be switched off: the hub has no storage".
var errNoSwitches = errors.New("инструменты не выключаются: у хаба нет хранилища")

// maxToolName caps the tool name in the body: MCP names are short, a long one is garbage.
const maxToolName = 128

// tool switches one tool of a registry server on or off (from any place: built-in, environment,
// UI). The model does not see a switched-off tool; the server is not reconnected.
func (a *api) tool(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID      string `json:"id"`
		Tool    string `json:"tool"`
		Enabled bool   `json:"enabled"`
	}
	if !httpjson.ReadWith(w, r, &body, maxBody, badBody) {
		return
	}
	if a.src.ToolsOff == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, errNoSwitches.Error())
		return
	}
	if body.Tool == "" || len(body.Tool) > maxToolName {
		httpjson.Error(w, http.StatusBadRequest, "tool: нужно имя инструмента на сервере")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	registry, _ := a.m.Registry()
	i := slices.IndexFunc(registry, func(x mcpreg.Server) bool { return x.ID == body.ID })
	if i < 0 {
		httpjson.Error(w, http.StatusNotFound, "нет такого сервера: "+body.ID)
		return
	}
	off := slices.DeleteFunc(slices.Clone(registry[i].DisabledTools), func(n string) bool { return n == body.Tool })
	if !body.Enabled {
		off = append(off, body.Tool)
		slices.Sort(off)
	}
	if err := a.src.ToolsOff.SetMCPToolsOff(r.Context(), body.ID, off); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.log.Info("mcp tool switched", "mcp_server", body.ID, "tool", body.Tool, "enabled", body.Enabled)
	a.reload(w, r)
}

// reload loads the registry from the sources into the manager and answers with the new state.
func (a *api) reload(w http.ResponseWriter, r *http.Request) {
	merged, shadowed, err := a.src.Load(r.Context())
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.m.Apply(merged, shadowed)
	httpjson.Write(w, http.StatusOK, a.snapshot())
}

// errStdio: stdio from the UI is off (Sources.AllowStdio).
// UI text: "stdio servers from the UI are off: this is a command on the hub's machine;
// CHESHIRE_MCP_UI_STDIO=true turns them on".
var errStdio = errors.New("stdio-серверы из UI выключены: это команда на машине хаба; включает CHESHIRE_MCP_UI_STDIO=true")

// check reports whether the record is usable: valid, a built-in server with this name exists, and
// stdio from the UI (fromUI) is allowed.
func (a *api) check(s mcpreg.Server, fromUI bool) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if fromUI && s.Transport == mcpreg.TransportStdio && !a.src.AllowStdio {
		return errStdio
	}
	if s.Transport == mcpreg.TransportBuiltin && !slices.Contains(a.src.Builtins, s.Builtin) {
		return fmt.Errorf("нет встроенного сервера %q", s.Builtin)
	}
	return nil
}

type testResponse struct {
	OK         bool         `json:"ok"`
	Error      string       `json:"error,omitempty"`
	DurationMS int64        `json:"duration_ms"`
	Server     string       `json:"server,omitempty"`
	Tools      []ToolStatus `json:"tools"`
}

// test connects to the record from the body (or to the registry record by id) without saving it.
func (a *api) test(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID     string         `json:"id,omitempty"`
		Server *mcpreg.Server `json:"server,omitempty"`
	}
	if !httpjson.ReadWith(w, r, &body, maxBody, badBody) {
		return
	}
	registry, _ := a.m.Registry()
	var s mcpreg.Server
	switch {
	case body.Server != nil:
		s = *body.Server
		// Secrets are filled in only from UI records: built-in and environment ones are not
		// edited, and a body with their id is a different record, not an edit.
		for _, old := range registry {
			if old.ID == s.ID && old.Origin == mcpreg.OriginStore {
				s = s.KeepSecrets(old)
			}
		}
	default:
		i := slices.IndexFunc(registry, func(x mcpreg.Server) bool { return x.ID == body.ID })
		if i < 0 {
			httpjson.Error(w, http.StatusNotFound, "нет такого сервера: "+body.ID)
			return
		}
		s = registry[i]
	}
	if err := a.check(s, body.Server != nil); err != nil {
		httpjson.Error(w, httpStatus(err), err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	res, err := a.m.Test(ctx, s)
	out := testResponse{OK: err == nil, Tools: res.Tools, DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		out.Error = err.Error()
	}
	if res.Server != nil {
		out.Server = res.Server.Name + " " + res.Server.Version
	}
	if out.Tools == nil {
		out.Tools = []ToolStatus{}
	}
	httpjson.Write(w, http.StatusOK, out)
}

func httpStatus(err error) int {
	if errors.Is(err, errStdio) {
		return http.StatusForbidden
	}
	return http.StatusBadRequest
}

// maxBody caps the request body of the MCP servers page; badBody is the start of the error text
// for a body that could not be parsed (this page has its own, as always; UI text: "bad request
// body: ").
const (
	maxBody = 64 << 10
	badBody = "плохое тело запроса: "
)
