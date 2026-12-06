// Package mcpclient is the hub as an MCP client (docs/architecture.md §5.6): one session per
// enabled registry server, a cache of their tools and one ADK Toolset for the agent.
//
// Built-in servers (internal/mcpserver) live in the hub process and connect in memory, stdio ones
// as a process the hub starts and restarts itself, HTTP ones over Streamable HTTP. To the model
// all three look the same. The tool list is cached: ADK asks for it on every model request, and a
// turn must not wait for a slow tools/list. It is refreshed on notifications/tools/list_changed
// and on a timer. A crashed server simply provides no tools, and the turn does not fail because
// of it; the client reconnects with a growing pause.
//
// Tool names for the model are shared by everyone: the hub's own tools take theirs first
// (Options.Reserved), then the servers in registry order; a clashing name of a later server is
// dropped with a warning and shown in the UI. A record's ToolPrefix keeps such names apart in
// advance.
package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/turnmeta"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/metric"
	adkagent "google.golang.org/adk/v2/agent"
)

// Default values (docs/architecture.md §5.6).
const (
	DefaultRefresh        = 5 * time.Minute
	DefaultConnectTimeout = 15 * time.Second
	defaultLocalTimeout   = 10 * time.Second // built-in and stdio
	defaultHTTPTimeout    = 15 * time.Second
	defaultMinBackoff     = time.Second
	defaultMaxBackoff     = time.Minute
)

// Options says how the manager connects servers and what it checks their tools against.
type Options struct {
	Log *slog.Logger
	// Builtin builds a built-in server by name (mcpserver.New with the hub's dependencies); nil
	// means no built-ins.
	Builtin func(name string) (*mcp.Server, error)
	// TurnMeta says where a turn comes from (hub.TurnMeta): it goes into the call's _meta for servers with SendTurnContext.
	TurnMeta func(context.Context) turnmeta.Turn
	// SpanContext returns a context with the "tool <name>" span of this call
	// (agent.ToolSpanContext), so mcp.call sits under it; nil means the tool context as is.
	SpanContext func(adkagent.Context) context.Context
	// Reserved are the tool names the hub executes itself: no MCP server can override them.
	Reserved []string
	// Filter says what else to hide from the model (for HA, the Assist satellite tools); nil means nothing.
	Filter func(s mcpreg.Server, tool string) bool
	// Meter records the hub.mcp.* metrics; nil means no metrics.
	Meter metric.Meter
	// Version is the hub version in clientInfo.
	Version string

	// Refresh, ConnectTimeout, MinBackoff, MaxBackoff are shortened by tests; 0 means the default.
	Refresh        time.Duration
	ConnectTimeout time.Duration
	MinBackoff     time.Duration
	MaxBackoff     time.Duration
}

// Manager holds the connections to the registry servers.
type Manager struct {
	opts  Options
	log   *slog.Logger
	tel   *telemetry
	ctx   context.Context
	stop  context.CancelFunc
	tools atomic.Pointer[snapshot]

	mu       sync.Mutex
	registry []mcpreg.Server // in order, the disabled ones included
	shadowed []mcpreg.Server // records from lower places whose id is already taken
	conns    map[string]*conn
	// private are the private tools (model names) the agent knows about: they went into
	// agent.Config.PrivateTools at assembly, the others are not shown until a restart.
	private map[string]bool
	frozen  bool
	warned  map[string]bool // which name clashes were already warned about
}

// New returns a manager without servers; Apply sets them.
func New(opts Options) *Manager {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.Refresh <= 0 {
		opts.Refresh = DefaultRefresh
	}
	if opts.ConnectTimeout <= 0 {
		opts.ConnectTimeout = DefaultConnectTimeout
	}
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = defaultMinBackoff
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = defaultMaxBackoff
	}
	ctx, stop := context.WithCancel(context.Background())
	m := &Manager{opts: opts, log: opts.Log, ctx: ctx, stop: stop, conns: map[string]*conn{},
		private: map[string]bool{}, warned: map[string]bool{}}
	m.tel = newTelemetry(opts.Meter, m.stateCounts)
	m.tools.Store(&snapshot{})
	return m
}

// Apply makes the registry current: new and changed servers connect, disabled and removed ones
// disconnect, the rest are left alone. The first call remembers the private tools
// (PrivateTools). It does not wait for connections: tools appear when the server answers.
func (m *Manager) Apply(registry, shadowed []mcpreg.Server) {
	m.mu.Lock()
	var stale []*conn
	keep := map[string]bool{}
	for _, s := range registry {
		if !s.Enabled {
			continue
		}
		keep[s.ID] = true
		if c, ok := m.conns[s.ID]; ok {
			if c.reg.Equal(s) {
				c.setTitle(s.Title)
				continue
			}
			stale = append(stale, c)
		}
		m.conns[s.ID] = m.startConn(s.Clone())
	}
	for id, c := range m.conns {
		if !keep[id] {
			stale = append(stale, c)
			delete(m.conns, id)
		}
	}
	m.registry = cloneAll(registry)
	m.shadowed = cloneAll(shadowed)
	if !m.frozen {
		for _, s := range registry {
			if s.Enabled {
				for _, name := range s.PrivateTools {
					if exposed, ok := exposedName(s, name); ok {
						m.private[exposed] = true
					}
				}
			}
		}
		m.frozen = true
	}
	m.mu.Unlock()
	for _, c := range stale {
		c.close()
	}
	m.rebuild()
}

// PrivateTools returns the servers' private tools in model names, for agent.Config.PrivateTools.
func (m *Manager) PrivateTools() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.private))
	for name := range m.private {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Registry returns the current registry (copies of the records) and the dropped records with a taken id.
func (m *Manager) Registry() (registry, shadowed []mcpreg.Server) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneAll(m.registry), cloneAll(m.shadowed)
}

// ToolNames returns the tool names the model sees now.
func (m *Manager) ToolNames() []string { return slices.Clone(m.tools.Load().names) }

// Close disconnects all servers and stops their processes.
func (m *Manager) Close(ctx context.Context) error {
	m.stop()
	m.mu.Lock()
	conns := make([]*conn, 0, len(m.conns))
	for _, c := range m.conns {
		conns = append(conns, c)
	}
	m.conns = map[string]*conn{}
	m.mu.Unlock()
	var errs []error
	for _, c := range conns {
		c.cancel()
	}
	for _, c := range conns {
		select {
		case <-c.done:
		case <-ctx.Done():
			errs = append(errs, fmt.Errorf("mcp server %s: %w", c.reg.ID, ctx.Err()))
		}
	}
	m.tools.Store(&snapshot{})
	return errors.Join(errs...)
}

func (m *Manager) startConn(s mcpreg.Server) *conn {
	ctx, cancel := context.WithCancel(m.ctx)
	c := &conn{m: m, reg: s, cancel: cancel, done: make(chan struct{}), kick: make(chan struct{}, 1),
		broken: make(chan error, 1), state: StateConnecting, since: time.Now()}
	go c.run(ctx)
	return c
}

func cloneAll(list []mcpreg.Server) []mcpreg.Server {
	out := make([]mcpreg.Server, len(list))
	for i, s := range list {
		out[i] = s.Clone()
	}
	return out
}

// timeout is the cap on one call of server s.
func timeout(s mcpreg.Server) time.Duration {
	if s.TimeoutMS > 0 {
		return time.Duration(s.TimeoutMS) * time.Millisecond
	}
	if s.Transport == mcpreg.TransportHTTP {
		return defaultHTTPTimeout
	}
	return defaultLocalTimeout
}
