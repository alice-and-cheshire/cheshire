// Package providers chooses, by settings, who answers turns and who recognises and synthesises
// speech (docs/architecture.md §6, docs/providers.md):
//
//   - LLM: anthropic (Claude Messages API) or openai, any OpenAI-compatible Chat Completions
//     (OpenAI by default, Ollama, vLLM; Token Factory is the old NEBIUS_API_KEY path);
//   - STT: any OpenAI-compatible /audio/transcriptions that accepts Ogg/Opus;
//   - TTS: a speech stream over WebSocket (stream, the vLLM-Omni protocol) or /audio/speech (openai).
//
// The current variable names (ANTHROPIC_API_KEY, SPEACHES_URL, …) work as they did. An
// unconfigured provider does not stop startup: its calls return ErrNotConfigured, the hub answers
// with fallback phrases, and the UI and the self-check say what is missing.
package providers

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/provider"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/speech"

	"google.golang.org/adk/v2/model"
)

// ErrNotConfigured: the provider is not configured; the same value as provider.ErrNotConfigured
// (the hub self-check classifies it without depending on this package).
var ErrNotConfigured = provider.ErrNotConfigured

func notConfigured(kind, missing string) error {
	if missing == "" {
		return fmt.Errorf("%s: %w", kind, ErrNotConfigured)
	}
	return fmt.Errorf("%s: %w: set %s", kind, ErrNotConfigured, missing)
}

// ModelTimeout caps one model request: a voice turn does not wait that long, but Alice's webhook
// delivers a late answer through the station and is ready to wait.
const ModelTimeout = 45 * time.Second

// Config holds all three providers as the settings chose them.
type Config struct {
	LLM LLMConfig
	STT STTConfig
	TTS TTSConfig
}

// Resolve picks all three from the settings; the error is the first value it cannot understand, with the key name.
func Resolve(src settings.Source) (Config, error) {
	var c Config
	var err error
	if c.LLM, err = ResolveLLM(src); err != nil {
		return c, err
	}
	if c.STT, err = ResolveSTT(src); err != nil {
		return c, err
	}
	if c.TTS, err = ResolveTTS(src); err != nil {
		return c, err
	}
	return c, nil
}

// Info is what was chosen, without keys: for the UI, the turn log, the log.
type Info struct {
	LLM LLMInfo `json:"llm"`
	STT STTInfo `json:"stt"`
	TTS TTSInfo `json:"tts"`
}

// LLMInfo is the model for the UI.
type LLMInfo struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
	// ModelKey, APIKeyKey are the settings the model and the key came from.
	ModelKey  string `json:"model_key,omitempty"`
	APIKeyKey string `json:"api_key_key,omitempty"`
	Missing   string `json:"missing,omitempty"`
}

// STTInfo is recognition for the UI.
type STTInfo struct {
	Provider string `json:"provider"`
	URL      string `json:"url,omitempty"`
	Model    string `json:"model,omitempty"`
	Language string `json:"language,omitempty"`
	// Prompt is builtin, off or custom (the text itself is not shown: it is long).
	Prompt  string `json:"prompt"`
	HasKey  bool   `json:"has_key"`
	Missing string `json:"missing,omitempty"`
}

// TTSInfo is synthesis for the UI.
type TTSInfo struct {
	Provider   string `json:"provider"`
	URL        string `json:"url,omitempty"`
	Voice      string `json:"voice,omitempty"`
	Model      string `json:"model,omitempty"`
	SampleRate int    `json:"sample_rate,omitempty"`
	Language   string `json:"language,omitempty"`
	HasKey     bool   `json:"has_key"`
	Missing    string `json:"missing,omitempty"`
}

// Info returns the description without secrets.
func (c Config) Info() Info {
	orNone := func(p string) string {
		if p == "" {
			return None
		}
		return p
	}
	prompt := "builtin"
	switch {
	case c.STT.PromptOff:
		prompt = "off"
	case c.STT.Prompt != speech.DefaultPrompt:
		prompt = "custom"
	}
	return Info{
		LLM: LLMInfo{Provider: orNone(c.LLM.Provider), Model: c.LLM.Model, Effort: c.LLM.Effort, BaseURL: c.LLM.BaseURL,
			ModelKey: c.LLM.ModelKey, APIKeyKey: c.LLM.APIKeyKey, Missing: c.LLM.Missing},
		STT: STTInfo{Provider: orNone(c.STT.Provider), URL: c.STT.URL, Model: c.STT.Model, Language: c.STT.Language,
			Prompt: prompt, HasKey: c.STT.APIKey != "", Missing: c.STT.Missing},
		TTS: TTSInfo{Provider: orNone(c.TTS.Provider), URL: c.TTS.URL, Voice: c.TTS.Voice, Model: c.TTS.Model,
			SampleRate: c.TTS.SampleRate, Language: c.TTS.Language, HasKey: c.TTS.APIKey != "", Missing: c.TTS.Missing},
	}
}

// Missing says what is lacking, by kind: {"llm": "LLM_API_KEY …"}; empty when all is configured.
func (i Info) Missing() map[string]string {
	out := map[string]string{}
	for kind, m := range map[string]string{"llm": i.LLM.Missing, "stt": i.STT.Missing, "tts": i.TTS.Missing} {
		if m != "" {
			out[kind] = m
		}
	}
	return out
}

// Set holds the assembled providers.
type Set struct {
	LLM    model.LLM
	STT    speech.Transcriber
	TTS    speech.Synthesizer
	Info   Info
	Config Config
}

// Build assembles the providers from a ready config.
func Build(c Config) Set {
	return Set{LLM: NewLLM(c.LLM, ModelTimeout), STT: NewSTT(c.STT), TTS: NewTTS(c.TTS), Info: c.Info(), Config: c}
}

// FromSettings builds the providers from the settings. An unconfigured one is not an error (a WARN
// with the key names); an error is a value that cannot be understood.
func FromSettings(_ context.Context, log *slog.Logger, src settings.Source) (Set, error) {
	c, err := Resolve(src)
	if err != nil {
		return Set{}, err
	}
	s := Build(c)
	if log != nil {
		i := s.Info
		log.Info("providers", "llm", i.LLM.Provider, "llm_model", i.LLM.Model, "llm_effort", i.LLM.Effort,
			"stt", i.STT.Provider, "stt_model", i.STT.Model, "tts", i.TTS.Provider, "tts_voice", i.TTS.Voice)
		for kind, missing := range i.Missing() {
			log.Warn("provider not configured: the hub answers with fallback phrases until it is", "kind", kind, "set", missing)
		}
	}
	return s, nil
}

// Checker is a cheap provider check without generation (llm.Claude, llm.Chat).
type Checker interface {
	Check(ctx context.Context) error
}

// CheckLLM checks the model for the hub self-check: the key is accepted, the server is alive. A
// model without a check counts as alive.
func CheckLLM(m model.LLM) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if c, ok := m.(Checker); ok {
			return c.Check(ctx)
		}
		return nil
	}
}
