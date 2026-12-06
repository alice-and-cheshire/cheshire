package llm

// Chat Completions streaming: the same connection as an ordinary answer, but
// stream:true, and text arrives in increments as SSE lines ("data: {chunk}",
// ending with "data: [DONE]"). Increments go to the runner as Partial answers
// (plain text only, it passes nothing else down), and the turn ends with one
// aggregated final answer: that is what goes into the session history, exactly
// as with an ordinary answer, so turns do not differ with or without streaming.

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// chatChunk is one SSE event of a Chat Completions stream.
type chatChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta        chatDelta `json:"delta"`
		FinishReason string    `json:"finish_reason"`
	} `json:"choices"`
	// usage comes with the last chunk, if the backend sends it at all.
	Usage *chatUsage `json:"usage"`
}

// chatDelta holds message pieces as they appear. A tool call
// arrives in fragments per index: the id and name in the first, the arguments cut
// as a string across the rest.
type chatDelta struct {
	Role             string              `json:"role"`
	Content          string              `json:"content"`
	ReasoningContent string              `json:"reasoning_content,omitempty"`
	ToolCalls        []chatToolCallDelta `json:"tool_calls,omitempty"`
}

type chatToolCallDelta struct {
	Index    int          `json:"index"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function chatFunction `json:"function"`
}

// generateStream runs one model request in streaming mode: first
// Partial answers with text increments, at the end the aggregated
// final one.
func (m *Chat) generateStream(ctx context.Context, req *model.LLMRequest, yield func(*model.LLMResponse, error) bool) {
	raw, err := m.requestBody(req, true)
	if err != nil {
		yield(nil, err)
		return
	}
	resp, err := m.post(ctx, raw)
	if err != nil {
		yield(nil, fmt.Errorf("chat completions: %w", err))
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		yield(nil, chatHTTPError(resp))
		return
	}
	// The backend may ignore stream:true and answer with an ordinary JSON body
	// (llm-gate does that for some models): take it whole instead of failing on
	// SSE parsing. The final answer is then single and not Partial: the runner does not care.
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		yield(decodeChatResponse(resp.Body))
		return
	}

	acc := streamAccumulator{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20) // a chunk is one line, but thinking can be long
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ":") { // SSE comments, heartbeat
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		if data = strings.TrimSpace(data); data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk chatChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			yield(nil, fmt.Errorf("chat completions: %w", err))
			return
		}
		acc.add(chunk)
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			if !yield(&model.LLMResponse{Content: genai.NewContentFromText(chunk.Choices[0].Delta.Content, genai.RoleModel), Partial: true}, nil) {
				return
			}
		}
	}
	if err := sc.Err(); err != nil {
		yield(nil, fmt.Errorf("chat completions: %w", err))
		return
	}
	out, err := acc.response()
	if !yield(out, err) {
		return
	}
}

// streamAccumulator assembles one streamed answer from chunks.
type streamAccumulator struct {
	model    string
	content  strings.Builder
	reason   strings.Builder
	calls    []*streamedCall
	finish   string
	usage    chatUsage
	hasUsage bool
}

// streamedCall is a tool call assembled from the fragments of one index.
type streamedCall struct {
	index int
	id    string
	name  string
	args  strings.Builder
}

func (a *streamAccumulator) add(c chatChunk) {
	if a.model == "" {
		a.model = c.Model
	}
	if c.Usage != nil {
		a.usage, a.hasUsage = *c.Usage, true
	}
	if len(c.Choices) == 0 {
		return
	}
	ch := c.Choices[0]
	if ch.FinishReason != "" {
		a.finish = ch.FinishReason
	}
	a.content.WriteString(ch.Delta.Content)
	a.reason.WriteString(ch.Delta.ReasoningContent)
	for _, tc := range ch.Delta.ToolCalls {
		call := a.call(tc.Index)
		if tc.ID != "" {
			call.id = tc.ID
		}
		if tc.Function.Name != "" {
			call.name = tc.Function.Name
		}
		call.args.WriteString(tc.Function.Arguments)
	}
}

func (a *streamAccumulator) call(index int) *streamedCall {
	for _, c := range a.calls {
		if c.index == index {
			return c
		}
	}
	c := &streamedCall{index: index}
	a.calls = append(a.calls, c)
	return c
}

// response assembles the aggregated final answer, in the same form as an
// ordinary (non-streaming) one, so the session history is the same in both modes.
func (a *streamAccumulator) response() (*model.LLMResponse, error) {
	if a.model == "" && a.content.Len() == 0 && a.reason.Len() == 0 && len(a.calls) == 0 && a.finish == "" {
		return nil, fmt.Errorf("chat completions: no choices")
	}
	content := &genai.Content{Role: genai.RoleModel}
	if a.reason.Len() > 0 {
		content.Parts = append(content.Parts, &genai.Part{Text: a.reason.String(), Thought: true})
	}
	if a.content.Len() > 0 {
		content.Parts = append(content.Parts, genai.NewPartFromText(a.content.String()))
	}
	slices.SortFunc(a.calls, func(x, y *streamedCall) int { return cmp.Compare(x.index, y.index) })
	for i, call := range a.calls {
		args := map[string]any{}
		if s := strings.TrimSpace(call.args.String()); s != "" {
			if err := json.Unmarshal([]byte(s), &args); err != nil {
				return nil, fmt.Errorf("tool call %s: arguments are not JSON: %w", call.name, err)
			}
		}
		id := call.id
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		content.Parts = append(content.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{ID: id, Name: call.name, Args: args}})
	}
	resp := &model.LLMResponse{
		Content:      content,
		FinishReason: finishReason(a.finish),
		ModelVersion: a.model,
		TurnComplete: true,
	}
	if a.hasUsage {
		resp.UsageMetadata = &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     a.usage.PromptTokens,
			CandidatesTokenCount: a.usage.CompletionTokens,
			TotalTokenCount:      a.usage.TotalTokens,
		}
	}
	return resp, nil
}
