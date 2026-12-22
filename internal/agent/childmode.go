package agent

// childmode.go is the child mode of a turn (Request.Child): the prompt tells the model to answer
// more simply and gently, and the before-tool callback blocks what a child may not do, even if the
// model listened to the child rather than the prompt:
//   - web_search on adult topics (sex, drugs, gambling, weapons, suicide…);
//   - home security: locks, alarm, gates and garage (hometools.SecurityCall: by domain, entity_id
//     words, the device name from the HA snapshot and the tool name);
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

	"github.com/alice-and-cheshire/cheshire/internal/agent/hometools"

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
	if unverified, _ := st.Get(stateUnverified); unverified == true && hometools.SecurityCall(t.Name(), args, devices) {
		return map[string]any{"error": unverifiedRefusal}, nil
	}
	return nil, nil
}

// childBlocked reports whether a child may not make this call; devices is the HA snapshot (Request.HomeDevices).
func childBlocked(name string, args map[string]any, devices string) bool {
	if name == "web_search" {
		return hometools.AnyString(args, reAdultTopic.MatchString)
	}
	return hometools.SecurityCall(name, args, devices)
}
