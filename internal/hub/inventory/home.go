package inventory

// home.go: where the home is, from Home Assistant's zone.home. The agent names it in the prompt for
// «ближайший», «рядом» questions (issue #5), and problem reports scrub it (Vocabulary.Home). It moves
// rarely, so it is read once and then hourly, on the snapshot's tick; a failure keeps the last one.

import (
	"context"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
)

// homeEvery: how often zone.home is read again after a success.
const homeEvery = time.Hour

// Home is the home's coordinates from zone.home; false before the first reading or without HA.
func (inv *Inventory) Home() (hass.Place, bool) {
	if inv == nil {
		return hass.Place{}, false
	}
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	return inv.homePlace, !inv.homeAt.IsZero()
}

// refreshHome reads zone.home when it is due. Coordinates are personal: never in a log line.
func (inv *Inventory) refreshHome(ctx context.Context) {
	inv.mu.RLock()
	due := inv.homeAt.IsZero() || time.Since(inv.homeAt) >= homeEvery
	inv.mu.RUnlock()
	if !due {
		return
	}
	p, err := inv.home.HomeZone(ctx)
	if err != nil {
		inv.log.Debug("HA zone.home unavailable", "err", err)
		return
	}
	inv.mu.Lock()
	first := inv.homeAt.IsZero()
	inv.homePlace, inv.homeAt = p, time.Now()
	inv.mu.Unlock()
	if first {
		inv.log.Info("home location read from HA " + hass.HomeZoneID)
	}
}
