package llm

// claude_response.go turns a Messages API response into an ADK response: parts, stop reason,
// tokens. The SDK assembles a stream of increments (Message.Accumulate) into the same Message,
// so both modes are parsed the same way.

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// textDelta is the text of a stream increment; "" means the event is not about text.
func textDelta(ev anthropic.MessageStreamEventUnion) string {
	delta, ok := ev.AsAny().(anthropic.ContentBlockDeltaEvent)
	if !ok {
		return ""
	}
	if t, ok := delta.Delta.AsAny().(anthropic.TextDelta); ok {
		return t.Text
	}
	return ""
}

// fromClaude translates the response into genai. ADK would consider a response of thinking alone
// unfinished and ask again, with the model's turn last, that is
// with a prefill the API rejects; so such a response is returned
// empty.
func fromClaude(msg *anthropic.Message) (*model.LLMResponse, error) {
	content := &genai.Content{Role: genai.RoleModel}
	substantive := false
	for _, b := range msg.Content {
		switch b := b.AsAny().(type) {
		case anthropic.ThinkingBlock:
			content.Parts = append(content.Parts, &genai.Part{Thought: true, Text: b.Thinking, ThoughtSignature: []byte(b.Signature)})
		case anthropic.RedactedThinkingBlock:
			content.Parts = append(content.Parts, &genai.Part{Thought: true, ThoughtSignature: []byte(redactedPrefix + b.Data)})
		case anthropic.TextBlock:
			if b.Text != "" {
				content.Parts = append(content.Parts, genai.NewPartFromText(b.Text))
				substantive = true
			}
		case anthropic.ToolUseBlock:
			args := map[string]any{}
			if raw := strings.TrimSpace(string(b.Input)); raw != "" && raw != "null" {
				if err := json.Unmarshal(b.Input, &args); err != nil {
					return nil, fmt.Errorf("claude: tool call %s: arguments are not JSON: %w", b.Name, err)
				}
			}
			content.Parts = append(content.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{ID: b.ID, Name: b.Name, Args: args}})
			substantive = true
		}
	}
	if !substantive {
		content.Parts = nil
	}
	resp := &model.LLMResponse{
		Content:       content,
		FinishReason:  claudeFinishReason(msg.StopReason),
		ModelVersion:  string(msg.Model),
		TurnComplete:  true,
		UsageMetadata: claudeUsage(msg.Usage),
	}
	if msg.StopReason == anthropic.StopReasonRefusal {
		resp.ErrorCode = "refusal"
		resp.ErrorMessage = strings.TrimSpace(string(msg.StopDetails.Category) + " " + msg.StopDetails.Explanation)
	}
	return resp, nil
}

// claudeUsage is the tokens in genai form: input includes the cache (read and written),
// as in Chat Completions, and Cached is how much of it was read from the cache.
func claudeUsage(u anthropic.Usage) *genai.GenerateContentResponseUsageMetadata {
	input := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	return &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:        int32(input),
		CachedContentTokenCount: int32(u.CacheReadInputTokens),
		CandidatesTokenCount:    int32(u.OutputTokens),
		TotalTokenCount:         int32(input + u.OutputTokens),
	}
}

func claudeFinishReason(r anthropic.StopReason) genai.FinishReason {
	switch r {
	case anthropic.StopReasonEndTurn, anthropic.StopReasonToolUse, anthropic.StopReasonStopSequence:
		return genai.FinishReasonStop
	case anthropic.StopReasonMaxTokens, anthropic.StopReasonModelContextWindowExceeded:
		return genai.FinishReasonMaxTokens
	case anthropic.StopReasonRefusal:
		return genai.FinishReasonSafety
	case "":
		return genai.FinishReasonUnspecified
	default:
		return genai.FinishReasonOther
	}
}
