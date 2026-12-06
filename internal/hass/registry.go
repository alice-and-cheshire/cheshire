package hass

// registry.go reads HA's registries: entities, devices, areas and Assist exposure.
// The only complete way to learn an entity's area; REST gives only states.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// registryTTL: the inventory snapshot calls Devices and Areas back to back: one WS connection
// for both, and the voice does not need freshness to the second.
const registryTTL = 5 * time.Second

// registryDeadline: the four lists of a big home arrive in a fraction of a second.
const registryDeadline = 15 * time.Second

// RegistryEntry is an entity registry entry: device, area and aliases.
// In newer HA (2026.x) the area is assigned to the DEVICE, while the entity's
// is empty and DeviceID links them (found live on 2026-10-26: REST
// /api/config/entity_registry returns 404, and entities have area_id null).
type RegistryEntry struct {
	DeviceID string
	AreaID   string
	Aliases  []string
}

// Registry is a snapshot of HA's registries over one WS connection.
type Registry struct {
	// Entity: entity_id → device/area/aliases.
	Entity map[string]RegistryEntry
	// DeviceArea: device_id → area_id.
	DeviceArea map[string]string
	// AreaName: area_id → name (with the area's aliases after slashes).
	AreaName map[string]string
	// Exposed: entity_id → whether the entity is exposed to Assist. nil means HA did not say
	// (an old version): there is nothing to filter by.
	Exposed map[string]bool
}

func emptyRegistry() *Registry {
	return &Registry{Entity: map[string]RegistryEntry{}, DeviceArea: map[string]string{}, AreaName: map[string]string{}}
}

// Area is the entity's area: its own, or if empty, its device's area.
func (r *Registry) Area(entityID string) string {
	e := r.Entity[entityID]
	if e.AreaID == "" && e.DeviceID != "" {
		return r.DeviceArea[e.DeviceID]
	}
	return e.AreaID
}

// registryCached returns the registries cached for registryTTL. On an error with a live cache, the cache is returned:
// the registry is not essential for states, and a stale area is better than none.
func (h *Client) registryCached(ctx context.Context) (*Registry, error) {
	h.regMu.Lock()
	defer h.regMu.Unlock()
	if h.registry != nil && time.Since(h.regAt) < registryTTL {
		return h.registry, nil
	}
	reg, err := h.loadRegistry(ctx)
	if err != nil {
		if h.registry != nil {
			return h.registry, nil
		}
		return nil, err
	}
	h.registry, h.regAt = reg, time.Now()
	return reg, nil
}

// Each registry list: a WS command and parsing its result into the snapshot. A list an
// old HA does not know (success=false) is simply skipped.
var registryLists = []struct {
	kind  string
	apply func(reg *Registry, raw json.RawMessage) error
}{
	{"config/entity_registry/list", applyEntities},
	{"config/device_registry/list", applyDevices},
	{"config/area_registry/list", applyAreas},
	{"homeassistant/expose_entity/list", applyExposed},
}

// loadRegistry loads all lists over one connection.
func (h *Client) loadRegistry(ctx context.Context) (*Registry, error) {
	conn, err := h.wsDial(ctx, registryDeadline)
	if err != nil {
		return nil, err
	}
	defer conn.close()
	cmds := make([]map[string]any, len(registryLists))
	for i, l := range registryLists {
		cmds[i] = map[string]any{"type": l.kind}
	}
	results, err := conn.exchange(cmds)
	if err != nil {
		return nil, err
	}
	reg := emptyRegistry()
	for i, l := range registryLists {
		res := results[i]
		if !res.Success || len(res.Result) == 0 {
			continue
		}
		if err := l.apply(reg, res.Result); err != nil {
			return nil, fmt.Errorf("ha ws: %s: %w", l.kind, err)
		}
	}
	return reg, nil
}

// applyEntities: aliases are empty here, HA 2026.x does not return them in list (found live on
// 2026-10-26), EntityAliasesBatch fetches them with per-entity get.
func applyEntities(reg *Registry, raw json.RawMessage) error {
	var list []struct {
		EntityID string `json:"entity_id"`
		DeviceID string `json:"device_id"`
		AreaID   string `json:"area_id"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, e := range list {
		reg.Entity[e.EntityID] = RegistryEntry{DeviceID: e.DeviceID, AreaID: e.AreaID}
	}
	return nil
}

func applyDevices(reg *Registry, raw json.RawMessage) error {
	var list []struct {
		ID     string `json:"id"`
		AreaID string `json:"area_id"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, d := range list {
		reg.DeviceArea[d.ID] = d.AreaID
	}
	return nil
}

// applyAreas: an area's aliases follow the name after slashes, so the model recognises «Спальня» in
// «bedroom / Спальня» and passes the English part to HA tools.
func applyAreas(reg *Registry, raw json.RawMessage) error {
	var list []struct {
		AreaID  string   `json:"area_id"`
		Name    string   `json:"name"`
		Aliases []string `json:"aliases"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, a := range list {
		name := a.Name
		if len(a.Aliases) > 0 {
			name += " / " + strings.Join(a.Aliases, " / ")
		}
		reg.AreaName[a.AreaID] = name
	}
	return nil
}

// applyExposed: not a single exposed entity more likely means another response format than
// such a home: an empty device list is worse than no filter.
func applyExposed(reg *Registry, raw json.RawMessage) error {
	var out struct {
		ExposedEntities map[string]map[string]bool `json:"exposed_entities"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	flags := make(map[string]bool, len(out.ExposedEntities))
	anyExposed := false
	for id, assistants := range out.ExposedEntities {
		flags[id] = assistants["conversation"]
		anyExposed = anyExposed || flags[id]
	}
	if anyExposed {
		reg.Exposed = flags
	}
	return nil
}
