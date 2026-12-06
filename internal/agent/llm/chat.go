package llm

// Chat is an ADK model.LLM over OpenAI Chat Completions.
//
// ADK v2.4 ships model/openaimodel, but it speaks the Responses API, and Token
// Factory's Responses API rejects the history ADK replays: assistant messages
// without id/annotations (422), and v2.4 sends the model's reasoning back as
// ordinary assistant text. Chat Completions works for every model in the
// Token Factory catalogue, tool calls and DeepSeek-style reasoning_content
// included (verified 2026-09-25), so the agent talks that instead.
// llm-gate (vLLM) speaks the same dialect, so the backup LLM is a
// TOKENFACTORY_BASE_URL away.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// DefaultChatModel is from Token Factory, measured through this agent on 2026-09-25: ~1 s
// for a simple question, ~3.5 s with web search, and of the fast models the most
// careful with facts (Qwen3-235B made up a winner after one search,
// gpt-oss-120b was faster but searched in circles).
const DefaultChatModel = "deepseek-ai/DeepSeek-V4.1-Flash"

// Chat is a Chat Completions model for the agent.
type Chat struct {
	name    string
	baseURL string
	key     string
	http    *http.Client
}

// NewChat builds the model: baseURL without a trailing slash (…/v1), key is the Bearer token.
func NewChat(name, baseURL, key string, hc *http.Client) *Chat {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Chat{name: name, baseURL: strings.TrimRight(baseURL, "/"), key: key, http: hc}
}

// BaseURL is where the model goes: Token Factory or llm-gate.
func (m *Chat) BaseURL() string { return m.baseURL }

// Effort: Chat Completions has no reasoning depth.
func (m *Chat) Effort() string { return "" }

type chatMessage struct {
	Role             string         `json:"role"`
	Content          string         `json:"content"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
}

type chatToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Arguments   string `json:"arguments,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

type chatTool struct {
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatUsage struct {
	PromptTokens     int32 `json:"prompt_tokens"`
	CompletionTokens int32 `json:"completion_tokens"`
	TotalTokens      int32 `json:"total_tokens"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Tools       []chatTool    `json:"tools,omitempty"`
	Temperature *float32      `json:"temperature,omitempty"`
	MaxTokens   int32         `json:"max_tokens,omitempty"`
	Stream      bool          `json:"stream,omitempty"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage chatUsage `json:"usage"`
}

func (m *Chat) Name() string { return m.name }

// GenerateContent answers in one piece, or as a stream when the runner asks (SSE):
// Token Factory sends text in increments, and the first finished
// sentence goes to TTS while the model works on the rest (design.md
// §5.2). A stream always ends with one aggregated final answer,
// which is what the runner puts into the session history.
func (m *Chat) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		name := m.name
		if req.Model != "" {
			name = req.Model
		}
		ctx, call := startCall(ctx, systemOpenAI, name, "", stream, req)
		if !stream {
			// An answer without a listener (onSentence nil) has no need for streaming.
			resp, err := m.generate(ctx, req)
			call.end(resp, finishOf(resp), err)
			yield(resp, err)
			return
		}
		// The span ends on the final answer or an error; a stream cut short by the consumer
		// is ended by the defer.
		ended := false
		end := func(resp *model.LLMResponse, err error) {
			if !ended {
				ended = true
				call.end(resp, finishOf(resp), err)
			}
		}
		defer end(nil, context.Canceled)
		m.generateStream(ctx, req, func(resp *model.LLMResponse, err error) bool {
			if resp != nil && resp.Partial {
				call.chunk()
			}
			if err != nil || (resp != nil && !resp.Partial) {
				end(resp, err)
			}
			return yield(resp, err)
		})
	}
}

func (m *Chat) generate(ctx context.Context, req *model.LLMRequest) (*model.LLMResponse, error) {
	raw, err := m.requestBody(req, false)
	if err != nil {
		return nil, err
	}
	resp, err := m.post(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("chat completions: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, chatHTTPError(resp)
	}
	return decodeChatResponse(resp.Body)
}

// requestBody marshals the Chat Completions call for req.
func (m *Chat) requestBody(req *model.LLMRequest, stream bool) ([]byte, error) {
	body := chatRequest{Model: m.name, Messages: toMessages(req), Stream: stream}
	if req.Model != "" {
		body.Model = req.Model
	}
	if cfg := req.Config; cfg != nil {
		body.Temperature = cfg.Temperature
		body.MaxTokens = cfg.MaxOutputTokens
		tools, err := toTools(cfg.Tools)
		if err != nil {
			return nil, err
		}
		body.Tools = tools
	}
	return json.Marshal(body)
}

func (m *Chat) post(ctx context.Context, raw []byte) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if m.key != "" { // Ollama and vLLM on their own network expect no key
		httpReq.Header.Set("Authorization", "Bearer "+m.key)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	return m.http.Do(httpReq)
}

// chatHTTPError reports a failed call with the start of the body.
func chatHTTPError(resp *http.Response) error {
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return fmt.Errorf("chat completions: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(payload[:min(len(payload), 300)]))
}

// decodeChatResponse parses one plain (non-streamed) JSON answer.
func decodeChatResponse(body io.Reader) (*model.LLMResponse, error) {
	payload, _ := io.ReadAll(io.LimitReader(body, 4<<20))
	var out chatResponse
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, fmt.Errorf("chat completions: %w", err)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("chat completions: no choices")
	}
	choice := out.Choices[0]
	content, err := fromMessage(choice.Message)
	if err != nil {
		return nil, err
	}
	return &model.LLMResponse{
		Content:      content,
		FinishReason: finishReason(choice.FinishReason),
		ModelVersion: out.Model,
		TurnComplete: true,
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     out.Usage.PromptTokens,
			CandidatesTokenCount: out.Usage.CompletionTokens,
			TotalTokenCount:      out.Usage.TotalTokens,
		},
	}, nil
}

// toMessages flattens ADK contents into chat messages. Reasoning goes back as
// reasoning_content only within the current turn (after the last user text):
// models that think between tool calls need it there, older turns only cost
// tokens.
func toMessages(req *model.LLMRequest) []chatMessage {
	var msgs []chatMessage
	if req.Config != nil && req.Config.SystemInstruction != nil {
		if text := joinText(req.Config.SystemInstruction.Parts); text != "" {
			msgs = append(msgs, chatMessage{Role: "system", Content: text})
		}
	}
	turnStart := currentTurnStart(req.Contents)
	for i, c := range req.Contents {
		switch {
		case c == nil:
		case c.Role == genai.RoleModel:
			if msg := assistantMessage(c, i > turnStart); msg.Content != "" || len(msg.ToolCalls) > 0 {
				msgs = append(msgs, msg)
			}
		default:
			msgs = appendUserMessages(msgs, c)
		}
	}
	return msgs
}

// currentTurnStart is the index of the last non-model content with text: where
// the current turn starts.
func currentTurnStart(contents []*genai.Content) int {
	turnStart := 0
	for i, c := range contents {
		if c != nil && c.Role != genai.RoleModel && joinText(c.Parts) != "" {
			turnStart = i
		}
	}
	return turnStart
}

// assistantMessage is one model content: its text, tool calls and, when
// reasoning is set, its thoughts.
func assistantMessage(c *genai.Content, reasoning bool) chatMessage {
	msg := chatMessage{Role: "assistant"}
	var thought strings.Builder
	for _, p := range c.Parts {
		switch {
		case p.FunctionCall != nil:
			msg.ToolCalls = append(msg.ToolCalls, toolCall(p.FunctionCall))
		case p.Thought:
			thought.WriteString(p.Text)
		default:
			msg.Content += p.Text
		}
	}
	if reasoning {
		msg.ReasoningContent = thought.String()
	}
	return msg
}

// toolCall is one function call as the chat API takes it; no args become {}.
func toolCall(fc *genai.FunctionCall) chatToolCall {
	args, _ := json.Marshal(fc.Args)
	if fc.Args == nil {
		args = []byte("{}")
	}
	return chatToolCall{
		ID:       fc.ID,
		Type:     "function",
		Function: chatFunction{Name: fc.Name, Arguments: string(args)},
	}
}

// appendUserMessages adds one user content: function responses (ADK puts them
// into user-role contents) and its text.
func appendUserMessages(msgs []chatMessage, c *genai.Content) []chatMessage {
	for _, p := range c.Parts {
		if p.FunctionResponse != nil {
			out, _ := json.Marshal(p.FunctionResponse.Response)
			msgs = append(msgs, chatMessage{Role: "tool", ToolCallID: p.FunctionResponse.ID, Content: string(out)})
		}
	}
	if text := joinText(c.Parts); text != "" {
		msgs = append(msgs, chatMessage{Role: "user", Content: text})
	}
	return msgs
}

func toTools(tools []*genai.Tool) ([]chatTool, error) {
	var out []chatTool
	for _, t := range tools {
		if t == nil {
			continue
		}
		for _, fn := range t.FunctionDeclarations {
			params, err := parameters(fn)
			if err != nil {
				return nil, fmt.Errorf("tool %s: %w", fn.Name, err)
			}
			out = append(out, chatTool{
				Type:     "function",
				Function: chatFunction{Name: fn.Name, Description: fn.Description, Parameters: params},
			})
		}
	}
	return out, nil
}

func fromMessage(msg chatMessage) (*genai.Content, error) {
	content := &genai.Content{Role: genai.RoleModel}
	if msg.ReasoningContent != "" {
		content.Parts = append(content.Parts, &genai.Part{Text: msg.ReasoningContent, Thought: true})
	}
	if msg.Content != "" {
		content.Parts = append(content.Parts, genai.NewPartFromText(msg.Content))
	}
	for i, tc := range msg.ToolCalls {
		args := map[string]any{}
		if s := strings.TrimSpace(tc.Function.Arguments); s != "" {
			if err := json.Unmarshal([]byte(s), &args); err != nil {
				return nil, fmt.Errorf("tool call %s: arguments are not JSON: %w", tc.Function.Name, err)
			}
		}
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		content.Parts = append(content.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{ID: id, Name: tc.Function.Name, Args: args}})
	}
	return content, nil
}

// finishOf is the answer's stop reason for the trace.
func finishOf(resp *model.LLMResponse) string {
	if resp == nil || resp.FinishReason == "" {
		return ""
	}
	return string(resp.FinishReason)
}

func finishReason(r string) genai.FinishReason {
	switch r {
	case "stop", "tool_calls":
		return genai.FinishReasonStop
	case "length":
		return genai.FinishReasonMaxTokens
	case "content_filter":
		return genai.FinishReasonSafety
	case "":
		return genai.FinishReasonUnspecified
	default:
		return genai.FinishReasonOther
	}
}
