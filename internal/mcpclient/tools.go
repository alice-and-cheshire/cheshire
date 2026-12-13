package mcpclient

// tools.go: the servers' tools for the agent: a snapshot of "what the model sees now" (who took a
// name, what is hidden and why) and an ADK tool over tools/call.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"
)

// Why a server tool is or is not with the model.
const (
	ToolActive    = "active"     // with the model
	ToolNotListed = "not_listed" // not in the record's Tools
	ToolFiltered  = "filtered"   // hidden by a hub rule (Options.Filter)
	ToolDisabled  = "disabled"   // switched off by the administrator in the UI (Server.DisabledTools)
	ToolBadName   = "bad_name"   // the prefixed name is not valid for the model
	ToolCollision = "collision"  // the name is taken by the hub or a server higher in the registry
	ToolRestart   = "restart"    // private, and the agent does not know it until a restart
)

// ToolStatus is a server tool in the UI.
type ToolStatus struct {
	// Name is the name on the server; Exposed is the name for the model (with ToolPrefix).
	Name        string `json:"name"`
	Exposed     string `json:"exposed"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
	// Owner is who took the name on ToolCollision: "hub" or a server id.
	Owner   string `json:"owner,omitempty"`
	Private bool   `json:"private,omitempty"`
}

// snapshot holds the model's tools and their breakdown; rebuilt on every change.
type snapshot struct {
	tools  []tool.Tool
	names  []string
	status map[string][]ToolStatus
}

// reName is a tool name the models accept (Anthropic, OpenAI): Latin letters, digits, _ and -.
var reName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// exposedName is the model's name for a server tool: the record's prefix plus the name with
// everything but Latin letters, digits, _ and - replaced by _ (MCP names can have dots). false
// means it is not usable.
func exposedName(s mcpreg.Server, name string) (string, bool) {
	var b strings.Builder
	b.WriteString(s.ToolPrefix)
	for _, r := range name {
		if r < 0x80 && (r == '_' || r == '-' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z')) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	return out, reName.MatchString(out)
}

// rebuild rebuilds the snapshot from the registry and the connection caches.
func (m *Manager) rebuild() {
	m.mu.Lock()
	defer m.mu.Unlock()
	owner := map[string]string{}
	for _, name := range m.opts.Reserved {
		owner[name] = "hub"
	}
	snap := &snapshot{status: map[string][]ToolStatus{}}
	for _, s := range m.registry {
		c := m.conns[s.ID]
		if c == nil {
			continue
		}
		c.mu.Lock()
		ready, list := c.state == StateReady, c.tools
		c.mu.Unlock()
		if !ready {
			continue
		}
		var statuses []ToolStatus
		for _, t := range list {
			exposed, ok := exposedName(s, t.Name)
			st := ToolStatus{Name: t.Name, Exposed: exposed, Description: t.Description,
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
			case owner[exposed] != "":
				st.Status, st.Owner = ToolCollision, owner[exposed]
				if key := s.ID + "/" + exposed; !m.warned[key] {
					m.warned[key] = true
					m.log.Warn("mcp tool name is taken, the tool is not offered to the model",
						"mcp_server", s.ID, "tool", exposed, "taken_by", st.Owner)
				}
			case st.Private && !m.private[exposed]:
				st.Status = ToolRestart
			default:
				st.Status = ToolActive
				owner[exposed] = s.ID
				snap.names = append(snap.names, exposed)
				snap.tools = append(snap.tools, newTool(c, t, exposed))
			}
			statuses = append(statuses, st)
		}
		snap.status[s.ID] = statuses
	}
	m.tools.Store(snap)
}

// Toolset returns the tools of all servers as one ADK set for agent.Config.Toolsets. It returns
// the snapshot, never waits and never fails: a crashed server simply provides no tools.
func (m *Manager) Toolset() tool.Toolset { return toolset{m} }

type toolset struct{ m *Manager }

func (toolset) Name() string { return "mcp" }

func (t toolset) Tools(adkagent.ReadonlyContext) ([]tool.Tool, error) {
	return t.m.tools.Load().tools, nil
}

// mcpTool is a server tool for ADK.
type mcpTool struct {
	c       *conn
	name    string // on the server
	exposed string // for the model
	decl    *genai.FunctionDeclaration
}

func newTool(c *conn, t *mcp.Tool, exposed string) *mcpTool {
	decl := &genai.FunctionDeclaration{Name: exposed, Description: t.Description}
	// A nil schema must stay a nil interface: otherwise "parameters": null goes into the request.
	if t.InputSchema != nil {
		decl.ParametersJsonSchema = t.InputSchema
	}
	if t.OutputSchema != nil {
		decl.ResponseJsonSchema = t.OutputSchema
	}
	return &mcpTool{c: c, name: t.Name, exposed: exposed, decl: decl}
}

func (t *mcpTool) Name() string                            { return t.exposed }
func (t *mcpTool) Description() string                     { return t.decl.Description }
func (t *mcpTool) IsLongRunning() bool                     { return false }
func (t *mcpTool) Declaration() *genai.FunctionDeclaration { return t.decl }

func (t *mcpTool) ProcessRequest(_ adkagent.Context, req *model.LLMRequest) error {
	return toolutils.PackTool(req, t)
}

// Run calls the tool on the server. The result is what the model would see from an ADK tool: the
// structuredContent object as is (our servers answer with it, and the turn log counts an error
// field in it as a failure), otherwise the text in the output field, as ADK mcptoolset does. A
// tool error (isError) is a Go error: ADK gives it to the model in the error field.
func (t *mcpTool) Run(ctx adkagent.Context, args any) (map[string]any, error) {
	parent := context.Context(ctx)
	if t.c.m.opts.SpanContext != nil {
		parent = t.c.m.opts.SpanContext(ctx)
	}
	return t.invoke(parent, args)
}

// invoke makes the call with a span and metrics; ctx carries the turn (station, person) for _meta.
func (t *mcpTool) invoke(ctx context.Context, args any) (map[string]any, error) {
	call := t.c.m.tel.start(ctx, t.c.reg.ID, t.exposed)
	res, outcome, err := t.call(call.ctx, args)
	call.end(outcome, err)
	return res, err
}

func (t *mcpTool) call(ctx context.Context, args any) (map[string]any, string, error) {
	sess := t.c.current()
	if sess == nil {
		return nil, outcomeUnavailable, fmt.Errorf("server %s is unavailable right now", t.c.reg.ID)
	}
	limit := timeout(t.c.reg)
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	params := &mcp.CallToolParams{Name: t.name, Arguments: t.c.reg.WithArgDefaults(t.name, args)}
	res, err := sess.CallTool(cctx, params)
	if errors.Is(err, mcp.ErrSessionMissing) && cctx.Err() == nil {
		// The server forgot the session (it restarted): it did not execute the call, so the call
		// can be repeated on a new one; the connection reconnects at once and the call waits for
		// it. Other breaks are not retried: the call may have arrived, and "add milk" twice is
		// worse than an error.
		t.c.markBroken(err)
		if fresh := t.c.awaitSession(cctx, sess, reconnectWait); fresh != nil {
			res, err = fresh.CallTool(cctx, params)
		}
	}
	switch {
	case err != nil && errors.Is(cctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		return nil, outcomeTimeout, fmt.Errorf("tool %s did not answer within %s", t.exposed, limit.Round(time.Second))
	case err != nil:
		if isConnError(err) {
			t.c.markBroken(err)
		}
		return nil, outcomeError, fmt.Errorf("tool %s: %w", t.exposed, err)
	case res.IsError:
		text := contentText(res.Content)
		if text == "" {
			text = "tool " + t.exposed + " returned an error"
		}
		return nil, outcomeToolError, errors.New(text)
	}
	if obj, ok := res.StructuredContent.(map[string]any); ok {
		return obj, outcomeOK, nil
	}
	if res.StructuredContent != nil {
		return map[string]any{"output": res.StructuredContent}, outcomeOK, nil
	}
	return map[string]any{"output": contentText(res.Content)}, outcomeOK, nil
}

// reconnectWait is how long a call waits for a new session after a break (within its own cap).
const reconnectWait = 5 * time.Second

// contentText renders the result content as text: text as is, the rest as a note.
func contentText(content []mcp.Content) string {
	var parts []string
	for _, c := range content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			parts = append(parts, fmt.Sprintf("[image %s, %d bytes]", c.MIMEType, len(c.Data)))
		case *mcp.AudioContent:
			parts = append(parts, fmt.Sprintf("[audio %s, %d bytes]", c.MIMEType, len(c.Data)))
		case *mcp.EmbeddedResource:
			if c.Resource != nil && c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
			} else if c.Resource != nil {
				parts = append(parts, "[resource "+c.Resource.URI+"]")
			}
		case *mcp.ResourceLink:
			parts = append(parts, "[resource "+c.URI+"]")
		}
	}
	return strings.Join(parts, "\n")
}
