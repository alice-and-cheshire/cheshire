package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// claudeServer is a fake Messages API: it answers in turn with bodies from
// replies and remembers the requests it got.
func claudeServer(t *testing.T, replies ...func(w http.ResponseWriter)) (*Claude, *[]map[string]any) {
	t.Helper()
	var sent []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("X-Api-Key") != "key" {
			t.Errorf("unexpected request %s key=%q", r.URL.Path, r.Header.Get("X-Api-Key"))
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body: %v", err)
		}
		sent = append(sent, body)
		if len(sent) > len(replies) {
			t.Errorf("unexpected request #%d", len(sent))
			w.WriteHeader(500)
			return
		}
		replies[len(sent)-1](w)
	}))
	t.Cleanup(srv.Close)
	m := &Claude{
		name:   "claude-haiku-5-5",
		effort: anthropic.OutputConfigEffortLow,
		client: anthropic.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("key"), option.WithMaxRetries(0)),
	}
	return m, &sent
}

func jsonReply(body string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

func sseReply(events ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			var head struct{ Type string }
			_ = json.Unmarshal([]byte(e), &head)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", head.Type, e)
		}
	}
}

func TestToClaudeMessages(t *testing.T) {
	got := ClaudeMessages([]*genai.Content{
		genai.NewContentFromText("вопрос 1", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{{Thought: true, ThoughtSignature: []byte("old")}, {Text: "ответ 1"}}},
		genai.NewContentFromText("вопрос 2", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{
			{Thought: true, ThoughtSignature: []byte("new")},
			{Thought: true, ThoughtSignature: []byte(redactedPrefix + "opaque")},
			{FunctionCall: &genai.FunctionCall{ID: "toolu_1", Name: "web_search", Args: map[string]any{"query": "q"}}},
			{FunctionCall: &genai.FunctionCall{Name: "HassTurnOn"}},
		}},
		// ADK puts the answers of parallel calls into separate contents.
		{Role: genai.RoleUser, Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{ID: "toolu_1", Name: "web_search", Response: map[string]any{"answer": "a"}}},
		}},
		{Role: genai.RoleUser, Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{Name: "HassTurnOn", Response: map[string]any{"ok": true}}},
		}},
		// An answer of thinking alone is not needed in the history.
		{Role: genai.RoleModel, Parts: []*genai.Part{{Thought: true, ThoughtSignature: []byte("lonely")}}},
	})
	raw, _ := json.Marshal(got)
	want := `[{"content":[{"text":"вопрос 1","type":"text"}],"role":"user"},` +
		`{"content":[{"text":"ответ 1","type":"text"}],"role":"assistant"},` + // thinking of the past turn is removed
		`{"content":[{"text":"вопрос 2","type":"text"}],"role":"user"},` +
		`{"content":[{"signature":"new","thinking":"","type":"thinking"},{"data":"opaque","type":"redacted_thinking"},` +
		`{"id":"toolu_1","input":{"query":"q"},"name":"web_search","type":"tool_use"},` +
		`{"id":"toolu_adk_1","input":{},"name":"HassTurnOn","type":"tool_use"}],"role":"assistant"},` +
		`{"content":[{"tool_use_id":"toolu_1","is_error":false,"content":[{"text":"{\"answer\":\"a\"}","type":"text"}],"type":"tool_result"},` +
		`{"tool_use_id":"toolu_adk_1","is_error":false,"content":[{"text":"{\"ok\":true}","type":"text"}],"type":"tool_result"}],"role":"user"}]`
	if string(raw) != want {
		t.Fatalf("messages\n got %s\nwant %s", raw, want)
	}
}

func TestToClaudeMessagesNoPrefill(t *testing.T) {
	got := ClaudeMessages([]*genai.Content{
		genai.NewContentFromText("привет", genai.RoleUser),
		genai.NewContentFromText("привет!", genai.RoleModel),
	})
	if n := len(got); n != 3 || got[n-1].Role != anthropic.MessageParamRoleUser {
		t.Fatalf("the history must end with a user turn: %+v", got)
	}
}

// A turn broke off in the middle of a tool call: the next turn must not
// hit a 400 for a call without an answer.
func TestToClaudeMessagesOrphanCall(t *testing.T) {
	got := ClaudeMessages([]*genai.Content{
		genai.NewContentFromText("включи свет", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "toolu_1", Name: "HassTurnOn"}}}},
		genai.NewContentFromText("ну что там?", genai.RoleUser),
	})
	if len(got) != 3 {
		t.Fatalf("messages %+v", got)
	}
	next := got[2].Content
	if len(next) != 2 || next[0].OfToolResult == nil || next[0].OfToolResult.ToolUseID != "toolu_1" || next[1].OfText == nil {
		raw, _ := json.Marshal(got[2])
		t.Fatalf("the orphan call needs a result before the user's text: %s", raw)
	}

	// A call last in the history (ADK has not appended the answer yet): an answer appears,
	// the history ends with a user message, not a prefill.
	got = ClaudeMessages([]*genai.Content{
		genai.NewContentFromText("включи свет", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "toolu_1", Name: "HassTurnOn"}}}},
	})
	if n := len(got); n != 3 || got[2].Content[0].OfToolResult == nil {
		t.Fatalf("messages %+v", got)
	}
}

func TestClaudeGenerate(t *testing.T) {
	m, sent := claudeServer(t, jsonReply(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-5-5",
		"content":[{"type":"thinking","thinking":"","signature":"sig"},{"type":"text","text":"Сейчас включу."},
		{"type":"tool_use","id":"toolu_1","name":"HassTurnOn","input":{"area":"спальня"}}],
		"stop_reason":"tool_use","usage":{"input_tokens":10,"cache_read_input_tokens":90,"cache_creation_input_tokens":0,"output_tokens":5}}`))
	req := &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("включи свет", genai.RoleUser)},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("system", genai.RoleUser),
			Temperature:       genai.Ptr[float32](0.3),
			MaxOutputTokens:   2048,
			Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{
				{Name: "web_search", Description: "search", ParametersJsonSchema: map[string]any{
					"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}},
					"required": []any{"query"}, "additionalProperties": false,
				}},
				{Name: "HassTurnOn"},
			}}},
		},
	}
	var resps []*model.LLMResponse
	for r, err := range m.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatal(err)
		}
		resps = append(resps, r)
	}

	body := (*sent)[0]
	if _, ok := body["temperature"]; ok {
		t.Error("temperature must not be sent: Claude 5.5 models reject it")
	}
	if body["model"] != "claude-haiku-5-5" || body["max_tokens"] != float64(2048) {
		t.Errorf("model/max_tokens: %v %v", body["model"], body["max_tokens"])
	}
	if eff := body["output_config"].(map[string]any)["effort"]; eff != "low" {
		t.Errorf("effort %v", eff)
	}
	if body["cache_control"] == nil {
		t.Error("the conversation must be cached")
	}
	tools := body["tools"].([]any)
	first, last := tools[0].(map[string]any), tools[1].(map[string]any)
	schema := first["input_schema"].(map[string]any)
	if schema["additionalProperties"] != false || schema["required"].([]any)[0] != "query" {
		t.Errorf("schema lost fields: %v", schema)
	}
	if first["cache_control"] != nil || last["cache_control"] == nil {
		t.Error("cache breakpoint goes on the last tool only")
	}
	if s := last["input_schema"].(map[string]any); s["type"] != "object" {
		t.Errorf("a tool without parameters still needs an object schema: %v", s)
	}
	if sys := body["system"].([]any)[0].(map[string]any)["text"]; sys != "system" {
		t.Errorf("system %v", sys)
	}

	if len(resps) != 1 {
		t.Fatalf("one response expected, got %d", len(resps))
	}
	r := resps[0]
	parts := r.Content.Parts
	if len(parts) != 3 || !parts[0].Thought || string(parts[0].ThoughtSignature) != "sig" ||
		parts[1].Text != "Сейчас включу." || parts[2].FunctionCall.ID != "toolu_1" || parts[2].FunctionCall.Args["area"] != "спальня" {
		t.Fatalf("parts %+v", parts)
	}
	if r.FinishReason != genai.FinishReasonStop || r.UsageMetadata.PromptTokenCount != 100 || r.UsageMetadata.CachedContentTokenCount != 90 {
		t.Fatalf("response %+v usage %+v", r, r.UsageMetadata)
	}
}

func TestClaudeStream(t *testing.T) {
	m, _ := claudeServer(t, sseReply(
		`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Плюс пять. "}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Без осадков."}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":12}}`,
		`{"type":"message_stop"}`,
	))
	req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("погода", genai.RoleUser)}}
	var partial []string
	var final *model.LLMResponse
	for r, err := range m.GenerateContent(context.Background(), req, true) {
		if err != nil {
			t.Fatal(err)
		}
		if r.Partial {
			partial = append(partial, r.Content.Parts[0].Text)
			continue
		}
		final = r
	}
	if strings.Join(partial, "|") != "Плюс пять. |Без осадков." {
		t.Fatalf("partials %q", partial)
	}
	if final == nil || len(final.Content.Parts) != 2 || final.Content.Parts[1].Text != "Плюс пять. Без осадков." ||
		string(final.Content.Parts[0].ThoughtSignature) != "sig" || final.UsageMetadata.CandidatesTokenCount != 12 {
		t.Fatalf("final %+v", final)
	}
}

// The thinking signature failed the check (the history changed): the request
// is retried without thinking.
func TestClaudeRetriesWithoutThinking(t *testing.T) {
	m, sent := claudeServer(t,
		func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid `+"`signature`"+` in `+"`thinking`"+` block. The block is bound to a different conversation."}}`)
		},
		jsonReply(`{"id":"msg_2","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"Готово."}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`),
	)
	req := &model.LLMRequest{Contents: []*genai.Content{
		genai.NewContentFromText("включи свет", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{{Thought: true, ThoughtSignature: []byte("sig")}, {FunctionCall: &genai.FunctionCall{ID: "toolu_1", Name: "HassTurnOn"}}}},
		{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{ID: "toolu_1", Name: "HassTurnOn", Response: map[string]any{}}}}},
	}}
	for r, err := range m.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatal(err)
		}
		if r.Content.Parts[0].Text != "Готово." {
			t.Fatalf("response %+v", r.Content)
		}
	}
	if len(*sent) != 2 {
		t.Fatalf("one retry expected, got %d requests", len(*sent))
	}
	raw, _ := json.Marshal((*sent)[1]["messages"])
	if strings.Contains(string(raw), "thinking") || !strings.Contains(string(raw), "tool_use") {
		t.Fatalf("the retry keeps tool calls and drops thinking: %s", raw)
	}
}

func TestFromClaudeThoughtOnly(t *testing.T) {
	var msg anthropic.Message
	if err := json.Unmarshal([]byte(`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5",
		"content":[{"type":"thinking","thinking":"","signature":"s"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`), &msg); err != nil {
		t.Fatal(err)
	}
	r, err := fromClaude(&msg)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Content.Parts) != 0 {
		t.Fatalf("a thought-only answer would make ADK ask again with a prefill: %+v", r.Content.Parts)
	}
}

func TestFromClaudeRefusal(t *testing.T) {
	var msg anthropic.Message
	if err := json.Unmarshal([]byte(`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[],
		"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"nope"},"usage":{"input_tokens":1,"output_tokens":0}}`), &msg); err != nil {
		t.Fatal(err)
	}
	r, _ := fromClaude(&msg)
	if r.FinishReason != genai.FinishReasonSafety || r.ErrorCode != "refusal" || r.ErrorMessage != "cyber nope" {
		t.Fatalf("refusal %+v", r)
	}
}
