package hometools

// security.go tells home security apart from the rest of the home: locks, alarm, gates, doors and
// the garage. The agent's child and unknown-voice guard (internal/agent/childmode.go) asks it
// about every home tool call, and the automation tool (automation_check.go) about every draft, so
// the answer lives with the home tools:
//   - by entity_id domain (lock., alarm_control_panel.);
//   - by entity_id words (garage_door, vorota: "_" is a letter in RE2, \b does not split on it);
//   - by the device name from the HA snapshot (switch.relay_2 named «Ворота»);
//   - by tool name (unlock, disarm), and purchases (purchase/order/buy), so a new tool does not
//     slip through silently.

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// reSecurityDevice matches home security in Home Assistant tool arguments.
var reSecurityDevice = regexp.MustCompile(`(?i)(^lock\.|^alarm_control_panel\.|замок|замк|двер|ворот|гараж|сигнализац|охран|` +
	`\block\b|\bunlock\b|\bdoor\b|\bgate\b|\bgarage\b|alarm_control)`)

// securityTokens are home security words in entity_id and English names: a whole word (lock, but
// not block) or a transliterated stem (vorota, dveri, zamok). No bare alarm: that is also an alarm
// clock (switch.alarm_clock); the alarm panel is caught by the alarm_control_panel domain.
var securityTokens = map[string]bool{"lock": true, "locks": true, "unlock": true, "door": true, "doors": true,
	"gate": true, "gates": true, "garage": true, "barrier": true, "shlagbaum": true, "kalitka": true}

var securityStems = []string{"vorot", "dver", "zamok", "zamk", "garazh", "garaj", "signaliz", "okhran", "ohran"}

// securityWords reports whether the string has a home security word (tokens split on non-letters and non-digits).
func securityWords(s string) bool {
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if securityTokens[w] {
			return true
		}
		for _, stem := range securityStems {
			if strings.HasPrefix(w, stem) {
				return true
			}
		}
	}
	return false
}

// SecurityText reports a string about home security: Russian stems, domains and entity_id words.
func SecurityText(s string) bool { return reSecurityDevice.MatchString(s) || securityWords(s) }

// reBlockedToolName matches tools that only a recognised adult may call.
var reBlockedToolName = regexp.MustCompile(`(?i)(unlock|disarm|alarm_?control_?panel|purchase|checkout|\border\b|\bbuy\b)`)

// SecurityCall reports that a tool call touches home security or buys something; devices is the
// HA snapshot of the prompt (it names the relay whose entity_id says nothing).
func SecurityCall(name string, args map[string]any, devices string) bool {
	switch {
	case reBlockedToolName.MatchString(name):
		return true
	case homeTool(name):
		return securityIn(args, devices)
	}
	return false
}

// securityIn reports home security anywhere in v: a string, a device named by it, a domain or device_class.
func securityIn(v any, devices string) bool {
	return AnyString(v, func(s string) bool { return SecurityText(s) || SecurityText(DeviceName(devices, s)) })
}

// DeviceName is the name of entity id in the HA snapshot: the line «Ворота [калитка] (switch.relay_2, off)»
// up to its id, without the room. "" means no such entity (or it is not an id).
func DeviceName(devices, id string) string {
	if devices == "" || !strings.Contains(id, ".") {
		return ""
	}
	for _, line := range strings.Split(devices, "\n") {
		i := strings.Index(line, "("+id+")")
		if i < 0 {
			i = strings.Index(line, "("+id+", ")
		}
		if i < 0 {
			continue
		}
		head := line[:i]
		if j := strings.LastIndex(head, "), "); j >= 0 {
			head = head[j+3:]
		} else if j := strings.Index(head, ": "); j >= 0 {
			head = head[j+2:] // the first one on the line comes after the room
		}
		return strings.TrimSpace(head)
	}
	return ""
}

// homeTool is a tool that acts on Home Assistant devices: Assist (Hass*), our home_control and
// ha_automation. GetLiveContext only reads, so it does not count. HA to-do lists (HassList*)
// are not devices: a child may say «добавь в дела закрыть дверь».
func homeTool(name string) bool {
	if strings.HasPrefix(name, "HassList") {
		return false
	}
	return name == "home_control" || name == automationToolName || strings.HasPrefix(name, "Hass")
}

// AnyString reports whether some string value of the arguments (at any depth) matches; the domain
// and device_class of a security device always match.
func AnyString(v any, match func(string) bool) bool {
	switch x := v.(type) {
	case string:
		return match(x)
	case map[string]any:
		for k, e := range x {
			if ((k == "domain" || k == "device_class") && AnyString(e, securityKind)) || AnyString(e, match) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(x, func(e any) bool { return AnyString(e, match) })
	}
	return false
}

// securityKind is a home security domain or device_class.
func securityKind(s string) bool {
	return s == "lock" || s == "alarm_control_panel" || s == "garage" || s == "door" || s == "gate"
}
