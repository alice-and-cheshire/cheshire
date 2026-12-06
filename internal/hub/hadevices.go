// hadevices.go — the stations' device_ids in the HA registry. The hub announces stations through
// MQTT discovery (identifiers ["cheshire_<node>"]), HA creates devices for them, and the hub finds
// their ids by reading the registry. The agent needs the id for the conversation API
// (agent.Request.DeviceID): HA runs «включи свет» without a room in the station's room, as with its
// own voice satellites.
package hub

import (
	"context"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
)

// How often to look: until all are found, once a minute (HA creates the device seconds after
// discovery), then once every half hour (a station may have been deleted and created again).
const (
	haDevicesRetry   = time.Minute
	haDevicesRefresh = 30 * time.Minute
)

// haDeviceLookup — the HA device registry (internal/hass.Client).
type haDeviceLookup interface {
	DevicesByIdentifier(ctx context.Context, domain string, ids []string) (map[string]string, error)
}

type haDevices struct {
	mu   sync.Mutex
	byID map[string]string // station device_id → device_id in HA
}

// haDeviceID — the station's device_id in HA; "" if not known yet.
func (c *core) haDeviceID(deviceID string) string {
	c.haDev.mu.Lock()
	defer c.haDev.mu.Unlock()
	return c.haDev.byID[deviceID]
}

// StartHADevices — looks up the stations' devices in the HA registry. Without HA or without the
// MQTT face there is nothing to look for: discovery creates the devices in HA.
func (h *Hub) StartHADevices(ctx context.Context, lookup haDeviceLookup) {
	if lookup == nil || h.cfg.MQTT.Broker == "" {
		return
	}
	go func() {
		for {
			wait := haDevicesRefresh
			if !h.c.resolveHADevices(ctx, lookup) {
				wait = haDevicesRetry
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}

// resolveHADevices — one pass; true means every station of the registry was found.
func (c *core) resolveHADevices(ctx context.Context, lookup haDeviceLookup) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	list := c.reg.List()
	ids := make([]string, 0, len(list))
	for _, st := range list {
		ids = append(ids, hamqtt.DeviceIdentifier(st.DeviceID))
	}
	found, err := lookup.DevicesByIdentifier(ctx, "mqtt", ids)
	if err != nil {
		c.log.Debug("ha devices: registry unavailable", "err", err)
		return false
	}
	next := map[string]string{}
	for _, st := range list {
		if id := found[hamqtt.DeviceIdentifier(st.DeviceID)]; id != "" {
			next[st.DeviceID] = id
		}
	}
	c.haDev.mu.Lock()
	changed := len(next) != len(c.haDev.byID)
	for k, v := range next {
		changed = changed || c.haDev.byID[k] != v
	}
	c.haDev.byID = next
	c.haDev.mu.Unlock()
	if changed {
		c.log.Info("ha devices", "found", len(next), "stations", len(list))
	}
	return len(next) == len(list)
}
