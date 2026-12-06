// commands.go — commands from HA: topics cheshire/<node>/volume/set | mute/set | stop | cancel/<kind> |
// alarm/stop | alarm/snooze.
package hamqtt

import (
	"strconv"
	"strings"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// cancelButtonKind — the button topic's suffix → the station's schedule kind. The buttons send the
// plural, and schedules are stored in the singular: without this map they found nothing.
var cancelButtonKind = map[string]string{"timers": "timer", "alarms": "alarm", "reminders": "reminder"}

// handleCommand — a command from HA to a station.
func (c *Client) handleCommand(topic string, payload []byte) {
	parts := strings.SplitN(topic, "/", 3)
	if len(parts) < 3 {
		return
	}
	node, cmd := parts[1], parts[2]
	switch {
	case cmd == "dnd":
		c.hub.RestoreDND(node, string(payload) == "ON")
		return
	case node == "hub" && cmd == "notify":
		c.notify("", payload)
		return
	}
	deviceID, ok := c.hub.DeviceByNode(node)
	if !ok {
		c.log.Warn("MQTT: command for nonexistent station", "topic", topic)
		return
	}
	switch cmd {
	case "volume/set", "mute/set", "stop":
		c.playerCommand(deviceID, cmd, payload)
	case "notify":
		c.notify(deviceID, payload)
	case "dnd/set":
		on := strings.EqualFold(strings.TrimSpace(string(payload)), "ON")
		if err := c.hub.SetDND(deviceID, on); err != nil {
			c.log.Warn("MQTT: do not disturb not set", "device", deviceID, "err", err)
			return
		}
		c.log.Info("MQTT: do not disturb", "device", deviceID, "on", on)
	case "alarm/stop", "alarm/snooze":
		c.alarmCommand(deviceID, cmd, payload)
	default:
		c.cancelCommand(deviceID, cmd, topic)
	}
}

// playerCommand — volume, microphone and "stop": the command goes to the station as is.
func (c *Client) playerCommand(deviceID, cmd string, payload []byte) {
	send := func(command *stationv1.Command) {
		if err := c.hub.Send(deviceID, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: command}}); err != nil {
			c.log.Warn("MQTT: command not delivered", "device", deviceID, "cmd", cmd, "err", err)
		}
	}
	switch cmd {
	case "volume/set":
		// HA sends a number, sometimes a fractional one ("35.0").
		f, err := strconv.ParseFloat(strings.TrimSpace(string(payload)), 64)
		if err != nil {
			return
		}
		level := uint32(min(max(f, 0), 100))
		send(&stationv1.Command{Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{
			Change: &stationv1.SetVolume_Level{Level: level},
		}}})
		c.log.Info("MQTT: volume", "device", deviceID, "level", level)
	case "mute/set":
		// The state in HA is not published here: the station reports it (VolumeChanged.muted,
		// Telemetry.muted). An optimistic publish showed "off" even when the command did not get
		// through.
		muted := string(payload) == "mute"
		send(&stationv1.Command{Kind: &stationv1.Command_SetMute{SetMute: &stationv1.SetMute{Muted: muted}}})
		c.log.Info("MQTT: microphone", "device", deviceID, "muted", muted)
	case "stop":
		send(&stationv1.Command{Kind: &stationv1.Command_Stop{Stop: &stationv1.StopStream{StreamId: 0}}}) // 0 = everything
		c.log.Info("MQTT: stop", "device", deviceID)
	}
}

// alarmCommand — stops or snoozes the ring. The button sends PRESS; a number in the payload
// (mqtt.publish from an automation) is minutes.
func (c *Client) alarmCommand(deviceID, cmd string, payload []byte) {
	minutes, _ := strconv.Atoi(strings.TrimSpace(string(payload)))
	snooze := cmd == "alarm/snooze"
	if err := c.hub.AlarmControl(deviceID, snooze, max(minutes, 0)); err != nil {
		c.log.Warn("MQTT: alarm control not delivered", "device", deviceID, "cmd", cmd, "err", err)
		return
	}
	c.log.Info("MQTT: alarm control", "device", deviceID, "cmd", cmd, "minutes", minutes)
}

// cancelCommand — the "cancel all" button for one schedule kind (cancel/timers|alarms|reminders):
// by id from the mirror, so cancelling timers does not touch alarms and vice versa.
func (c *Client) cancelCommand(deviceID, cmd, topic string) {
	button, ok := strings.CutPrefix(cmd, "cancel/")
	if !ok {
		return
	}
	kind, known := cancelButtonKind[button]
	if !known {
		c.log.Warn("MQTT: unknown cancel button", "topic", topic)
		return
	}
	c.hub.CancelKind(deviceID, kind)
	c.log.Info("MQTT: schedules cancelled", "device", deviceID, "kind", kind)
}
