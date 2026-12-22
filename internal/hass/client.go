// Package hass is the Home Assistant client for everyone who needs the home from code: the agent's
// tools (internal/agent), the hub's inventory (the device snapshot for the prompt), weather and to-do
// lists. It lives in a separate package because
// it has its own reason to change, HA versions and their APIs, and none of them is about the agent.
//
// HA speaks over three channels, and each is needed for its own purpose:
//   - REST (/api/...): states, services, the conversation API; client.go, conversation.go;
//   - WebSocket (/api/websocket): entity/device/area registries, aliases and the weather
//     forecast, which REST does not have; ws.go, registry.go, aliases.go, forecast.go;
//   - MCP (/api/mcp): Assist tools for the model; mcp.go.
package hass

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// Client is one home. URL and Token are required for any call; HTTP is the REST client
// (the owner sets the timeouts: the agent's tools and the hub's inventory need different ones).
type Client struct {
	URL   string
	Token string
	HTTP  *http.Client

	// Registry cache (WS): Devices, Areas and the inventory call them back to back, and one
	// WS connection for several calls is cheaper than three.
	regMu    sync.Mutex
	regAt    time.Time
	registry *Registry
}

// Configured reports whether there is somewhere to go and something to go with. Without a token HA answers 401 to everything, and
// callers find it easier to ask in advance than to sort out errors.
func (h *Client) Configured() bool { return h != nil && h.URL != "" && h.Token != "" }

// state is an /api/states record.
type state struct {
	EntityID    string         `json:"entity_id"`
	State       string         `json:"state"`
	Attributes  map[string]any `json:"attributes"`
	LastUpdated time.Time      `json:"last_updated"`
}

func (h *Client) states(ctx context.Context) ([]state, error) {
	var out []state
	if err := h.call(ctx, http.MethodGet, "/api/states", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CallService calls an HA service: domain.service with data.
func (h *Client) CallService(ctx context.Context, domain, service string, data map[string]any) error {
	return h.call(ctx, http.MethodPost, "/api/services/"+domain+"/"+service, data, nil)
}

// StatusError is an HA answer other than 2xx: the config API says what is wrong with a config in
// Body (HTTP 400, {"message": "Message malformed: …"}), and 404 means there is no such item.
type StatusError struct {
	Path   string
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("home assistant %s: HTTP %d: %s", e.Path, e.Status, e.Body)
}

func (h *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := h.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("home assistant %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return &StatusError{Path: path, Status: resp.StatusCode, Body: string(bytes.TrimSpace(raw))}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
