// turnreport.go — the turn's outcome: one line in the log (design §9), metrics, a journal record
// (internal/turnlog) and the turn span's attributes. Everything is collected in turnReport during
// the turn and handed out once, in finishTurn.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// turnJournal — where turn outcomes go. memory — the latest turns with sound recordings (UI,
// /ui/api/turns); store — where the UI reads turns from (the turns table of the database, or
// memory); recorder — where the hub writes turns (the database; nil means nowhere); sink — the
// turn's OTLP record (a no-op without export); writes — database writes still in progress
// (recordTurn): tests wait for them.
type turnJournal struct {
	memory   *turnlog.Memory
	store    turnlog.Store
	recorder turnlog.Recorder
	sink     TurnSink
	writes   sync.WaitGroup
}

// turnReport — the turn's outcome.
type turnReport struct {
	in       turnInput
	device   string
	station  string
	room     string
	firmware string
	zero     time.Time // end of speech: the timings' zero point

	heard      string // raw STT
	text       string // what went to the agent
	sttBackend string
	sttModel   string
	route      string
	answer     string
	light      string // the answer colour, the ring scene
	mood       string
	followup   bool
	fallback   string // what replaced synthesis that gave no sound (fallback.go)
	// Who spoke (speaker.go): voiceprint — there was a fingerprint; speaker — the recognised name,
	// speakerScore — the similarity to the best profile (also when not recognised).
	voiceprint   bool
	speaker      string
	speakerID    string
	speakerScore *float64
	speakerChild bool // the recognised profile is marked as a child's
	// childMode — the turn is in child mode, and why: profile | voice | previous; "" — no (childmode.go).
	childMode string
	// unverified — the voice is not recognised and there are children at home: home security and purchases are closed to the agent.
	unverified bool
	// private — the turn called a personal tool (memory about the person): its text, answer and
	// recording are stored nowhere except the memory file (privateTurn).
	private bool
	err     error

	stt, agent, firstSentence, firstAudio time.Duration
	pcmBytes                              int
	agentOut                              agentResult
}

func newTurnReport(sess *stationSession, in turnInput) *turnReport {
	zero := in.endedAt
	if zero.IsZero() {
		zero = time.Now()
	}
	return &turnReport{
		in: in, device: sess.st.DeviceID, station: sess.st.Name, room: sess.st.Room, firmware: sess.fw,
		zero: zero, route: routeFailed,
	}
}

// agentResult — what from the agent's answer goes into the journal. A struct of its own rather than
// agent.Response: the journal must not change together with the agent's internals.
type agentResult struct {
	model, effort string
	firstSentence time.Duration
	tokens        agent.Usage
	calls         []toolCall
}

// toolCall — a tool call in the journal.
type toolCall struct {
	name     string
	args     json.RawMessage
	result   string
	err      string
	duration time.Duration
}

// fromResponse — the agent's answer as an agentResult. On an error the agent returns a partial
// Response (Usage, Calls) along with it: take what there is.
func fromResponse(resp agent.Response) agentResult {
	out := agentResult{
		model: resp.Model, effort: resp.Effort,
		firstSentence: resp.Timing.FirstSentence,
		tokens:        resp.Usage,
	}
	for _, c := range resp.Calls {
		out.calls = append(out.calls, toolCall{name: c.Name, args: c.Args, result: c.Result, err: c.Error, duration: c.Duration})
	}
	return out
}

func (r *turnReport) applyAgent(a agentResult) {
	r.agentOut = a
	r.firstSentence = 0
	if a.firstSentence > 0 {
		// The first phrase is an offset from the end of speech: STT, then the agent up to it.
		r.firstSentence = r.stt + a.firstSentence
	}
}

// recordAgent — metrics of the agent run and its tools.
func (tr *turnRunner) recordAgent(ctx context.Context, rep *turnReport, err error) {
	failed := err != nil && ctx.Err() == nil
	if rep.model() == "" && err == nil {
		return // the model was not called: an HA local intent
	}
	tr.metrics.Turns().RecordLLM(ctx, rep.model(), rep.agent, failed)
	for _, c := range rep.agentOut.calls {
		tr.metrics.Turns().RecordTool(ctx, c.name, c.duration, c.err != "")
	}
}

// model — the turn's model as the agent named it: "" means the model was not called (an HA local
// intent, the hub's routes).
func (r *turnReport) model() string { return r.agentOut.model }

// outcome — ok | error | cancelled and the cancel reason.
func (r *turnReport) outcome(ctx context.Context) (string, string) {
	if r.route == routeCancelled {
		return "cancelled", cancelReason(context.Cause(ctx))
	}
	if r.err != nil {
		return "error", ""
	}
	return "ok", ""
}

// finishTurn — the turn's outcome in every direction. The turn's ctx may already be cancelled: the
// record, metrics and log bypass the cancellation.
func (tr *turnRunner) finishTurn(ctx context.Context, span trace.Span, sess *stationSession, rep *turnReport) {
	total := time.Since(rep.zero)
	outcome, reason := rep.outcome(ctx)
	wctx := context.WithoutCancel(ctx)
	rec := tr.buildTurn(rep, total, outcome, reason, span.SpanContext())

	tr.metrics.Turns().RecordTurn(wctx, telemetry.Turn{
		Station: rep.station, Route: rep.route, Failed: rep.err != nil, STTBackend: rep.sttBackend,
		STT: rep.stt, Agent: rep.agent, FirstSentence: rep.firstSentence, FirstAudio: rep.firstAudio, Total: total,
		Model: rec.Model, TokensIn: rep.agentOut.tokens.Input, TokensCached: rep.agentOut.tokens.Cached,
		TokensOut: rep.agentOut.tokens.Output,
	})
	if outcome == "cancelled" {
		tr.metrics.Turns().AddTurnCancel(wctx, rep.station, reason)
	}
	if rep.in.start == startFollowup && !rep.in.noSpeech {
		tr.metrics.Turns().AddFollowup(wctx, rep.station, "used")
	}
	tr.logTurn(wctx, rep, rec)

	ogg := rep.in.ogg
	if rep.private {
		ogg = nil // a recording of what the person asked to remember is personal too
	}
	tr.turns.memory.Add(rec, ogg)
	tr.recordTurn(wctx, rec)
	tr.turns.sink.Emit(wctx, rec)
	tr.c.rememberLastTurn(rep.device, rec)

	span.SetAttributes(attribute.String("cheshire.route", rep.route), attribute.String("cheshire.outcome", outcome),
		attribute.String("cheshire.turn.id", rec.ID), attribute.Bool("cheshire.barge_in", rep.in.bargeIn))
	span.SetAttributes(langfuseTurn(rec, tr.cfg.TraceContent)...)
	if reason != "" {
		span.SetAttributes(attribute.String("cheshire.cancel_reason", reason))
	}
	if rep.err != nil {
		span.SetStatus(codes.Error, rep.err.Error())
	}
	span.End()
}

// buildTurn — the journal record (docs/ui-api.md, Turn).
func (tr *turnRunner) buildTurn(rep *turnReport, total time.Duration, outcome, reason string, sc trace.SpanContext) turnlog.Turn {
	in := rep.in
	at := in.startedAt
	if at.IsZero() {
		at = rep.zero
	}
	t := turnlog.Turn{
		ID: turnlog.NewID(at), At: at.UTC(), DeviceID: rep.device, Station: rep.station, Room: rep.room,
		Firmware: rep.firmware, Start: in.start, WakeWord: in.wakeWord, DoaDeg: in.doa, BargeIn: in.bargeIn,
		EndReason: in.endReason, EndDetector: in.endDetector,
		Text: rep.text, STTText: rep.heard, STTBackend: rep.sttBackend, STTModel: rep.sttModel, Answer: rep.answer,
		Route: rep.route, Outcome: outcome, CancelReason: reason, Error: errText(rep.err),
		Model: rep.model(), Effort: rep.agentOut.effort,
		Timing: turnlog.Timings{
			UtteranceMS: turnlog.MS(in.utterance), STTMS: turnlog.MS(rep.stt), AgentMS: turnlog.MS(rep.agent),
			FirstSentenceMS: turnlog.MS(rep.firstSentence), FirstAudioMS: turnlog.MS(rep.firstAudio), TotalMS: turnlog.MS(total),
		},
		Followup: rep.followup, FollowupDepth: in.followupDepth, Light: rep.light, Mood: rep.mood,
		AudioBytes: len(in.ogg), HasAudio: len(in.ogg) > 0, Fallback: rep.fallback,
		Speaker: rep.speaker, SpeakerScore: rep.speakerScore, SpeakerID: rep.speakerID,
		ChildMode: rep.childMode, SpeechEnhancement: in.enhancement, Traits: traitsRecord(in.traits),
		Ultrasound: tr.ultrasoundAt(rep.device),
	}
	if ca := in.caScore; ca != nil {
		t.CAScore = new(float64(*ca))
	}
	if sc.HasTraceID() {
		t.TraceID = sc.TraceID().String()
	}
	if u := rep.agentOut.tokens; u.Input+u.Output > 0 {
		t.Tokens = &turnlog.Tokens{Input: u.Input, Cached: u.Cached, Output: u.Output}
	}
	for _, c := range rep.agentOut.calls {
		t.Tools = append(t.Tools, turnlog.ToolCall{Name: c.name, Args: c.args,
			Result: turnlog.Truncate(c.result, turnlog.MaxToolResult), Error: c.err, MS: turnlog.MS(c.duration)})
	}
	if rep.private {
		t.Private = true
		t.Text, t.STTText, t.Answer = redacted, redacted, redacted
		t.AudioBytes, t.HasAudio = 0, false
	}
	return t
}

// turnWriteTimeout — the ceiling of writing a turn to the database: Postgres over the network must not pile up goroutines.
const turnWriteTimeout = 10 * time.Second

// recordTurn — the turn into the database journal (Deps.Recorder), if there is one. In the
// background: the turn is over, and the write must not hold its goroutine; until it lands, the UI
// sees the turn in the memory ring (internal/hub/uiapi, turns.go).
func (tr *turnRunner) recordTurn(ctx context.Context, rec turnlog.Turn) {
	w := tr.turns.recorder
	if w == nil {
		return
	}
	tr.turns.writes.Add(1)
	go func() {
		defer tr.turns.writes.Done()
		ctx, cancel := context.WithTimeout(ctx, turnWriteTimeout)
		defer cancel()
		if _, err := w.Put(ctx, rec); err != nil {
			tr.log.WarnContext(ctx, "turn not saved to the database", "id", rec.ID, "err", err)
		}
	}()
}

// langfuseTurn — the turn trace's attributes for Langfuse (OTLP traces): the trace name is the
// route, the user is the recognised person's id, the root's input and output are the utterance and
// the answer if texts in the trace are on (OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT). The
// texts are taken from the journal record: for a personal turn it already says «[личное]».
func langfuseTurn(rec turnlog.Turn, content bool) []attribute.KeyValue {
	out := []attribute.KeyValue{
		attribute.String("langfuse.trace.name", rec.Route),
		attribute.Bool("cheshire.private", rec.Private),
	}
	if rec.SpeakerID != "" {
		out = append(out, attribute.String("langfuse.user.id", rec.SpeakerID))
	}
	if rec.Station != "" {
		out = append(out, attribute.String("langfuse.trace.metadata.station", rec.Station))
	}
	if content {
		if rec.Text != "" {
			out = append(out, attribute.String("langfuse.observation.input", rec.Text))
		}
		if rec.Answer != "" {
			out = append(out, attribute.String("langfuse.observation.output", rec.Answer))
		}
	}
	return out
}

func (tr *turnRunner) logTurn(ctx context.Context, rep *turnReport, rec turnlog.Turn) {
	tools := make([]string, 0, len(rec.Tools))
	for _, c := range rec.Tools {
		tools = append(tools, c.Name)
	}
	attrs := []any{
		"device", rep.device, "turn", rep.in.id, "id", rec.ID, "route", rep.route, "outcome", rec.Outcome,
		"heard", rec.STTText, "answer", rec.Answer, "light", rep.light, "followup", rep.followup,
		"start", rep.in.start, "barge_in", rep.in.bargeIn, "end", rep.in.endDetector, "stt", rep.sttBackend,
		"stt_ms", rep.stt.Milliseconds(), "agent_ms", rep.agent.Milliseconds(),
		"first_sentence_ms", rep.firstSentence.Milliseconds(),
		"first_audio_ms", rep.firstAudio.Milliseconds(), "total_ms", int64(rec.Timing.TotalMS),
		"pcm_bytes", rep.pcmBytes, "ogg_bytes", len(rep.in.ogg), "tools", strings.Join(tools, ","),
		"tokens_in", rep.agentOut.tokens.Input, "tokens_cached", rep.agentOut.tokens.Cached,
		"tokens_out", rep.agentOut.tokens.Output,
	}
	if rec.CancelReason != "" {
		attrs = append(attrs, "cancel_reason", rec.CancelReason)
	}
	if e := rep.in.enhancement; e != "" {
		attrs = append(attrs, "speech_enhancement", e)
	}
	if ca := rep.in.caScore; ca != nil {
		attrs = append(attrs, "ca_score", *ca)
	}
	if rep.fallback != "" {
		attrs = append(attrs, "tts_fallback", rep.fallback)
	}
	if rep.speaker != "" {
		attrs = append(attrs, "speaker", rep.speaker)
	}
	if rep.childMode != "" {
		attrs = append(attrs, "child_mode", rep.childMode)
	}
	if rep.private {
		attrs = append(attrs, "private", true)
	}
	if rep.err != nil {
		tr.log.WarnContext(ctx, "turn", append(attrs, "err", rep.err.Error())...)
		return
	}
	tr.log.InfoContext(ctx, "turn", attrs...)
}

// Turn cancel reasons (the cause of the reply context, docs/ui-api.md cancel_reason).
var (
	errBargeIn     = errors.New("barge_in")
	errSuperseded  = errors.New("superseded")
	errArbiterLost = errors.New("arbiter_lost")
	errStopWord    = errors.New("stop_word")
	errDisconnect  = errors.New("disconnect")
)

// cancelReason — the cancel cause as a cancel_reason value; a dropped session is disconnect.
func cancelReason(cause error) string {
	for _, e := range []error{errBargeIn, errSuperseded, errArbiterLost, errStopWord, errDisconnect} {
		if errors.Is(cause, e) {
			return e.Error()
		}
	}
	return errDisconnect.Error()
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// redacted — stands in for personal text in the log and the journal (the UI shows it).
const redacted = "[личное]"

// rePersonal — an utterance about memory of oneself: its text is not written to the INFO STT line,
// even before the agent calls the memory tool (then the whole turn becomes personal).
var rePersonal = regexp.MustCompile(`(?i)обо\s+мне|про\s+меня|забудь\s+(?:это|всё|все|про)`)

// reRemember — any request to remember or take into account: «запомни: я вегетарианка», «запомни
// мой день рождения», «я не ем мясо, учти». The model will call the memory tool with it, and the STT
// line goes to the journal before the turn becomes personal. Except «запомни мой голос»
// (reEnroll): there it is only a name. The word boundary is not \b: in RE2 it is ASCII only and
// does not see Cyrillic.
var reRemember = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:запомни|запиши\s+(?:себе|обо|про)|учти|имей\s+в\s+виду)(?:$|[^\p{L}])`)

func personalPhrase(s string) bool {
	return rePersonal.MatchString(s) || (reRemember.MatchString(s) && !reEnroll.MatchString(s))
}

// traitsRecord — the speaker's SpeakerTraits into the turn journal.
func traitsRecord(t *stationv1.SpeakerTraits) *turnlog.Traits {
	if t == nil {
		return nil
	}
	return &turnlog.Traits{ChildScore: round3(t.GetChildScore()), FemaleScore: round3(t.GetFemaleScore()),
		Child: t.GetChild(), Female: t.GetFemale(), AdultConfident: t.GetAdultConfident(), Model: t.GetModelVersion()}
}

// ultrasoundAt — the station's last ultrasound report; nil if the station does not send it.
func (tr *turnRunner) ultrasoundAt(device string) *turnlog.Ultrasound {
	a := tr.c.telemetryOf(device).GetAudio()
	if len(a.GetUltrasoundBandDb()) == 0 {
		return nil
	}
	u := &turnlog.Ultrasound{PeakHz: float64(a.GetUltrasoundPeakHz()), ToneWindows: a.GetUltrasoundToneWindows()}
	for _, db := range a.GetUltrasoundBandDb() {
		u.BandDB = append(u.BandDB, float64(round3(db)))
	}
	return u
}

// round3 — three digits: float32 → float64 without a "0.800000011920929" tail in JSON.
func round3(v float32) float64 { return math.Round(float64(v)*1000) / 1000 }
