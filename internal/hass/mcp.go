package hass

import (
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPTransport is HA's MCP server (the mcp_server integration with the Assist API): the tools
// Assist has for exposed entities. HA serves it stateless over
// Streamable HTTP without a GET stream, hence DisableStandaloneSSE.
func (h *Client) MCPTransport() mcp.Transport {
	return &mcp.StreamableClientTransport{
		Endpoint: h.URL + "/api/mcp",
		HTTPClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: bearer{token: h.Token, base: http.DefaultTransport},
		},
		DisableStandaloneSSE: true,
	}
}

type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}
