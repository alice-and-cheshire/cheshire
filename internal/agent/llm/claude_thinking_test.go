package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

const signatureRejected = `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid ` +
	"`signature`" + ` in ` + "`thinking`" + ` block."}}`

func errorReply(status int, body string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// thinkingTurn is a turn with the current turn's thinking before a tool call.
func thinkingTurn() *model.LLMRequest {
	return &model.LLMRequest{Contents: []*genai.Content{
		genai.NewContentFromText("включи свет", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{
			{Thought: true, ThoughtSignature: []byte("sig")},
			{Thought: true, ThoughtSignature: []byte(redactedPrefix + "data")},
			{FunctionCall: &genai.FunctionCall{ID: "toolu_1", Name: "HassTurnOn"}},
		}},
		{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{ID: "toolu_1", Name: "HassTurnOn", Response: map[string]any{}}}}},
	}}
}

func collect(t *testing.T, seq func(func(*model.LLMResponse, error) bool)) ([]*model.LLMResponse, error) {
	t.Helper()
	var out []*model.LLMResponse
	var last error
	for r, err := range seq {
		if err != nil {
			last = err
			continue
		}
		out = append(out, r)
	}
	return out, last
}

// Exactly one retry: if the API answers the same without thinking, the error reaches the
// agent instead of going round in circles.
func TestClaudeRetriesOnlyOnce(t *testing.T) {
	m, sent := claudeServer(t, errorReply(400, signatureRejected), errorReply(400, signatureRejected))
	_, err := collect(t, m.GenerateContent(context.Background(), thinkingTurn(), false))
	if err == nil || !strings.Contains(err.Error(), "claude:") {
		t.Fatalf("error %v", err)
	}
	if len(*sent) != 2 {
		t.Fatalf("requests %d", len(*sent))
	}
}

// Another 400, not about signatures: no retry, thinking stays in the request.
func TestClaudeNoRetryOnOtherErrors(t *testing.T) {
	m, sent := claudeServer(t, errorReply(400, `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: too large"}}`))
	if _, err := collect(t, m.GenerateContent(context.Background(), thinkingTurn(), false)); err == nil {
		t.Fatal("the API error must reach the agent")
	}
	if len(*sent) != 1 {
		t.Fatalf("requests %d", len(*sent))
	}
	raw, _ := json.Marshal((*sent)[0]["messages"])
	if !strings.Contains(string(raw), `"signature":"sig"`) || !strings.Contains(string(raw), "redacted_thinking") {
		t.Fatalf("current-turn thinking must be replayed as is: %s", raw)
	}
}

// Stream: the signature error arrives before the first event, the retry does not duplicate text.
func TestClaudeStreamRetriesWithoutThinking(t *testing.T) {
	m, sent := claudeServer(t, errorReply(400, signatureRejected), sseReply(
		`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":3,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Включила."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}`,
		`{"type":"message_stop"}`,
	))
	resps, err := collect(t, m.GenerateContent(context.Background(), thinkingTurn(), true))
	if err != nil {
		t.Fatal(err)
	}
	if len(resps) != 2 || !resps[0].Partial || resps[0].Content.Parts[0].Text != "Включила." || resps[1].Partial {
		t.Fatalf("responses %+v", resps)
	}
	raw, _ := json.Marshal((*sent)[1]["messages"])
	if strings.Contains(string(raw), "thinking") {
		t.Fatalf("the retry must drop thinking: %s", raw)
	}
}

// The 5.5 models answer 400 to temperature, tool_choice and prefill: the request carries none
// of the three, whatever the agent set.
func TestClaudeRequestHasNoRejectedFields(t *testing.T) {
	m, sent := claudeServer(t, jsonReply(`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"Да."}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	req := &model.LLMRequest{
		Contents: []*genai.Content{
			genai.NewContentFromText("вопрос", genai.RoleUser),
			genai.NewContentFromText("Начало ответа", genai.RoleModel),
		},
		Config: &genai.GenerateContentConfig{
			Temperature: genai.Ptr[float32](0.3),
			TopP:        genai.Ptr[float32](0.9),
			ToolConfig:  &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{Mode: genai.FunctionCallingConfigModeAny}},
			Tools:       []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{{Name: "x"}}}},
		},
	}
	if _, err := collect(t, m.GenerateContent(context.Background(), req, false)); err != nil {
		t.Fatal(err)
	}
	body := (*sent)[0]
	for _, k := range []string{"temperature", "top_p", "tool_choice"} {
		if _, ok := body[k]; ok {
			t.Errorf("%s must not be sent", k)
		}
	}
	msgs := body["messages"].([]any)
	if last := msgs[len(msgs)-1].(map[string]any); last["role"] != "user" {
		t.Fatalf("the request ends with a prefill: %v", last)
	}
}

func TestWithoutThinking(t *testing.T) {
	msgs := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("q")),
		{Role: anthropic.MessageParamRoleAssistant, Content: []anthropic.ContentBlockParamUnion{
			anthropic.NewThinkingBlock("sig", ""), anthropic.NewRedactedThinkingBlock("d"),
		}},
		{Role: anthropic.MessageParamRoleAssistant, Content: []anthropic.ContentBlockParamUnion{
			anthropic.NewThinkingBlock("sig", ""), anthropic.NewToolUseBlock("toolu_1", map[string]any{}, "x"),
		}},
	}
	got := withoutThinking(msgs)
	if len(got) != 2 || len(got[1].Content) != 1 || got[1].Content[0].OfToolUse == nil {
		raw, _ := json.Marshal(got)
		t.Fatalf("a message of thinking only goes away, others keep the rest: %s", raw)
	}
	if len(msgs[2].Content) != 2 {
		t.Fatal("the original history must stay intact for the caller")
	}
}

func TestIsThinkingBindingError(t *testing.T) {
	if isThinkingBindingError(errors.New("signature")) || isThinkingBindingError(nil) {
		t.Fatal("only API errors count")
	}
}

// Two turns break off in a row: each unanswered call gets its own tool_result, already
// answered ones are not duplicated.
func TestAnswerOrphanCallsSeveral(t *testing.T) {
	msgs := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("q")),
		{Role: anthropic.MessageParamRoleAssistant, Content: []anthropic.ContentBlockParamUnion{
			anthropic.NewToolUseBlock("a", map[string]any{}, "x"), anthropic.NewToolUseBlock("b", map[string]any{}, "y"),
		}},
		{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{
			anthropic.NewToolResultBlock("a", "{}", false), anthropic.NewTextBlock("ну?"),
		}},
	}
	got := answerOrphanCalls(msgs)
	next := got[2].Content
	if len(next) != 3 || next[0].OfToolResult.ToolUseID != "a" || next[1].OfToolResult.ToolUseID != "b" ||
		next[1].OfToolResult.IsError.Value != true || next[2].OfText == nil {
		raw, _ := json.Marshal(next)
		t.Fatalf("results %s", raw)
	}
}

func TestMediaBlock(t *testing.T) {
	if _, ok := mediaBlock(&genai.Blob{MIMEType: "image/png", Data: []byte{1}}); !ok {
		t.Fatal("png")
	}
	if _, ok := mediaBlock(&genai.Blob{MIMEType: "application/pdf", Data: []byte{1}}); !ok {
		t.Fatal("pdf")
	}
	if _, ok := mediaBlock(&genai.Blob{MIMEType: "audio/wav"}); ok {
		t.Fatal("audio is not accepted by the API")
	}
	got := ClaudeMessages([]*genai.Content{{Role: genai.RoleUser, Parts: []*genai.Part{
		{Text: "что тут?"}, {InlineData: &genai.Blob{MIMEType: "image/jpeg", Data: []byte{1}}},
	}}})
	if len(got) != 1 || len(got[0].Content) != 2 || got[0].Content[1].OfImage == nil {
		t.Fatalf("image %+v", got)
	}
}

func TestClaudeFinishReason(t *testing.T) {
	for r, want := range map[anthropic.StopReason]genai.FinishReason{
		anthropic.StopReasonEndTurn: genai.FinishReasonStop, anthropic.StopReasonMaxTokens: genai.FinishReasonMaxTokens,
		anthropic.StopReasonRefusal: genai.FinishReasonSafety, "": genai.FinishReasonUnspecified, "pause_turn": genai.FinishReasonOther,
	} {
		if got := claudeFinishReason(r); got != want {
			t.Errorf("%q → %v, want %v", r, got, want)
		}
	}
}
