package agent

// genai.go puts model requests into the turn's trace as "generations" (OpenTelemetry GenAI semantics,
// Langfuse). The llm.call span (internal/agent/llm) ends before the turn, while the turn may become
// personal later: the model calls the memory tool in a second request. So generations holds the turn's
// request spans and ends them at the end of the turn (with the real end time): texts go into the
// span only if the turn is not personal and texts in the trace are on (Config.TraceContent).
//
// What goes in as text: the messages of THIS turn, i.e. the human's utterance, model answers with tool
// calls and tool answers (personal ones as in the journal, without content; results
// up to 4 KB). The system prompt never goes in: it has facts the person asked to remember
// and the home snapshot. Nor does the history of past turns: it may contain an earlier personal turn.

import (
	"encoding/json"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genai"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
)

// generations are one turn's model requests (llm.Generations).
type generations struct {
	content bool
	private map[string]bool

	mu   sync.Mutex
	held []heldGeneration
	done bool
}

// heldGeneration is a request span waiting for the end of the turn, and its texts (already taken: the
// ADK request is not ours after the turn).
type heldGeneration struct {
	span          trace.Span
	end           time.Time
	input, output string
}

func newGenerations(content bool, private map[string]bool) *generations {
	return &generations{content: content, private: private}
}

// Hold keeps a request span until the end of the turn. If the turn is already over (a request from a goroutine
// that outlived it), end it at once and without texts.
func (g *generations) Hold(gen llm.Generation) {
	h := heldGeneration{span: gen.Span, end: gen.End}
	if g.content {
		h.input = g.inputOf(gen)
		h.output = g.outputOf(gen)
	}
	g.mu.Lock()
	if g.done {
		g.mu.Unlock()
		gen.Span.End(trace.WithTimestamp(gen.End))
		return
	}
	g.held = append(g.held, h)
	g.mu.Unlock()
}

// release is the end of the turn: texts (if the turn is not personal) and ending the spans.
func (g *generations) release(private bool) {
	g.mu.Lock()
	held := g.held
	g.held, g.done = nil, true
	g.mu.Unlock()
	for _, h := range held {
		if g.content && !private {
			if h.input != "" {
				h.span.SetAttributes(attribute.String("langfuse.observation.input", h.input))
			}
			if h.output != "" {
				h.span.SetAttributes(attribute.String("langfuse.observation.output", h.output))
			}
		}
		h.span.SetAttributes(attribute.Bool("cheshire.private", private))
		h.span.End(trace.WithTimestamp(h.end))
	}
}

// chatMessage is a message in the form Langfuse shows as a chat (role/content and
// tool_calls, as in Chat Completions).
type chatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []chatCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type chatCall struct {
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// inputOf is this turn's messages from the request: from the last human utterance on.
func (g *generations) inputOf(gen llm.Generation) string {
	if gen.Request == nil {
		return ""
	}
	contents := gen.Request.Contents
	start := -1
	for i := len(contents) - 1; i >= 0; i-- {
		if userText(contents[i]) {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var msgs []chatMessage
	for _, c := range contents[start:] {
		msgs = append(msgs, g.messages(c)...)
	}
	return marshalMessages(msgs)
}

// outputOf is the model's answer as one message.
func (g *generations) outputOf(gen llm.Generation) string {
	if gen.Response == nil || gen.Response.Content == nil {
		return ""
	}
	msgs := g.messages(gen.Response.Content)
	if len(msgs) == 0 {
		return ""
	}
	raw, err := json.Marshal(msgs[0])
	if err != nil {
		return ""
	}
	return string(raw)
}

// userText is the human's utterance (not tool answers, which also go with role user).
func userText(c *genai.Content) bool {
	if c == nil || c.Role != genai.RoleUser {
		return false
	}
	for _, p := range c.Parts {
		if p != nil && p.Text != "" && !p.Thought {
			return true
		}
	}
	return false
}

// messages turns one genai message into chat messages: text and calls as one, each tool
// answer as its own. Model thinking is left out.
func (g *generations) messages(c *genai.Content) []chatMessage {
	if c == nil {
		return nil
	}
	role := "user"
	if c.Role == genai.RoleModel {
		role = "assistant"
	}
	main := chatMessage{Role: role}
	var tools []chatMessage
	for _, p := range c.Parts {
		switch {
		case p == nil || p.Thought:
		case p.FunctionCall != nil:
			fc := p.FunctionCall
			args := marshalArgs(fc.Args)
			if g.private[fc.Name] {
				args = redactArgs(fc.Args)
			}
			main.ToolCalls = append(main.ToolCalls, chatCall{ID: fc.ID, Type: "function",
				Function: chatFunction{Name: fc.Name, Arguments: string(args)}})
		case p.FunctionResponse != nil:
			fr := p.FunctionResponse
			result := fr.Response
			if g.private[fr.Name] {
				result = redactResult(result)
			}
			text, _ := describeResult(result, nil)
			tools = append(tools, chatMessage{Role: "tool", ToolCallID: fr.ID, Name: fr.Name, Content: text})
		case p.Text != "":
			main.Content += p.Text
		}
	}
	var out []chatMessage
	if main.Content != "" || len(main.ToolCalls) > 0 {
		out = append(out, main)
	}
	return append(out, tools...)
}

func marshalMessages(msgs []chatMessage) string {
	if len(msgs) == 0 {
		return ""
	}
	raw, err := json.Marshal(msgs)
	if err != nil {
		return ""
	}
	return string(raw)
}
