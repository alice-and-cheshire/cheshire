package hometools

import (
	"context"
	"testing"
)

// describeOf is a snapshot of names and rooms for the tests.
func describeOf(places map[string][2]string) func(string) (string, string) {
	return func(id string) (string, string) { return places[id][0], places[id][1] }
}

// Issue #8: «выключи везде свет» needs words, not a sound: which rooms, and what did not switch, by name.
func TestControlConfirmation(t *testing.T) {
	places := map[string][2]string{
		"light.a": {"Лампа", "Кухня"}, "light.b": {"Торшер", "Спальня"}, "switch.c": {"Гирлянда", "Гостиная"},
		"light.d": {"Бра", "Кабинет"}, "fan.e": {"Вентилятор", "Спальня"}, "light.dead": {"Лампа у окна", "Спальня"},
	}
	cases := []struct {
		ids    []string
		known  []string
		action string
		want   string
	}{
		{[]string{"light.a"}, []string{"light.a"}, "off", ""},
		{[]string{"light.b", "fan.e"}, []string{"light.b", "fan.e"}, "on", ""},
		{[]string{"light.a", "light.b"}, []string{"light.a", "light.b"}, "on", "Включила свет в комнатах: Кухня, Спальня."},
		{[]string{"light.a", "light.b", "switch.c", "light.d"}, []string{"light.a", "light.b", "switch.c", "light.d"}, "off", "Выключила свет везде."},
		{[]string{"light.a", "fan.e"}, []string{"light.a", "fan.e"}, "toggle", "Переключила устройства в комнатах: Кухня, Спальня."},
		{[]string{"light.a", "light.dead", "lock.door_x"}, []string{"light.a"}, "off", "Не смогла выключить: door x, Лампа у окна."},
	}
	for _, tc := range cases {
		home, _ := fakeServices(t)
		c := &Control{Home: home, Known: known(tc.known...), Describe: describeOf(places)}
		res := c.control(context.Background(), homeControlArgs{EntityIDs: tc.ids, Action: tc.action})
		if !res.Ok || res.Speak != tc.want {
			t.Errorf("%v %s: speak %q, want %q (%+v)", tc.ids, tc.action, res.Speak, tc.want, res)
		}
	}

	// Without names and rooms: no «везде», the failed one by its entity_id words; many are cut short.
	home, _ := fakeServices(t)
	c := &Control{Home: home, Known: known("light.a", "light.b")}
	res := c.control(context.Background(), homeControlArgs{EntityIDs: []string{"light.a", "light.b", "light.v1", "light.v2", "light.v3", "light.v4", "light.v5"}, Action: "off"})
	if res.Speak != "Не смогла выключить: v1, v2, v3, v4 и другие." {
		t.Errorf("speak %q", res.Speak)
	}
}
