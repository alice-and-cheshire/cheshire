package providers

// probe.go: testing a provider from a UI button (POST /ui/api/providers/test): for the model, a key
// check and one short answer; for speech, synthesising a phrase and recognising it, like the hub
// self-check (internal/hub/selftest.go), but with providers that are not saved yet.

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
	"github.com/alice-and-cheshire/cheshire/internal/speech"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// TestPhrase is what synthesis says and recognition must hear (the same as in the self-check).
// It is spoken, so it is Russian ("Connection check. The speaker hears and speaks.").
const TestPhrase = "Проверка связи. Колонка слышит и говорит."

// testMatch is the share of the phrase's words recognition must return.
const testMatch = 0.75

// TestStep is one step of a test.
type TestStep struct {
	Name   string  `json:"name"` // check, generate, tts, stt
	OK     bool    `json:"ok"`
	MS     float64 `json:"ms"`
	Detail string  `json:"detail,omitempty"`
	Error  string  `json:"error,omitempty"`
}

// TestResult is the outcome of testing one kind.
type TestResult struct {
	Kind     string     `json:"kind"`
	Provider string     `json:"provider"`
	OK       bool       `json:"ok"`
	Steps    []TestStep `json:"steps"`
	// Warning: the test passed with a caveat (the model is not in the server's /models).
	Warning string `json:"warning,omitempty"`
}

func (r *TestResult) step(name string, started time.Time, detail string, err error) bool {
	s := TestStep{Name: name, OK: err == nil, MS: float64(time.Since(started).Microseconds()) / 1000, Detail: detail}
	if err != nil {
		s.Error = err.Error()
	}
	r.Steps = append(r.Steps, s)
	return err == nil
}

// TestLLM checks the key and server (Check), then asks for a short answer without tools. The
// prompt is Russian like the agent's ("Answer in one word: are you working?").
func TestLLM(ctx context.Context, m model.LLM) TestResult {
	r := TestResult{Kind: "llm", Provider: speech.ProviderName(m)}
	started := time.Now()
	err := CheckLLM(m)(ctx)
	if errors.Is(err, llm.ErrModelNotListed) {
		r.Warning, err = err.Error(), nil
	}
	if !r.step("check", started, "", err) {
		return r
	}
	started = time.Now()
	req := &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("Ответь одним словом: работаешь?", genai.RoleUser)},
		Config:   &genai.GenerateContentConfig{MaxOutputTokens: 512},
	}
	var text strings.Builder
	for resp, err := range m.GenerateContent(ctx, req, false) {
		if err != nil {
			r.step("generate", started, "", err)
			return r
		}
		if resp != nil && resp.Content != nil {
			for _, p := range resp.Content.Parts {
				if p != nil && !p.Thought {
					text.WriteString(p.Text)
				}
			}
		}
	}
	answer := strings.TrimSpace(text.String())
	if answer == "" {
		r.step("generate", started, "", errors.New("empty answer"))
		return r
	}
	r.OK = r.step("generate", started, answer, nil)
	return r
}

// TestSpeech synthesises TestPhrase and recognises it. kind says whose outcome matters: "tts" is
// synthesis (recognition only confirms the audio makes sense), "stt" is recognition (without
// synthesised audio there is nothing to test).
func TestSpeech(ctx context.Context, kind string, tts speech.Synthesizer, stt speech.Transcriber) TestResult {
	r := TestResult{Kind: kind, Provider: speech.ProviderName(tts)}
	if kind == "stt" {
		r.Provider = speech.ProviderName(stt)
	}
	started := time.Now()
	pcm, err := Synthesize(ctx, tts, TestPhrase)
	detail := ""
	if err == nil {
		detail = (time.Duration(len(pcm)/2) * time.Second / speech.SynthSampleRate).Round(10 * time.Millisecond).String()
	}
	if !r.step("tts", started, detail, err) {
		return r
	}
	started = time.Now()
	heard, err := stt.Transcribe(ctx, bytes.NewReader(speech.WAV(pcm, speech.SynthSampleRate)))
	heard = strings.TrimSpace(heard)
	if err == nil && rutext.WordMatch(TestPhrase, heard) < testMatch {
		err = errors.New("heard something else than was said")
	}
	sttOK := r.step("stt", started, heard, err)
	r.OK = sttOK || kind == "tts"
	if !sttOK && kind == "tts" {
		r.Warning = "synthesis works, but the recogniser did not confirm the phrase: " + err.Error()
	}
	return r
}

// Synthesize returns the whole phrase as PCM s16le 24 kHz.
func Synthesize(ctx context.Context, tts speech.Synthesizer, text string) ([]byte, error) {
	s, err := tts.Session(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.Close() }()
	var out []byte
	err = s.Speak(ctx, rutext.Speech(text), func(pcm []byte) error {
		out = append(out, pcm...)
		return nil
	})
	if err == nil && len(out) == 0 {
		err = errors.New("tts: no audio")
	}
	return out, err
}
