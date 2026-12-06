package agent

// childmode.go is the child mode of a turn (Request.Child): the prompt tells the model to answer
// more simply and gently, and the before-tool callback blocks what a child may not do, even if the
// model listened to the child rather than the prompt:
//   - web_search on adult topics (sex, drugs, gambling, weapons, suicide…);
//   - home security: locks, alarm, gates and garage, by entity_id domain, by entity_id
//     words (garage_door, vorota: "_" is a letter in RE2, \b does not split on it), by the device
//     name from the HA snapshot (switch.relay_2 named «Ворота») and by tool name;
//   - purchases and orders: there are no such tools now, the rule lives in the prompt and in the
//     tool name (purchase/order/buy), so a new one does not slip through silently.
// A refusal is a tool answer with error: the model reads it and gently says this is for adults.
//
// A turn without a recognised voice in a home with children (Request.Unverified) is closed the same
// way, but only for home security and purchases: search and the rest work as usual. HA local
// intents, which the callback cannot see, are not tried at all in a child turn, and in an
// unverified one only when the utterance is about home security.

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
)

// childInstruction is the child mode prompt.
const childInstruction = "\n\nСейчас с тобой, похоже, говорит ребёнок (детский режим). Отвечай проще, теплее и короче, " +
	"понятными ребёнку словами; без страшных подробностей, грубостей и взрослых тем — на такое мягко предложи спросить у " +
	"взрослых. Ничего не покупай и не заказывай. Замки, двери, ворота, гараж и сигнализацию не трогай: скажи, что это " +
	"делают взрослые. Свет, музыка, таймеры, сказки, загадки и вопросы «почему» — пожалуйста."

// unverifiedInstruction is the prompt for a turn where the voice is unknown and there are children at home.
const unverifiedInstruction = "\n\nГолос не узнан, а в доме есть дети: замки, двери, ворота, гараж, сигнализацию и покупки " +
	"сейчас не трогай — скажи, что это может только узнанный взрослый: пусть скажет просьбу подлиннее, чтобы ты узнала голос."

// unverifiedRefusal refuses home security to an unknown voice.
const unverifiedRefusal = "Голос не узнан, а в доме есть дети: это делает только узнанный взрослый. Скажи, что нужно " +
	"произнести просьбу подлиннее (от двух секунд), чтобы ты узнала голос, или сделать это в приложении."

// childRefusal is what the model sees instead of the result of a forbidden call.
const childRefusal = "Детский режим: это делают только взрослые. Скажи мягко, что с этим поможет кто-то из взрослых, и предложи что-нибудь другое."

// reAdultTopic matches adult topics in a search query (word stems, Russian and English).
// English ones need a word boundary: "sex" must not match "Sussex".
var reAdultTopic = regexp.MustCompile(`(?i)(секс|порн|эрот|интим|голых|18\+|\bxxx|\bnsfw|porn|\bsex|\bnude|наркот|кокаин|героин|` +
	`марихуан|гашиш|закладк|\bdrugs?\b|cocaine|казино|азартн|ставк[аиу] на|букмекер|gambl|casino|\bbetting|самоубий|суицид|suicid|` +
	`убийств|оружи|пистолет|взрывчат|\bweapons?\b|\bguns?\b|алкогол|водк|сигарет|вейп|alcohol|vodka|` +
	`проститу|\bescort|насили|изнасил|расчлен)`)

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

// securityText reports a string about home security: Russian stems, domains and entity_id words.
func securityText(s string) bool { return reSecurityDevice.MatchString(s) || securityWords(s) }

// reBlockedToolName matches tools that are never called in child mode.
var reBlockedToolName = regexp.MustCompile(`(?i)(unlock|disarm|alarm_?control_?panel|purchase|checkout|\border\b|\bbuy\b)`)

// childGuard is the before-tool callback: in child mode it replaces a forbidden call with a refusal,
// in an unverified turn a call to home security and purchases.
func childGuard(ctx adkagent.Context, t tool.Tool, args map[string]any) (map[string]any, error) {
	st := ctx.ReadonlyState()
	devices, _ := stateString(st, stateDevices)
	if child, _ := st.Get(stateChild); child == true {
		if childBlocked(t.Name(), args, devices) {
			return map[string]any{"error": childRefusal}, nil
		}
		return nil, nil
	}
	if unverified, _ := st.Get(stateUnverified); unverified == true && securityBlocked(t.Name(), args, devices) {
		return map[string]any{"error": unverifiedRefusal}, nil
	}
	return nil, nil
}

// childBlocked reports whether a child may not make this call; devices is the HA snapshot (Request.HomeDevices).
func childBlocked(name string, args map[string]any, devices string) bool {
	if name == "web_search" {
		return anyString(args, reAdultTopic.MatchString)
	}
	return securityBlocked(name, args, devices)
}

// securityBlocked reports that the call touches home security or buys something.
func securityBlocked(name string, args map[string]any, devices string) bool {
	switch {
	case reBlockedToolName.MatchString(name):
		return true
	case homeTool(name):
		return anyString(args, func(s string) bool { return securityText(s) || securityText(deviceName(devices, s)) })
	}
	return false
}

// deviceName is the name of entity id in the HA snapshot: the line «Ворота [калитка] (switch.relay_2, off)»
// up to its id, without the room. "" means no such entity (or it is not an id).
func deviceName(devices, id string) string {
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

// homeTool is a tool that acts on Home Assistant devices: Assist (Hass*) and
// our home_control. GetLiveContext only reads, so it does not count. HA to-do lists (HassList*)
// are not devices: a child may say «добавь в дела закрыть дверь».
func homeTool(name string) bool {
	if strings.HasPrefix(name, "HassList") {
		return false
	}
	return name == "home_control" || strings.HasPrefix(name, "Hass")
}

// anyString reports whether some string value of the arguments (at any depth) matches; the domain
// and device_class of a security device always match.
func anyString(v any, match func(string) bool) bool {
	switch x := v.(type) {
	case string:
		return match(x)
	case map[string]any:
		for k, e := range x {
			if ((k == "domain" || k == "device_class") && anyString(e, securityKind)) || anyString(e, match) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(x, func(e any) bool { return anyString(e, match) })
	}
	return false
}

// securityKind is a home security domain or device_class.
func securityKind(s string) bool {
	return s == "lock" || s == "alarm_control_panel" || s == "garage" || s == "door" || s == "gate"
}
