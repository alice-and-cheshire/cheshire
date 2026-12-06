package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
)

// systemPrompt is the system prompt of the first request of one turn req of an agent cfg, without what
// ADK appends, plus the moments before and after the turn (the device snapshot is stamped with a time).
func systemPrompt(t *testing.T, cfg Config, req Request) (sys string, before, after time.Time) {
	t.Helper()
	m := &roundModel{rounds: [][]*genai.Part{{text("Да.")}}}
	cfg.Model, cfg.Idle = m, time.Minute
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req.ConversationID = "c"
	before = time.Now()
	if _, err := a.Run(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	after = time.Now()
	sys, _, _ = strings.Cut(joinText(m.requests[0].Config.SystemInstruction.Parts), "\n\nYou are an agent.")
	return sys, before, after
}

func memoryStub(t *testing.T) tool.Tool {
	t.Helper()
	tl, err := functiontool.New(functiontool.Config{Name: testMemoryTool, Description: "память"},
		func(adkagent.Context, struct{}) (struct{}, error) { return struct{}{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

// The turn prompt's parts and their order: the room's base prompt, the person (with the memory tool only
// if it is registered), sound instead of an answer, ring colours, the device snapshot.
func TestSystemPromptParts(t *testing.T) {
	base := func(now time.Time, room string) string { return "BASE " + room + " " + now.Location().String() }
	req := Request{Room: "кухня", Speaker: "Глаша", Text: "привет", HomeDevices: "Кухня: Лампа (light.k) off"}
	person := func(memory string) string { return personInstruction(mapState(personState(req)), memory) }

	sys, before, after := systemPrompt(t, Config{Instruction: base, Location: time.UTC, DoneSound: true, Moods: true,
		Tools: []tool.Tool{memoryStub(t)}, MemoryTool: testMemoryTool}, req)
	head := "BASE кухня UTC" + person(testMemoryTool) + doneSoundInstruction + moodInstruction
	if !strings.HasPrefix(sys, head) {
		t.Fatalf("head:\n%s", sys)
	}
	if rest := sys[len(head):]; rest != devicesInstruction(req.HomeDevices, before.UTC()) && rest != devicesInstruction(req.HomeDevices, after.UTC()) {
		t.Fatalf("devices:\n%s", rest)
	}

	// The memory tool's name without the tool itself, without sound, colours and snapshot.
	req.HomeDevices = ""
	sys, _, _ = systemPrompt(t, Config{Instruction: base, MemoryTool: testMemoryTool}, req)
	if want := "BASE кухня UTC" + person(""); sys != want {
		t.Fatalf("got\n%s\nwant\n%s", sys, want)
	}

	// Without Config.Instruction, the built-in home prompt without a named city.
	sys, _, _ = systemPrompt(t, Config{}, req)
	if !strings.Contains(sys, "для дома") || strings.Contains(sys, "Берлин") {
		t.Fatalf("default prompt:\n%s", sys)
	}
}
