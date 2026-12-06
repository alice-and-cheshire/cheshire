package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

func TestToMessages(t *testing.T) {
	req := &model.LLMRequest{
		Config: &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText("system", genai.RoleUser)},
		Contents: []*genai.Content{
			genai.NewContentFromText("вопрос 1", genai.RoleUser),
			{Role: genai.RoleModel, Parts: []*genai.Part{{Text: "old thinking", Thought: true}, {Text: "ответ 1"}}},
			genai.NewContentFromText("вопрос 2", genai.RoleUser),
			{Role: genai.RoleModel, Parts: []*genai.Part{
				{Text: "new thinking", Thought: true},
				{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "web_search", Args: map[string]any{"query": "q"}}},
			}},
			{Role: genai.RoleUser, Parts: []*genai.Part{
				{FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "web_search", Response: map[string]any{"answer": "a"}}},
			}},
		},
	}
	got := toMessages(req)
	want := []chatMessage{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "вопрос 1"},
		{Role: "assistant", Content: "ответ 1"}, // reasoning of an older turn is dropped
		{Role: "user", Content: "вопрос 2"},
		{Role: "assistant", ReasoningContent: "new thinking", ToolCalls: []chatToolCall{{ID: "call_1", Type: "function", Function: chatFunction{Name: "web_search", Arguments: `{"query":"q"}`}}}},
		{Role: "tool", ToolCallID: "call_1", Content: `{"answer":"a"}`},
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("messages\n got %s\nwant %s", gotJSON, wantJSON)
	}
}

func TestParametersFromGenaiSchema(t *testing.T) {
	params, err := parameters(&genai.FunctionDeclaration{
		Name: "f",
		Parameters: &genai.Schema{
			Type:       genai.TypeObject,
			Properties: map[string]*genai.Schema{"area": {Type: genai.TypeString}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	props := params["properties"].(map[string]any)
	if params["type"] != "object" || props["area"].(map[string]any)["type"] != "string" {
		t.Fatalf("types were not lowered: %v", params)
	}
	empty, _ := parameters(&genai.FunctionDeclaration{Name: "g"})
	if empty["type"] != "object" || empty["properties"] == nil {
		t.Fatalf("a tool without parameters needs an empty object schema: %v", empty)
	}
}

func TestGenerate(t *testing.T) {
	var sent chatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("unexpected request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,
			"reasoning_content":"думаю","tool_calls":[{"id":"c1","type":"function","function":{"name":"HassTurnOn","arguments":"{\"area\":\"спальня\"}"}},
			{"type":"function","function":{"name":"web_search","arguments":""}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()

	m := &Chat{name: "m", baseURL: srv.URL + "/v1", key: "key", http: srv.Client()}
	req := &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("включи свет", genai.RoleUser)},
		Config: &genai.GenerateContentConfig{
			Temperature:     genai.Ptr[float32](0.3),
			MaxOutputTokens: 100,
			Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{
				{Name: "HassTurnOn", Description: "on", ParametersJsonSchema: map[string]any{"type": "object", "properties": map[string]any{"area": map[string]any{"type": "string"}}}},
			}}},
		},
	}
	var resp *model.LLMResponse
	for r, err := range m.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatal(err)
		}
		resp = r
	}
	if sent.Stream || sent.MaxTokens != 100 || sent.Tools[0].Function.Name != "HassTurnOn" || *sent.Temperature != 0.3 {
		t.Fatalf("request %+v", sent)
	}
	parts := resp.Content.Parts
	if len(parts) != 3 || !parts[0].Thought || parts[0].Text != "думаю" {
		t.Fatalf("parts %+v", parts)
	}
	if fc := parts[1].FunctionCall; fc.ID != "c1" || fc.Args["area"] != "спальня" {
		t.Fatalf("first call %+v", fc)
	}
	if fc := parts[2].FunctionCall; fc.ID != "call_1" || len(fc.Args) != 0 {
		t.Fatalf("a call without id/arguments should get a generated id and empty args: %+v", fc)
	}
	if resp.UsageMetadata.TotalTokenCount != 15 || resp.FinishReason != genai.FinishReasonStop {
		t.Fatalf("usage/finish %+v %v", resp.UsageMetadata, resp.FinishReason)
	}
}

func TestGenerateHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"model not found"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	m := &Chat{name: "nope", baseURL: srv.URL, key: "k", http: srv.Client()}
	for _, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, false) {
		if err == nil {
			t.Fatal("want an error for HTTP 404")
		}
	}
}

// sseServer answers a streamed Chat Completions call with the given data
// events (each already a JSON chunk or [DONE]).
func sseServer(t *testing.T, sent *chatRequest, events []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(sent)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, data := range events {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		}
	}))
}

func TestGenerateStream(t *testing.T) {
	var sent chatRequest
	srv := sseServer(t, &sent, []string{
		`{"model":"m","choices":[{"delta":{"role":"assistant","reasoning_content":"думаю"}}]}`,
		`{"model":"m","choices":[{"delta":{"content":"Канберра — "}}]}`,
		`{"model":"m","choices":[{"delta":{"content":"столица."},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		`[DONE]`,
	})
	defer srv.Close()

	m := &Chat{name: "m", baseURL: srv.URL, key: "key", http: srv.Client()}
	var partials []string
	var final *model.LLMResponse
	for resp, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, true) {
		if err != nil {
			t.Fatal(err)
		}
		if resp.Partial {
			partials = append(partials, resp.Content.Parts[0].Text)
			continue
		}
		final = resp
	}
	if !sent.Stream {
		t.Fatal("the request must ask for streaming")
	}
	if want := []string{"Канберра — ", "столица."}; !slices.Equal(partials, want) {
		t.Fatalf("partials %q", partials)
	}
	parts := final.Content.Parts
	if len(parts) != 2 || !parts[0].Thought || parts[0].Text != "думаю" || parts[1].Text != "Канберра — столица." {
		t.Fatalf("final parts %+v", parts)
	}
	if final.Partial || !final.TurnComplete || final.FinishReason != genai.FinishReasonStop {
		t.Fatalf("final must be the aggregated non-partial answer: %+v", final)
	}
	if final.UsageMetadata == nil || final.UsageMetadata.TotalTokenCount != 15 {
		t.Fatalf("usage %+v", final.UsageMetadata)
	}
}

func TestGenerateStreamToolCalls(t *testing.T) {
	var sent chatRequest
	srv := sseServer(t, &sent, []string{
		`{"model":"m","choices":[{"delta":{"role":"assistant","reasoning_content":"думаю"}}]}`,
		`{"model":"m","choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"web_search","arguments":"{\"quer"}}]}}]}`,
		`{"model":"m","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"y\":\"погода\"}"}}]}}]}`,
		`{"model":"m","choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`[DONE]`,
	})
	defer srv.Close()

	m := &Chat{name: "m", baseURL: srv.URL, key: "key", http: srv.Client()}
	var partials, finals int
	var final *model.LLMResponse
	for resp, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, true) {
		if err != nil {
			t.Fatal(err)
		}
		if resp.Partial {
			partials++ // no text deltas in this stream: nothing to forward
			continue
		}
		finals++
		final = resp
	}
	if partials != 0 || finals != 1 {
		t.Fatalf("partials=%d finals=%d: a call-only stream forwards nothing", partials, finals)
	}
	parts := final.Content.Parts
	if len(parts) != 2 || !parts[0].Thought {
		t.Fatalf("parts %+v", parts)
	}
	if fc := parts[1].FunctionCall; fc.ID != "c1" || fc.Name != "web_search" || fc.Args["query"] != "погода" {
		t.Fatalf("the call must be assembled from fragments: %+v", fc)
	}
	if final.FinishReason != genai.FinishReasonStop || !final.TurnComplete {
		t.Fatalf("finish %v turnComplete %v", final.FinishReason, final.TurnComplete)
	}
}

func TestGenerateStreamPlainJSONFallback(t *testing.T) {
	var sent chatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Готово."}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	m := &Chat{name: "m", baseURL: srv.URL, key: "key", http: srv.Client()}
	var finals int
	var final *model.LLMResponse
	for resp, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, true) {
		if err != nil {
			t.Fatal(err)
		}
		if resp.Partial {
			t.Fatal("a plain JSON body must not produce partial events")
		}
		finals++
		final = resp
	}
	if !sent.Stream || finals != 1 {
		t.Fatalf("stream requested=%v, finals=%d", sent.Stream, finals)
	}
	if final.Content.Parts[0].Text != "Готово." || !final.TurnComplete {
		t.Fatalf("final %+v", final)
	}
}

func TestGenerateStreamEmpty(t *testing.T) {
	var sent chatRequest
	srv := sseServer(t, &sent, []string{`[DONE]`})
	defer srv.Close()

	m := &Chat{name: "m", baseURL: srv.URL, key: "key", http: srv.Client()}
	for _, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, true) {
		if err == nil || !strings.Contains(err.Error(), "no choices") {
			t.Fatalf("an empty stream must fail like an empty answer, got %v", err)
		}
	}
}
