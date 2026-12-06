package speech

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"

	"github.com/gorilla/websocket"
)

// maxPCMBytes is a safety ceiling for synthesis (~2.9 minutes of PCM at 24 kHz
// 16-bit mono). If the server sends more, the turn is aborted before the stream
// fills the hub's memory.
const maxPCMBytes = 8 << 20

// TTS is the client for qwen3-tts-ru through the tts-ru-prep proxy (WebSocket
// /v1/audio/speech/stream). The proxy itself fills in language "Russian",
// the default voice if none is named, and adds RUAccent stress marks
// (the proxy is deployed separately from this repository); the hub sends finished
// sentences, so sentence buffering on the proxy side is not needed.
type TTS struct {
	url   string // full ws://…/v1/audio/speech/stream (http:// is accepted too)
	voice string // empty means the proxy's default voice
	// The rest is TTSOptions (tts_options.go); NewTTS sets what has always been there.
	language string // the language field of session.config
	rate     int    // sample_rate of session.config and the rate of the PCM that arrives
	model    string // the model field; empty means not sent
	apiKey   string // Bearer on the handshake; empty means no header
}

// NewTTS creates the synthesis client. url is the full endpoint path;
// voice is the voice name, an empty string leaves the choice to the proxy.
func NewTTS(url, voice string) *TTS {
	return NewTTSWith(TTSOptions{URL: url, Voice: voice})
}

// Client → server frames: text JSON frames (the vLLM-Omni protocol).
type (
	ttsSessionConfig struct {
		Type             string `json:"type"`
		Model            string `json:"model,omitempty"`   // empty is not sent: the proxy chooses itself
		Language         string `json:"language"`          // "Russian": the deployed proxy capitalises the value and does not fill in an empty one
		Voice            string `json:"voice"`             // empty: the proxy's default voice
		SplitGranularity string `json:"split_granularity"` // "none": the hub sends finished sentences
		ResponseFormat   string `json:"response_format"`   // "pcm": raw bytes, no WAV header
		SampleRate       int    `json:"sample_rate"`       // 24000: Qwen3-TTS native output
		StreamAudio      bool   `json:"stream_audio"`      // PCM chunks as they are decoded
		Stress           bool   `json:"stress"`            // RUAccent stress marks on the proxy side
	}
	ttsInputText struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	ttsInputDone struct {
		Type string `json:"type"`
	}
)

// ttsEvent is a server event. The format of the error field varies: in audio.done it is a
// bool (OpenAI style "error": false), in an error event an object or the bare
// message of the tts-ru-prep proxy. We parse raw and sort it out as it comes.
type ttsEvent struct {
	Type    string          `json:"type"`
	Message string          `json:"message"`
	Error   json.RawMessage `json:"error"`
}

// errText is the error text from the raw error, if it is an error (not false/nil).
func (e ttsEvent) errText() string {
	raw := string(e.Error)
	if raw == "" || raw == "null" || raw == "false" {
		return ""
	}
	var obj struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(e.Error, &obj); err == nil && obj.Message != "" {
		return obj.Message
	}
	return raw
}

// wsURL turns http(s):// into ws(s)://: gorilla accepts only ws schemes,
// while in the hub's config it is handier to write the service address as is.
func wsURL(raw string) string {
	switch {
	case strings.HasPrefix(raw, "http://"):
		return "ws://" + strings.TrimPrefix(raw, "http://")
	case strings.HasPrefix(raw, "https://"):
		return "wss://" + strings.TrimPrefix(raw, "https://")
	default:
		return raw
	}
}

// TTSSession is one WebSocket connection for the agent's whole answer: the config
// is sent once, each sentence is input.text + input.done (flush),
// audio flows without reconnect pauses between sentences (the tts-ru-prep protocol
// keeps the session open between utterances; found on 2026-10-25: a connection
// per sentence sounded «медленно, паузы в странных местах»).
type TTSSession struct {
	conn  *websocket.Conn
	watch chan struct{}
	t     *TTS
	// rs resamples to SynthSampleRate if the server sends another rate (TTS_SAMPLE_RATE).
	rs *resampler
}

// Session opens the connection and sends session.config.
func (t *TTS) Session(ctx context.Context) (*TTSSession, error) {
	var header http.Header
	if t.apiKey != "" {
		header = http.Header{"Authorization": []string{"Bearer " + t.apiKey}}
	}
	conn, _, err := (&websocket.Dialer{HandshakeTimeout: 15 * time.Second}).
		DialContext(ctx, wsURL(t.url), header)
	if err != nil {
		return nil, fmt.Errorf("speech/tts: connecting to %s: %w", t.url, err)
	}
	cfg := ttsSessionConfig{
		Type:             "session.config",
		Model:            t.model,
		Voice:            t.voice,
		Language:         t.language, // the deployed proxy does not fill in an empty value, it capitalises it
		SplitGranularity: "none",
		ResponseFormat:   "pcm",
		SampleRate:       t.rate,
		StreamAudio:      true,
		Stress:           true,
	}
	if err := conn.WriteJSON(cfg); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("speech/tts: session.config: %w", err)
	}
	sess := &TTSSession{conn: conn, watch: make(chan struct{}), t: t, rs: newResampler(t.rate, SynthSampleRate)}
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-sess.watch:
		}
	}()
	return sess, nil
}

// Silence before speech: the first leadHead samples (50 ms at 24 kHz) go out at once,
// so the receiver sees synthesis has started; the last leadTail before the first sound
// stay for a soft consonant onset; everything in between is dropped. leadLevel is
// the "already sound" threshold (≈ −40 dBFS).
const (
	leadHead  = 1200
	leadTail  = 1200
	leadLevel = 320
)

// MaxUtterance: text longer than this (in runes) goes to synthesis sentence by sentence. Qwen3-TTS
// sometimes ends a long utterance before the text does: of 196 characters about
// Berlin the last words «и Берлинской стеной» were never spoken, while sentence by sentence the same
// sentences sound in full (tools/speech-eval, 2026-11-29).
const MaxUtterance = 120

// Speak speaks the answer in the open session: input.text + input.done, reading until
// session.done (flush). A long text is several flushes by sentence (Utterances),
// in one session, without reconnecting. PCM goes to onPCM as it is decoded.
func (s *TTSSession) Speak(ctx context.Context, text string, onPCM func(pcm []byte) error) error {
	for _, u := range Utterances(text, MaxUtterance) {
		if err := s.speakOne(ctx, u, onPCM); err != nil {
			return err
		}
	}
	return nil
}

// Utterances cuts text into chunks for synthesis: whole sentences (SplitSentences),
// joined while the chunk is no longer than limit runes. A sentence longer than limit goes alone.
func Utterances(text string, limit int) []string {
	if utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	var out []string
	cur := ""
	for _, ph := range rutext.SplitSentences(text) {
		switch {
		case cur == "":
			cur = ph
		case utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(ph) <= limit:
			cur += " " + ph
		default:
			out = append(out, cur)
			cur = ph
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// speakOne is one flush.
//
// Silence at the start of synthesis is cut to 100 ms: Qwen3-TTS sometimes starts
// a sentence with a second of silence («Лифт на третьем этаже»: 1.0 s, round trip
// through tools/speech-eval 2026-11-29; usually 0.05–0.35 s), and all of it is extra
// waiting before the first sound of the answer.
func (s *TTSSession) speakOne(ctx context.Context, text string, onPCM func(pcm []byte) error) error {
	if err := s.send(text); err != nil {
		return err
	}
	f := ttsFlush{rs: s.rs, onPCM: onPCM, lead: leadTrim{leading: true}}
	for {
		mt, data, err := s.conn.ReadMessage()
		if err != nil {
			return readFailed(ctx, err)
		}
		if mt == websocket.BinaryMessage {
			if err := f.audio(data); err != nil {
				return err
			}
			continue
		}
		if done, err := f.event(data); done || err != nil {
			return err
		}
	}
}

// readFailed is a session read error; a ctx cancel is called a cancel.
func readFailed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("speech/tts: cancelled: %w", ctx.Err())
	}
	return fmt.Errorf("speech/tts: read: %w", err)
}

// send sends a sentence and a flush: input.text + input.done.
func (s *TTSSession) send(text string) error {
	if err := s.conn.WriteJSON(ttsInputText{Type: "input.text", Text: text}); err != nil {
		return fmt.Errorf("speech/tts: input.text: %w", err)
	}
	if err := s.conn.WriteJSON(ttsInputDone{Type: "input.done"}); err != nil {
		return fmt.Errorf("speech/tts: input.done: %w", err)
	}
	return nil
}

// ttsFlush parses the frames of one flush: PCM into onPCM, events until session.done.
type ttsFlush struct {
	rs    *resampler
	onPCM func(pcm []byte) error
	total int // PCM bytes from the server
	lead  leadTrim
}

// audio is a binary frame: PCM s16le from the server.
func (f *ttsFlush) audio(data []byte) error {
	if len(data)%2 != 0 {
		return fmt.Errorf("speech/tts: odd-sized PCM frame (%d bytes)", len(data))
	}
	f.total += len(data)
	if f.total > maxPCMBytes {
		return fmt.Errorf("speech/tts: PCM exceeded %d MB", maxPCMBytes>>20)
	}
	pcm := f.lead.cut(f.rs.push(pcmle.DecodeInt16(data)))
	if len(pcm) == 0 {
		return nil
	}
	if err := f.onPCM(pcmle.Int16Bytes(pcm)); err != nil {
		return fmt.Errorf("speech/tts: PCM receiver: %w", err)
	}
	return nil
}

// event is a text frame; done means the sentence flush finished (session.done), the session is alive.
func (f *ttsFlush) event(data []byte) (done bool, err error) {
	var ev ttsEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		slog.Warn("speech/tts: malformed text frame", "err", err, "frame", string(data))
		return false, nil
	}
	switch ev.Type {
	case "error":
		msg := ev.errText()
		if msg == "" {
			msg = ev.Message
		}
		return false, fmt.Errorf("speech/tts: synthesis error: %s", msg)
	case "session.done":
		// A sentence entirely of silence: hand over the tail too, the receiver is waiting for sound.
		if tail := f.lead.rest(); len(tail) > 0 {
			if err := f.onPCM(pcmle.Int16Bytes(tail)); err != nil {
				return false, fmt.Errorf("speech/tts: PCM receiver: %w", err)
			}
		}
		return true, nil
	}
	if msg := ev.errText(); msg != "" && ev.Type != "audio.done" {
		return false, fmt.Errorf("speech/tts: synthesis error: %s", msg)
	}
	return false, nil
}

// leadTrim cuts silence before speech (leadHead, leadTail above).
type leadTrim struct {
	leading  bool    // no sound yet
	headSent int     // silence samples already sent out at once
	tail     []int16 // the last silence before the first sound, at most leadTail
}

// cut is what of the frame to hand to the receiver; an empty result means nothing.
func (t *leadTrim) cut(pcm []int16) []int16 {
	if !t.leading || len(pcm) == 0 {
		return pcm
	}
	k := firstLoud(pcm)
	quiet := pcm
	if k >= 0 {
		quiet = pcm[:k]
	}
	n := min(len(quiet), leadHead-t.headSent)
	head := quiet[:n]
	t.headSent += n
	t.tail = keepTail(append(t.tail, quiet[n:]...), leadTail)
	if k < 0 {
		return head
	}
	out := append(append(append([]int16(nil), head...), t.tail...), pcm[k:]...)
	t.leading, t.tail = false, nil
	return out
}

// rest is the held-back silence, if there never was any sound.
func (t *leadTrim) rest() []int16 {
	if !t.leading {
		return nil
	}
	return t.tail
}

// Close closes the session (session.close) and the connection.
func (s *TTSSession) Close() error {
	close(s.watch)
	_ = s.conn.WriteJSON(map[string]string{"type": "session.close"})
	return s.conn.Close()
}

// firstLoud is the index of the first sample louder than leadLevel, -1 if the whole frame is silence.
func firstLoud(pcm []int16) int {
	for i, v := range pcm {
		if v > leadLevel || v < -leadLevel {
			return i
		}
	}
	return -1
}

// keepTail is the last n samples.
func keepTail(pcm []int16, n int) []int16 {
	if len(pcm) <= n {
		return pcm
	}
	return append([]int16(nil), pcm[len(pcm)-n:]...)
}
