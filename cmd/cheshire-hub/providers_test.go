package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// Provider routes: behind the login (protect); POST only JSON from the same site (httpjson.Guard).
func TestProviderRoutes(t *testing.T) {
	src := settings.Map{"TTS_URL": "ws://tts/v1/audio/speech/stream", "STT_URL": "http://stt/v1", "ANTHROPIC_API_KEY": "k"}
	prov, err := openProviders(context.Background(), discard(), src)
	if err != nil {
		t.Fatal(err)
	}
	if speechName(prov) != "stream/openai" {
		t.Fatalf("providers %s", speechName(prov))
	}
	mux := http.NewServeMux()
	denied := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	}
	prov.Routes(mux, denied)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/ui/api/providers", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("without login: %d", rec.Code)
	}

	mux = http.NewServeMux()
	prov.Routes(mux, auth.Open)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/ui/api/providers", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"writable":false`) {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/ui/api/providers/test", strings.NewReader(`{"kind":"llm"}`)))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("POST without JSON: %d", rec.Code)
	}
}

// Without speech addresses and a model key the hub starts: providers are "not configured", the
// self-test and the providers page say which variable is missing (docs/providers.md). The
// hub.ConfigFrom test checked this while it chose the providers (plan step 4).
func TestHubConfigWithoutProviders(t *testing.T) {
	prov, err := openProviders(context.Background(), discard(), settings.Map{})
	if err != nil {
		t.Fatal(err)
	}
	var cfg hub.Config
	var deps hub.Deps
	prov.hubConfig(&cfg, &deps)
	m := cfg.Providers.NotConfigured
	if m["stt"] != "STT_URL" || m["tts"] != "TTS_URL" || m["llm"] == "" {
		t.Fatalf("not configured: %v", m)
	}
	if prov.info.TTS.Provider != "none" || cfg.Providers.LLM != "none" || cfg.LLMCheck == nil || deps.STT == nil || deps.TTS == nil {
		t.Fatalf("providers: %+v %+v", prov.info, cfg.Providers)
	}
}

// The old names give what they always did: speaches, streaming speech, Claude by the Anthropic key.
func TestHubConfigLegacyProviders(t *testing.T) {
	src := settings.Map{
		"SPEACHES_URL": "http://stt.example.lan/v1", "TTS_URL": "ws://tts.example.lan/v1/audio/speech/stream",
		"SPEACHES_MODEL": "m1", "TTS_VOICE": "Eugene", "ANTHROPIC_API_KEY": "sk-ant-x", "NEBIUS_API_KEY": "nb",
		"CLAUDE_MODEL": "claude-sonnet-5-5",
	}
	prov, err := openProviders(context.Background(), discard(), src)
	if err != nil {
		t.Fatal(err)
	}
	var cfg hub.Config
	prov.hubConfig(&cfg, &hub.Deps{})
	p := prov.info
	if p.STT.Provider != "openai" || p.STT.URL != "http://stt.example.lan/v1" || p.STT.Model != "m1" || p.STT.Language != "ru" ||
		p.STT.Prompt != "builtin" || cfg.SpeachesModel != "m1" || cfg.SpeachesURL != "http://stt.example.lan/v1" {
		t.Fatalf("STT: %+v", p.STT)
	}
	if p.TTS.Provider != "stream" || p.TTS.Language != "Russian" || p.TTS.SampleRate != 24000 || cfg.TTSVoice != "Eugene" ||
		cfg.TTSURL != "ws://tts.example.lan/v1/audio/speech/stream" {
		t.Fatalf("TTS: %+v voice %q", p.TTS, cfg.TTSVoice)
	}
	if p.LLM.Provider != "anthropic" || p.LLM.Model != "claude-sonnet-5-5" || p.LLM.Effort != "low" ||
		cfg.LLMModel != "claude-sonnet-5-5" || cfg.LLMEffort != "low" || cfg.Providers.LLM != "anthropic" ||
		len(cfg.Providers.NotConfigured) != 0 {
		t.Fatalf("LLM: %+v %+v", p.LLM, cfg.Providers)
	}
}

// A provider value that cannot be parsed stops the start with the key's name.
func TestOpenProvidersErrors(t *testing.T) {
	for _, c := range []struct{ key, value, want string }{
		{"TTS_PROVIDER", "piper", "TTS_PROVIDER"},
		{"TTS_SAMPLE_RATE", "fast", "TTS_SAMPLE_RATE"},
		{"LLM_PROVIDER", "gemini", "LLM_PROVIDER"},
		{"SPEACHES_URL", "stt.example.lan", "STT_URL"},
	} {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			src := settings.Map{"SPEACHES_URL": "http://stt.example.lan/v1", "TTS_URL": "ws://tts.example.lan/v1/audio/speech/stream"}
			src[c.key] = c.value
			_, err := openProviders(context.Background(), discard(), src)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want %q", err, c.want)
			}
		})
	}
}

func speechName(p providerSet) string {
	n := func(v any) string {
		if x, ok := v.(interface{ Provider() string }); ok {
			return x.Provider()
		}
		return "?"
	}
	return n(p.TTS) + "/" + n(p.STT)
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// An unknown provider prevents starting and saving settings (checkHubConfig is the admin check),
// and its error stands where it stood while hub.ConfigFrom parsed the providers: after numbers and
// durations, before HASS_URL.
func TestHubConfigProviderErrorOrder(t *testing.T) {
	err := checkHubConfig(settings.Map{"CHESHIRE_SELFTEST_INTERVAL": "often", "LLM_PROVIDER": "bogus", "HASS_TOKEN": "t"})
	if err == nil {
		t.Fatal("bogus LLM_PROVIDER accepted")
	}
	msg := err.Error()
	i, j, k := strings.Index(msg, "CHESHIRE_SELFTEST_INTERVAL"), strings.Index(msg, "LLM_PROVIDER"), strings.Index(msg, "HASS_URL")
	if i < 0 || j < 0 || k < 0 || i > j || j > k {
		t.Fatalf("order of errors: %q", msg)
	}
	if err := checkHubConfig(settings.Map{}); err != nil {
		t.Fatalf("empty settings: %v", err)
	}
}
