package agent

// run.go is the turn: HA local intents, then the model with tools; the answer's sentences
// are streamed to the consumer as they become ready.

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genai"

	"go.opentelemetry.io/otel/attribute"

	"github.com/alice-and-cheshire/cheshire/internal/agent/hometools"
	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
)

// toolResultLogLimit is how much of a tool's answer to log: diagnostics need the
// beginning ("not found", ok), not the whole search output.
const toolResultLogLimit = 300

// errNoConversation is a turn without a conversation key: nothing to tie the history to.
var errNoConversation = errors.New("agent: empty conversation id")

// turn is what the turn managed to collect: Response is built from it both on success and on
// error (a failure without tokens and calls tells the turn journal nothing).
type turn struct {
	started    time.Time
	first      time.Duration
	onSentence func(text string) error
	route      Route
	usage      Usage
	calls      *callLog
	model      string
	effort     string
}

// speak hands a sentence to the consumer and notes the first one.
func (t *turn) speak(s string) error {
	if t.first == 0 {
		t.first = time.Since(t.started)
	}
	return t.onSentence(s)
}

// response is everything except the text and what derives from it.
func (t *turn) response() Response {
	r := Response{
		Route:  t.route,
		Timing: Timing{Total: time.Since(t.started), FirstSentence: t.first},
		Tools:  t.calls.names(),
		Calls:  t.calls.calls(),
		Usage:  t.usage,
	}
	if t.route == RouteLLM {
		r.Model, r.Effort = t.model, t.effort
	}
	return r
}

// Run handles one user utterance. Finished sentences stream into onSentence
// as they appear (nil means no streaming, the whole answer at once; a sentence
// is the model's text as is, the consumer cleans it up for TTS): the hub's TTS
// starts from the first sentence without waiting for generation to end. The full answer is
// in Response.Text. Cancel through ctx: barge-in, «хватит», a lost connection; an
// onSentence error also aborts the turn. Turns of one conversation run in
// order: a new question waits until the previous one finishes or is cancelled.
//
// On error Response is not empty: route, tokens, tool calls and latencies up to the
// failure; Text is empty.
func (a *Agent) Run(ctx context.Context, req Request, onSentence func(text string) error) (resp Response, err error) {
	if req.ConversationID == "" {
		return Response{}, errNoConversation
	}
	ctx, span := startRunSpan(ctx, req)
	defer func() { endRunSpan(span, resp, err) }()
	// Model requests are closed at the end of the turn: by then it is clear whether it is personal (genai.go).
	t := &turn{started: time.Now(), onSentence: onSentence, calls: newCallLog(a.private, a.traceContent), model: a.model, effort: a.effort}
	gens := newGenerations(a.traceContent, a.private)
	ctx = llm.WithGenerations(ctx, gens)
	defer func() { gens.release(req.Private || t.calls.usedPrivate()) }()
	// Cancelling this context stops the model request and the tools
	// mid-turn.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	c := a.acquire(req.ConversationID)
	defer a.release(c)
	c.mu.Lock()
	defer c.mu.Unlock()

	defer t.calls.closeOpen()
	stale := c.sessionID == "" || t.started.Sub(c.last) > a.idle
	c.last = t.started

	// Local intents first: HA executes them itself, no model needed. But not in a child
	// turn and not about home security from an unknown voice: an HA intent bypasses childGuard.
	if req.LocalIntentsFirst && a.home.Configured() && !req.Child && !(req.Unverified && hometools.SecurityText(req.Text)) {
		if resp, handled, err := a.localIntent(ctx, c, req, t); handled || err != nil {
			return resp, err
		}
	}

	if stale {
		if c.sessionID != "" {
			_ = a.sessions.Delete(ctx, &session.DeleteRequest{AppName: appName, UserID: req.ConversationID, SessionID: c.sessionID})
		}
		c.sessionID = strconv.FormatInt(t.started.UnixNano(), 36)
		c.unanswered = false
	}
	// A Langfuse session is one conversation with the model: turns that share history until an Idle pause.
	span.SetAttributes(attribute.String("langfuse.session.id", req.ConversationID+"/"+c.sessionID))
	return a.runModel(withCallLog(ctx, t.calls), c, req, t)
}

// turnState is the session state for this turn: room, HA snapshot, person, display and utterance.
func turnState(req Request) map[string]any {
	st := personState(req)
	st[stateRoom], st[stateDevices] = req.Room, req.HomeDevices
	st[stationtools.StateDisplay], st[stationtools.StateHeard] = req.Display, req.Text
	return st
}

// runModel is a model turn: runner events into sentences, the answer text and the call journal.
func (a *Agent) runModel(ctx context.Context, c *conversation, req Request, t *turn) (Response, error) {
	t.route = RouteLLM
	message := userMessage(req, c.unanswered)
	c.unanswered = true // cleared when the model finishes speaking

	// Streaming is requested from the backend only when someone needs the sentences: without
	// a listener (tests, checks) the reply comes in one piece.
	runCfg := adkagent.RunConfig{StreamingMode: adkagent.StreamingModeSSE}
	if t.onSentence == nil {
		runCfg = adkagent.RunConfig{}
	}

	ans := &modelAnswer{}
	for ev, err := range a.runner.Run(ctx, req.ConversationID, c.sessionID,
		genai.NewContentFromText(message, genai.RoleUser), runCfg,
		runner.WithStateDelta(turnState(req))) {
		if err != nil {
			return t.response(), err
		}
		if err := a.event(ctx, req, t, ans, ev); err != nil {
			return t.response(), err
		}
	}

	text := strings.TrimSpace(ans.text.String())
	c.unanswered = text == "" || ctx.Err() != nil
	if err := a.speakRest(t, &ans.stream, ans.streamed, text); err != nil {
		return t.response(), err
	}
	return a.settle(t, text), nil
}

// modelAnswer is the model's answer while the turn's events arrive.
type modelAnswer struct {
	text     strings.Builder
	stream   sentenceStream
	streamed bool // whether partial texts came from the stream
	// The answer in the draw parameter of the last message with calls (stationtools/draw.go).
	drawn string
}

// event handles one runner event: tokens, partial text into sentences, tool
// calls, the final text.
func (a *Agent) event(ctx context.Context, req Request, t *turn, ans *modelAnswer, ev *session.Event) error {
	if ev == nil {
		return nil
	}
	a.account(t, ev)
	if ev.Content == nil {
		return nil
	}
	if ev.Partial {
		return ans.partial(t, ev.Content)
	}
	calls := a.noteCalls(ctx, req, t, ev.Content)
	if !ev.IsFinalResponse() {
		if calls {
			// Text produced around a tool call is not part of the
			// answer; what was already spoken cannot be taken back, but the tail
			// is dropped.
			ans.stream.drop()
			ans.drawn = stationtools.DrawAnswer(ev.Content)
		}
		return nil
	}
	ans.final(ev)
	return nil
}

// partial is partial text from the stream: finished sentences go straight to the consumer.
func (ans *modelAnswer) partial(t *turn, content *genai.Content) error {
	if t.onSentence == nil {
		return nil
	}
	ans.streamed = true
	for _, p := range content.Parts {
		if p == nil || p.Text == "" || p.Thought {
			continue
		}
		for _, s := range ans.stream.add(p.Text) {
			if err := t.speak(s); err != nil {
				return err
			}
		}
	}
	return nil
}

// final is the turn's final event: its text goes into the answer.
func (ans *modelAnswer) final(ev *session.Event) {
	// The turn ended with draw: the stream never saw its answer's sentences, they go out below from the finished text.
	if ev.Actions.SkipSummarization {
		ans.text.WriteString(ans.drawn)
		ans.streamed = false
	}
	for _, p := range ev.Content.Parts {
		if p.Text != "" && !p.Thought {
			ans.text.WriteString(p.Text)
		}
	}
}

// settle is the turn's Response with the completed text: the mood and "done" markers are
// moved from the text into fields.
func (a *Agent) settle(t *turn, text string) Response {
	resp := t.response()
	mood := ""
	if a.moods {
		tagged := text
		text, mood = settleMood(text, resp.Tools)
		// A marker alone without words: nothing to say, like [сделано].
		if text == "" && tagged != "" && a.doneSound {
			text = doneMarker
		}
	}
	done := false
	if a.doneSound {
		text, done = settleDone(text, resp.Tools)
		if say := t.calls.mustSay(); done && say != "" {
			text, done = say, false
		}
	}
	resp.Text = text
	// A joke ending in a question does not expect an answer, that is its punchline.
	resp.ExpectFollowup = expectsReply(text) && !slices.Contains(resp.Tools, anekdotToolName)
	resp.Mood = mood
	resp.Done = done
	return resp
}

// account takes tokens and the model from the event.
func (a *Agent) account(t *turn, ev *session.Event) {
	if u := ev.UsageMetadata; u != nil {
		t.usage.Input += int(u.PromptTokenCount)
		t.usage.Cached += int(u.CachedContentTokenCount)
		t.usage.Output += int(u.CandidatesTokenCount)
	}
	if ev.ModelVersion != "" && !ev.Partial {
		t.model = ev.ModelVersion
	}
}

// noteCalls writes the event's tool calls and answers to the journal and the log; true means
// the event has calls.
func (a *Agent) noteCalls(ctx context.Context, req Request, t *turn, content *genai.Content) bool {
	calls := false
	now := time.Now()
	for _, p := range content.Parts {
		if p == nil {
			continue
		}
		if fc := p.FunctionCall; fc != nil {
			calls = true
			t.calls.called(fc, now)
			a.log.Info("tool call", "conv", req.ConversationID, "tool", fc.Name, "args", a.maskPlace(string(t.calls.logArgs(fc.Name, fc.Args))))
		}
		if fr := p.FunctionResponse; fr != nil {
			t.calls.answered(fr, now)
			if a.log.Enabled(ctx, slog.LevelDebug) && !a.private[fr.Name] {
				result, _ := describeResult(fr.Response, nil)
				a.log.Debug("tool result", "conv", req.ConversationID, "tool", fr.Name,
					"result", truncateRunes(result, toolResultLogLimit))
			}
		}
	}
	return calls
}

// speakRest finishes speaking: the tail of the stream or, if the backend answered in one piece
// (ignoring stream:true), the whole text cut into sentences.
func (a *Agent) speakRest(t *turn, stream *sentenceStream, streamed bool, text string) error {
	if t.onSentence == nil {
		return nil
	}
	if streamed {
		if tail := stream.flush(); tail != "" {
			return t.speak(tail)
		}
		return nil
	}
	for _, s := range rutext.SplitSentences(text) {
		if err := t.speak(s); err != nil {
			return err
		}
	}
	return nil
}
