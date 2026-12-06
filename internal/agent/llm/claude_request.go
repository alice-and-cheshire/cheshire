package llm

// claude_request.go turns an ADK request into a Messages API request: history, tools,
// system prompt. Everything the 5.5 models reject (temperature, tool_choice,
// prefill) is deliberately kept out.

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// continueText is a human turn that closes a history ending with a model turn:
// otherwise it is a prefill, and the 5.5 models answer it with 400.
const continueText = "Продолжай."

// notExecuted is the answer to a call that never ran.
const notExecuted = `{"error":"not executed: the turn was interrupted"}`

// params translates an ADK request into a Messages API request. temperature is not
// passed even if the agent set it: Claude 5.5 models answer it with 400,
// effort sets the depth. tool_choice is not set either; it defaults to auto.
func (m *Claude) params(req *model.LLMRequest) (anthropic.MessageNewParams, error) {
	p := anthropic.MessageNewParams{
		Model:     anthropic.Model(cmp.Or(req.Model, m.name)),
		MaxTokens: claudeMaxTokens,
		Messages:  ClaudeMessages(req.Contents),
		// Cache up to the last block: within a turn each next request
		// repeats the previous one in full.
		CacheControl: anthropic.NewCacheControlEphemeralParam(),
	}
	if m.effort != "" {
		p.OutputConfig.Effort = m.effort
	}
	cfg := req.Config
	if cfg == nil {
		return p, nil
	}
	if cfg.MaxOutputTokens > 0 {
		p.MaxTokens = int64(cfg.MaxOutputTokens)
	}
	if cfg.SystemInstruction != nil {
		if text := joinText(cfg.SystemInstruction.Parts); text != "" {
			p.System = []anthropic.TextBlockParam{{Text: text}}
		}
	}
	tools, err := toClaudeTools(cfg.Tools)
	if err != nil {
		return p, err
	}
	p.Tools = tools
	return p, nil
}

// ClaudeMessages is the ADK history as Claude will receive it. Exported so that
// consumers can test that the API will accept their history (draw in the agent).
//
// ADK puts tool answers into user contents, sometimes one per call:
// adjacent messages of the same role are merged, tool answers go at the start
// of the user message as the API requires. Thinking is kept only after the last
// human turn.
func ClaudeMessages(contents []*genai.Content) []anthropic.MessageParam {
	turnStart := lastHumanTurn(contents)
	ids := &callIDs{}
	var msgs []anthropic.MessageParam
	add := func(role anthropic.MessageParamRole, blocks []anthropic.ContentBlockParamUnion) {
		if len(blocks) == 0 {
			return
		}
		if n := len(msgs); n > 0 && msgs[n-1].Role == role {
			msgs[n-1].Content = append(msgs[n-1].Content, blocks...)
			return
		}
		msgs = append(msgs, anthropic.MessageParam{Role: role, Content: blocks})
	}

	for i, c := range contents {
		if c == nil {
			continue
		}
		if c.Role == genai.RoleModel {
			add(anthropic.MessageParamRoleAssistant, assistantBlocks(c.Parts, i > turnStart, ids))
			continue
		}
		// Tool answers go first and in the message right after the
		// calls: if the previous user content is already merged, append to it.
		add(anthropic.MessageParamRoleUser, userBlocks(c.Parts, ids))
	}
	msgs = answerOrphanCalls(msgs)
	// A last message from the model would be a prefill, which the 5.5 models
	// reject. ADK does not do that, but an extra turn beats a 400.
	if n := len(msgs); n > 0 && msgs[n-1].Role == anthropic.MessageParamRoleAssistant {
		msgs = append(msgs, anthropic.NewUserMessage(anthropic.NewTextBlock(continueText)))
	}
	return msgs
}

// lastHumanTurn is the index of the last human turn (not the model's and not a tool
// answer): the current turn starts there.
func lastHumanTurn(contents []*genai.Content) int {
	turnStart := 0
	for i, c := range contents {
		if c != nil && c.Role != genai.RoleModel && joinText(c.Parts) != "" {
			turnStart = i
		}
	}
	return turnStart
}

// userBlocks is user content: tool answers first, then text and media.
func userBlocks(parts []*genai.Part, ids *callIDs) []anthropic.ContentBlockParamUnion {
	var results, rest []anthropic.ContentBlockParamUnion
	for _, p := range parts {
		switch {
		case p == nil || p.Thought:
		case p.FunctionResponse != nil:
			out, _ := json.Marshal(p.FunctionResponse.Response)
			results = append(results, anthropic.NewToolResultBlock(ids.result(p.FunctionResponse), string(out), false))
		case p.InlineData != nil:
			if b, ok := mediaBlock(p.InlineData); ok {
				rest = append(rest, b)
			}
		case p.Text != "":
			rest = append(rest, anthropic.NewTextBlock(p.Text))
		}
	}
	return append(results, rest...)
}

// answerOrphanCalls gives every tool_use an answer in the next message. A turn
// cut short by a timeout or a cancel (barge-in, «хватит»)
// leaves a call without an answer in the session; Token Factory tolerated that, Claude
// answers 400 to every following turn of the conversation.
func answerOrphanCalls(msgs []anthropic.MessageParam) []anthropic.MessageParam {
	for i := 0; i < len(msgs); i++ {
		if msgs[i].Role != anthropic.MessageParamRoleAssistant {
			continue
		}
		var calls []string
		for _, b := range msgs[i].Content {
			if b.OfToolUse != nil {
				calls = append(calls, b.OfToolUse.ID)
			}
		}
		if len(calls) == 0 {
			continue
		}
		if i+1 == len(msgs) {
			msgs = append(msgs, anthropic.MessageParam{Role: anthropic.MessageParamRoleUser})
		}
		next := &msgs[i+1]
		answered := map[string]bool{}
		split := 0
		for split < len(next.Content) && next.Content[split].OfToolResult != nil {
			answered[next.Content[split].OfToolResult.ToolUseID] = true
			split++
		}
		var missing []anthropic.ContentBlockParamUnion
		for _, id := range calls {
			if !answered[id] {
				missing = append(missing, anthropic.NewToolResultBlock(id, notExecuted, true))
			}
		}
		if len(missing) > 0 {
			next.Content = slices.Concat(next.Content[:split], missing, next.Content[split:])
		}
	}
	return msgs
}

// assistantBlocks translates a model turn. keepThinking means a turn of the current
// turn, whose thinking goes back as is. A turn of thinking alone is not sent
// at all: the API does not accept a message without content.
func assistantBlocks(parts []*genai.Part, keepThinking bool, ids *callIDs) []anthropic.ContentBlockParamUnion {
	var blocks []anthropic.ContentBlockParamUnion
	substantive := false
	for _, p := range parts {
		switch {
		case p == nil:
		case p.Thought:
			if b, ok := thinkingBlock(p, keepThinking); ok {
				blocks = append(blocks, b)
			}
		case p.FunctionCall != nil:
			args := p.FunctionCall.Args
			if args == nil {
				args = map[string]any{}
			}
			blocks = append(blocks, anthropic.NewToolUseBlock(ids.call(p.FunctionCall), args, p.FunctionCall.Name))
			substantive = true
		case p.Text != "":
			blocks = append(blocks, anthropic.NewTextBlock(p.Text))
			substantive = true
		}
	}
	if !substantive {
		return nil
	}
	return blocks
}

// callIDs fills in ids for calls that have none (ADK erases
// the ones it generated itself) and finds them by name for the answers: the API requires
// tool_result to refer to a tool_use.
type callIDs struct {
	n       int
	pending map[string][]string
}

func (c *callIDs) call(fc *genai.FunctionCall) string {
	if fc.ID != "" {
		return fc.ID
	}
	c.n++
	id := fmt.Sprintf("toolu_adk_%d", c.n)
	if c.pending == nil {
		c.pending = map[string][]string{}
	}
	c.pending[fc.Name] = append(c.pending[fc.Name], id)
	return id
}

func (c *callIDs) result(fr *genai.FunctionResponse) string {
	if fr.ID != "" {
		return fr.ID
	}
	if q := c.pending[fr.Name]; len(q) > 0 {
		c.pending[fr.Name] = q[1:]
		return q[0]
	}
	return "toolu_adk_orphan"
}

// mediaBlock is an image or PDF from InlineData; the API accepts no other types.
func mediaBlock(b *genai.Blob) (anthropic.ContentBlockParamUnion, bool) {
	data := base64.StdEncoding.EncodeToString(b.Data)
	switch b.MIMEType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return anthropic.NewImageBlockBase64(b.MIMEType, data), true
	case "application/pdf":
		return anthropic.NewDocumentBlock(anthropic.Base64PDFSourceParam{Data: data}), true
	}
	return anthropic.ContentBlockParamUnion{}, false
}

// toClaudeTools translates ADK function declarations (our own tools and MCP).
// The cache goes on the last tool: the tool set is stable between
// turns, the prompt after it is not.
func toClaudeTools(tools []*genai.Tool) ([]anthropic.ToolUnionParam, error) {
	var out []anthropic.ToolUnionParam
	for _, t := range tools {
		if t == nil {
			continue
		}
		for _, fn := range t.FunctionDeclarations {
			schema, err := parameters(fn)
			if err != nil {
				return nil, fmt.Errorf("tool %s: %w", fn.Name, err)
			}
			tool := anthropic.ToolParam{Name: fn.Name, InputSchema: inputSchema(schema)}
			if fn.Description != "" {
				tool.Description = anthropic.String(fn.Description)
			}
			out = append(out, anthropic.ToolUnionParam{OfTool: &tool})
		}
	}
	if n := len(out); n > 0 {
		out[n-1].OfTool.CacheControl = anthropic.NewCacheControlEphemeralParam()
	}
	return out, nil
}

// inputSchema spreads a JSON schema over the SDK fields; everything except properties and
// required ($defs, additionalProperties, …) goes as is.
func inputSchema(schema map[string]any) anthropic.ToolInputSchemaParam {
	s := anthropic.ToolInputSchemaParam{Properties: schema["properties"], ExtraFields: map[string]any{}}
	if req, ok := schema["required"].([]any); ok {
		for _, r := range req {
			if name, ok := r.(string); ok {
				s.Required = append(s.Required, name)
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(schema)) {
		if k != "properties" && k != "required" && k != "type" {
			s.ExtraFields[k] = schema[k]
		}
	}
	return s
}

// joinText is the text of the parts without thinking.
func joinText(parts []*genai.Part) string {
	var b strings.Builder
	for _, p := range parts {
		if p != nil && !p.Thought {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
