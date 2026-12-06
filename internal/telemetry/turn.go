package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/metric"
)

// Turns is the voice turn by stage: recognition, model, tools, synthesis.
type Turns struct {
	turns        metric.Int64Counter
	duration     metric.Float64Histogram
	llmTokens    metric.Int64Counter
	sttDuration  metric.Float64Histogram
	sttErrors    metric.Int64Counter
	ttsFirstPCM  metric.Float64Histogram
	ttsErrors    metric.Int64Counter
	llmDuration  metric.Float64Histogram
	llmErrors    metric.Int64Counter
	toolCalls    metric.Int64Counter
	toolErrors   metric.Int64Counter
	toolDuration metric.Float64Histogram
	utterance    metric.Float64Histogram
	cancels      metric.Int64Counter
	ends         metric.Int64Counter
	followups    metric.Int64Counter
	falseWakes   metric.Int64Counter
	localIntents metric.Int64Counter
}

func (tr *Turns) init(b *builder) {
	tr.turns = b.counter("hub.turns", "Completed voice turns")
	tr.duration = b.histogram("hub.turn.duration", "Duration of a voice-turn stage", "s", secondsBuckets...)
	tr.llmTokens = b.counter("hub.llm.tokens", "LLM tokens used by voice turns")
	tr.sttDuration = b.histogram("hub.stt.duration", "Speech recognition time by backend (whisper on the hub, rnnt on the station)", "s", secondsBuckets...)
	tr.sttErrors = b.counter("hub.stt.errors", "Failed speech recognitions by backend")
	tr.ttsFirstPCM = b.histogram("hub.tts.first_pcm.duration", "From opening a TTS session to its first PCM chunk", "s", secondsBuckets...)
	tr.ttsErrors = b.counter("hub.tts.errors", "Failed speech syntheses")
	tr.llmDuration = b.histogram("hub.llm.duration", "Agent run time by model", "s", secondsBuckets...)
	tr.llmErrors = b.counter("hub.llm.errors", "Failed agent runs by model")
	tr.toolCalls = b.counter("hub.tool.calls", "Agent tool calls by tool")
	tr.toolErrors = b.counter("hub.tool.errors", "Agent tool calls that returned an error, by tool")
	tr.toolDuration = b.histogram("hub.tool.duration", "Agent tool call duration by tool", "s", secondsBuckets...)
	tr.utterance = b.histogram("hub.utterance.duration", "Length of what the person said, wake to end of speech", "s",
		0.5, 1, 1.5, 2, 3, 4, 6, 8, 12, 20)
	tr.cancels = b.counter("hub.turn.cancels", "Turns cut short, by reason")
	tr.ends = b.counter("hub.turn.ends", "Who closed the listening phase: detector and side (station or hub)")
	tr.followups = b.counter("hub.followup", "Follow-up windows opened and used")
	tr.falseWakes = b.counter("hub.false_wakes", "Wakes nobody followed with speech")
	tr.localIntents = b.counter("hub.local_intents", "Turns answered by Home Assistant local intents without the model")
}

// Turn holds the measurements of one voice turn; speech texts are deliberately left out.
type Turn struct {
	Station string
	Route   string
	Failed  bool
	// STTBackend is whisper (hub) or rnnt (station): with RNNT the recognition time on the hub is
	// zero, and in the shared stt stage histogram it would drag whisper down.
	STTBackend    string
	STT           time.Duration
	Agent         time.Duration
	FirstSentence time.Duration
	FirstAudio    time.Duration
	Total         time.Duration
	Model         string
	TokensIn      int
	TokensCached  int
	TokensOut     int
}

// RecordTurn records the counter, the stage timings and the token use.
func (tr *Turns) RecordTurn(ctx context.Context, t Turn) {
	outcome := "ok"
	if t.Failed {
		outcome = "error"
	}
	tr.turns.Add(ctx, 1, attrs("station", t.Station, "route", t.Route, "outcome", outcome))
	stt := t.STT
	if t.STTBackend == "rnnt" {
		stt = 0 // the station recognised it: see Turn.STTBackend
	}
	for stage, d := range map[string]time.Duration{
		"stt": stt, "agent": t.Agent, "first_sentence": t.FirstSentence, "first_audio": t.FirstAudio, "total": t.Total,
	} {
		if d <= 0 {
			continue // the stage did not happen: a zero must not spoil the distribution
		}
		tr.duration.Record(ctx, d.Seconds(), attrs("station", t.Station, "stage", stage))
	}
	model := orUnknown(t.Model)
	for kind, n := range map[string]int{"input": t.TokensIn, "cached": t.TokensCached, "output": t.TokensOut} {
		if n > 0 {
			tr.llmTokens.Add(ctx, int64(n), attrs("kind", kind, "model", model))
		}
	}
}

// RecordSTT records one recognition: whisper on the hub or RNNT on the station (its decoding
// time). provider is the hub's recognition provider (openai, none) or station for RNNT.
func (tr *Turns) RecordSTT(ctx context.Context, backend, provider string, d time.Duration, failed bool) {
	if failed {
		tr.sttErrors.Add(ctx, 1, attrs("backend", backend, "provider", provider))
		return
	}
	if d > 0 {
		tr.sttDuration.Record(ctx, d.Seconds(), attrs("backend", backend, "provider", provider))
	}
}

// RecordTTS records one synthesised phrase: time to the first PCM (0 when there was no audio) and
// the outcome. provider is stream, openai or none.
func (tr *Turns) RecordTTS(ctx context.Context, provider string, firstPCM time.Duration, failed bool) {
	if failed {
		tr.ttsErrors.Add(ctx, 1, attrs("provider", provider))
	}
	if firstPCM > 0 {
		tr.ttsFirstPCM.Record(ctx, firstPCM.Seconds(), attrs("provider", provider))
	}
}

// RecordLLM records one agent run: duration and outcome per model.
func (tr *Turns) RecordLLM(ctx context.Context, model string, d time.Duration, failed bool) {
	a := attrs("model", orUnknown(model))
	if failed {
		tr.llmErrors.Add(ctx, 1, a)
	}
	if d > 0 {
		tr.llmDuration.Record(ctx, d.Seconds(), a)
	}
}

// RecordTool records one tool call by the agent.
func (tr *Turns) RecordTool(ctx context.Context, tool string, d time.Duration, failed bool) {
	a := attrs("tool", orUnknown(tool))
	tr.toolCalls.Add(ctx, 1, a)
	if failed {
		tr.toolErrors.Add(ctx, 1, a)
	}
	if d > 0 {
		tr.toolDuration.Record(ctx, d.Seconds(), a)
	}
}

// RecordUtterance records the length of a person's utterance.
func (tr *Turns) RecordUtterance(ctx context.Context, station string, d time.Duration) {
	if d <= 0 {
		return
	}
	tr.utterance.Record(ctx, d.Seconds(), attrs("station", station))
}

// AddTurnCancel: a turn was cut off: barge_in, arbiter_lost, stop_word, disconnect, timeout,
// station_cancel (button, mute), replaced.
func (tr *Turns) AddTurnCancel(ctx context.Context, station, reason string) {
	tr.cancels.Add(ctx, 1, attrs("station", station, "reason", reason))
}

// AddTurnEnd records who closed listening: by is station or hub, detector is how (neural_vad,
// rms_vad, intonation, hub, max_length, no_speech, cancelled).
func (tr *Turns) AddTurnEnd(ctx context.Context, station, detector, by string) {
	tr.ends.Add(ctx, 1, attrs("station", station, "detector", orUnknown(detector), "by", by))
}

// AddFollowup counts the follow-up window: event opened or used (someone spoke in it).
func (tr *Turns) AddFollowup(ctx context.Context, station, event string) {
	tr.followups.Add(ctx, 1, attrs("station", station, "event", event))
}

// AddFalseWakes counts wakes with no speech after them: from the station report
// (Telemetry.false_wakes, already the difference with the previous report) and from turns closed as NO_SPEECH.
func (tr *Turns) AddFalseWakes(ctx context.Context, station string, n int64) {
	if n <= 0 {
		return
	}
	tr.falseWakes.Add(ctx, n, attrs("station", station))
}

// AddLocalIntent: HA executed the turn itself, the model was not called.
func (tr *Turns) AddLocalIntent(ctx context.Context, station string) {
	tr.localIntents.Add(ctx, 1, attrs("station", station))
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
