package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent/hometools"
	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// liveContext is a stand-in for HA's GetLiveContext: every lamp is off.
func liveContext(t *testing.T) tool.Tool {
	t.Helper()
	tl, err := functiontool.New(functiontool.Config{Name: "homeassistant__GetLiveContext", Description: "state"},
		func(adkagent.Context, struct{}) (map[string]any, error) {
			return map[string]any{"output": "light.desk: off"}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

// stateAnswer is what the model saw as the GetLiveContext answer in its second request.
func stateAnswer(m *roundModel) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.requests[len(m.requests)-1].Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				return p.FunctionResponse.Response
			}
		}
	}
	return nil
}

// Issue #8: «выключи везде свет» answered from GetLiveContext («уже выключен») while two bulbs burned.
// During a command the state's answer itself says to send the command; a question gets the state as is.
func TestStateDuringCommandSaysToSendIt(t *testing.T) {
	for heard, want := range map[string]bool{
		"выключи везде свет":            true,
		"Алиса, включите подсветку":     true,
		"можешь погасить свет?":         true,
		"можешь выключить свет в кухне": true,
		"свет на кухне выключен?":       false,
		"какие лампы горят":             false,
	} {
		m := &roundModel{rounds: [][]*genai.Part{
			{call("c1", "homeassistant__GetLiveContext", map[string]any{})},
			{text("Готово.")},
		}}
		a, err := New(Config{Model: m, Tools: []tool.Tool{liveContext(t)}, Idle: time.Minute, Location: time.UTC})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Run(context.Background(), Request{ConversationID: "c", Text: heard}, nil); err != nil {
			t.Fatal(err)
		}
		got := stateAnswer(m)
		if got["output"] != "light.desk: off" {
			t.Fatalf("%q: the state itself is lost: %v", heard, got)
		}
		if note, _ := got[stateNoteField].(string); (note != "") != want || (want && !strings.Contains(note, "home_control")) {
			t.Errorf("%q: note %q, want %v", heard, note, want)
		}
	}
}

// A sound after «выключи везде свет» said nothing about the six lamps that did not switch: home_control's
// speak replaces the done marker; the model's own words stay.
func TestToolSpeakBeatsTheDoneSound(t *testing.T) {
	home, _ := fakeServices(t)
	places := map[string][2]string{"light.a": {"Лампа", "Кухня"}, "light.b": {"Торшер", "Спальня"}, "light.dead": {"Лампа у окна", "Спальня"}}
	hc := &hometools.Control{Home: home, Known: known("light.a", "light.b"), Describe: func(id string) (string, string) {
		return places[id][0], places[id][1]
	}}
	tl, err := hc.Tool()
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"entity_ids": []any{"light.a", "light.b", "light.dead"}, "action": "off"}
	for answer, want := range map[string]string{
		doneMarker:   "Выключила свет в комнатах: Кухня, Спальня. Не смогла выключить: Лампа у окна.",
		"Выключила.": "Выключила свет в комнатах: Кухня, Спальня. Не смогла выключить: Лампа у окна.",
		"Выключила, кроме окна.": "Выключила, кроме окна.",
	} {
		m := &roundModel{rounds: [][]*genai.Part{{call("c1", "home_control", args)}, {text(answer)}}}
		a, err := New(Config{Model: m, Tools: []tool.Tool{tl}, Idle: time.Minute, Location: time.UTC, DoneSound: true})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "выключи везде свет"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Done || resp.Text != want {
			t.Errorf("%q: done=%v text %q, want %q", answer, resp.Done, resp.Text, want)
		}
	}

	// One room, everything switched: the sound stays.
	m := &roundModel{rounds: [][]*genai.Part{{call("c1", "home_control", map[string]any{"entity_ids": []any{"light.a"}, "action": "off"})}, {text(doneMarker)}}}
	a, err := New(Config{Model: m, Tools: []tool.Tool{tl}, Idle: time.Minute, Location: time.UTC, DoneSound: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "выключи свет"}, nil); err != nil || !resp.Done || resp.Text != "" {
		t.Fatalf("a one-room command keeps its sound: %+v %v", resp, err)
	}
}

// The prompt tells the model to send a command whatever the state says, and not to argue when the
// person says a lamp still burns.
func TestPromptCommandRules(t *testing.T) {
	ins := devicesInstruction("Кухня: Лампа (light.a, off)", time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC))
	for _, want := range []string{"всегда команда", "не сообщает своё состояние", "ещё раз — один раз"} {
		if !strings.Contains(ins, want) {
			t.Errorf("no %q in the device rules", want)
		}
	}
	if !strings.Contains(doneSoundInstruction, "Выключила свет везде.") {
		t.Error("the done sound rule must exclude «везде»")
	}
}
