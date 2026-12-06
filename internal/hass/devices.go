package hass

import "context"

// Device is an entity's state enriched with the area and aliases from
// HA's registries (entity + device: in newer HA the area is assigned to the
// device). If the registries are unavailable, AreaID is empty and there are no aliases:
// a list without areas is better than none.
type Device struct {
	EntityID     string
	FriendlyName string
	State        string
	AreaID       string
	DeviceClass  string
	Aliases      []string
	// Hidden means the entity is not exposed to Assist. A boundary the owner drew
	// in HA's settings: what the agent must not control.
	Hidden bool
	// Exposed means HA confirmed the entity is exposed. Not the same as !Hidden: when
	// HA said nothing, the entity may get into the prompt but cannot be controlled directly.
	Exposed bool
}

// Devices returns all /api/states entities with areas from the WS registry. No aliases here:
// HA 2026.x returns them only one entity at a time, and there are a thousand of them, so the inventory fetches
// them with EntityAliasesBatch for those that make it into the prompt.
func (h *Client) Devices(ctx context.Context) ([]Device, error) {
	states, err := h.states(ctx)
	if err != nil {
		return nil, err
	}
	reg, regErr := h.registryCached(ctx)
	if regErr != nil {
		// States matter more than the registry: a station with no areas in the prompt is better
		// than a dead prompt.
		reg = emptyRegistry()
	}
	out := make([]Device, 0, len(states))
	for _, s := range states {
		friendly, _ := s.Attributes["friendly_name"].(string)
		dc, _ := s.Attributes["device_class"].(string)
		out = append(out, Device{
			EntityID:     s.EntityID,
			FriendlyName: friendly,
			State:        s.State,
			AreaID:       reg.Area(s.EntityID),
			DeviceClass:  dc,
			Aliases:      reg.Entity[s.EntityID].Aliases,
			Hidden:       reg.Exposed != nil && !reg.Exposed[s.EntityID],
			Exposed:      reg.Exposed[s.EntityID],
		})
	}
	return out, nil
}

// Areas returns the areas from the area registry (WS): id → name (+ aliases after
// slashes, if set). No registry or it cannot be read means an empty map.
func (h *Client) Areas(ctx context.Context) map[string]string {
	reg, err := h.registryCached(ctx)
	if err != nil {
		return map[string]string{}
	}
	return reg.AreaName
}

// Registry is a snapshot of the registries (cached): for whoever needs more than Devices and Areas,
// for example to check whether an entity is exposed to Assist.
func (h *Client) Registry(ctx context.Context) (*Registry, error) {
	return h.registryCached(ctx)
}
