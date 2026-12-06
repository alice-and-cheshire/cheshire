package mcpserver

// tools.go: integration tools on the built-in servers. An integration provides the name, the
// description, the argument and result types and Run; MCP derives the schemas from the types, so
// the model sees the same tool it saw when every integration registered itself (mcp.go in its
// package, before plan step 6; testdata/tools.golden.json pins this).

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addTool registers the tool name on s. readOnly is a hint to clients that the tool changes
// nothing. An error from run reaches the model as a tool error.
func addTool[A, R any](s *mcp.Server, name, description string, readOnly bool, run func(context.Context, A) (R, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}},
		func(ctx context.Context, _ *mcp.CallToolRequest, args A) (*mcp.CallToolResult, R, error) {
			r, err := run(ctx, args)
			return nil, r, err
		})
}

// answers wraps the Run of an integration that reports a refusal in the answer itself (the error field), not as an error.
func answers[A, R any](run func(context.Context, A) R) func(context.Context, A) (R, error) {
	return func(ctx context.Context, args A) (R, error) { return run(ctx, args), nil }
}
