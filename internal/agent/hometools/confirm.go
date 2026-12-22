package hometools

// confirm.go is what home_control insists the person hears (issue #8). A sound instead of words
// (the agent's done sound) is enough when the person sees the result: «выключи свет» in the room
// they stand in. «Выключи везде свет» touched rooms they cannot see, and part of it may not have
// gone out at all (unavailable lamps): then a sound said «всё сделано» about a house where two
// bulbs still burned. The tool's speak field tells the agent that a sound is not enough.

import (
	"slices"
	"strings"
)

// speakAreas is how many rooms are still named; more is «везде».
const speakAreas = 3

// speakNames is how many devices that were not switched are named; the rest is «и другие».
const speakNames = 4

// verbs are the past tense of each action, as the assistant speaks of herself.
var verbs = map[string]string{"on": "Включила", "off": "Выключила", "toggle": "Переключила"}

// infinitives are the same for «не смогла …».
var infinitives = map[string]string{"on": "включить", "off": "выключить", "toggle": "переключить"}

// confirmation is the sentence the person must hear after this command, "" when a sound is
// enough: one room and everything went out.
func (c *Control) confirmation(action string, res homeControlResult) string {
	var parts []string
	if areas := c.areasOf(res.Done); len(areas) > 1 {
		what := "свет"
		if !allLights(res.Done) {
			what = "устройства"
		}
		where := "везде"
		if len(areas) <= speakAreas {
			where = "в комнатах: " + strings.Join(areas, ", ")
		}
		parts = append(parts, verbs[action]+" "+what+" "+where+".")
	}
	if len(res.Rejected) > 0 {
		parts = append(parts, "Не смогла "+infinitives[action]+": "+c.namesOf(res.Rejected)+".")
	}
	return strings.Join(parts, " ")
}

// areasOf are the distinct rooms of ids in order of first appearance; devices without a room do
// not count, so a home without rooms in HA never hears «везде».
func (c *Control) areasOf(ids []string) []string {
	if c.Describe == nil {
		return nil
	}
	var areas []string
	seen := map[string]bool{}
	for _, id := range ids {
		if _, area := c.Describe(id); area != "" && !seen[area] {
			seen[area] = true
			areas = append(areas, area)
		}
	}
	return areas
}

// namesOf names the devices by their friendly names (an entity_id read aloud says nothing),
// sorted so the same failure sounds the same.
func (c *Control) namesOf(rejected map[string]string) string {
	var names []string
	for id := range rejected {
		name := ""
		if c.Describe != nil {
			name, _ = c.Describe(id)
		}
		if name == "" {
			_, name, _ = strings.Cut(id, ".")
			name = strings.ReplaceAll(name, "_", " ")
		}
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) > speakNames {
		return strings.Join(names[:speakNames], ", ") + " и другие"
	}
	return strings.Join(names, ", ")
}

// allLights: only lights and what powers them (switch), so the sentence can say «свет».
func allLights(ids []string) bool {
	for _, id := range ids {
		if !strings.HasPrefix(id, "light.") && !strings.HasPrefix(id, "switch.") {
			return false
		}
	}
	return true
}
