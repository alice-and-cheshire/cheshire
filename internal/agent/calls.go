package agent

// calls.go is the turn's tool call journal (Response.Calls). The order of calls is known from
// runner events (which call was in which model message), while time and error are known only to
// the callbacks around the tool itself: ADK runs parallel calls at once and returns their
// answers in one event. So the journal is assembled from both: callbacks write by call id,
// Run orders them by events.

import (
	"context"
	"encoding/json"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
)

// callResultLimit is how much of a tool's answer to keep: the turn journal needs the beginning
// ("not found", ok), not the whole search output (docs/ui-api.md: 4 KB).
const callResultLimit = 4 << 10

// callLogKey is the context key of the turn journal: tool callbacks see the turn's
// context, while their Agent is shared by all conversations.
type callLogKey struct{}

// callLog holds one turn's calls; private are personal tools (privacy.go), whose calls are
// written without content; content means arguments and answers go into tool spans and serve as
// the observation's input and output (Config.TraceContent).
type callLog struct {
	mu      sync.Mutex
	order   []*callEntry
	byID    map[string]*callEntry
	private map[string]bool
	content bool
	// speak are the sentences tools insist the person hears (done.go, SpeakField).
	speak []string
}

// callEntry is what is known about a call.
type callEntry struct {
	call    ToolCall
	id      string
	seen    time.Time // when the call arrived in an event
	started time.Time // before-tool callback
	ended   bool
	span    trace.Span // "tool <name>" while the tool runs
}

func newCallLog(private map[string]bool, content bool) *callLog {
	return &callLog{byID: map[string]*callEntry{}, private: private, content: content}
}

// usedPrivate means the turn called a personal tool: it is personal, its request texts stay out of the trace.
func (l *callLog) usedPrivate() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.byID {
		if l.private[e.call.Name] {
			return true
		}
	}
	return false
}

// logArgs are the call's arguments for the journal, log and span.
func (l *callLog) logArgs(name string, args map[string]any) json.RawMessage {
	if l != nil && l.private[name] {
		return redactArgs(args)
	}
	return marshalArgs(args)
}

// logResult is the tool's answer for the journal and span.
func (l *callLog) logResult(name string, result map[string]any) map[string]any {
	if l != nil && l.private[name] {
		return redactResult(result)
	}
	return result
}

func withCallLog(ctx context.Context, l *callLog) context.Context {
	return context.WithValue(ctx, callLogKey{}, l)
}

func callLogFrom(ctx context.Context) *callLog {
	l, _ := ctx.Value(callLogKey{}).(*callLog)
	return l
}

// entry is the call's record by id; created by whichever comes first (event or callback).
func (l *callLog) entry(id, name string) *callEntry {
	if id != "" {
		if e := l.byID[id]; e != nil {
			return e
		}
	}
	e := &callEntry{id: id, call: ToolCall{Name: name}}
	if id != "" {
		l.byID[id] = e
	}
	return e
}

// called is a call from a model message, in event order.
func (l *callLog) called(fc *genai.FunctionCall, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(fc.ID, fc.Name)
	if e.seen.IsZero() {
		e.seen = at
		e.call.Args = l.logArgs(fc.Name, fc.Args)
		l.order = append(l.order, e)
	}
}

// answered is a tool's answer from an event. The callback has already written it if the tool
// got to run; otherwise (no such tool, ADK answered itself) it is taken from here.
func (l *callLog) answered(fr *genai.FunctionResponse, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(fr.ID, fr.Name)
	if e.ended {
		return
	}
	e.ended = true
	e.call.Result, e.call.Error = describeResult(l.logResult(fr.Name, fr.Response), nil)
	if !e.seen.IsZero() {
		e.call.Duration = at.Sub(e.seen)
	}
}

// start and finish are the callbacks around the tool.
func (l *callLog) start(id, name string, at time.Time, span trace.Span) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(id, name)
	e.started, e.span = at, span
}

func (l *callLog) finish(id, name string, result map[string]any, err error, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(id, name)
	e.ended = true
	e.call.Result, e.call.Error = describeResult(l.logResult(name, result), err)
	if !e.started.IsZero() {
		e.call.Duration = at.Sub(e.started)
	}
	if e.span != nil {
		endToolSpan(e.span, e.call, l.content)
		e.span = nil
	}
}

// closeOpen ends the spans of tools that never answered: the turn broke off, and the
// trace must not hang with open spans.
func (l *callLog) closeOpen() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.byID {
		if e.span != nil {
			e.span.SetStatus(codes.Error, "the turn ended before the tool answered")
			e.span.End()
			e.span = nil
		}
	}
}

// calls is the journal in call order.
func (l *callLog) calls() []ToolCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.order) == 0 {
		return nil
	}
	out := make([]ToolCall, len(l.order))
	for i, e := range l.order {
		out[i] = e.call
	}
	return out
}

// names are the call names in order (Response.Tools).
func (l *callLog) names() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, e := range l.order {
		out = append(out, e.call.Name)
	}
	return out
}

// beforeTool and afterTool are the agent's callbacks. They change nothing: nil, nil lets the
// call through. beforeTool goes first so it also sees calls that the next
// callback (the search limit) replaces with an answer.
func beforeTool(ctx adkagent.Context, t tool.Tool, args map[string]any) (map[string]any, error) {
	if l := callLogFrom(ctx); l != nil {
		l.start(ctx.FunctionCallID(), t.Name(), time.Now(), startToolSpan(ctx, t.Name(), ctx.FunctionCallID(), l.logArgs(t.Name(), args), l.content))
	}
	return nil, nil
}

func afterTool(ctx adkagent.Context, t tool.Tool, _, result map[string]any, err error) (map[string]any, error) {
	if l := callLogFrom(ctx); l != nil {
		l.finish(ctx.FunctionCallID(), t.Name(), result, err, time.Now())
		l.noteSpeak(result)
	}
	return nil, nil
}

func marshalArgs(args map[string]any) json.RawMessage {
	if args == nil {
		return json.RawMessage("{}")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return json.RawMessage("{}")
	}
	return raw
}

// describeResult is the result and error for the journal. Our tools report a failure to
// the model in an error field ({"ok":false,"error":"..."}), not as a Go error, which would abort
// the turn; for the journal it is a failure all the same.
func describeResult(result map[string]any, err error) (string, string) {
	var text, problem string
	if result != nil {
		raw, mErr := json.Marshal(result)
		if mErr == nil {
			text = truncateBytes(string(raw), callResultLimit)
		}
		if s, ok := result["error"].(string); ok {
			problem = s
		}
	}
	if err != nil {
		problem = err.Error()
	}
	return text, problem
}

// truncateBytes cuts to at most limit bytes without splitting a letter.
func truncateBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
