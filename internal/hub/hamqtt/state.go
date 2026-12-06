// state.go — the stations' state into HA topics: availability, volume, microphone, sensors,
// buttons and schedules. All methods accept a nil client (MQTT off).
package hamqtt

import (
	"encoding/json"
	"fmt"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// DeviceInfo — what HA knows about a station's device.
type DeviceInfo struct {
	Name, Firmware, Platform string
	// Room — the room from the hub's registry: it gives the predictable entity_id of «Сказать»
	// (notify.cheshire_<room>) that automations refer to.
	Room string
}

// Announce — a station is connected: publishes (or updates) the device and "online".
func (c *Client) Announce(deviceID string, info DeviceInfo) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.devices[deviceID] = device(info)
	c.mu.Unlock()
	c.publishDevice(deviceID)
	c.publish(deviceID, "availability", "online", true)
}

// Offline — the station's session dropped: the device becomes unavailable.
func (c *Client) Offline(deviceID string) {
	if c == nil {
		return
	}
	c.publish(deviceID, "availability", "offline", true)
}

// Telemetry — station metrics into HA sensors. New firmware (system_uptime) also reports the
// microphone and volume: they seed the HA state after a hub restart.
func (c *Client) Telemetry(deviceID string, tm *stationv1.Telemetry) {
	if c == nil || tm == nil {
		return
	}
	if tm.WifiRssiDbm != 0 {
		c.publish(deviceID, "rssi", fmt.Sprintf("%d", tm.WifiRssiDbm), false)
	}
	if tm.SocTempC != 0 {
		c.publish(deviceID, "temperature", fmt.Sprintf("%.1f", tm.SocTempC), false)
	}
	if tm.IlluminancePresent || tm.IlluminanceLux != 0 {
		c.publish(deviceID, "illuminance", fmt.Sprintf("%.0f", tm.IlluminanceLux), false)
	}
	if tm.MemAvailableBytes != 0 {
		c.publish(deviceID, "memory", fmt.Sprintf("%d", tm.MemAvailableBytes>>20), false)
	}
	if tm.SystemUptime != nil {
		c.Volume(deviceID, tm.Volume, tm.Muted)
	}
}

// Volume — a station's volume and microphone (VolumeChanged, fresh telemetry).
func (c *Client) Volume(deviceID string, level uint32, muted bool) {
	if c == nil {
		return
	}
	c.publish(deviceID, "volume", fmt.Sprintf("%d", level), true)
	state := "unmute"
	if muted {
		state = "mute"
	}
	c.publish(deviceID, "mute", state, true)
}

// Button — a station button press into an event entity (HA automations without integrations).
func (c *Client) Button(deviceID, button, gesture string) {
	if c == nil {
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"event_type": button + "_" + gesture,
		"button":     button,
		"gesture":    gesture,
	})
	c.publish(deviceID, "buttons", string(payload), false)
}

// Schedules — a snapshot of the station's schedules into sensors: the count (state) + a list in
// the attributes, the nearest per kind as timestamp sensors (HA draws a countdown). Empty is an
// empty string: the sensor becomes unknown.
func (c *Client) Schedules(deviceID string, list []*stationv1.TimerInfo) {
	if c == nil {
		return
	}
	next := map[string]time.Time{}
	var items []map[string]string
	for _, t := range list {
		at := t.GetAt().AsTime()
		items = append(items, map[string]string{
			"kind": t.GetKind(), "label": t.GetLabel(),
			"at": at.Format("02.01 15:04"),
		})
		if cur, ok := next[t.GetKind()]; !ok || at.Before(cur) {
			next[t.GetKind()] = at
		}
	}
	state, _ := json.Marshal(map[string]int{"count": len(list)})
	c.publish(deviceID, "schedules_state", string(state), true)
	attrs, _ := json.Marshal(map[string]any{"items": items})
	c.publish(deviceID, "schedules_attrs", string(attrs), true)
	for kind, suffix := range map[string]string{
		"timer": "next_timer", "alarm": "next_alarm", "reminder": "next_reminder",
	} {
		if at, ok := next[kind]; ok {
			c.publish(deviceID, suffix, at.Format(time.RFC3339), true)
		} else {
			c.publish(deviceID, suffix, "", true)
		}
	}
}

// ScheduleFired — a schedule firing into an HA event entity.
func (c *Client) ScheduleFired(deviceID, kind, label string) {
	if c == nil {
		return
	}
	payload, _ := json.Marshal(map[string]string{"event_type": kind, "label": label})
	c.publish(deviceID, "schedule_fired", string(payload), false)
}

// DND — the state of the do-not-disturb switch (retained: HA and a hub restart remember it).
func (c *Client) DND(deviceID string, on bool) {
	if c == nil {
		return
	}
	state := "OFF"
	if on {
		state = "ON"
	}
	c.publish(deviceID, "dnd", state, true)
}

// Ring — a station's ringing schedule.
type Ring struct {
	ID, Kind, Label string
	Since           time.Time
}

// Ringing — what is ringing on the station: the «Звонит» binary_sensor and a list in the attributes.
func (c *Client) Ringing(deviceID string, list []Ring) {
	if c == nil {
		return
	}
	state := "OFF"
	if len(list) > 0 {
		state = "ON"
	}
	items := make([]map[string]string, 0, len(list))
	for _, r := range list {
		items = append(items, map[string]string{"id": r.ID, "kind": r.Kind, "label": r.Label, "since": r.Since.UTC().Format(time.RFC3339)})
	}
	attrs, _ := json.Marshal(map[string]any{"items": items})
	c.publish(deviceID, "ringing_attrs", string(attrs), true)
	c.publish(deviceID, "ringing", state, true)
}

// publish — a value into the station's topic. Retained values are remembered (repeated after a
// reconnect), and the same value is not sent again: telemetry every 30 s must not rewrite the
// retained volume every time.
func (c *Client) publish(deviceID, suffix, value string, retain bool) {
	topic := "cheshire/" + NodeID(deviceID) + "/" + suffix
	if retain {
		c.mu.Lock()
		prev, seen := c.retained[topic]
		c.retained[topic] = value
		c.mu.Unlock()
		if seen && prev == value {
			return
		}
	}
	c.enqueue(message{topic: topic, retain: retain, payload: value})
}
