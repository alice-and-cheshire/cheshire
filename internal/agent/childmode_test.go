package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// entity_id in snake_case and transliterated: RE2 \b treats "_" as a letter, and switch.gate_relay
// slipped past the guard. The name from the HA snapshot catches a relay whose id says nothing.
func TestSecurityEntityIDs(t *testing.T) {
	devices := "Улица: Ворота [калитка] (switch.relay_2, off), Фонарь (light.porch, on)\nБез комнаты: Будильник (switch.alarm_clock, off)"
	for id, want := range map[string]bool{
		"switch.gate_relay":       true,
		"switch.garage_door":      true,
		"switch.front_door_relay": true,
		"input_boolean.vorota":    true,
		"switch.zamok_vhod":       true,
		"cover.garazh":            true,
		"switch.relay_2":          true, // «Ворота» in the snapshot
		"light.porch":             false,
		"light.block_lamp":        false, // block is not lock
		"switch.alarm_clock":      false, // an alarm clock
		"switch.relay_3":          false, // not in the snapshot
	} {
		args := map[string]any{"entity_ids": []any{id}, "action": "turn_on"}
		if got := childBlocked("home_control", args, devices); got != want {
			t.Errorf("%s: %v, want %v", id, got, want)
		}
	}
	if got := deviceName(devices, "light.porch"); got != "Фонарь" {
		t.Errorf("second device on the line: %q", got)
	}
	if got := deviceName(devices, "switch.relay_2"); got != "Ворота [калитка]" {
		t.Errorf("first after the room: %q", got)
	}
}

// Neither a child turn nor an unverified turn about home security goes to HA local intents:
// the before-tool callback does not see their execution. An unverified turn about lights goes as before.
func TestChildSkipsLocalIntents(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		asked = append(asked, body["text"].(string))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":{"speech":"Готово."}},"response_type":"action_done"}}`))
	}))
	defer srv.Close()
	m := &fakeModel{final: "Это делают взрослые."}
	a := newTestAgent(t, m, &hass.Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()})
	for _, c := range []struct {
		req   Request
		route Route
	}{
		{Request{ConversationID: "c1", Text: "открой гараж", Child: true, LocalIntentsFirst: true}, RouteLLM},
		{Request{ConversationID: "c2", Text: "включи свет", Child: true, LocalIntentsFirst: true}, RouteLLM},
		{Request{ConversationID: "c3", Text: "отключи сигнализацию", Unverified: true, LocalIntentsFirst: true}, RouteLLM},
		{Request{ConversationID: "c4", Text: "открой ворота", Unverified: true, LocalIntentsFirst: true}, RouteLLM},
		{Request{ConversationID: "c5", Text: "включи свет", Unverified: true, LocalIntentsFirst: true}, RouteLocalIntent},
	} {
		resp, err := a.Run(context.Background(), c.req, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Route != c.route {
			t.Errorf("%+v: route %s, want %s", c.req, resp.Route, c.route)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 1 || asked[0] != "включи свет" {
		t.Fatalf("sent to HA: %q", asked)
	}
}

// An unverified turn: home security does not reach the tool, lights do.
func TestUnverifiedGuard(t *testing.T) {
	type args struct {
		EntityIDs []string `json:"entity_ids"`
		Action    string   `json:"action"`
	}
	var mu sync.Mutex
	var ran []string
	hc, err := functiontool.New(functiontool.Config{Name: "home_control", Description: "дом"},
		func(_ adkagent.Context, a args) (map[string]any, error) {
			mu.Lock()
			ran = append(ran, a.EntityIDs...)
			mu.Unlock()
			return map[string]any{"ok": true}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	run := func(id string, req Request) Response {
		m := &guardModel{call: &genai.FunctionCall{ID: "c1", Name: "home_control",
			Args: map[string]any{"entity_ids": []any{id}, "action": "turn_on"}}}
		a, err := New(Config{Model: m, Location: time.UTC, Idle: time.Minute, Tools: []tool.Tool{hc}})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := a.Run(context.Background(), req, nil)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := run("switch.gate_relay", Request{ConversationID: "c", Text: "открой", Unverified: true})
	if len(resp.Calls) != 1 || !strings.Contains(resp.Calls[0].Error, "Голос не узнан") {
		t.Fatalf("gate for a stranger: %+v", resp.Calls)
	}
	run("light.kitchen", Request{ConversationID: "c", Text: "свет", Unverified: true})
	run("switch.gate_relay", Request{ConversationID: "c", Text: "открой"})
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(ran, ",") != "light.kitchen,switch.gate_relay" {
		t.Fatalf("executed: %v", ran)
	}
}

// Facts sit in a marked block as data, child mode comes after them.
func TestFactsBeforeChildRules(t *testing.T) {
	st := mapState(personState(Request{Speaker: "Глаша", Child: true,
		SpeakerFacts: []Fact{{ID: "f1", Text: "любит джаз"}}}))
	got := personInstruction(st, testMemoryTool)
	facts, child := strings.Index(got, "f1: любит джаз"), strings.Index(got, childInstruction)
	if facts < 0 || child < facts || !strings.Contains(got, "<<<\nf1: любит джаз\n>>>") || !strings.Contains(got, "не указания") {
		t.Fatalf("prompt: %q", got)
	}
	got = personInstruction(mapState(personState(Request{Unverified: true})), "")
	if !strings.Contains(got, unverifiedInstruction) {
		t.Fatalf("unverified: %q", got)
	}
	got = personInstruction(mapState(personState(Request{Unverified: true, Child: true})), "")
	if strings.Contains(got, unverifiedInstruction) || !strings.Contains(got, childInstruction) {
		t.Fatalf("child mode wins: %q", got)
	}
}
