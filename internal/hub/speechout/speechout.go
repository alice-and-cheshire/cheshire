// Package speechout is the hub's speech out: a phrase on the station's live stream (live.go),
// replacing synthesis when it is down (fallback.go), the fixed-phrase cache (phrases.go), short
// sounds instead of a voice (chime.go) and the TTS → STT self-test (selftest.go). Its own state is
// the cache, replacement counters and the self-test result; from the session layer it needs only
// the session it talks to (Session): its send, the owner of its live stream and dropping that stream.
package speechout

import (
	"context"
	"errors"
	"log/slog"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	"go.opentelemetry.io/otel/trace"
)

// Session — the station being spoken to: a port of the hub's session layer.
type Session interface {
	// Station — whose session (name in metrics, device_id in the log).
	Station() *stations.Station
	// Send — a message to the station; a closed session answers ErrSessionClosed.
	Send(*stationv1.Downlink) error
	// Live — the owner of the session's live stream (one per session).
	Live() *Live
	// StopTTS — drops the live stream on the speaker (StopStream StreamID): a turn without sound
	// must end with this, otherwise the speaker spins "thinking".
	StopTTS()
}

// ErrSessionClosed — the station's session is closed: its Send writes nothing more, and there is no
// point playing a synthesis replacement into it.
var ErrSessionClosed = errors.New("hub: station session closed")

// Config — what the hub's speech is built from.
type Config struct {
	Log     *slog.Logger
	Metrics *telemetry.Metrics
	// Tracer — the hub's tracer (tests replace the hub's provider after the build).
	Tracer func() trace.Tracer
	// STT and TTS — recognition and synthesis from the providers; STT is only for the self-test
	// (synthesis → recognition), the hub recognises the turn's utterance itself.
	STT speech.Transcriber
	TTS speech.Synthesizer
	// LLMProvider and NotConfigured — what the self-test reports about the providers (the model
	// provider; what is missing, by kind); LLMCheck — a cheap model check, nil means none.
	LLMProvider   string
	NotConfigured map[string]string
	LLMCheck      func(context.Context) error
	// PhraseDir and Voice — the phrase cache directory (empty — memory only) and the synthesis voice
	// (the cache key); Phrases — the owner's fixed phrases: the cache holds them.
	PhraseDir, Voice string
	Phrases          []string
}

// Out — the hub's speech out.
type Out struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	tracer  func() trace.Tracer
	stt     speech.Transcriber
	tts     speech.Synthesizer
	// llmProvider, notConfigured and llmCheck — what the self-test reports about the providers and
	// how it checks the model (Config).
	llmProvider   string
	notConfigured map[string]string
	llmCheck      func(context.Context) error

	// phrases — the fixed-phrase cache for when synthesis is down (phrases.go).
	phrases *phraseCache
	// fallbacks — how many times synthesis was replaced since start, by kind of replacement (UI).
	fallbacks fallbackCounts
	// selfTest — the latest self-test result (selftest.go).
	selfTest selfTestState
}

// New — the hub's speech from c.
func New(c Config) *Out {
	return &Out{log: c.Log, metrics: c.Metrics, tracer: c.Tracer, stt: c.STT, tts: c.TTS,
		llmProvider: c.LLMProvider, notConfigured: c.NotConfigured, llmCheck: c.LLMCheck,
		phrases: newPhraseCache(c.PhraseDir, c.Voice, c.Phrases, c.Log)}
}

// Fallbacks — how many times synthesis was replaced since start, by kind of replacement (UI).
func (o *Out) Fallbacks() map[string]int { return o.fallbacks.snapshot() }

// PhraseStats — how many fixed phrases of how many are in the cache, and when it last caught up
// (UI).
func (o *Out) PhraseStats() (cached, total int, warmAt time.Time) { return o.phrases.stats() }
