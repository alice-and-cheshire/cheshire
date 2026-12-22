// control.go controls lights and sockets by entity_id.
//
// Assist tools look a device up by name: the model guesses, HA refuses, and
// «включи подсветку» cost 3–5 rounds and 7–9 s and ended in "not found by name"
// (November 2026 logs: HA refuses when several devices share an alias,
// and the names are technical). The model already has the device list with entity_id in the prompt,
// so there is nothing to guess: one call for all devices at once.
package hometools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// homeControlTimeout: cloud devices answer in seconds; a voice answer cannot wait
// longer, and by then the command has already gone out.
const homeControlTimeout = 8 * time.Second

// controllable are the domains this tool controls: lights and what powers
// them. Locks, alarms and gates are deliberately out of its reach, even if
// exposed to Assist: a recognition mistake costs more there.
var controllable = map[string]bool{
	"light": true, "switch": true, "fan": true, "input_boolean": true, "humidifier": true,
}

// Control links the agent to HA services.
type Control struct {
	Home *hass.Client
	// Known reports whether the entity is in the device list the model saw. Only what is
	// exposed to Assist and alive gets there, so the tool reaches no further than
	// what the owner allowed voice to. Without it nothing is controlled.
	Known func(entityID string) bool
	// Refresh is an out-of-turn snapshot: the next turn sees the new state.
	Refresh func()
	// Describe is the friendly name and room of an entity from the last snapshot, unavailable ones
	// included ("" when unknown): the spoken confirmation names rooms and what failed (confirm.go).
	Describe func(entityID string) (name, area string)
}

type homeControlArgs struct {
	// entity_id from the device list; all that are needed, in one call.
	EntityIDs []string `json:"entity_ids"`
	// on | off | toggle
	Action string `json:"action"`
	// Brightness in percent 1..100 (lights only, only with action=on).
	BrightnessPct int `json:"brightness_pct,omitempty"`
}

type homeControlResult struct {
	Ok bool `json:"ok"`
	// Done is who the command went to.
	Done []string `json:"done,omitempty"`
	// Rejected maps entity_id to why it was not touched.
	Rejected map[string]string `json:"rejected,omitempty"`
	Note     string            `json:"note,omitempty"`
	Error    string            `json:"error,omitempty"`
	// Speak is what the person must hear: several rooms or devices that were not switched; a sound
	// is not enough then (confirm.go, the agent's SpeakField).
	Speak string `json:"speak,omitempty"`
}

// Tool registers home_control with the agent.
func (c *Control) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "home_control",
		Description: "Включить, выключить или переключить свет, розетки, вентиляторы по entity_id из списка устройств. " +
			"Все нужные устройства — одним вызовом: entity_ids=[\"light.a\",\"switch.b\"]. action: on|off|toggle. " +
			"brightness_pct — яркость 1..100 для света (с action=on). Просьбу включить или выключить всегда отправляй " +
			"этим вызовом, даже если в списке устройство уже в нужном состоянии: состояние может отставать или врать. " +
			"Если в ответе есть speak — скажи это (можно своими словами), звука вместо ответа тогда мало.",
	}, func(ctx adkagent.Context, args homeControlArgs) (homeControlResult, error) {
		return c.control(ctx, args), nil
	})
}

// serviceCall is one HA service call.
type serviceCall struct {
	domain, service string
	ids             []string
	data            map[string]any
}

// callOutcome is how a call ended. slow means the answer did not arrive, but the request went out
// while there was still time: HA received it.
type callOutcome struct {
	ids  []string
	err  error
	slow bool
}

// serviceCalls decides which services to call. Only light.turn_on handles brightness; without it the
// generic HA service takes everything at once.
func serviceCalls(args homeControlArgs, service string, lights, others []string) []serviceCall {
	var calls []serviceCall
	if args.BrightnessPct > 0 && args.Action == "on" {
		calls = []serviceCall{{"light", "turn_on", lights, map[string]any{"brightness_pct": args.BrightnessPct}}, {"homeassistant", service, others, nil}}
	} else {
		calls = []serviceCall{{"homeassistant", service, append(lights, others...), nil}}
	}
	return slices.DeleteFunc(calls, func(c serviceCall) bool { return len(c.ids) == 0 })
}

// send calls the services concurrently, under one deadline. In sequence a slow cloud
// lamp would eat the socket's time: the second call went out on an expired context, or did not go out
// at all and still counted as "done" (that was the case until 2026-11-29).
func (c *Control) send(ctx context.Context, calls []serviceCall) []callOutcome {
	out := make([]callOutcome, len(calls))
	var wg sync.WaitGroup
	for i, call := range calls {
		wg.Go(func() {
			data := map[string]any{"entity_id": call.ids}
			maps.Copy(data, call.data)
			err := c.Home.CallService(ctx, call.domain, call.service, data)
			out[i] = callOutcome{ids: call.ids, err: err,
				slow: errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded)}
		})
	}
	wg.Wait()
	return out
}

func (c *Control) control(ctx context.Context, args homeControlArgs) homeControlResult {
	if c.Home == nil || c.Home.Token == "" || c.Known == nil {
		return homeControlResult{Error: "умный дом не настроен"}
	}
	service, ok := map[string]string{"on": "turn_on", "off": "turn_off", "toggle": "toggle"}[args.Action]
	if !ok {
		return homeControlResult{Error: "action: on|off|toggle"}
	}
	if args.BrightnessPct < 0 || args.BrightnessPct > 100 {
		return homeControlResult{Error: "brightness_pct: 1..100"}
	}
	res := homeControlResult{Rejected: map[string]string{}}
	var lights, others []string
	for _, raw := range args.EntityIDs {
		id := strings.TrimSpace(raw)
		domain, _, _ := strings.Cut(id, ".")
		switch {
		case !controllable[domain]:
			res.Rejected[id] = "этим инструментом не управляется: только свет, розетки и вентиляторы"
		case !c.Known(id):
			res.Rejected[id] = "нет в списке устройств или устройство недоступно"
		case domain == "light":
			lights = append(lights, id)
		default:
			others = append(others, id)
		}
	}
	if len(lights)+len(others) == 0 {
		res.Error = "ни одного подходящего entity_id"
		return res
	}

	if err := ctx.Err(); err != nil {
		// The turn is already cancelled or out of time: no command will go out, and "done" would
		// be untrue.
		res.Error = fmt.Sprintf("команда не отправлена: %v", err)
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, homeControlTimeout)
	defer cancel()
	failed := false
	for _, out := range c.send(ctx, serviceCalls(args, service, lights, others)) {
		switch {
		case out.err == nil:
			res.Done = append(res.Done, out.ids...)
		case out.slow:
			// The command went out, the cloud device just answers slower than a voice turn can
			// wait. A refusal would make the model repeat it, and toggle would undo everything.
			res.Done = append(res.Done, out.ids...)
			res.Note = "команда отправлена, устройство подтверждает долго; повторять не надо"
		default:
			failed = true
			res.Error = fmt.Sprintf("Home Assistant не выполнил: %v", out.err)
		}
	}
	res.Speak = c.confirmation(args.Action, res)
	if failed {
		return res
	}
	res.Ok = true
	if c.Refresh != nil {
		go c.Refresh()
	}
	return res
}
