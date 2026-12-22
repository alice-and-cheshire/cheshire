package inventory

// describe.go — an entity's name and room as spoken: home_control names the rooms a command
// reached and the lamps it could not switch (issue #8: «Не смогла выключить: Лампа у окна»). Every
// entity of the snapshot, unavailable ones included: those are exactly the ones that fail.

import (
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
)

// place — an entity's friendly name and the spoken name of its room.
type place struct{ name, area string }

func placesOf(devices []hass.Device, areas map[string]string) map[string]place {
	out := make(map[string]place, len(devices))
	for _, d := range devices {
		p := place{area: spokenArea(areas[d.AreaID])}
		if d.FriendlyName != "" && !strings.EqualFold(d.FriendlyName, d.EntityID) {
			p.name = d.FriendlyName
		}
		out[d.EntityID] = p
	}
	return out
}

// spokenArea — the room as the speaker says it: the Russian name of a typical English one
// («bedroom» → «Спальня»), otherwise the name from HA.
func spokenArea(name string) string {
	if ru, ok := roomRu[strings.ToLower(strings.TrimSpace(name))]; ok {
		return ru
	}
	return name
}

// Describe — the friendly name and the room of an entity from the last snapshot; "" for what is
// not known (no snapshot yet, no name or no room in HA).
func (inv *Inventory) Describe(entityID string) (name, area string) {
	if inv == nil {
		return "", ""
	}
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	p := inv.places[entityID]
	return p.name, p.area
}
