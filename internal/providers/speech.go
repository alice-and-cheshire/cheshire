package providers

// speech.go: recognition and synthesis by settings: STT is any OpenAI-compatible
// /audio/transcriptions, TTS is a speech stream over WebSocket (stream) or /audio/speech (openai).

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
)

// Synthesis providers; recognition has one, OpenAI.
const (
	TTSStream = "stream"
	// None: the provider is not configured (UI, metric labels).
	None = "none"
)

// DefaultSTTModel is the default recognition model (as before).
const DefaultSTTModel = "deepdml/faster-whisper-large-v3-turbo-ct2"

// STTConfig is recognition. APIKey never goes into the log or JSON.
type STTConfig struct {
	// Provider is OpenAI or "" (not configured).
	Provider string
	URL      string
	Model    string
	APIKey   string `json:"-"`
	// Language: "" means do not send it (STT_LANGUAGE=auto).
	Language string
	// Prompt is the hint; PromptOff means send none.
	Prompt    string `json:"-"`
	PromptOff bool
	Missing   string
}

// Configured reports whether there is recognition.
func (c STTConfig) Configured() bool { return c.Provider != "" }

// ResolveSTT picks recognition from the settings; no address means Missing, not an error.
func ResolveSTT(src settings.Source) (STTConfig, error) {
	c := STTConfig{
		URL:      strings.TrimRight(settings.String(src, "STT_URL", ""), "/"),
		Model:    settings.String(src, "STT_MODEL", DefaultSTTModel),
		APIKey:   settings.String(src, "STT_API_KEY", ""),
		Language: settings.String(src, "STT_LANGUAGE", "ru"),
		Prompt:   settings.Raw(src, "STT_PROMPT"),
	}
	if strings.EqualFold(c.Language, "auto") {
		c.Language = ""
	}
	switch p := strings.TrimSpace(c.Prompt); {
	case strings.EqualFold(p, "off"):
		c.Prompt, c.PromptOff = "", true
	case p == "":
		c.Prompt = speech.DefaultPrompt
	default:
		c.Prompt = p
	}
	if c.URL == "" {
		c.Missing = "STT_URL"
		return c, nil
	}
	if err := checkURL("STT_URL", c.URL, "http", "https"); err != nil {
		return c, err
	}
	c.Provider = OpenAI
	return c, nil
}

// NewSTT builds recognition from the config; when not configured, NotConfiguredSTT.
func NewSTT(c STTConfig) speech.Transcriber {
	if !c.Configured() {
		return NotConfiguredSTT{Missing: c.Missing}
	}
	s := speech.NewSpeaches(c.URL, c.Model, c.APIKey)
	s.Language = c.Language
	s.Prompt = c.Prompt
	return s
}

// TTSConfig is synthesis. APIKey never goes into the log or JSON.
type TTSConfig struct {
	// Provider is TTSStream, OpenAI or "" (not configured).
	Provider   string
	URL        string
	Voice      string
	Model      string
	APIKey     string `json:"-"`
	SampleRate int
	// Language is for stream only.
	Language string
	Missing  string
}

// Configured reports whether there is synthesis.
func (c TTSConfig) Configured() bool { return c.Provider != "" }

// CacheVoice is what sets a phrase's sound apart for the hub's phrase cache: for the speech stream
// the voice, as before (the cache on the volume stays valid); for openai also the model and protocol.
func (c TTSConfig) CacheVoice() string {
	if c.Provider == OpenAI {
		return "openai/" + c.Model + "/" + c.Voice
	}
	return c.Voice
}

// ResolveTTS picks synthesis from the settings; no address means Missing, not an error.
func ResolveTTS(src settings.Source) (TTSConfig, error) {
	c := TTSConfig{
		URL:      settings.String(src, "TTS_URL", ""),
		Voice:    settings.String(src, "TTS_VOICE", ""),
		Model:    settings.String(src, "TTS_MODEL", ""),
		APIKey:   settings.String(src, "TTS_API_KEY", ""),
		Language: settings.String(src, "TTS_LANGUAGE", speech.DefaultTTSLanguage),
	}
	rate, err := settings.Int(src, "TTS_SAMPLE_RATE", speech.SynthSampleRate)
	if err != nil {
		return c, err
	}
	if rate < 8000 || rate > 192000 {
		return c, fmt.Errorf("TTS_SAMPLE_RATE=%d: want 8000..192000", rate)
	}
	c.SampleRate = rate
	provider := strings.ToLower(settings.String(src, "TTS_PROVIDER", ""))
	if provider != "" && !slices.Contains([]string{TTSStream, OpenAI}, provider) {
		return c, fmt.Errorf("TTS_PROVIDER=%q: want stream or openai", provider)
	}
	if c.URL == "" {
		c.Missing = "TTS_URL"
		return c, nil
	}
	if provider == "" {
		provider = OpenAI
		lower := strings.ToLower(c.URL)
		if strings.HasPrefix(lower, "ws://") || strings.HasPrefix(lower, "wss://") ||
			strings.HasSuffix(strings.TrimRight(lower, "/"), "/speech/stream") {
			provider = TTSStream
		}
	}
	schemes := []string{"http", "https"}
	if provider == TTSStream {
		schemes = append(schemes, "ws", "wss")
	}
	if err := checkURL("TTS_URL", c.URL, schemes...); err != nil {
		return c, err
	}
	if provider == OpenAI {
		if c.Model == "" {
			c.Model = speech.DefaultOpenAITTSModel
		}
		if c.Voice == "" {
			c.Voice = speech.DefaultOpenAITTSVoice
		}
		c.Language = ""
	}
	c.Provider = provider
	return c, nil
}

// NewTTS builds synthesis from the config; when not configured, NotConfiguredTTS.
func NewTTS(c TTSConfig) speech.Synthesizer {
	switch c.Provider {
	case TTSStream:
		return speech.NewTTSWith(speech.TTSOptions{URL: c.URL, Voice: c.Voice, Language: c.Language,
			SampleRate: c.SampleRate, Model: c.Model, APIKey: c.APIKey}).Synthesizer()
	case OpenAI:
		return speech.NewOpenAITTS(c.URL, c.Model, c.Voice, c.APIKey, c.SampleRate)
	}
	return NotConfiguredTTS{Missing: c.Missing}
}

// NotConfiguredSTT is the absence of recognition: every call is ErrNotConfigured.
type NotConfiguredSTT struct{ Missing string }

func (NotConfiguredSTT) Provider() string { return None }

func (s NotConfiguredSTT) Transcribe(context.Context, io.Reader) (string, error) {
	return "", notConfigured("stt", s.Missing)
}

// NotConfiguredTTS is the absence of synthesis: no session opens, ErrNotConfigured.
type NotConfiguredTTS struct{ Missing string }

func (NotConfiguredTTS) Provider() string { return None }

func (s NotConfiguredTTS) Session(context.Context) (speech.SynthSession, error) {
	return nil, notConfigured("tts", s.Missing)
}
