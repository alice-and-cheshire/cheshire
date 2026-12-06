package providers

import (
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
)

// Every combination of "new name, the provider's old name, default value".
func TestResolveLLM(t *testing.T) {
	for _, c := range []struct {
		name string
		src  settings.Map
		want LLMConfig
	}{
		{"nothing", settings.Map{}, LLMConfig{Missing: "LLM_API_KEY (or ANTHROPIC_API_KEY / NEBIUS_API_KEY)"}},
		{"legacy anthropic (the owner's hub)", settings.Map{"ANTHROPIC_API_KEY": "a", "NEBIUS_API_KEY": "n", "CLAUDE_MODEL": "claude-sonnet-5-5"},
			LLMConfig{Provider: Anthropic, Model: "claude-sonnet-5-5", Effort: "low", APIKey: "a", ModelKey: "CLAUDE_MODEL", APIKeyKey: "ANTHROPIC_API_KEY"}},
		{"legacy anthropic defaults", settings.Map{"ANTHROPIC_API_KEY": "a", "CLAUDE_EFFORT": "medium"},
			LLMConfig{Provider: Anthropic, Model: llm.DefaultClaudeModel, Effort: "medium", APIKey: "a", APIKeyKey: "ANTHROPIC_API_KEY"}},
		{"legacy token factory", settings.Map{"NEBIUS_API_KEY": "n"},
			LLMConfig{Provider: OpenAI, Model: llm.DefaultChatModel, BaseURL: TokenFactoryURL, APIKey: "n", APIKeyKey: "NEBIUS_API_KEY"}},
		{"legacy llm-gate", settings.Map{"NEBIUS_API_KEY": "n", "MODEL": "qwen", "TOKENFACTORY_BASE_URL": "http://gate:8000/v1/"},
			LLMConfig{Provider: OpenAI, Model: "qwen", BaseURL: "http://gate:8000/v1", APIKey: "n", ModelKey: "MODEL", APIKeyKey: "NEBIUS_API_KEY"}},
		{"new key wins over legacy", settings.Map{"LLM_PROVIDER": "anthropic", "LLM_API_KEY": "new", "ANTHROPIC_API_KEY": "old", "LLM_MODEL": "claude-opus-5-5", "CLAUDE_MODEL": "x", "LLM_EFFORT": "high"},
			LLMConfig{Provider: Anthropic, Model: "claude-opus-5-5", Effort: "high", APIKey: "new", ModelKey: "LLM_MODEL", APIKeyKey: "LLM_API_KEY"}},
		{"auto by key prefix", settings.Map{"LLM_API_KEY": "sk-ant-api03-x"},
			LLMConfig{Provider: Anthropic, Model: llm.DefaultClaudeModel, Effort: "low", APIKey: "sk-ant-api03-x", APIKeyKey: "LLM_API_KEY"}},
		{"auto openai key", settings.Map{"LLM_API_KEY": "sk-proj", "LLM_BASE_URL": "https://api.openai.com/v1", "LLM_MODEL": "gpt-5-mini"},
			LLMConfig{Provider: OpenAI, Model: "gpt-5-mini", BaseURL: "https://api.openai.com/v1", APIKey: "sk-proj", ModelKey: "LLM_MODEL", APIKeyKey: "LLM_API_KEY"}},
		{"ollama without a key", settings.Map{"LLM_BASE_URL": "http://ollama:11434/v1", "LLM_MODEL": "qwen3:8b"},
			LLMConfig{Provider: OpenAI, Model: "qwen3:8b", BaseURL: "http://ollama:11434/v1", ModelKey: "LLM_MODEL"}},
		{"ollama without a model", settings.Map{"LLM_PROVIDER": "openai", "LLM_BASE_URL": "http://ollama:11434/v1"},
			LLMConfig{Missing: "LLM_MODEL", BaseURL: "http://ollama:11434/v1"}},
		{"explicit openai, legacy anthropic key ignored", settings.Map{"LLM_PROVIDER": "openai", "ANTHROPIC_API_KEY": "a"},
			LLMConfig{Missing: "LLM_API_KEY (or NEBIUS_API_KEY), or LLM_BASE_URL of your own server", BaseURL: OpenAIURL}},
		// A new key without an address goes only to OpenAI, not Token Factory, and there is no
		// model to guess.
		{"openai key alone goes to openai", settings.Map{"LLM_API_KEY": "sk-proj-x"},
			LLMConfig{Missing: "LLM_MODEL", BaseURL: OpenAIURL, APIKey: "sk-proj-x", APIKeyKey: "LLM_API_KEY"}},
		{"openai key and model", settings.Map{"LLM_API_KEY": "sk-proj-x", "LLM_MODEL": "gpt-5-mini"},
			LLMConfig{Provider: OpenAI, Model: "gpt-5-mini", BaseURL: OpenAIURL, APIKey: "sk-proj-x", ModelKey: "LLM_MODEL", APIKeyKey: "LLM_API_KEY"}},
		{"new key with legacy address", settings.Map{"LLM_API_KEY": "k", "TOKENFACTORY_BASE_URL": TokenFactoryURL},
			LLMConfig{Provider: OpenAI, Model: llm.DefaultChatModel, BaseURL: TokenFactoryURL, APIKey: "k", APIKeyKey: "LLM_API_KEY"}},
		{"legacy key with own server needs a model", settings.Map{"NEBIUS_API_KEY": "n", "LLM_BASE_URL": "http://ollama:11434/v1"},
			LLMConfig{Missing: "LLM_MODEL", BaseURL: "http://ollama:11434/v1", APIKey: "n", APIKeyKey: "NEBIUS_API_KEY"}},
		{"explicit anthropic without a key", settings.Map{"LLM_PROVIDER": "anthropic", "NEBIUS_API_KEY": "n"},
			LLMConfig{Missing: "LLM_API_KEY (or ANTHROPIC_API_KEY)"}},
		{"anthropic proxy", settings.Map{"LLM_PROVIDER": "anthropic", "LLM_API_KEY": "k", "LLM_BASE_URL": "https://proxy.example/anthropic"},
			LLMConfig{Provider: Anthropic, Model: llm.DefaultClaudeModel, Effort: "low", BaseURL: "https://proxy.example/anthropic", APIKey: "k", APIKeyKey: "LLM_API_KEY"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := ResolveLLM(c.src)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
	for _, bad := range []settings.Map{
		{"LLM_PROVIDER": "gemini"},
		{"ANTHROPIC_API_KEY": "a", "LLM_EFFORT": "turbo"},
		{"ANTHROPIC_API_KEY": "a", "CLAUDE_EFFORT": "turbo"},
		{"LLM_BASE_URL": "ollama:11434"},
	} {
		if _, err := ResolveLLM(bad); err == nil {
			t.Errorf("%v: want an error", bad)
		}
	}
}

func TestResolveSpeech(t *testing.T) {
	stt, err := ResolveSTT(settings.Map{"SPEACHES_URL": "http://whisper:8000/v1/", "SPEACHES_MODEL": "m"})
	if err != nil || stt.Provider != OpenAI || stt.URL != "http://whisper:8000/v1" || stt.Model != "m" ||
		stt.Language != "ru" || stt.Prompt != speech.DefaultPrompt || stt.PromptOff {
		t.Fatalf("old names: %+v %v", stt, err)
	}
	stt, _ = ResolveSTT(settings.Map{"STT_URL": "https://api.openai.com/v1", "SPEACHES_URL": "http://old", "STT_LANGUAGE": "auto", "STT_PROMPT": "off", "STT_API_KEY": "k"})
	if stt.URL != "https://api.openai.com/v1" || stt.Language != "" || !stt.PromptOff || stt.Prompt != "" || stt.APIKey != "k" {
		t.Fatalf("new names: %+v", stt)
	}
	if stt, _ := ResolveSTT(settings.Map{}); stt.Configured() || stt.Missing != "STT_URL" {
		t.Fatalf("without an address: %+v", stt)
	}
	if _, err := ResolveSTT(settings.Map{"STT_URL": "ws://x"}); err == nil {
		t.Fatal("ws:// for STT")
	}

	for _, c := range []struct {
		src      settings.Map
		provider string
	}{
		{settings.Map{"TTS_URL": "ws://tts:8000/v1/audio/speech/stream"}, TTSStream},
		{settings.Map{"TTS_URL": "https://tts.example/v1/audio/speech/stream"}, TTSStream},
		{settings.Map{"TTS_URL": "http://speaches:8000/v1"}, OpenAI},
		{settings.Map{"TTS_URL": "http://tts:8000/v1/audio/speech/stream", "TTS_PROVIDER": "openai"}, OpenAI},
	} {
		got, err := ResolveTTS(c.src)
		if err != nil || got.Provider != c.provider {
			t.Errorf("%v: %+v %v", c.src, got, err)
		}
	}
	tts, _ := ResolveTTS(settings.Map{"TTS_URL": "ws://tts/v1/audio/speech/stream", "TTS_VOICE": "Eugene"})
	if tts.Language != "Russian" || tts.SampleRate != 24000 || tts.Model != "" || tts.CacheVoice() != "Eugene" {
		t.Fatalf("speech stream by default: %+v", tts)
	}
	tts, _ = ResolveTTS(settings.Map{"TTS_URL": "http://speaches/v1", "TTS_SAMPLE_RATE": "22050"})
	if tts.Model != speech.DefaultOpenAITTSModel || tts.Voice != speech.DefaultOpenAITTSVoice || tts.Language != "" ||
		tts.SampleRate != 22050 || !strings.HasPrefix(tts.CacheVoice(), "openai/") {
		t.Fatalf("openai by default: %+v", tts)
	}
	for _, bad := range []settings.Map{
		{"TTS_URL": "http://x", "TTS_PROVIDER": "piper"},
		{"TTS_URL": "http://x", "TTS_SAMPLE_RATE": "abc"},
		{"TTS_URL": "http://x", "TTS_SAMPLE_RATE": "100"},
		{"TTS_URL": "ws://x", "TTS_PROVIDER": "openai"},
	} {
		if _, err := ResolveTTS(bad); err == nil {
			t.Errorf("%v: want an error", bad)
		}
	}
}

// The old speech names are aliases in the catalog: the UI shows one key, both work.
func TestSpeechAliases(t *testing.T) {
	for key, alias := range map[string]string{"STT_URL": "SPEACHES_URL", "STT_MODEL": "SPEACHES_MODEL", "LLM_EFFORT": "CLAUDE_EFFORT"} {
		k, ok := settings.Get(key)
		if !ok || len(k.Aliases) != 1 || k.Aliases[0] != alias {
			t.Errorf("%s: %+v", key, k)
		}
	}
	for _, key := range Keys() {
		if _, ok := settings.Get(key); !ok {
			t.Errorf("%s not in the catalog", key)
		}
	}
}

func TestInfoHidesKeys(t *testing.T) {
	c, err := Resolve(settings.Map{"ANTHROPIC_API_KEY": "sk-ant-secret", "STT_URL": "http://s", "STT_API_KEY": "stt-secret",
		"TTS_URL": "http://t", "TTS_API_KEY": "tts-secret"})
	if err != nil {
		t.Fatal(err)
	}
	i := c.Info()
	if s := strings.Join([]string{i.LLM.Provider, i.LLM.Model, i.STT.URL, i.TTS.URL}, " "); strings.Contains(s, "secret") {
		t.Fatal(s)
	}
	if !i.STT.HasKey || !i.TTS.HasKey || i.LLM.APIKeyKey != "ANTHROPIC_API_KEY" || len(i.Missing()) != 0 {
		t.Fatalf("%+v", i)
	}
}
