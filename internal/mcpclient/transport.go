package mcpclient

// transport.go: how to reach a server: a process over stdio or Streamable HTTP with headers.
// Built-ins connect in memory (conn.connect).

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"sort"

	"github.com/alice-and-cheshire/cheshire/internal/logging"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/turnmeta"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// inheritedEnv is what a stdio server gets from the hub's environment. Not the whole
// environment: it holds model keys, the HA token and passwords, and the server may be someone
// else's. Its own variables are set in the record's Env.
var inheritedEnv = []string{"PATH", "HOME", "LANG", "LC_ALL", "TZ", "TMPDIR", "SSL_CERT_FILE", "SSL_CERT_DIR"}

func clientTransport(s mcpreg.Server, log *slog.Logger) (mcp.Transport, error) {
	switch s.Transport {
	case mcpreg.TransportStdio:
		cmd := exec.Command(s.Command, s.Args...)
		cmd.Env = stdioEnv(s.Env)
		cmd.Stderr = newLineLogger(log.With("mcp_server", s.ID, "stream", "stderr"))
		return &mcp.CommandTransport{Command: cmd}, nil
	case mcpreg.TransportHTTP:
		return &mcp.StreamableClientTransport{
			Endpoint:             s.URL,
			HTTPClient:           &http.Client{Transport: headers{set: s.Headers, base: http.DefaultTransport}},
			DisableStandaloneSSE: s.DisableSSE,
		}, nil
	}
	return nil, fmt.Errorf("transport %q is not supported here", s.Transport)
}

func stdioEnv(own map[string]string) []string {
	var env []string
	for _, k := range inheritedEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	keys := make([]string, 0, len(own))
	for k := range own {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+own[k])
	}
	return env
}

// headers adds the record's headers (Authorization and so on) to every request.
type headers struct {
	set  map[string]string
	base http.RoundTripper
}

func (h headers) RoundTrip(r *http.Request) (*http.Response, error) {
	if len(h.set) == 0 {
		return h.base.RoundTrip(r)
	}
	r = r.Clone(r.Context())
	for k, v := range h.set {
		r.Header.Set(k, v)
	}
	return h.base.RoundTrip(r)
}

// maxStderrLine caps a server stderr line without a newline.
const maxStderrLine = 8 << 10

// newLineLogger logs the process stderr line by line at debug level: it is the server's debugging, not ours.
func newLineLogger(log *slog.Logger) io.Writer {
	return logging.Lines(maxStderrLine, func(line string) { log.Debug(line) })
}

// newClient returns the client of one connection: it refreshes tools on list_changed and puts the
// turn context into the calls' _meta if the record allows it.
func (m *Manager) newClient(c *conn) *mcp.Client {
	version := m.opts.Version
	if version == "" {
		version = "dev"
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "cheshire-hub", Version: version}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { c.nudge() },
	})
	if c.reg.SendTurnContext && m.opts.TurnMeta != nil {
		client.AddSendingMiddleware(turnContext(c.reg.SharePerson, m.opts.TurnMeta))
	}
	return client
}

// turnContext is the tools/call middleware: the turn's station, room and time zone, and the
// person only if the server is allowed to know it (docs/architecture.md §5.4).
func turnContext(sharePerson bool, of func(context.Context) turnmeta.Turn) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				if p, ok := req.GetParams().(*mcp.CallToolParams); ok {
					t := of(ctx)
					if !sharePerson {
						t = t.WithoutPerson()
					}
					if !t.Empty() {
						if p.Meta == nil {
							p.Meta = mcp.Meta{}
						}
						p.Meta[turnmeta.Key] = t.Map()
					}
				}
			}
			return next(ctx, method, req)
		}
	}
}
