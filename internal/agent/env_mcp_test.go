package agent

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

func TestHomeTool(t *testing.T) {
	for name, ok := range map[string]bool{"HassTurnOn": true, "GetLiveContext": true, "HassLightSet": true,
		"HassListAddItem": true, "todo__get_items": true,
		"HassStartTimer": false, "HassCancelAllTimers": false, "HassBroadcast": false} {
		if HomeTool(name) != ok {
			t.Errorf("%s: %v", name, !ok)
		}
	}
}

// Declension of the city for the prompt: «дома в Берлине», or «в городе X» where it cannot be guessed.
func TestInCity(t *testing.T) {
	for city, want := range map[string]string{"Берлин": "в Берлине", "Москва": "в Москве", "Сочи": "в Сочи",
		"Ярославль": "в городе Ярославль", "Тверь": "в городе Тверь"} {
		if got := inCity(city); got != want {
			t.Errorf("%s: %q, want %q", city, got, want)
		}
	}
	if prepositional(" ") != nil {
		t.Error("empty name")
	}
}

// An MCP tool call runs under its own "tool <name>" span: ToolSpanContext finds it by the call id
// and puts it into the context the MCP client hands to the server.
func TestToolSpanContext(t *testing.T) {
	var got context.Context
	tl, err := functiontool.New(functiontool.Config{Name: "remote", Description: "remote"},
		func(ctx adkagent.Context, _ pingArgs) (map[string]any, error) {
			got = ToolSpanContext(ctx)
			return map[string]any{"ok": true}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{Model: &scriptModel{steps: []step{
		{parts: []*genai.Part{call("c1", "remote", nil)}},
		{parts: []*genai.Part{text("Готово.")}},
	}}, Tools: []tool.Tool{tl}, Idle: time.Minute, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "сделай"}, nil); err != nil {
		t.Fatal(err)
	}
	if got == nil || trace.SpanFromContext(got) == nil {
		t.Fatal("no context for the MCP call")
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("привет", 10); got != "привет" {
		t.Fatal(got)
	}
	if got := truncateRunes("привет", 3); got != "при…" {
		t.Fatal(got)
	}
}

func TestTavilyTool(t *testing.T) {
	tl, err := (&Tavily{Key: "k"}).Tool()
	if err != nil || tl.Name() != "web_search" {
		t.Fatalf("%v %v", tl, err)
	}
}
