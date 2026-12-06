// Package mcpreg is the registry record of the MCP servers the hub connects to as a client
// (docs/architecture.md §5.5). The type is shared by two branches: the storage (STORE) keeps the
// records in the database and implements Store, the client (MCP) reads and connects them. The
// package has no dependencies, so neither branch waits for the other.
package mcpreg

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
)

// Transport is how the hub reaches the server.
type Transport string

const (
	// TransportBuiltin is a server from this repository, inside the hub process (Builtin is its name).
	TransportBuiltin Transport = "builtin"
	// TransportStdio is a process the hub starts itself (Command, Args, Env).
	TransportStdio Transport = "stdio"
	// TransportHTTP is Streamable HTTP at URL with the Headers.
	TransportHTTP Transport = "http"
)

// Origin is where a record comes from: it is edited only in its own place.
type Origin string

const (
	OriginBuiltin Origin = "builtin" // built in, switched on by a setting
	OriginEnv     Origin = "env"     // CHESHIRE_MCP_SERVERS, read-only in the UI
	OriginStore   Origin = "store"   // added in the UI
)

// Server is one MCP server.
type Server struct {
	// ID is the permanent name: [a-z0-9][a-z0-9-]{0,39}. Calls in the log and metrics are labelled with it.
	ID string `json:"id"`
	// Title is the name for people.
	Title     string    `json:"title,omitempty"`
	Transport Transport `json:"transport"`
	// Builtin is the name of a built-in server (cmd/cheshire-mcp list).
	Builtin string `json:"builtin,omitempty"`
	// Command, Args, Env start a stdio server. Env values are secrets.
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// URL, Headers: an HTTP server. Header values are secrets (Authorization).
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// DisableSSE: do not open the GET notification stream; stateless servers (HA) do not keep it.
	// Without it the tool list is refreshed only on the client's timer.
	DisableSSE bool `json:"disable_sse,omitempty"`

	Enabled bool `json:"enabled"`
	// Tools are the server tools the model sees (server names, without ToolPrefix); empty means all.
	Tools []string `json:"tools,omitempty"`
	// ToolPrefix is prepended to tool names for the model ("gh_" → gh_search): it separates
	// equal names of different servers. Empty for built-ins: the prompt and the log know their names.
	ToolPrefix string `json:"tool_prefix,omitempty"`
	// PrivateTools are tools (server names) whose arguments and results go into the turn log and
	// the log without their content.
	PrivateTools []string `json:"private_tools,omitempty"`
	// SendTurnContext: put the turn's station and room into the call's _meta (internal/turnmeta);
	// SharePerson: the person too. Yes for built-ins, no by default for others.
	SendTurnContext bool `json:"send_turn_context,omitempty"`
	SharePerson     bool `json:"share_person,omitempty"`
	// TimeoutMS caps one call, ms; 0 means the client default.
	TimeoutMS int `json:"timeout_ms,omitempty"`

	// Origin is where the record comes from; not stored, set by whoever returned it.
	Origin Origin `json:"origin,omitempty"`

	// DisabledTools are tools (server names) the administrator switched off in the UI. They live
	// apart from the record (ToolSwitches), so tools of built-in and environment servers, whose
	// records cannot be edited in the UI, can be switched off too. Not part of the record's JSON
	// (neither in the storage nor in CHESHIRE_MCP_SERVERS), and needs no reconnect (Equal ignores it).
	DisabledTools []string `json:"-"`
}

var (
	reID     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	rePrefix = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,15}$`)
)

// Validate reports whether the record can be connected.
func (s Server) Validate() error {
	if !reID.MatchString(s.ID) {
		return fmt.Errorf("mcp server %q: id must match %s", s.ID, reID)
	}
	var errs []error
	switch s.Transport {
	case TransportBuiltin:
		if s.Builtin == "" {
			errs = append(errs, errors.New("builtin: name is required"))
		}
	case TransportStdio:
		if s.Command == "" {
			errs = append(errs, errors.New("stdio: command is required"))
		}
	case TransportHTTP:
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("http: bad url %q", s.URL))
		}
	default:
		errs = append(errs, fmt.Errorf("unknown transport %q", s.Transport))
	}
	if s.ToolPrefix != "" && !rePrefix.MatchString(s.ToolPrefix) {
		errs = append(errs, fmt.Errorf("tool_prefix must match %s", rePrefix))
	}
	if s.TimeoutMS < 0 {
		errs = append(errs, errors.New("negative timeout"))
	}
	if s.SharePerson && !s.SendTurnContext {
		errs = append(errs, errors.New("share_person needs send_turn_context"))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("mcp server %s: %w", s.ID, err)
	}
	return nil
}

// ErrNotFound: no record with this ID.
var ErrNotFound = errors.New("mcp server not found")

// ToolSwitches holds the tools switched off in the UI, by server id (Server.DisabledTools). The
// storage implements it; without it tools cannot be switched off in the UI.
type ToolSwitches interface {
	// MCPToolsOff maps server id → switched-off tools.
	MCPToolsOff(ctx context.Context) (map[string][]string, error)
	// SetMCPToolsOff replaces the list of server id; an empty list removes the entry.
	SetMCPToolsOff(ctx context.Context, id string, tools []string) error
}

// Store holds the records added in the UI (Origin store). The storage implements it; Put replaces
// the whole record, and the storage encrypts the secrets (Env, Headers) itself.
type Store interface {
	ListMCPServers(ctx context.Context) ([]Server, error)
	PutMCPServer(ctx context.Context, s Server) error
	DeleteMCPServer(ctx context.Context, id string) error
}
