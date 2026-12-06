// Package mcpserver holds Cheshire's built-in MCP servers, docs/architecture.md §5.3. Today there
// is one, the calculator; weather, currency rates, to-do lists, transport, events and jokes became
// external servers (docs/mcp.md, "Recommended external servers"). The hub runs the built-ins in
// its own process and talks to them with the same client as to other servers
// (internal/mcpclient); cmd/cheshire-mcp serves any of them over stdio or Streamable HTTP.
//
// A server is a thin wrapper: an integration provides a name, a description, types and Run, and
// one function here registers them (tools.go). The name catalog and dependency assembly live here
// too.
package mcpserver

import (
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/calc"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Deps is what the built-in servers are built from. The hub passes its clock and log,
// cmd/cheshire-mcp builds them from the environment.
type Deps struct {
	Log *slog.Logger
	// Now is the home clock (HOME_TIMEZONE zone); nil means the process clock.
	Now func() time.Time
	// Version is the version in serverInfo.
	Version string
}

// Builtin is a built-in server.
type Builtin struct {
	// Name is the name in the registry (mcpreg.Server.Builtin) and in `cheshire-mcp serve <name>`.
	Name string
	// Title is the name for people (shown in the web UI, so it is Russian).
	Title string
	// Tools are the names of its tools, the same the model sees (prompt, child mode, turn log).
	Tools []string
	// Timeout caps one call when the integration has its own retries and requests longer than
	// the shared 10 s; 0 means the client default.
	Timeout time.Duration

	add func(s *mcp.Server, d Deps) error
}

// builtins in order: this is their order in the registry, and the first one in the registry
// keeps a tool name on a clash.
var builtins = []Builtin{
	{Name: "calc", Title: "Калькулятор", Tools: []string{calc.ToolName},
		add: func(s *mcp.Server, d Deps) error {
			c := &calc.Calculator{Now: d.Now}
			addTool(s, calc.ToolName, calc.Description, true, answers(c.Run))
			return nil
		}},
}

// List returns all built-in servers in order.
func List() []Builtin { return slices.Clone(builtins) }

// Lookup returns a built-in server by name.
func Lookup(name string) (Builtin, bool) {
	for _, b := range builtins {
		if b.Name == name {
			return b, true
		}
	}
	return Builtin{}, false
}

// New builds the built-in server name. Every call is a new instance with its own state; the only
// thing they share is what came in d.
func New(name string, d Deps) (*mcp.Server, error) {
	b, ok := Lookup(name)
	if !ok {
		return nil, fmt.Errorf("unknown built-in MCP server %q", name)
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	version := d.Version
	if version == "" {
		version = "dev"
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "cheshire-" + name, Title: b.Title, Version: version}, nil)
	if err := b.add(s, d); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return s, nil
}
