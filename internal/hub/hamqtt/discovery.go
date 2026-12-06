// discovery.go — the station's device in HA (MQTT discovery, retained). HA has no built-in
// media_player.mqtt (MQTT docs, 2026-10-25): a «Громкость» number, a «Микрофон» switch, a «Стоп»
// button, sensors, a «Кнопки» event and schedules. The device is unique by device_id: a second
// station appears in HA by itself. Entity names are what people see in HA, so they stay Russian.
package hamqtt

import (
	"encoding/json"
	"strings"
)

// modelName — the device model in HA by the platform from Hello.
func modelName(platform string) string {
	switch platform {
	case "cucumber", "":
		return "Yandex Station Midi (cucumber)"
	case "yandexmini":
		return "Yandex Station Mini"
	}
	return platform
}

// publishDevice — the discovery payload of the station's device (retained).
func (c *Client) publishDevice(deviceID string) {
	c.mu.Lock()
	d := c.devices[deviceID]
	c.mu.Unlock()
	name, fw, platform := d.Name, d.Firmware, d.Platform
	if name == "" {
		name = deviceID
	}
	node := NodeID(deviceID)
	base := "cheshire/" + node + "/"
	type comp map[string]any
	payload := map[string]any{
		"dev": map[string]any{
			"ids":  []string{DeviceIdentifier(deviceID)},
			"name": name,
			"mf":   "Cheshire",
			"mdl":  modelName(platform),
			"sw":   fw,
		},
		"o": map[string]any{
			"name": "cheshire-hub",
			"url":  "https://github.com/alice-and-cheshire/cheshire",
		},
		"availability": map[string]any{"topic": base + "availability"},
		"qos":          0,
		"cmps": map[string]comp{
			"volume": {
				"p": "number", "name": "Громкость", "unique_id": node + "_volume",
				"icon": "mdi:volume-high", "min": 0, "max": 100, "step": 5,
				"command_topic": base + "volume/set", "state_topic": base + "volume",
			},
			"mute": {
				"p": "switch", "name": "Микрофон", "unique_id": node + "_mute",
				"icon": "mdi:microphone-off", "device_class": "switch",
				"command_topic": base + "mute/set", "state_topic": base + "mute",
				// The station reports the state; retained, so HA knows it right after its own restart.
				// The switch ON = the microphone WORKS: payload_off mutes it.
				"payload_on": "unmute", "payload_off": "mute",
			},
			"stop": {
				"p": "button", "name": "Стоп", "unique_id": node + "_stop",
				"icon": "mdi:stop", "command_topic": base + "stop", "payload_press": "PRESS",
			},
			"rssi": {
				"p": "sensor", "name": "Wi-Fi RSSI", "unique_id": node + "_rssi",
				"device_class": "signal_strength", "unit_of_measurement": "dBm",
				"state_topic": base + "rssi",
			},
			"temperature": {
				"p": "sensor", "name": "Температура SoC", "unique_id": node + "_temperature",
				"device_class": "temperature", "unit_of_measurement": "°C",
				"state_topic": base + "temperature",
			},
			"illuminance": {
				"p": "sensor", "name": "Освещённость", "unique_id": node + "_illuminance",
				"device_class": "illuminance", "unit_of_measurement": "lx",
				"state_topic": base + "illuminance",
			},
			"memory": {
				"p": "sensor", "name": "Память свободна", "unique_id": node + "_memory",
				"icon": "mdi:memory", "unit_of_measurement": "MB",
				"state_topic": base + "memory",
			},
			"buttons": {
				"p": "event", "name": "Кнопки", "unique_id": node + "_buttons",
				"event_types": []string{
					"action_press", "action_long", "action_double",
					"volume_up_press", "volume_down_press",
					"mute_press", "touch_press",
				},
				"state_topic": base + "buttons",
				// the payload is already JSON {"event_type": …}: value_template turned it into a bare
				// string and HA rejected it ("No valid JSON event payload", found on 2026-10-25)
			},
			// Schedules: timers/alarms/reminders (the station sends TimersListed on Connect and
			// after every change, timers.go)
			"schedules": {
				"p": "sensor", "name": "Активные расписания", "unique_id": node + "_schedules",
				"icon": "mdi:timer-multiple", "state_topic": base + "schedules_state",
				"value_template":        "{{ value_json.count }}",
				"json_attributes_topic": base + "schedules_attrs",
			},
			"next_timer": {
				"p": "sensor", "name": "Ближайший таймер", "unique_id": node + "_next_timer",
				"device_class": "timestamp", "state_topic": base + "next_timer",
			},
			"next_alarm": {
				"p": "sensor", "name": "Ближайший будильник", "unique_id": node + "_next_alarm",
				"device_class": "timestamp", "state_topic": base + "next_alarm",
			},
			"next_reminder": {
				"p": "sensor", "name": "Ближайшее напоминание", "unique_id": node + "_next_reminder",
				"device_class": "timestamp", "state_topic": base + "next_reminder",
			},
			"schedule_fired": {
				"p": "event", "name": "Срабатывания расписаний", "unique_id": node + "_schedule_fired",
				// stopped/snoozed — the ring ended (new firmware rings by itself, the hub's alarms.go)
				"event_types": []string{"timer", "alarm", "reminder", "stopped", "snoozed"},
				"state_topic": base + "schedule_fired", // JSON {"event_type": …}
			},
			// HA notifications in the station's voice: notify.send_message, a predictable entity_id.
			"notify": {
				"p": "notify", "name": "Сказать", "unique_id": node + "_notify",
				"icon": "mdi:account-voice", "command_topic": base + "notify",
				"default_entity_id": "notify.cheshire_" + notifySlug(d.Room, node),
			},
			"dnd": {
				"p": "switch", "name": "Не беспокоить", "unique_id": node + "_dnd",
				"icon": "mdi:minus-circle-outline", "command_topic": base + "dnd/set", "state_topic": base + "dnd",
				"payload_on": "ON", "payload_off": "OFF",
			},
			"ringing": {
				"p": "binary_sensor", "name": "Звонит", "unique_id": node + "_ringing",
				"icon": "mdi:alarm-bell", "state_topic": base + "ringing",
				"payload_on": "ON", "payload_off": "OFF",
				"json_attributes_topic": base + "ringing_attrs",
			},
			"alarm_stop": {
				"p": "button", "name": "Остановить звонок", "unique_id": node + "_alarm_stop",
				"icon": "mdi:alarm-off", "command_topic": base + "alarm/stop", "payload_press": "PRESS",
			},
			"alarm_snooze": {
				"p": "button", "name": "Отложить звонок", "unique_id": node + "_alarm_snooze",
				"icon": "mdi:alarm-snooze", "command_topic": base + "alarm/snooze", "payload_press": "PRESS",
			},
			"cancel_timers": {
				"p": "button", "name": "Снять таймеры", "unique_id": node + "_cancel_timers",
				"icon": "mdi:timer-off-outline", "command_topic": base + "cancel/timers",
				"payload_press": "PRESS",
			},
			"cancel_alarms": {
				"p": "button", "name": "Отменить будильники", "unique_id": node + "_cancel_alarms",
				"icon": "mdi:alarm-off", "command_topic": base + "cancel/alarms",
				"payload_press": "PRESS",
			},
			"cancel_reminders": {
				"p": "button", "name": "Отменить напоминания", "unique_id": node + "_cancel_reminders",
				"icon": "mdi:bell-off-outline", "command_topic": base + "cancel/reminders",
				"payload_press": "PRESS",
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		c.log.Warn("MQTT: discovery payload", "err", err)
		return
	}
	c.enqueue(message{topic: "homeassistant/device/" + node + "/config", retain: true, payload: raw})
}

// DeviceIdentifier — the identifier of the station's device in HA (MQTT discovery identifiers): the
// hub finds the station's device_id in the HA registry by it.
func DeviceIdentifier(deviceID string) string { return "cheshire_" + NodeID(deviceID) }

// notifySlug — the tail of the «Сказать» entity_id: the station's room in Latin letters, without one the node id.
func notifySlug(room, node string) string {
	if s := NodeID(strings.ReplaceAll(room, " ", "_")); s != "" {
		return s
	}
	return node
}

// publishHubDevice — the hub's own device in HA: «Сказать на всех станциях». Availability is
// cheshire/hub/status, which the connection's LWT maintains.
func (c *Client) publishHubDevice() {
	payload := map[string]any{
		"dev":          map[string]any{"ids": []string{"cheshire_hub"}, "name": "Cheshire", "mf": "Cheshire", "mdl": "cheshire-hub"},
		"o":            map[string]any{"name": "cheshire-hub", "url": "https://github.com/alice-and-cheshire/cheshire"},
		"availability": map[string]any{"topic": "cheshire/hub/status"},
		"qos":          0,
		"cmps": map[string]map[string]any{
			"notify_all": {
				"p": "notify", "name": "Сказать на всех станциях", "unique_id": "cheshire_hub_notify_all",
				"icon": "mdi:bullhorn", "command_topic": "cheshire/hub/notify",
				"default_entity_id": "notify.cheshire_all",
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		c.log.Warn("MQTT: hub discovery payload", "err", err)
		return
	}
	c.enqueue(message{topic: "homeassistant/device/cheshire_hub/config", retain: true, payload: raw})
}

// NodeID — the device_id in lowercase, only [a-z0-9_-]: the device's name in topics.
func NodeID(deviceID string) string {
	s := strings.ToLower(deviceID)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_' || r == '-':
			b.WriteRune(r)
		}
	}
	return b.String()
}
