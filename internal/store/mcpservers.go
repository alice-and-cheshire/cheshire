package store

// mcpservers.go: MCP servers added in the UI (mcpreg.Store, docs/architecture.md §5.5). A record
// is a JSON mcpreg.Server; the Env and Headers values (tokens, Authorization) are encrypted one by
// one, so the rest stays readable when inspecting the database.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
)

func mcpWhere(id, part, key string) string { return "mcp_servers/" + id + "/" + part + "/" + key }

// ListMCPServers returns the records in order; secrets are decrypted (those that do not decrypt are empty).
func (c *Conn) ListMCPServers(ctx context.Context) ([]mcpreg.Server, error) {
	rows, err := c.query(ctx, `SELECT id, body FROM mcp_servers ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []mcpreg.Server
	for rows.Next() {
		var id, body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		var s mcpreg.Server
		if err := json.Unmarshal([]byte(body), &s); err != nil {
			return nil, fmt.Errorf("mcp server %s: %w", id, err)
		}
		s.ID = id
		s.Env = c.openMap(id, "env", s.Env)
		s.Headers = c.openMap(id, "headers", s.Headers)
		s.Origin = mcpreg.OriginStore
		out = append(out, s)
	}
	return out, rows.Err()
}

// PutMCPServer adds or replaces a whole record; a new one goes to the end.
func (c *Conn) PutMCPServer(ctx context.Context, s mcpreg.Server) error {
	if err := s.Validate(); err != nil {
		return err
	}
	env, err := c.sealMap(s.ID, "env", s.Env)
	if err != nil {
		return err
	}
	headers, err := c.sealMap(s.ID, "headers", s.Headers)
	if err != nil {
		return err
	}
	s.Env, s.Headers, s.Origin = env, headers, ""
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	now := ms(c.now())
	return c.atomically(ctx, func(c *Conn) error {
		var pos int
		if err := c.queryRow(ctx, `SELECT COALESCE(MAX(position), -1) + 1 FROM mcp_servers`).Scan(&pos); err != nil {
			return err
		}
		_, err := c.exec(ctx, `INSERT INTO mcp_servers (id, body, position, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET body = excluded.body, updated_at = excluded.updated_at`, s.ID, string(body), pos, now, now)
		return err
	})
}

// DeleteMCPServer removes a record; a missing one gives mcpreg.ErrNotFound.
func (c *Conn) DeleteMCPServer(ctx context.Context, id string) error {
	res, err := c.exec(ctx, `DELETE FROM mcp_servers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("mcp server %s: %w", id, mcpreg.ErrNotFound)
	}
	return nil
}

func (c *Conn) sealMap(id, part string, m map[string]string) (map[string]string, error) {
	if len(m) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		sealed, err := c.seal(mcpWhere(id, part, k), v)
		if err != nil {
			return nil, err
		}
		out[k] = sealed
	}
	return out, nil
}

func (c *Conn) openMap(id, part string, m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		plain, err := c.open(mcpWhere(id, part, k), v)
		if err != nil {
			plain = ""
		}
		out[k] = plain
	}
	return out
}

// compile-time: the storage is the registry of MCP servers from the UI.
var _ mcpreg.Store = (*Store)(nil)

// metaMCPToolsOff holds the tools switched off in the UI (mcpreg.ToolSwitches): JSON {id: [names]}
// in meta rather than in the mcp_servers record, so tools of built-in and environment servers,
// which have no row in mcp_servers, can be switched off too. A table of its own for one map is not needed.
const metaMCPToolsOff = "mcp_tools_off"

// MCPToolsOff maps server id → switched-off tools.
func (c *Conn) MCPToolsOff(ctx context.Context) (map[string][]string, error) {
	raw, ok, err := c.Meta(ctx, metaMCPToolsOff)
	if err != nil || !ok {
		return map[string][]string{}, err
	}
	out := map[string][]string{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string][]string{}, fmt.Errorf("meta %s: %w", metaMCPToolsOff, err)
	}
	return out, nil
}

// SetMCPToolsOff replaces the list of server id; an empty one removes the server from the map.
func (c *Conn) SetMCPToolsOff(ctx context.Context, id string, tools []string) error {
	return c.atomically(ctx, func(c *Conn) error {
		off, err := c.MCPToolsOff(ctx)
		if err != nil {
			return err
		}
		if len(tools) == 0 {
			delete(off, id)
		} else {
			off[id] = tools
		}
		if len(off) == 0 {
			return c.DeleteMeta(ctx, metaMCPToolsOff)
		}
		body, err := json.Marshal(off)
		if err != nil {
			return err
		}
		return c.SetMeta(ctx, metaMCPToolsOff, string(body))
	})
}
