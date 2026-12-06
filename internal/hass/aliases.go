package hass

// aliases.go handles entity aliases through the WebSocket API: REST can only read
// states, and config/entity_registry/* is the only way to read and set
// aliases from code (in the UI these are the entity's «Псевдонимы»). Both our
// agent (the device list in the prompt) and HA's native Assist then understand the aliases: one name, two
// consumers.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// aliasesDeadline: a batch of get for a hundred entities arrives within a second; longer means HA
// is busy, and the inventory snapshot will do without aliases.
const aliasesDeadline = 20 * time.Second

// EntityAliases returns an entity's current aliases. HA 2026.x does not return them
// in list, only in per-entity get (found live on 2026-10-26).
func (h *Client) EntityAliases(ctx context.Context, entityID string) []string {
	return h.EntityAliasesBatch(ctx, []string{entityID})[entityID]
}

// EntityAliasesBatch returns the aliases of a group of entities over one WS connection. The
// inventory calls it for the filtered (voice) entities, not for all thousand. A failure
// is not an error: without aliases the device list is worse but alive, so we return what
// managed to arrive.
func (h *Client) EntityAliasesBatch(ctx context.Context, entityIDs []string) map[string][]string {
	out := map[string][]string{}
	if len(entityIDs) == 0 || !h.Configured() {
		return out
	}
	conn, err := h.wsDial(ctx, aliasesDeadline)
	if err != nil {
		return out
	}
	defer conn.close()
	cmds := make([]map[string]any, len(entityIDs))
	for i, eid := range entityIDs {
		cmds[i] = map[string]any{"type": "config/entity_registry/get", "entity_id": eid}
	}
	results, _ := conn.exchange(cmds) // a partial answer beats an empty one
	for i, eid := range entityIDs {
		res := results[i]
		if !res.Success {
			continue
		}
		var e struct {
			Aliases []*string `json:"aliases"`
		}
		if err := json.Unmarshal(res.Result, &e); err == nil {
			if names := aliasNames(e.Aliases); len(names) > 0 {
				out[eid] = names
			}
		}
	}
	return out
}

// aliasNames are the names without the service null. In HA 2026 a null in the alias list means
// "the entity's own name works too" (see SetEntityAliases).
func aliasNames(aliases []*string) []string {
	var out []string
	for _, a := range aliases {
		if a != nil && *a != "" {
			out = append(out, *a)
		}
	}
	return out
}

// errInvalidFormat means HA rejected the request schema (it does not know null in aliases).
var errInvalidFormat = errors.New("ha ws: invalid_format")

// SetEntityAliases replaces an entity's aliases (entity registry update).
//
// The list always includes null: in HA 2026 it means "the own name works too". Without it
// the entity can no longer be found by its own name: the lamp bedroom-lamp-1 with
// the alias «подсветка» would not turn on under any other name (a live case,
// 2026-11-04, when this tool wiped the null). An HA that does not know null gets the request
// without it.
func (h *Client) SetEntityAliases(ctx context.Context, entityID string, aliases []string) error {
	conn, err := h.wsDial(ctx, registryDeadline)
	if err != nil {
		return err
	}
	defer conn.close()
	withName := make([]*string, 0, len(aliases)+1)
	withName = append(withName, nil)
	for _, a := range aliases {
		withName = append(withName, &a)
	}
	err = conn.updateAliases(entityID, withName)
	if errors.Is(err, errInvalidFormat) {
		return conn.updateAliases(entityID, withName[1:])
	}
	return err
}

func (c *wsConn) updateAliases(entityID string, aliases []*string) error {
	results, err := c.exchange([]map[string]any{{
		"type":      "config/entity_registry/update",
		"entity_id": entityID,
		"aliases":   aliases,
	}})
	if err != nil {
		return fmt.Errorf("ha ws: update: %w", err)
	}
	m := results[0]
	if m.Type != "result" || !m.Success {
		if m.Error.Code == "invalid_format" {
			return fmt.Errorf("%w: %s", errInvalidFormat, m.Error.Message)
		}
		if m.Error.Message != "" {
			return fmt.Errorf("ha ws: %s: %s", m.Error.Code, m.Error.Message)
		}
		return fmt.Errorf("ha ws: update failed (%q)", m.Type)
	}
	return nil
}
