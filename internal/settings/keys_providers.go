package settings

// keys_providers.go: the agent's model, speech recognition and synthesis, web search. The file of
// the PROVIDERS branch (docs/architecture.md §6, docs/providers.md). The STT and TTS names are
// new, the current ones became their Aliases. Each provider has its own old LLM key and model
// (ANTHROPIC_API_KEY, NEBIUS_API_KEY, CLAUDE_MODEL, MODEL), so they are separate keys, not
// aliases, and internal/providers makes the choice "new name, then the provider's old name, then
// its default".

// Values of LLM_PROVIDER, TTS_PROVIDER and LLM_EFFORT (internal/providers checks them too).
var (
	llmProviders = []string{"anthropic", "openai"}
	ttsProviders = []string{"stream", "openai"}
	llmEfforts   = []string{"low", "medium", "high", "xhigh", "max"}
)

func init() {
	Register(
		// The agent's model.
		Key{Name: "LLM_PROVIDER", Group: GroupLLM, Type: TypeEnum, Options: llmProviders,
			Doc: "LLM provider: anthropic or openai (any OpenAI-compatible Chat Completions server); empty picks one by the keys that are set."},
		Key{Name: "LLM_API_KEY", Group: GroupLLM, Secret: true,
			Doc: "API key of the LLM provider; optional for an OpenAI-compatible server on your own network (Ollama, vLLM)."},
		Key{Name: "LLM_MODEL", Group: GroupLLM,
			Doc: "Model name; empty means claude-haiku-5-5 for anthropic; openai needs one (except the legacy Token Factory path)."},
		Key{Name: "LLM_EFFORT", Group: GroupLLM, Type: TypeEnum, Default: "low", Options: llmEfforts,
			Aliases: []string{"CLAUDE_EFFORT"}, Doc: "Reasoning effort of Claude models."},
		Key{Name: "LLM_BASE_URL", Group: GroupLLM, Type: TypeURL,
			Doc: "API base URL: an OpenAI-compatible …/v1 (Ollama http://host:11434/v1, vLLM) or an Anthropic-compatible proxy; empty means the provider's own (https://api.openai.com/v1 for openai)."},
		Key{Name: "ANTHROPIC_API_KEY", Group: GroupLLM, Secret: true,
			Doc: "Legacy: Anthropic API key, used when LLM_API_KEY is empty; on its own it selects anthropic."},
		Key{Name: "CLAUDE_MODEL", Group: GroupLLM, Default: "claude-haiku-5-5",
			Doc: "Legacy: Claude model, used when LLM_MODEL is empty."},
		Key{Name: "NEBIUS_API_KEY", Group: GroupLLM, Secret: true,
			Doc: "Legacy: API key of the OpenAI-compatible provider, used when LLM_API_KEY is empty; on its own (without ANTHROPIC_API_KEY) it selects openai."},
		Key{Name: "MODEL", Group: GroupLLM, Default: "deepseek-ai/DeepSeek-V4.1-Flash",
			Doc: "Legacy: Chat Completions model, used when LLM_MODEL is empty."},
		Key{Name: "TOKENFACTORY_BASE_URL", Group: GroupLLM, Type: TypeURL, Default: "https://api.tokenfactory.nebius.com/v1",
			Doc: "Legacy: Chat Completions base URL, used when LLM_BASE_URL is empty; NEBIUS_API_KEY without it means Token Factory."},

		// Recognition.
		Key{Name: "STT_URL", Group: GroupSpeech, Type: TypeURL, Aliases: []string{"SPEACHES_URL"},
			Doc: "Base URL (…/v1) of an OpenAI-compatible /audio/transcriptions that accepts Ogg/Opus (speaches, faster-whisper-server, OpenAI)."},
		Key{Name: "STT_MODEL", Group: GroupSpeech, Default: "deepdml/faster-whisper-large-v3-turbo-ct2",
			Aliases: []string{"SPEACHES_MODEL"}, Doc: "STT model name (whisper-1 for OpenAI)."},
		Key{Name: "STT_API_KEY", Group: GroupSpeech, Secret: true, Doc: "STT API key; empty sends none."},
		Key{Name: "STT_LANGUAGE", Group: GroupSpeech, Default: "ru",
			Doc: "Language hint (ISO 639-1); auto lets the server detect it."},
		Key{Name: "STT_PROMPT", Group: GroupSpeech, Type: TypeText,
			Doc: "Initial prompt of the recogniser; empty means the built-in Russian command vocabulary, off sends none."},

		// Synthesis.
		Key{Name: "TTS_PROVIDER", Group: GroupSpeech, Type: TypeEnum, Options: ttsProviders,
			Doc: "TTS protocol: stream (WebSocket …/audio/speech/stream) or openai (POST /audio/speech); empty picks by TTS_URL."},
		Key{Name: "TTS_URL", Group: GroupSpeech, Type: TypeURL,
			Doc: "TTS endpoint: ws(s)://…/v1/audio/speech/stream for stream, …/v1 for openai."},
		Key{Name: "TTS_VOICE", Group: GroupSpeech, Doc: "TTS voice; empty means the server's default (alloy for openai)."},
		Key{Name: "TTS_MODEL", Group: GroupSpeech,
			Doc: "TTS model; empty means tts-1 for openai and the server's choice for stream."},
		Key{Name: "TTS_API_KEY", Group: GroupSpeech, Secret: true, Doc: "TTS API key; empty sends none."},
		Key{Name: "TTS_SAMPLE_RATE", Group: GroupSpeech, Type: TypeInt, Default: "24000",
			Doc: "Sample rate of the PCM the TTS server returns; anything but 24000 is resampled."},
		Key{Name: "TTS_LANGUAGE", Group: GroupSpeech, Default: "Russian",
			Doc: "Language field of the stream protocol (openai has none)."},

		// Web search and conversation.
		Key{Name: "TAVILY_API_KEY", Group: GroupLLM, Secret: true, Doc: "Tavily key for web search; empty turns it off."},
		Key{Name: "TAVILY_SEARCH_DEPTH", Group: GroupLLM, Default: "fast", Doc: "Tavily search depth."},
		Key{Name: "ALICE_CONVERSATION_IDLE", Group: GroupLLM, Type: TypeDuration, Default: "10m",
			Doc: "Silence after which a conversation starts over."},
		Key{Name: "ALICE_MAX_SEARCHES", Group: GroupLLM, Type: TypeInt, Default: "3",
			Doc: "Web searches allowed per turn."},
	)
}
