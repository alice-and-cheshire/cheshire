package agent

// env_mcp.go is where the agent meets the hub's MCP client (docs/architecture.md §5): which tools
// of the Home Assistant MCP server suit the agent and which span a call runs under. The hub takes HA
// from the MCP server registry (internal/mcpclient).

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel/trace"
	adkagent "google.golang.org/adk/v2/agent"
)

// HomeTool reports an HA MCP server tool that suits the agent: no timers and announcements,
// which need an Assist satellite (the agent has none, they would only fail). The filter of the hub's
// MCP registry for the HA server.
func HomeTool(name string) bool {
	return !strings.Contains(name, "Timer") && !strings.Contains(name, "Broadcast")
}

// ToolSpanContext is the tool context with this call's "tool <name>" span (calls.go): the MCP
// client opens its mcp.call under it. Outside a turn the context is returned as is.
func ToolSpanContext(ctx adkagent.Context) context.Context {
	l := callLogFrom(ctx)
	if l == nil {
		return ctx
	}
	l.mu.Lock()
	var span trace.Span
	if e := l.byID[ctx.FunctionCallID()]; e != nil {
		span = e.span
	}
	l.mu.Unlock()
	if span == nil {
		return ctx
	}
	return trace.ContextWithSpan(ctx, span)
}
