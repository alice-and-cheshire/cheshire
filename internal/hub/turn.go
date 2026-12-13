// turn.go — the answer to a turn: STT → route → agent → TTS. Lives in its own goroutine and is
// cancelled by its context (barge-in, the stop word, a lost dispute, a dropped connection; the
// reason is context.Cause). Every exit from here leaves the speaker in a definite state: either an
// answer with the last marker or StopStream; otherwise the ring spins "thinking" until the timeout.
// The turn's outcome (log, metrics, journal) is in turnreport.go, the voice in livestream.go.
package hub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// turnRunner — the station turn: recognition, routes without the model (stop, ring, do-not-disturb,
// voices, time), the agent, the spoken answer and the turn's outcome in the journal
// (turnreport.go). New builds it; the session loop (connect.go) hands it the utterance in the reply goroutine.
type turnRunner struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	cfg     Config
	c       *core // station sessions: their telemetry, last turn, devices in HA
	spans   *hubSpans
	clock   homeClock
	inv     Devices // the HA device snapshot for the prompt
	stt     speech.Transcriber
	agent   TurnAgent
	answers answers
	voices  *voices
	turns   turnJournal // the turn journal: memory, database and OTLP (turnreport.go)
	// Routes without the model: schedules and rings, quiet and music (stop).
	sched *schedules
	quiet Quiet
	music Music
}

// answers — the turn's answer in the station's voice (internal/hub/speechout): timings and the
// error go to the turn report. Both the turn and voices (speaker.go) answer with it.
type answers struct{ out *speechout.Out }

// Stage ceilings. Without them a hung whisper or TTS would hold the turn (and the ring) forever:
// the speaches and TTS clients have no timeouts of their own, cancelling is only through ctx.
const (
	sttTimeout   = 20 * time.Second
	agentTimeout = 60 * time.Second
	ttsTimeout   = 90 * time.Second
)

// Routes that are not agent.Route (docs/ui-api.md).
const (
	routeEmpty     = "empty"      // STT heard nothing
	routeWakeOnly  = "wake_only"  // only the name was said
	routeFalseWake = "false_wake" // the spotter fired, but there is no name in the speech: stay silent
	routeStop      = "stop"       // «Алиса, стоп»: the hub handled it
	routeTime      = "time"       // «который час»: the hub answered
	routeCancelled = "cancelled"
	routeFailed    = "failed"
)

// turnInput — everything the session loop knows about the turn by the end of speech.
type turnInput struct {
	id       uint32
	ogg      []byte
	noSpeech bool   // the speaker closed the turn as "nobody spoke" (a follow-up window, a false wake)
	local    string // the transcript of the speaker's local RNNT; empty means whisper on the hub

	start         string // wake | followup | button | hub
	wakeWord      string
	doa           *float64
	bargeIn       bool
	followupDepth int
	startedAt     time.Time // wake or the start of listening
	endedAt       time.Time // end of speech: zero point of the turn's timings
	endReason     string
	endDetector   string
	utterance     time.Duration
	rnntDecode    time.Duration
	// voiceprint — the utterance's voice fingerprint (L2-normalised ECAPA); nil if the station did not send one.
	voiceprint []float32
	// voiceprintModel — the fingerprint version (SpeechEnded.voiceprint_model); "" means old firmware.
	voiceprintModel string
	// traits — gender and age from the fingerprint, from the speaker; nil if not sent. A soft hint
	// for an unknown voice (child mode, childmode.go): a recognised profile matters more. The turn
	// journal gets this utterance's estimates; they are not written to the profile.
	traits *stationv1.SpeakerTraits
	// enhancement — how the speaker processed the turn's sound (SpeechEnded.speech_enhancement).
	enhancement string
	// caScore — the word's counter-activation (WakeDetected.ca_score); nil if none.
	caScore *float32
	// inFollowup — a wake turn that came while the agent waited for a reply to its question: a
	// plausible reply goes to the agent without the name (wakeConfirmed).
	inFollowup bool
}

// runTurn — the whole answer to one turn. A panic in the agent's tools would take down the whole hub
// and every other station with it: the turn is the failure boundary. noSpeech: we recognise,
// because there may be speech in the preroll, but without it we stay silent whatever happens.
func (tr *turnRunner) runTurn(ctx context.Context, sess *stationSession, in turnInput, run *replyRun) {
	ctx, span := tr.spans.tracer().Start(ctx, "turn", trace.WithNewRoot(), trace.WithTimestamp(in.startedAt),
		trace.WithAttributes(attrStation(sess.st.Name), attribute.String("cheshire.start", in.start),
			attribute.String("cheshire.wake_word", in.wakeWord), attribute.String("cheshire.end_detector", in.endDetector)))
	rep := newTurnReport(sess, in)
	defer func() {
		if p := recover(); p != nil {
			rep.err = fmt.Errorf("panic: %v", p)
			tr.log.ErrorContext(ctx, "panic in turn", "device", sess.st.DeviceID, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			stopTTS(sess)
		}
		tr.finishTurn(ctx, span, sess, rep)
	}()

	tr.transcribe(ctx, sess, in, rep)
	if rep.err != nil || rep.route == routeCancelled {
		if rep.route == routeCancelled || in.noSpeech {
			return
		}
		// The error sound comes at once, before synthesis: it is there even when TTS is down.
		rep.answer = phraseSTTDown
		tr.answerLight(sess, rep, lightFailure)
		tr.answers.say(ctx, sess, rep, utterance{Text: rep.answer, Lead: speechout.ErrorPCM})
		return
	}

	heard := cleanTranscript(rep.heard)
	rep.text = heard.Text
	tr.voices.identify(ctx, sess, in, rep)
	if tr.routeHeard(ctx, sess, rep, in, heard, run) {
		return
	}
	tr.askAgent(ctx, sess, rep, heard.Text, run)
}

// routeHeard — a turn without the model: a false trigger, noise, «Алиса.» and a pause, "stop", a
// ring, do-not-disturb, voices, time. true means the turn was answered (or closed silently).
func (tr *turnRunner) routeHeard(ctx context.Context, sess *stationSession, rep *turnReport, in turnInput, heard transcript, run *replyRun) bool {
	switch {
	case !wakeConfirmed(in, heard):
		// A false trigger: no answer, no follow-up, the ring goes dark. The turn stays in the journal
		// with its text, so one can see what the spotter wakes up on.
		rep.route = routeFalseWake
		stopTTS(sess)
	case heard.Text == "" && !heard.WakeOnly:
		// An empty STT is noise, not an utterance: stay silent and do NOT continue the dialogue. An
		// answer («не расслышала») seeded a loop by itself: it ended with a question → follow-up
		// window → noise → again (2026-10-26: the speaker kept asking itself).
		rep.route = routeEmpty
		if !in.noSpeech {
			stopTTS(sess)
		}
	case heard.WakeOnly:
		// «Алиса.» and a pause: the person expects to be heard. The model is not needed here.
		rep.route = routeWakeOnly
		rep.followup = true
		run.expect.Store(true)
		rep.answer = phraseListening
		tr.answers.speak(ctx, sess, rep, rep.answer)
	case heard.Stop:
		tr.stopRoute(ctx, sess, rep)
	case tr.ringRoute(ctx, sess, rep, heard.Text), tr.dndRoute(ctx, sess, rep, heard.Text),
		tr.voices.voiceRoute(ctx, sess, rep, in, heard.Text, run):
	case asksTime(heard.Text):
		rep.route = routeTime
		rep.answer = spokenTime(tr.clock.now())
		tr.answers.speak(ctx, sess, rep, rep.answer)
	default:
		return false
	}
	return true
}

// stopRoute — «Алиса, стоп»: a command, not a question. Silently stop everything and do not call
// the model: its history may hold a question this very wake cancelled, and it answered it («Алиса,
// погода», «Алиса, стоп», and the speaker read out the forecast, 2026-11-06).
func (tr *turnRunner) stopRoute(ctx context.Context, sess *stationSession, rep *turnReport) {
	tr.voices.enroll.set(sess.st.DeviceID, nil)
	// A timer, alarm or reminder is ringing: "stop" is about it and only it (the station plays the
	// ring, StopStream does not touch it). Music keeps playing, it was only ducked under the ring
	// (issue #7); a second «стоп», with nothing ringing, stops everything as below.
	if tr.sched.rings.any(sess.st.DeviceID) {
		rep.route = routeAlarmStop
		stopTTS(sess)
		if err := tr.sched.alarmControl(ctx, sess, "", stationv1.AlarmAction_ALARM_ACTION_STOP, 0, "voice"); err != nil {
			rep.err = err
		}
		return
	}
	rep.route = routeStop
	tr.stopEverything(sess)
}

// transcribe — the turn's STT: whisper on the hub or the speaker's local RNNT. An error goes to
// rep.err, a cancellation to routeCancelled.
func (tr *turnRunner) transcribe(ctx context.Context, sess *stationSession, in turnInput, rep *turnReport) {
	backend := "whisper"
	if in.local != "" {
		backend = "rnnt"
	}
	rep.sttBackend = backend
	provider := speech.ProviderName(tr.stt)
	if in.local != "" {
		provider = "station"
	}
	sctx, span := tr.spans.tracer().Start(ctx, "stt", trace.WithAttributes(attribute.String("cheshire.stt.backend", backend),
		attribute.String("cheshire.provider", provider)))
	defer span.End()
	started := time.Now()
	var raw string
	var err error
	if in.local != "" {
		raw = in.local
		tr.metrics.Turns().RecordSTT(ctx, backend, provider, in.rnntDecode, false)
	} else {
		rep.sttModel = tr.cfg.SpeachesModel
		sttCtx, cancel := context.WithTimeout(sctx, sttTimeout)
		raw, err = tr.stt.Transcribe(sttCtx, bytes.NewReader(in.ogg))
		cancel()
		tr.metrics.Turns().RecordSTT(ctx, backend, provider, time.Since(started), err != nil && ctx.Err() == nil)
	}
	rep.stt = time.Since(started)
	rep.heard = raw
	if err != nil {
		spanError(span, err)
		if ctx.Err() != nil {
			rep.route = routeCancelled
			return
		}
		rep.err = fmt.Errorf("stt: %w", err)
		return
	}
	// device in the log: without attribution, turns of two speakers in one room are indistinguishable.
	// A request to remember something about oneself is not written at INFO (privateTurn).
	text := raw
	if personalPhrase(raw) {
		text = redacted
	}
	tr.log.InfoContext(ctx, "STT", "device", sess.st.DeviceID, "text", text, "backend", backend,
		"ms", rep.stt.Milliseconds(), "ogg_bytes", len(in.ogg))
}

// agentContext — the turn's ctx for the agent's tools (station, person) and a note for the
// utterance: the speaker's question the person is answering.
func (tr *turnRunner) agentContext(ctx context.Context, sess *stationSession, rep *turnReport) (turnCtx context.Context, extra string, asked string) {
	asked = sess.takePendingAsk()
	turnCtx = withTurnPerson(withTurnStation(ctx, sess), rep.person())
	if asked != "" {
		extra = askedContext(asked)
	}
	return turnCtx, extra, asked
}

// askAgent — the utterance to the model (or HA's local intents) and speaking the answer.
func (tr *turnRunner) askAgent(ctx context.Context, sess *stationSession, rep *turnReport, text string, run *replyRun) {
	turnCtx, extraContext, asked := tr.agentContext(ctx, sess, rep)
	// The agent span is the parent of the agent's spans (agent.run, llm.call, tool): they take it from ctx.
	agentCtx, span := tr.spans.tracer().Start(turnCtx, "agent")
	agentCtx, cancelAgent := context.WithTimeout(agentCtx, agentTimeout)
	defer cancelAgent()
	agentAt := time.Now()
	req := agent.Request{
		ConversationID: sess.conv.id(sess.st.DeviceID, rep.speakerID),
		Text:           text,
		Room:           sess.st.Room,
		Locale:         "ru-RU",
		// A reply to the speaker's question continues the conversation; the model leads it.
		LocalIntentsFirst: asked == "",
		Context:           extraContext,
		HomeDevices:       tr.inv.Text(), // the HA snapshot: we address by entity_id
		Display:           sess.display,
		DeviceID:          tr.c.haDeviceID(sess.st.DeviceID),
	}
	tr.voices.personalize(&req, rep)
	// A request to remember or «что ты обо мне знаешь» is a personal turn even before the memory
	// tool: the texts of its model requests do not go into the trace (internal/agent/genai.go).
	req.Private = personalPhrase(text)
	resp, err := tr.agent.Run(agentCtx, req, func(sentence string) error {
		tr.log.DebugContext(ctx, "agent sentence", "text", sentence, "ms", time.Since(agentAt).Milliseconds())
		return nil
	})
	rep.agent = time.Since(agentAt)
	rep.applyAgent(fromResponse(resp))
	// «Что ты обо мне знаешь» calls no tool (the facts are in the prompt), but the answer is them.
	rep.private = slices.Contains(resp.Tools, hubtools.MemoryTool) || personalPhrase(text)
	sess.conv.done(rep.speakerID, rep.private)
	tr.recordAgent(ctx, rep, err)
	if err != nil {
		spanError(span, err)
	}
	span.End()
	if ctx.Err() != nil {
		rep.route = routeCancelled
		return
	}
	if err != nil {
		rep.err = fmt.Errorf("agent: %w", err)
		rep.answer = phraseAgentDown
		tr.answerLight(sess, rep, lightFailure)
		tr.answers.speak(ctx, sess, rep, rep.answer)
		return
	}
	tr.answerAgent(ctx, sess, rep, resp, run)
}

// answerAgent — the agent's answer on the station: the route into the report, a sound instead of a
// plain "done", numbers in words for HA's local intents, a continuation window if the model asked back.
func (tr *turnRunner) answerAgent(ctx context.Context, sess *stationSession, rep *turnReport, resp agent.Response, run *replyRun) {
	rep.route = string(resp.Route)
	if resp.Route == agent.RouteLocalIntent {
		tr.metrics.Turns().AddLocalIntent(ctx, sess.st.Name)
	}
	rep.mood = resp.Mood
	if resp.Done {
		tr.answerLight(sess, rep, lightDone)
		tr.answers.chime(ctx, sess, rep)
		return
	}
	answer := resp.Text
	if resp.Route == agent.RouteLocalIntent {
		// The model is told to write numbers in words, but HA does not know that.
		answer = rutext.SpellNumbers(answer)
	}
	if answer == "" {
		if resp.Route == agent.RouteLocalIntent {
			// HA did it and has nothing to say («отмена»).
			stopTTS(sess)
			return
		}
		answer = phraseNothingToSay
	}
	rep.answer = answer
	rep.followup = resp.ExpectFollowup
	// The agent asked something back: after playback the station hears StartListening
	// (onPlaybackFinished) and continues the dialogue without the wake word; the history is in the agent.
	run.expect.Store(resp.ExpectFollowup)
	tr.answerLight(sess, rep, resp.Mood)
	tr.answers.speak(ctx, sess, rep, answer)
}

// speak — the turn's answer as a live stream (queued with announcements) and timings into the report.
func (a answers) speak(ctx context.Context, sess *stationSession, rep *turnReport, text string) {
	a.say(ctx, sess, rep, utterance{Text: text})
}

// say — the same for a phrase with a sound before it or a generic phrase for when there is no synthesis.
func (a answers) say(ctx context.Context, sess *stationSession, rep *turnReport, u utterance) {
	ttsCtx, cancel := context.WithTimeout(ctx, ttsTimeout)
	defer cancel()
	res, err := a.out.Say(ttsCtx, sess, u)
	rep.pcmBytes = res.PCMBytes
	rep.fallback = res.Fallback
	if !res.FirstAudio.IsZero() {
		rep.firstAudio = res.FirstAudio.Sub(rep.zero)
	}
	if err == nil {
		return
	}
	switch {
	case ctx.Err() != nil:
		rep.route = routeCancelled
	case rep.err == nil:
		rep.err = fmt.Errorf("tts: %w", err)
	}
}

// answerChime — how a turn with a sound looks in the journal instead of the answer text (the UI shows it).
const answerChime = "(звук)"

// chime — a sound instead of an answer. Without synthesis, so it plays even when TTS is down.
func (a answers) chime(ctx context.Context, sess *stationSession, rep *turnReport) {
	rep.answer = answerChime
	rep.pcmBytes = len(speechout.ChimePCM)
	err := a.out.PlayPCM(ctx, sess, speechout.ChimePCM)
	rep.firstAudio = time.Since(rep.zero)
	if err != nil && !errors.Is(err, context.Canceled) {
		rep.err = fmt.Errorf("chime: %w", err)
	}
}
