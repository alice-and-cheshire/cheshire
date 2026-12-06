package llm

// claude_thinking.go handles Claude's thinking between requests: what to send back and how to
// recover from a failed signature check. A signature binds the block to everything sent
// before it; the turn's prompt changes every minute, so only the current turn's thinking
// goes back, and if even that fails, one retry without it.

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"google.golang.org/genai"
)

// redactedPrefix tells redacted thinking from ordinary thinking in ThoughtSignature.
const redactedPrefix = "redacted:"

// thinkingBlock is thinking for the history. Thinking from past turns and thinking without a signature
// are not sent: the former would fail the check, the API would not accept the latter.
func thinkingBlock(p *genai.Part, keep bool) (anthropic.ContentBlockParamUnion, bool) {
	if !keep || len(p.ThoughtSignature) == 0 {
		return anthropic.ContentBlockParamUnion{}, false
	}
	sig := string(p.ThoughtSignature)
	if data, ok := strings.CutPrefix(sig, redactedPrefix); ok {
		return anthropic.NewRedactedThinkingBlock(data), true
	}
	return anthropic.NewThinkingBlock(sig, p.Text), true
}

// isThinkingBindingError reports that the API rejected a thinking block's signature: the history
// before it changed.
func isThinkingBindingError(err error) bool {
	var apiErr *anthropic.Error
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && strings.Contains(apiErr.Error(), "signature")
}

// withoutThinking removes all thinking, to recover from a failed signature
// check. A message with nothing left is dropped entirely.
func withoutThinking(msgs []anthropic.MessageParam) []anthropic.MessageParam {
	out := make([]anthropic.MessageParam, 0, len(msgs))
	for _, m := range msgs {
		m.Content = slices.DeleteFunc(slices.Clone(m.Content), func(b anthropic.ContentBlockParamUnion) bool {
			return b.OfThinking != nil || b.OfRedactedThinking != nil
		})
		if len(m.Content) > 0 {
			out = append(out, m)
		}
	}
	return out
}
