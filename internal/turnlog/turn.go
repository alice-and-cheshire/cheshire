// Package turnlog is the log of voice turns: the Turn record (docs/ui-api.md), its storage and
// reading. The hub writes every finished turn to three places: a ring in memory (the latest 200
// and the microphone recordings of the latest 50, so fresh turns and their audio show at once),
// the turns table of its database (internal/store, retention CHESHIRE_TURN_RETENTION) and an OTLP
// log record (Emitter) for those who collect the log with their own collector. The UI reads
// through Store: the database if it answered, otherwise the ring. The hub no longer reads
// ClickHouse: clickhouse.go is only a one-off import from there.
package turnlog

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// Turn is the full record of a turn; it is also the body of the OTLP record and the row of the
// turns table. Fields the hub does not know are omitted.
type Turn struct {
	ID       string    `json:"id"`
	TraceID  string    `json:"trace_id,omitempty"`
	At       time.Time `json:"at"`
	DeviceID string    `json:"device_id"`
	Station  string    `json:"station,omitempty"`
	Room     string    `json:"room,omitempty"`
	Firmware string    `json:"firmware,omitempty"`

	Start       string   `json:"start,omitempty"` // wake | followup | button | hub
	WakeWord    string   `json:"wake_word,omitempty"`
	DoaDeg      *float64 `json:"doa_deg,omitempty"`
	BargeIn     bool     `json:"barge_in"`
	EndReason   string   `json:"end_reason,omitempty"`
	EndDetector string   `json:"end_detector,omitempty"`

	Text       string `json:"text,omitempty"`     // what went to the agent (after stripping the wake word)
	STTText    string `json:"stt_text,omitempty"` // raw STT result
	STTBackend string `json:"stt_backend,omitempty"`
	STTModel   string `json:"stt_model,omitempty"`
	Answer     string `json:"answer,omitempty"`

	Route        string `json:"route"`
	Outcome      string `json:"outcome"` // ok | error | cancelled
	CancelReason string `json:"cancel_reason,omitempty"`
	Error        string `json:"error,omitempty"`

	Model  string     `json:"model,omitempty"`
	Effort string     `json:"effort,omitempty"`
	Timing Timings    `json:"timings"`
	Tokens *Tokens    `json:"tokens,omitempty"`
	Tools  []ToolCall `json:"tools,omitempty"`

	Followup      bool   `json:"followup"`
	FollowupDepth int    `json:"followup_depth"`
	Light         string `json:"light,omitempty"`
	Mood          string `json:"mood,omitempty"`
	AudioBytes    int    `json:"audio_bytes"`
	HasAudio      bool   `json:"has_audio"`
	// Fallback: synthesis gave no audio and something else played: cached | generic | earcon.
	Fallback string `json:"tts_fallback,omitempty"`
	// Speaker is who spoke, recognised by voice; SpeakerScore is the similarity to the best
	// profile (an unrecognised speaker has one too). Voice prints never go into the log.
	Speaker      string   `json:"speaker,omitempty"`
	SpeakerScore *float64 `json:"speaker_score,omitempty"`
	// SpeakerID is the id of the recognised person (voice profile): the log filter by person and
	// the trace user in Langfuse. The name can change, the id cannot.
	SpeakerID string `json:"speaker_id,omitempty"`
	// Traits is the station classifier's age and gender estimate for this utterance; it is not
	// written to the profile. ChildMode: the turn was in child mode, and why: profile | voice.
	Traits    *Traits `json:"traits,omitempty"`
	ChildMode string  `json:"child_mode,omitempty"`
	// SpeechEnhancement is how the station processed the turn's audio: blend | wet ("" for none).
	// CAScore is the wake word counter-activation (proximity and loudness, the stations' contest).
	SpeechEnhancement string   `json:"speech_enhancement,omitempty"`
	CAScore           *float64 `json:"ca_score,omitempty"`
	// Ultrasound is the station's last passive ultrasound meter report before the turn (Midi):
	// whether there was anything above 18 kHz in the room when it woke up.
	Ultrasound *Ultrasound `json:"ultrasound,omitempty"`
	// Private: the turn called a private tool (memory about a person): text, reply and microphone
	// recording are not stored, and calls keep only the action and the outcome.
	Private bool `json:"private,omitempty"`
}

// Traits are the station's SpeakerTraits.
type Traits struct {
	ChildScore     float64 `json:"child_score"`
	FemaleScore    float64 `json:"female_score"`
	Child          bool    `json:"child"`
	Female         bool    `json:"female"`
	AdultConfident bool    `json:"adult_confident"`
	Model          string  `json:"model,omitempty"`
}

// Ultrasound is a snapshot of AudioStats.ultrasound_*: the 18-23, 23-30 and 30-45 kHz bands
// relative to 2-8 kHz (dB, mean over the report window), the strongest peak and the windows with
// a tone since audiod started.
type Ultrasound struct {
	BandDB      []float64 `json:"band_db"`
	PeakHz      float64   `json:"peak_hz,omitempty"`
	ToneWindows uint64    `json:"tone_windows"`
}

// Timings are in milliseconds. Zero is the end of speech: utterance_ms is the length of speech
// before it; stt_ms and agent_ms are consecutive durations; first_sentence_ms, first_audio_ms and
// total_ms are offsets from zero.
type Timings struct {
	UtteranceMS     float64 `json:"utterance_ms,omitempty"`
	STTMS           float64 `json:"stt_ms,omitempty"`
	AgentMS         float64 `json:"agent_ms,omitempty"`
	FirstSentenceMS float64 `json:"first_sentence_ms,omitempty"`
	FirstAudioMS    float64 `json:"first_audio_ms,omitempty"`
	TotalMS         float64 `json:"total_ms"`
}

// Tokens are the turn's tokens; Cached is part of Input.
type Tokens struct {
	Input  int `json:"input"`
	Cached int `json:"cached"`
	Output int `json:"output"`
}

// ToolCall is a tool call made by the agent.
type ToolCall struct {
	Name   string          `json:"name"`
	Args   json.RawMessage `json:"args,omitempty"`
	Result string          `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	MS     float64         `json:"ms"`
}

// MaxToolResult: a tool result is cut in the record, since search returns tens of KB.
const MaxToolResult = 4 << 10

// Truncate returns s cut to at most n bytes (plus "…"), on a rune boundary.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "…"
}

// MS is a duration in milliseconds (float, as in the contract).
func MS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Summary is a row of the turn list.
type Summary struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	DeviceID string    `json:"device_id"`
	Station  string    `json:"station,omitempty"`
	Text     string    `json:"text,omitempty"`
	Answer   string    `json:"answer,omitempty"`
	Route    string    `json:"route"`
	Outcome  string    `json:"outcome"`
	Error    string    `json:"error,omitempty"`
	TotalMS  float64   `json:"total_ms"`
	Tools    []string  `json:"tools"`
	HasAudio bool      `json:"has_audio"`
	Speaker  string    `json:"speaker,omitempty"`
	// ChildMode: the turn was in child mode (profile | voice).
	ChildMode string `json:"child_mode,omitempty"`
	Private   bool   `json:"private,omitempty"`
}

// Summary is the short form of the record.
func (t Turn) Summary() Summary {
	tools := make([]string, 0, len(t.Tools))
	for _, c := range t.Tools {
		tools = append(tools, c.Name)
	}
	return Summary{
		ID: t.ID, At: t.At, DeviceID: t.DeviceID, Station: t.Station, Text: t.Text, Answer: t.Answer,
		Route: t.Route, Outcome: t.Outcome, Error: t.Error, TotalMS: t.Timing.TotalMS, Tools: tools, HasAudio: t.HasAudio,
		Speaker: t.Speaker, ChildMode: t.ChildMode, Private: t.Private,
	}
}

// crockford is the ULID alphabet: no I, L, O, U, and strings sort as time.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewID returns a ULID: 48 bits of milliseconds and 80 random bits, 26 Crockford base32
// characters. The id sorts by time: in the database and the UI a new turn shows without the at field.
func NewID(at time.Time) string {
	var b [16]byte
	ms := uint64(at.UnixMilli())
	for i := 5; i >= 0; i-- {
		b[i] = byte(ms)
		ms >>= 8
	}
	_, _ = rand.Read(b[6:])
	// 128 bits → 26 characters of 5 bits (the first character holds the top 3 bits).
	var out [26]byte
	var acc uint64
	bits := 0
	idx := 25
	for i := 15; i >= 0; i-- {
		acc |= uint64(b[i]) << bits
		bits += 8
		for bits >= 5 && idx >= 0 {
			out[idx] = crockford[acc&31]
			acc >>= 5
			bits -= 5
			idx--
		}
	}
	if idx >= 0 {
		out[idx] = crockford[acc&31]
	}
	return string(out[:])
}

// Query holds the filters of the turn list.
type Query struct {
	Limit    int
	Before   time.Time // strictly earlier; zero means from the newest
	DeviceID string
	Route    string
	// SpeakerID: turns of one recognised person.
	SpeakerID string
	Q         string // substring of the text or reply, case-insensitive
}

// match reports whether the record passes the Query filters (the in-memory ring).
func (q Query) match(t *Turn) bool {
	if !q.Before.IsZero() && !t.At.Before(q.Before) {
		return false
	}
	if q.DeviceID != "" && t.DeviceID != q.DeviceID {
		return false
	}
	if q.Route != "" && t.Route != q.Route {
		return false
	}
	if q.SpeakerID != "" && t.SpeakerID != q.SpeakerID {
		return false
	}
	if q.Q != "" {
		needle := strings.ToLower(q.Q)
		if !strings.Contains(strings.ToLower(t.Text), needle) && !strings.Contains(strings.ToLower(t.Answer), needle) {
			return false
		}
	}
	return true
}
