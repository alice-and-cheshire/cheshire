package agent

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// mapState is the session state for the prompt.
type mapState map[string]any

func (m mapState) Get(k string) (any, error) {
	v, ok := m[k]
	if !ok {
		return nil, session.ErrStateKeyNotExist
	}
	return v, nil
}

func (m mapState) All() iter.Seq2[string, any] {
	return func(yield func(string, any) bool) {
		for k, v := range m {
			if !yield(k, v) {
				return
			}
		}
	}
}

// testMemoryTool is the memory tool name in tests (in the hub, hubtools.MemoryTool).
const testMemoryTool = "personal_memory"

func TestPersonInstruction(t *testing.T) {
	st := mapState(personState(Request{Speaker: "Глаша", Greet: true,
		SpeakerFacts: []Fact{{ID: "f1", Text: "не ест мясо"}}}))
	got := personInstruction(st, testMemoryTool)
	for _, want := range []string{"Говорит: Глаша", "приветствия по имени", "f1: не ест мясо", testMemoryTool + "(action=save"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	if strings.Contains(got, "детский режим") {
		t.Error("child mode without Child")
	}
	// Without a name, neither facts nor a greeting: the previous speaker does not pass to a stranger.
	st = mapState(personState(Request{Greet: true, SpeakerFacts: []Fact{{ID: "f1", Text: "секрет"}}, Child: true}))
	got = personInstruction(st, testMemoryTool)
	if strings.Contains(got, "секрет") || strings.Contains(got, "приветств") || !strings.Contains(got, "детский режим") ||
		!strings.Contains(got, "не узнан") {
		t.Errorf("unknown child: %q", got)
	}
	if got := personInstruction(mapState(personState(Request{Speaker: "Глаша"})), ""); strings.Contains(got, testMemoryTool) {
		t.Errorf("memory tool without the tool: %q", got)
	}
}

func TestChildBlocked(t *testing.T) {
	for _, c := range []struct {
		tool string
		args map[string]any
		want bool
	}{
		{"web_search", map[string]any{"query": "почему небо голубое"}, false},
		{"web_search", map[string]any{"query": "порно"}, true},
		{"web_search", map[string]any{"query": "лучшее казино онлайн"}, true},
		{"web_search", map[string]any{"query": "Sussex weather"}, false},
		{"web_search", map[string]any{"query": "how to buy a gun"}, true},
		{"home_control", map[string]any{"entity_ids": []any{"light.kitchen"}, "action": "turn_on"}, false},
		{"home_control", map[string]any{"entity_ids": []any{"lock.front_door"}, "action": "turn_off"}, true},
		{"HassTurnOff", map[string]any{"name": "входная дверь"}, true},
		{"HassTurnOn", map[string]any{"name": "свет", "domain": []any{"lock"}}, true},
		{"HassTurnOn", map[string]any{"name": "ночник"}, false},
		{"HassLockUnlock", map[string]any{}, true},
		{"purchase_item", map[string]any{}, true},
		{"alarm", map[string]any{"action": "set", "hhmm": "07:00"}, false},
		{"todo", map[string]any{"item": "закрыть дверь"}, false},
		{"HassListAddItem", map[string]any{"item": "закрыть дверь", "name": "дела"}, false},
	} {
		if got := childBlocked(c.tool, c.args, ""); got != c.want {
			t.Errorf("%s %v: %v, want %v", c.tool, c.args, got, c.want)
		}
	}
}

// guardModel calls a tool and looks at what it was answered.
type guardModel struct {
	mu      sync.Mutex
	n       int
	call    *genai.FunctionCall
	results []map[string]any
}

func (m *guardModel) Name() string { return "guard" }

func (m *guardModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.mu.Lock()
		m.n++
		n := m.n
		for _, c := range req.Contents {
			for _, p := range c.Parts {
				if p.FunctionResponse != nil && n > 1 {
					m.results = append(m.results, p.FunctionResponse.Response)
				}
			}
		}
		m.mu.Unlock()
		if n%2 == 1 {
			yield(&model.LLMResponse{TurnComplete: true, Content: &genai.Content{Role: genai.RoleModel,
				Parts: []*genai.Part{{FunctionCall: m.call}}}}, nil)
			return
		}
		yield(&model.LLMResponse{TurnComplete: true, Content: genai.NewContentFromText("ок", genai.RoleModel)}, nil)
	}
}

// In child mode a forbidden call does not reach the tool; in adult mode it does.
func TestChildGuardStopsTool(t *testing.T) {
	type args struct {
		Query string `json:"query"`
	}
	var ran int
	var mu sync.Mutex
	search, err := functiontool.New(functiontool.Config{Name: "web_search", Description: "поиск"},
		func(adkagent.Context, args) (map[string]any, error) {
			mu.Lock()
			ran++
			mu.Unlock()
			return map[string]any{"ok": true}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	m := &guardModel{call: &genai.FunctionCall{ID: "c1", Name: "web_search", Args: map[string]any{"query": "казино"}}}
	a, err := New(Config{Model: m, Location: time.UTC, Idle: time.Minute, Tools: []tool.Tool{search}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "найди казино", Child: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ran != 0 || len(resp.Calls) != 1 || !strings.Contains(resp.Calls[0].Error, "Детский режим") {
		t.Fatalf("child: ran=%d calls=%+v", ran, resp.Calls)
	}
	if _, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "найди казино"}, nil); err != nil {
		t.Fatal(err)
	}
	if ran != 1 {
		t.Fatalf("adult: ran=%d", ran)
	}
}

// A personal tool: the model sees the whole answer, the turn journal only the action and outcome.
func TestPrivateToolRedacted(t *testing.T) {
	type args struct {
		Action string `json:"action"`
		Text   string `json:"text"`
	}
	mem, err := functiontool.New(functiontool.Config{Name: testMemoryTool, Description: "память"},
		func(adkagent.Context, args) (map[string]any, error) {
			return map[string]any{"ok": true, "id": "f1", "facts": []any{map[string]any{"id": "f1", "text": "не ест мясо"}}}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	m := &guardModel{call: &genai.FunctionCall{ID: "c1", Name: testMemoryTool, Args: map[string]any{"action": "save", "text": "не ест мясо"}}}
	a, err := New(Config{Model: m, Location: time.UTC, Idle: time.Minute, Tools: []tool.Tool{mem}, PrivateTools: []string{testMemoryTool}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "запомни", Speaker: "Глаша"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Calls) != 1 {
		t.Fatalf("calls: %+v", resp.Calls)
	}
	c := resp.Calls[0]
	var got map[string]any
	_ = json.Unmarshal(c.Args, &got)
	if strings.Contains(string(c.Args), "мяс") || got["action"] != "save" || strings.Contains(c.Result, "мяс") || !strings.Contains(c.Result, `"ok":true`) {
		t.Fatalf("journal: %s %s", c.Args, c.Result)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.results) == 0 || !strings.Contains(mustJSON(m.results[0]), "мяс") {
		t.Fatalf("the model does not see the answer: %v", m.results)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
