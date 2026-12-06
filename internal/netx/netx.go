// Package netx holds network helpers with no dependencies inside the module: the agent,
// cmd/cheshire-hub and the standalone MCP server (cmd/cheshire-mcp) use them; the latter has no
// reason to pull in the agent with its model SDKs for one HTTP client (plan step 5).
package netx

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"
)

// IPv4Client is a client that uses IPv4 only: the cluster DNS returns only AAAA for open-meteo
// (a live A record exists too), and IPv6 does not get out of the cluster (evening timeouts of
// "weather in Moscow", 2026-10-27). The jokes go through the same client.
func IPv4Client() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if strings.HasPrefix(network, "tcp") && !strings.HasSuffix(network, "4") {
					network = "tcp4"
				}
				return dialer.DialContext(ctx, network, addr)
			},
		},
	}
}
