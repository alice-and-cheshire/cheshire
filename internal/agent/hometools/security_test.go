package hometools

import "testing"

// entity_id in snake_case and transliterated: RE2 \b treats "_" as a letter, and switch.gate_relay
// slipped past the guard. The name from the HA snapshot catches a relay whose id says nothing.
func TestSecurityCall(t *testing.T) {
	devices := "Улица: Ворота [калитка] (switch.relay_2, off), Фонарь (light.porch, on)\nБез комнаты: Будильник (switch.alarm_clock, off)"
	for id, want := range map[string]bool{
		"switch.gate_relay":    true,
		"switch.garage_door":   true,
		"input_boolean.vorota": true,
		"cover.garazh":         true,
		"lock.front":           true,
		"switch.relay_2":       true, // «Ворота» in the snapshot
		"light.porch":          false,
		"light.block_lamp":     false, // block is not lock
		"switch.alarm_clock":   false, // an alarm clock
		"switch.relay_3":       false, // not in the snapshot
	} {
		args := map[string]any{"entity_ids": []any{id}, "action": "on"}
		if got := SecurityCall("home_control", args, devices); got != want {
			t.Errorf("%s: %v, want %v", id, got, want)
		}
	}
	if !SecurityCall("HassTurnOn", map[string]any{"domain": []any{"lock"}}, "") {
		t.Error("the lock domain must count")
	}
	if !SecurityCall("shop_purchase", nil, "") || SecurityCall("HassListAddItem", map[string]any{"item": "закрыть дверь"}, "") {
		t.Error("a purchase tool counts, a to-do item does not")
	}
	if SecurityCall("web_search", map[string]any{"q": "дверь"}, "") {
		t.Error("only home tools are checked by their arguments")
	}
	if got := DeviceName(devices, "light.porch"); got != "Фонарь" {
		t.Errorf("second device on the line: %q", got)
	}
	if got := DeviceName(devices, "switch.relay_2"); got != "Ворота [калитка]" {
		t.Errorf("first after the room: %q", got)
	}
	if DeviceName("", "light.porch") != "" || DeviceName(devices, "porch") != "" {
		t.Error("no snapshot or not an id: no name")
	}
}
