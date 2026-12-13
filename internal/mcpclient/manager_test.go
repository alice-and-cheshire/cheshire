package mcpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/turnmeta"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/tool"
)

type echoArgs struct {
	Text string `json:"text" jsonschema:"what to echo"`
}

type echoResult struct {
	Ok    bool   `json:"ok"`
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
	Room  string `json:"room,omitempty"`
	Who   string `json:"who,omitempty"`
}

// testServer is a server with echo (structuredContent), fail (isError), plain (text only), slow
// and one more tool named calc, which the hub has in Reserved.
func testServer(name string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: name, Version: "test"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "echo", Description: "echo " + name},
		func(_ context.Context, req *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, echoResult, error) {
			res := echoResult{Ok: true, Text: args.Text}
			if t, ok, _ := turnmeta.From(req.Params.Meta); ok {
				res.Room, res.Who = t.Room, t.Person
			}
			return nil, res, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "fail"}, func(context.Context, *mcp.CallToolRequest, echoArgs) (*mcp.CallToolResult, echoResult, error) {
		return nil, echoResult{}, errors.New("broke")
	})
	s.AddTool(&mcp.Tool{Name: "plain.text", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "just text"}}}, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "slow"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ echoArgs) (*mcp.CallToolResult, echoResult, error) {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		return nil, echoResult{Ok: true}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "calc"}, func(context.Context, *mcp.CallToolRequest, echoArgs) (*mcp.CallToolResult, echoResult, error) {
		return nil, echoResult{Ok: true}, nil
	})
	return s
}

func fastOptions() Options {
	return Options{Refresh: time.Hour, ConnectTimeout: 5 * time.Second, MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond}
}

func newTestManager(t *testing.T, opts Options) *Manager {
	t.Helper()
	if opts.Builtin == nil {
		opts.Builtin = func(name string) (*mcp.Server, error) { return testServer(name), nil }
	}
	m := New(opts)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := m.Close(ctx); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return m
}

func builtin(id string) mcpreg.Server {
	return mcpreg.Server{ID: id, Transport: mcpreg.TransportBuiltin, Builtin: id, Enabled: true, SendTurnContext: true, SharePerson: true}
}

// eventually waits for a condition: connections happen in the background.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func ready(m *Manager, id string) func() bool {
	return func() bool {
		for _, s := range m.Status() {
			if s.Server.ID == id {
				return s.State == StateReady
			}
		}
		return false
	}
}

func toolByName(t *testing.T, m *Manager, name string) *mcpTool {
	t.Helper()
	tools, err := m.Toolset().Tools(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools {
		if tl.Name() == name {
			return tl.(*mcpTool)
		}
	}
	t.Fatalf("no tool %q among %v", name, m.ToolNames())
	return nil
}

func statusOf(m *Manager, id string) ServerStatus {
	for _, s := range m.Status() {
		if s.Server.ID == id {
			return s
		}
	}
	return ServerStatus{}
}

func TestBuiltinsNamesAndCollisions(t *testing.T) {
	m := newTestManager(t, func() Options {
		o := fastOptions()
		o.Reserved = []string{"calc", "timer"}
		o.Filter = func(s mcpreg.Server, tool string) bool { return tool != "slow" }
		return o
	}())
	second := builtin("second")
	second.ToolPrefix = "two_"
	third := builtin("third")
	third.Tools = []string{"echo"}
	m.Apply([]mcpreg.Server{builtin("first"), second, third}, nil)
	for _, id := range []string{"first", "second", "third"} {
		eventually(t, id, ready(m, id))
	}

	names := m.ToolNames()
	want := []string{"echo", "fail", "plain_text", "two_calc", "two_echo", "two_fail", "two_plain_text"}
	if !slices.Equal(names, want) {
		t.Fatalf("names %v, want %v", names, want)
	}
	why := func(id, tool string) ToolStatus {
		for _, ts := range statusOf(m, id).Tools {
			if ts.Name == tool {
				return ts
			}
		}
		t.Fatalf("%s has no %s", id, tool)
		return ToolStatus{}
	}
	// calc belongs to the hub; slow is hidden by the filter; for the third server echo is taken by the first, the rest is not listed.
	if st := why("first", "calc"); st.Status != ToolCollision || st.Owner != "hub" {
		t.Fatalf("calc: %+v", st)
	}
	if st := why("first", "slow"); st.Status != ToolFiltered {
		t.Fatalf("slow: %+v", st)
	}
	if st := why("third", "echo"); st.Status != ToolCollision || st.Owner != "first" {
		t.Fatalf("third echo: %+v", st)
	}
	if st := why("third", "fail"); st.Status != ToolNotListed {
		t.Fatalf("third fail: %+v", st)
	}
	if st := why("second", "calc"); st.Status != ToolActive || st.Exposed != "two_calc" {
		t.Fatalf("prefix frees the name: %+v", st)
	}
}

func TestCallResults(t *testing.T) {
	var turn atomic.Pointer[turnmeta.Turn]
	opts := fastOptions()
	opts.TurnMeta = func(context.Context) turnmeta.Turn { return *turn.Load() }
	m := newTestManager(t, opts)
	anon := builtin("anon")
	anon.ToolPrefix, anon.SharePerson = "anon_", false
	quiet := builtin("quiet")
	quiet.ToolPrefix, quiet.SendTurnContext, quiet.SharePerson, quiet.TimeoutMS = "q_", false, false, 200
	m.Apply([]mcpreg.Server{builtin("full"), anon, quiet}, nil)
	for _, id := range []string{"full", "anon", "quiet"} {
		eventually(t, id, ready(m, id))
	}
	turn.Store(&turnmeta.Turn{DeviceID: "STATION-1", Room: "kitchen", PersonID: "p1", Person: "Glasha"})
	ctx := context.Background()

	// structuredContent as an object as is, with the turn context in _meta.
	res, err := toolByName(t, m, "echo").invoke(ctx, map[string]any{"text": "hello"})
	if err != nil || res["ok"] != true || res["text"] != "hello" || res["room"] != "kitchen" || res["who"] != "Glasha" {
		t.Fatalf("echo: %v %v", res, err)
	}
	// share_person=false: no person; send_turn_context=false: nothing at all.
	if res, _ := toolByName(t, m, "anon_echo").invoke(ctx, map[string]any{"text": "x"}); res["room"] != "kitchen" || res["who"] != nil {
		t.Fatalf("anon: %v", res)
	}
	if res, _ := toolByName(t, m, "q_echo").invoke(ctx, map[string]any{"text": "x"}); res["room"] != nil {
		t.Fatalf("quiet: %v", res)
	}
	// isError: an error with the server's text.
	if _, err := toolByName(t, m, "fail").invoke(ctx, map[string]any{"text": "x"}); err == nil || err.Error() != "broke" {
		t.Fatalf("fail: %v", err)
	}
	// Text only goes into output, as with ADK mcptoolset.
	if res, err := toolByName(t, m, "plain_text").invoke(ctx, map[string]any{}); err != nil || res["output"] != "just text" {
		t.Fatalf("plain: %v %v", res, err)
	}
	// The call cap.
	start := time.Now()
	if _, err := toolByName(t, m, "q_slow").invoke(ctx, map[string]any{"text": "x"}); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("slow: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("timeout_ms ignored")
	}
	// Schema and description come from the server, the name is the model's.
	decl := toolByName(t, m, "anon_echo").Declaration()
	if decl.Name != "anon_echo" || decl.Description != "echo anon" || decl.ParametersJsonSchema == nil || decl.ResponseJsonSchema == nil {
		t.Fatalf("declaration %+v", decl)
	}
}

func TestApplyAndPrivateTools(t *testing.T) {
	m := newTestManager(t, fastOptions())
	a := builtin("a")
	a.PrivateTools = []string{"echo"}
	m.Apply([]mcpreg.Server{a}, nil)
	eventually(t, "a", ready(m, "a"))
	if got := m.PrivateTools(); !slices.Equal(got, []string{"echo"}) {
		t.Fatalf("private at start: %v", got)
	}
	// A new server with a private tool: the agent does not know it, so it is absent until a restart.
	b := builtin("b")
	b.ToolPrefix, b.PrivateTools = "b_", []string{"echo"}
	m.Apply([]mcpreg.Server{a, b}, nil)
	eventually(t, "b", ready(m, "b"))
	if slices.Contains(m.ToolNames(), "b_echo") || !slices.Contains(m.ToolNames(), "b_fail") {
		t.Fatalf("names %v", m.ToolNames())
	}
	// Disabled: no tools and no connection; the same registry: no reconnect.
	before := statusOf(m, "a").Since
	b.Enabled = false
	m.Apply([]mcpreg.Server{a, b}, nil)
	if slices.Contains(m.ToolNames(), "b_fail") || statusOf(m, "b").State != StateDisabled {
		t.Fatalf("disabled b: %v %+v", m.ToolNames(), statusOf(m, "b"))
	}
	if statusOf(m, "a").Since != before {
		t.Fatal("unchanged a reconnected")
	}
	// Removed: gone from the status too; dropped records are shown separately.
	m.Apply([]mcpreg.Server{a}, []mcpreg.Server{{ID: "a", Origin: mcpreg.OriginStore}})
	st := m.Status()
	if len(st) != 2 || !st[1].Shadowed {
		t.Fatalf("status %+v", st)
	}
}

// The tool list is refreshed on notifications/tools/list_changed, without the timer.
func TestListChanged(t *testing.T) {
	srv := testServer("live")
	opts := fastOptions()
	opts.Builtin = func(string) (*mcp.Server, error) { return srv, nil }
	m := newTestManager(t, opts)
	m.Apply([]mcpreg.Server{builtin("live")}, nil)
	eventually(t, "live", ready(m, "live"))
	mcp.AddTool(srv, &mcp.Tool{Name: "fresh"}, func(context.Context, *mcp.CallToolRequest, echoArgs) (*mcp.CallToolResult, echoResult, error) {
		return nil, echoResult{Ok: true}, nil
	})
	eventually(t, "fresh tool", func() bool { return slices.Contains(m.ToolNames(), "fresh") })
	srv.RemoveTools("fresh")
	eventually(t, "fresh gone", func() bool { return !slices.Contains(m.ToolNames(), "fresh") })
}

// HTTP: the record's headers on every request; the server goes down, the tools vanish; it comes back, so do they.
func TestHTTPReconnect(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return testServer("remote") }, nil)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer h.Close()
	m := newTestManager(t, fastOptions())
	remote := mcpreg.Server{ID: "remote", Transport: mcpreg.TransportHTTP, URL: h.URL, Enabled: true,
		Headers: map[string]string{"Authorization": "Bearer s3cret"}, DisableSSE: true, ToolPrefix: "r_"}
	m.Apply([]mcpreg.Server{remote}, nil)
	eventually(t, "remote", ready(m, "remote"))
	if res, err := toolByName(t, m, "r_echo").invoke(context.Background(), map[string]any{"text": "a"}); err != nil || res["text"] != "a" {
		t.Fatalf("echo: %v %v", res, err)
	}

	up.Store(false)
	// A call on a dead server is an error, not a hung turn; the refresh timer exposes the failure.
	if _, err := toolByName(t, m, "r_echo").invoke(context.Background(), map[string]any{"text": "a"}); err == nil {
		t.Fatal("call on a dead server")
	}
	m.rebuildNow("remote")
	eventually(t, "remote failing", func() bool { return statusOf(m, "remote").State == StateFailing })
	if len(m.ToolNames()) != 0 {
		t.Fatalf("a failing server offers tools: %v", m.ToolNames())
	}
	up.Store(true)
	eventually(t, "remote back", ready(m, "remote"))
	if !slices.Contains(m.ToolNames(), "r_echo") {
		t.Fatalf("names %v", m.ToolNames())
	}

	// A wrong token: the server is failing with a clear error.
	bad := remote
	bad.ID, bad.Headers = "bad", map[string]string{"Authorization": "Bearer wrong"}
	if _, err := m.Test(context.Background(), bad); err == nil {
		t.Fatal("test with a wrong token")
	}
	res, err := m.Test(context.Background(), remote)
	if err != nil || len(res.Tools) != 5 || res.Server == nil || res.Server.Name != "remote" {
		t.Fatalf("test: %+v %v", res, err)
	}
}

// rebuildNow makes the connection check the server now, not after Refresh.
func (m *Manager) rebuildNow(id string) {
	m.mu.Lock()
	c := m.conns[id]
	m.mu.Unlock()
	if c != nil {
		c.nudge()
	}
}

// stdio: the hub starts the process itself and restarts it when it dies.
func TestStdioRestart(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHESHIRE_SECRET_THAT_MUST_NOT_LEAK", "x")
	m := newTestManager(t, fastOptions())
	m.Apply([]mcpreg.Server{{ID: "proc", Transport: mcpreg.TransportStdio, Command: exe, Enabled: true,
		Args: []string{"-test.run=^$"}, Env: map[string]string{stdioServerEnv: "1"}}}, nil)
	eventually(t, "proc", ready(m, "proc"))
	pid := func() string {
		res, err := toolByName(t, m, "pid").invoke(context.Background(), map[string]any{})
		if err != nil {
			t.Fatalf("pid: %v", err)
		}
		return fmt.Sprint(res["pid"])
	}
	first := pid()
	if res, _ := toolByName(t, m, "env").invoke(context.Background(), map[string]any{}); res["leaked"] != false {
		t.Fatalf("the hub's environment leaked into the process: %v", res)
	}
	_, _ = toolByName(t, m, "exit").invoke(context.Background(), map[string]any{})
	eventually(t, "a new process", func() bool {
		if !ready(m, "proc")() || !slices.Contains(m.ToolNames(), "pid") {
			return false
		}
		res, err := toolByName(t, m, "pid").invoke(context.Background(), map[string]any{})
		return err == nil && fmt.Sprint(res["pid"]) != first
	})
}

// stdioServerEnv turns the test binary started with it into a stdio MCP server.
const stdioServerEnv = "CHESHIRE_MCPCLIENT_TEST_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(stdioServerEnv) == "1" {
		s := mcp.NewServer(&mcp.Implementation{Name: "proc", Version: "test"}, nil)
		type none struct{}
		type pidResult struct {
			PID int `json:"pid"`
		}
		type envResult struct {
			Leaked bool `json:"leaked"`
		}
		mcp.AddTool(s, &mcp.Tool{Name: "pid"}, func(context.Context, *mcp.CallToolRequest, none) (*mcp.CallToolResult, pidResult, error) {
			return nil, pidResult{PID: os.Getpid()}, nil
		})
		mcp.AddTool(s, &mcp.Tool{Name: "env"}, func(context.Context, *mcp.CallToolRequest, none) (*mcp.CallToolResult, envResult, error) {
			_, leaked := os.LookupEnv("CHESHIRE_SECRET_THAT_MUST_NOT_LEAK")
			return nil, envResult{Leaked: leaked}, nil
		})
		mcp.AddTool(s, &mcp.Tool{Name: "exit"}, func(context.Context, *mcp.CallToolRequest, none) (*mcp.CallToolResult, pidResult, error) {
			os.Exit(3)
			return nil, pidResult{}, nil
		})
		fmt.Fprintln(os.Stderr, "stdio test server up")
		_ = s.Run(context.Background(), &mcp.StdioTransport{})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The ADK set: tools come from the snapshot, there is never an error.
func TestToolsetNeverFails(t *testing.T) {
	m := newTestManager(t, fastOptions())
	m.Apply([]mcpreg.Server{{ID: "gone", Transport: mcpreg.TransportHTTP, URL: "http://127.0.0.1:1/mcp", Enabled: true}}, nil)
	eventually(t, "failing", func() bool { return statusOf(m, "gone").State == StateFailing })
	tools, err := m.Toolset().Tools(nil)
	if err != nil || len(tools) != 0 {
		t.Fatalf("%v %v", tools, err)
	}
	var _ tool.Toolset = m.Toolset()
	if st := statusOf(m, "gone"); st.Error == "" {
		t.Fatalf("error not shown: %+v", st)
	}
}

func TestExposedName(t *testing.T) {
	for _, c := range []struct {
		prefix, name, want string
		ok                 bool
	}{
		{"", "get_weather", "get_weather", true},
		{"gh_", "search.issues", "gh_search_issues", true},
		{"", "поиск", "_____", true},
		{"", strings.Repeat("a", 65), strings.Repeat("a", 65), false},
	} {
		got, ok := exposedName(mcpreg.Server{ToolPrefix: c.prefix}, c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("%q%q: %q %v", c.prefix, c.name, got, ok)
		}
	}
}

// The server forgot the session (a restart): the call waits for a new one and passes without an error for the model.
func TestSessionLostRetry(t *testing.T) {
	var forget atomic.Bool
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return testServer("remote") }, nil)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if forget.Load() && r.Header.Get("Mcp-Session-Id") != "" && r.Method == http.MethodPost {
			forget.Store(false)
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer h.Close()
	m := newTestManager(t, fastOptions())
	m.Apply([]mcpreg.Server{{ID: "remote", Transport: mcpreg.TransportHTTP, URL: h.URL, Enabled: true, DisableSSE: true}}, nil)
	eventually(t, "remote", ready(m, "remote"))
	echo := toolByName(t, m, "echo")
	time.Sleep(150 * time.Millisecond) // the session is older than MaxBackoff: a break means an immediate reconnect
	forget.Store(true)
	res, err := echo.invoke(context.Background(), map[string]any{"text": "again"})
	if err != nil || res["text"] != "again" {
		t.Fatalf("retry on a lost session: %v %v", res, err)
	}
}

// A server that dies soon after connecting reconnects with a growing pause, not once per
// MinBackoff forever.
func TestShortSessionsBackOff(t *testing.T) {
	var connects atomic.Int32
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return testServer("flaky") }, nil)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A connection is an initialize request; the body is read and put back.
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			if bytes.Contains(body, []byte(`"method":"initialize"`)) {
				connects.Add(1)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		handler.ServeHTTP(w, r)
	}))
	defer h.Close()
	opts := fastOptions()
	opts.MinBackoff, opts.MaxBackoff = 20*time.Millisecond, 2*time.Second
	m := newTestManager(t, opts)
	m.Apply([]mcpreg.Server{{ID: "flaky", Transport: mcpreg.TransportHTTP, URL: h.URL, Enabled: true, DisableSSE: true}}, nil)
	// Every session lives ~30 ms: longer than MinBackoff, but not "healthy".
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(30 * time.Millisecond):
				m.mu.Lock()
				c := m.conns["flaky"]
				m.mu.Unlock()
				if c != nil {
					select {
					case c.broken <- errors.New("dropped"):
					default:
					}
				}
			}
		}
	}()
	time.Sleep(time.Second)
	// With pauses of 20, 40, 80, 160, 320, 640 ms there are at most ~7 connections a second; without them there would be ~20.
	if n := connects.Load(); n > 9 {
		t.Fatalf("%d connections a second: no pause", n)
	}
}

// ArgDefaults fill in what the model left out and never override what it set (issue #2: wind in m/s).
func TestArgDefaults(t *testing.T) {
	m := newTestManager(t, fastOptions())
	s := builtin("d")
	s.ToolPrefix = "d_"
	s.ArgDefaults = map[string]map[string]any{"echo": {"text": "default"}}
	m.Apply([]mcpreg.Server{s}, nil)
	eventually(t, "d", ready(m, "d"))
	ctx := context.Background()
	if res, err := toolByName(t, m, "d_echo").invoke(ctx, map[string]any{}); err != nil || res["text"] != "default" {
		t.Fatalf("missing argument: %v %v", res, err)
	}
	if res, err := toolByName(t, m, "d_echo").invoke(ctx, nil); err != nil || res["text"] != "default" {
		t.Fatalf("no arguments: %v %v", res, err)
	}
	if res, err := toolByName(t, m, "d_echo").invoke(ctx, map[string]any{"text": "mine"}); err != nil || res["text"] != "mine" {
		t.Fatalf("explicit argument: %v %v", res, err)
	}
}
