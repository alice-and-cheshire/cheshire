package hass

// ws.go is HA's WebSocket API: the handshake and command exchange. A connection is single-use:
// registries, aliases and forecasts are rare operations, and keeping a socket open and watching
// its health costs more than opening a new one (tens of milliseconds on a LAN).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// wsHandshakeTimeout: a LAN connection opens in milliseconds; longer means HA is down,
// and a voice turn cannot wait for it.
const wsHandshakeTimeout = 10 * time.Second

// errNotConfigured: without a URL and token there is no point in calling HA.
var errNotConfigured = errors.New("home assistant is not configured")

// wsMsg is the HA WebSocket message envelope: type, success, error.
type wsMsg struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Result  json.RawMessage `json:"result"`
	Error   struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// wsConn is an authorised connection.
type wsConn struct {
	*websocket.Conn
	// lastID is the last command id: HA requires ids on a connection to only grow
	// (otherwise id_reuse), and the alias retry goes over the same socket.
	lastID int
}

// wsURL is the WebSocket API address from HA's base URL: the same scheme with ws instead of http.
func wsURL(base string) string {
	switch {
	case strings.HasPrefix(base, "https://"):
		base = "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		base = "ws://" + strings.TrimPrefix(base, "http://")
	default:
		base = "ws://" + base
	}
	return base + "/api/websocket"
}

// wsDial opens a connection and authorises: auth_required → auth → auth_ok.
// deadline bounds the whole exchange on this connection: a hung HA does not hold up the turn.
func (h *Client) wsDial(ctx context.Context, deadline time.Duration) (*wsConn, error) {
	if !h.Configured() {
		return nil, errNotConfigured
	}
	d := websocket.Dialer{HandshakeTimeout: wsHandshakeTimeout}
	conn, resp, err := d.DialContext(ctx, wsURL(h.URL), nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("ha ws: %w (http %d)", err, resp.StatusCode)
		}
		return nil, fmt.Errorf("ha ws: %w", err)
	}
	c := &wsConn{Conn: conn}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < deadline {
		deadline = time.Until(dl)
	}
	_ = conn.SetReadDeadline(time.Now().Add(deadline))
	_ = conn.SetWriteDeadline(time.Now().Add(deadline))
	if err := c.auth(h.Token); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *wsConn) auth(token string) error {
	var m wsMsg
	if err := c.ReadJSON(&m); err != nil || m.Type != "auth_required" {
		return fmt.Errorf("ha ws: expected auth_required, got %q (%v)", m.Type, err)
	}
	if err := c.WriteJSON(map[string]string{"type": "auth", "access_token": token}); err != nil {
		return fmt.Errorf("ha ws: auth: %w", err)
	}
	if err := c.ReadJSON(&m); err != nil {
		return fmt.Errorf("ha ws: auth reply: %w", err)
	}
	switch m.Type {
	case "auth_ok":
		return nil
	case "auth_invalid":
		return fmt.Errorf("ha ws: token rejected: %s", m.Message)
	default:
		return fmt.Errorf("ha ws: expected auth_ok, got %q", m.Type)
	}
}

// close says goodbye by the protocol: HA logs a warning for dropped sockets.
func (c *wsConn) close() {
	_ = c.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = c.Close()
}

// exchange sends the commands at once and collects the answers by id. HA 2026 runs
// commands in parallel and does NOT answer in the order they were sent, so pairing them in order
// is wrong. Each command's id is set here; the answer to the i-th command is in the i-th element
// (Type == "" means there was no answer). A read error is returned together with what managed to
// arrive: part of the answer is sometimes enough for the caller (aliases).
func (c *wsConn) exchange(cmds []map[string]any) ([]wsMsg, error) {
	out := make([]wsMsg, len(cmds))
	first := c.lastID + 1
	sent := 0
	for _, cmd := range cmds {
		c.lastID++
		cmd["id"] = c.lastID
		if err := c.WriteJSON(cmd); err != nil {
			if sent == 0 {
				return out, fmt.Errorf("ha ws: %v: %w", cmd["type"], err)
			}
			break
		}
		sent++
	}
	for got := 0; got < sent; {
		var m wsMsg
		if err := c.ReadJSON(&m); err != nil {
			return out, fmt.Errorf("ha ws: reading results: %w", err)
		}
		i := m.ID - first
		if i < 0 || i >= sent || m.Type == "event" || out[i].Type != "" {
			continue // an event outside our requests or a duplicate: do not hang on them
		}
		if m.Type == "" {
			m.Type = "result"
		}
		out[i] = m
		got++
	}
	return out, nil
}
