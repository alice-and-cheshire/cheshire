// Package llm holds the agent's models: ADK model.LLM adapters over the Claude Messages API
// (the main one, claude*.go) and OpenAI Chat Completions (the fallback, Token Factory and
// llm-gate, chat*.go). It is a separate package because it changes for its own reasons,
// provider APIs and their quirks, and the agent need not know about them: it sees only
// model.LLM. Every model request is an llm.call span (trace.go).
package llm

// Claude is an ADK model.LLM over the Claude Messages API (the official Go SDK).
//
// An ADK turn is a loop of requests: the model calls tools, the runner appends
// their answers and asks again. Next to the calls Claude returns signed
// thinking blocks, which must be sent back unchanged,
// but only as long as everything sent before them (system, tools, messages)
// is unchanged. The turn's prompt is rendered anew every turn (date down to the minute,
// device snapshot), so thinking from past turns would not pass the signature
// check. It goes back only within the current turn, and past ones are removed
// entirely: that is the "leading run" of blocks, which may be removed. If the minute
// does change mid-turn and the API rejects the signatures, the request is retried
// once without thinking: the model simply re-plans (claude_thinking.go).
//
// Claude 5.5 models answer 400 to temperature, a forced tool_choice and
// prefill (a last message from the model): the request carries none of the
// three (claude_request.go).
//
// In genai a thinking block lives as Part{Thought: true}: the text (usually
// empty, display defaults to omitted) in Text, the signature in ThoughtSignature.
// Redacted thinking (redacted_thinking) carries the redactedPrefix in the
// same signature.

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// DefaultClaudeModel is closest in speed and price to DeepSeek-V4.1-Flash,
// which the voice assistant ran on: an answer to a simple request without
// thinking in a second or two.
const DefaultClaudeModel = "claude-haiku-5-5"

// claudeMaxTokens is the answer ceiling if the agent did not set one.
const claudeMaxTokens = 4096

// Claude is a Claude model for the agent.
type Claude struct {
	name   string
	effort anthropic.OutputConfigEffort
	client anthropic.Client
}

// NewClaude builds the model. An empty effort means the model's default; opts are for tests
// (WithBaseURL) and proxies.
func NewClaude(key, name, effort string, timeout time.Duration, opts ...option.RequestOption) *Claude {
	opts = append([]option.RequestOption{option.WithAPIKey(key), option.WithRequestTimeout(timeout)}, opts...)
	return &Claude{
		name:   name,
		effort: anthropic.OutputConfigEffort(effort),
		client: anthropic.NewClient(opts...),
	}
}

// Name is the default model name (an ADK request may name another).
func (m *Claude) Name() string { return m.name }

// Effort is the reasoning depth the model answers with; "" means the model's default.
// The hub's turn journal shows it next to the model.
func (m *Claude) Effort() string { return string(m.effort) }

// errStopped means the stream's consumer stopped reading (the runner cancelled the turn).
var errStopped = errors.New("stream consumer stopped")

// GenerateContent answers in one piece or as a stream, like Chat: in a stream the text
// goes out as Partial increments (the first sentence straight to TTS), and the turn
// ends with one aggregated final answer that the runner puts into the
// history.
func (m *Claude) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		params, err := m.params(req)
		if err != nil {
			yield(nil, err)
			return
		}
		ctx, call := startCall(ctx, systemAnthropic, string(params.Model), m.Effort(), stream, req)
		chunks := func(r *model.LLMResponse, err error) bool {
			if r != nil && r.Partial {
				call.chunk()
			}
			return yield(r, err)
		}
		msg, err := m.send(ctx, params, stream, chunks)
		if isThinkingBindingError(err) {
			call.thinkingRetry()
			params.Messages = withoutThinking(params.Messages)
			msg, err = m.send(ctx, params, stream, chunks)
		}
		if errors.Is(err, errStopped) {
			call.end(nil, "", context.Canceled)
			return
		}
		if err != nil {
			err = fmt.Errorf("claude: %w", err)
			call.end(nil, "", err)
			yield(nil, err)
			return
		}
		resp, err := fromClaude(msg)
		call.cacheWrite = int(msg.Usage.CacheCreationInputTokens)
		call.end(resp, string(msg.StopReason), err)
		yield(resp, err)
	}
}

// send makes one request. An API error in a stream arrives before the first event,
// so a retry after it does not duplicate text already handed out.
func (m *Claude) send(ctx context.Context, params anthropic.MessageNewParams, stream bool, yield func(*model.LLMResponse, error) bool) (*anthropic.Message, error) {
	if !stream {
		return m.client.Messages.New(ctx, params)
	}
	s := m.client.Messages.NewStreaming(ctx, params)
	defer func() { _ = s.Close() }()
	var msg anthropic.Message
	for s.Next() {
		ev := s.Current()
		if err := msg.Accumulate(ev); err != nil {
			return nil, err
		}
		if text := textDelta(ev); text != "" {
			if !yield(&model.LLMResponse{Content: genai.NewContentFromText(text, genai.RoleModel), Partial: true}, nil) {
				return nil, errStopped
			}
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	return &msg, nil
}
