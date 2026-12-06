package mcpclient

// status.go: what the integrations page shows: the state of each server, its tools and why one of
// them is not with the model; and testing a record before saving it.

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerStatus is a registry server in the UI.
type ServerStatus struct {
	Server mcpreg.Server
	State  State
	Error  string
	// Since is when State began; Listed is when the tool list was refreshed.
	Since  time.Time
	Listed time.Time
	// Shadowed: the record has no effect, its id is taken by a record from a higher place.
	Shadowed bool
	Tools    []ToolStatus
}

// Status returns all registry records in order, then the dropped ones.
func (m *Manager) Status() []ServerStatus {
	snap := m.tools.Load()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ServerStatus, 0, len(m.registry)+len(m.shadowed))
	for _, s := range m.registry {
		st := ServerStatus{Server: s.Clone(), State: StateDisabled}
		if c := m.conns[s.ID]; c != nil {
			c.mu.Lock()
			st.State, st.Error, st.Since, st.Listed = c.state, c.err, c.since, c.listed
			c.mu.Unlock()
			st.Tools = slices.Clone(snap.status[s.ID])
		}
		out = append(out, st)
	}
	for _, s := range m.shadowed {
		out = append(out, ServerStatus{Server: s.Clone(), State: StateDisabled, Shadowed: true})
	}
	return out
}

// TestResult is the outcome of testing a record.
type TestResult struct {
	Tools    []ToolStatus
	Duration time.Duration
	Server   *mcp.Implementation
}

// Test connects to the record s apart from the registry, fetches the tool list and disconnects.
// The tool names are checked against what the model sees now: which will pass and which would
// take someone else's name. A built-in server is built as a new instance.
func (m *Manager) Test(ctx context.Context, s mcpreg.Server) (TestResult, error) {
	if err := s.Validate(); err != nil {
		return TestResult{}, err
	}
	start := time.Now()
	c := &conn{m: m, reg: s.Clone(), kick: make(chan struct{}, 1), broken: make(chan error, 1)}
	sess, closeFn, err := c.connect(ctx)
	if err != nil {
		return TestResult{}, fmt.Errorf("connect: %w", err)
	}
	defer closeFn()
	lctx, cancel := context.WithTimeout(ctx, m.opts.ConnectTimeout)
	defer cancel()
	var tools []*mcp.Tool
	for t, err := range sess.Tools(lctx, nil) {
		if err != nil {
			return TestResult{}, fmt.Errorf("tools/list: %w", err)
		}
		tools = append(tools, t)
	}
	res := TestResult{Duration: time.Since(start)}
	if ir := sess.InitializeResult(); ir != nil {
		res.Server = ir.ServerInfo
	}
	owners := m.owners(s.ID)
	for _, t := range tools {
		exposed, ok := exposedName(s, t.Name)
		st := ToolStatus{Name: t.Name, Exposed: exposed, Description: t.Description, Status: ToolActive,
			Private: slices.Contains(s.PrivateTools, t.Name)}
		switch {
		case len(s.Tools) > 0 && !slices.Contains(s.Tools, t.Name):
			st.Status = ToolNotListed
		case m.opts.Filter != nil && !m.opts.Filter(s, t.Name):
			st.Status = ToolFiltered
		case slices.Contains(s.DisabledTools, t.Name):
			st.Status = ToolDisabled
		case !ok:
			st.Status = ToolBadName
		case owners[exposed] != "":
			st.Status, st.Owner = ToolCollision, owners[exposed]
		}
		res.Tools = append(res.Tools, st)
	}
	return res, nil
}

// owners returns who holds tool names for the model now, except the server self: the hub and other servers.
func (m *Manager) owners(self string) map[string]string {
	out := map[string]string{}
	for _, name := range m.opts.Reserved {
		out[name] = "hub"
	}
	snap := m.tools.Load()
	for id, list := range snap.status {
		if id == self {
			continue
		}
		for _, t := range list {
			if t.Status == ToolActive {
				out[t.Exposed] = id
			}
		}
	}
	return out
}
