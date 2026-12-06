import type { ProviderChange, ProvidersView, TestResult } from "./providers";

// Mock of the providers page for `VITE_MOCK=1 npm run dev`: a store in memory, a key from the
// "environment" is read-only, the check answers with success after half a second.

const view: ProvidersView = {
  writable: true,
  restart_required: false,
  running: {
    llm: { provider: "anthropic", model: "claude-haiku-5-5", effort: "low", api_key_key: "ANTHROPIC_API_KEY" },
    stt: { provider: "openai", url: "http://stt.example.lan:8000/v1", model: "deepdml/faster-whisper-large-v3-turbo-ct2", language: "ru", prompt: "builtin", has_key: false },
    tts: { provider: "stream", url: "ws://tts.example.lan:8000/v1/audio/speech/stream", sample_rate: 24000, language: "Russian", has_key: false },
  },
  settings: [
    { key: "LLM_PROVIDER", kind: "llm", type: "enum", options: ["anthropic", "openai"], doc: "LLM provider: anthropic or openai; empty picks one by the keys that are set.", set: false },
    { key: "LLM_API_KEY", kind: "llm", type: "string", doc: "API key of the LLM provider.", secret: true, set: false },
    { key: "LLM_MODEL", kind: "llm", type: "string", doc: "Model name.", set: false },
    { key: "LLM_EFFORT", kind: "llm", type: "enum", options: ["low", "medium", "high", "xhigh", "max"], default: "low", doc: "Reasoning effort of Claude models.", set: false },
    { key: "LLM_BASE_URL", kind: "llm", type: "url", doc: "API base URL.", set: false },
    { key: "ANTHROPIC_API_KEY", kind: "llm", legacy: true, type: "string", doc: "Legacy: Anthropic API key.", secret: true, set: true, source: "env", env_name: "ANTHROPIC_API_KEY", read_only: true },
    { key: "CLAUDE_MODEL", kind: "llm", legacy: true, type: "string", default: "claude-haiku-5-5", doc: "Legacy: Claude model.", set: false },
    { key: "STT_URL", kind: "stt", type: "url", doc: "Base URL of /audio/transcriptions.", set: true, value: "http://stt.example.lan:8000/v1", source: "env", env_name: "SPEACHES_URL", read_only: true },
    { key: "STT_MODEL", kind: "stt", type: "string", default: "deepdml/faster-whisper-large-v3-turbo-ct2", doc: "STT model name.", set: false },
    { key: "STT_API_KEY", kind: "stt", type: "string", doc: "STT API key.", secret: true, set: false },
    { key: "STT_LANGUAGE", kind: "stt", type: "string", default: "ru", doc: "Language hint; auto lets the server detect it.", set: false },
    { key: "STT_PROMPT", kind: "stt", type: "text", doc: "Initial prompt; empty means built-in, off sends none.", set: false },
    { key: "TTS_PROVIDER", kind: "tts", type: "enum", options: ["stream", "openai"], doc: "TTS protocol.", set: false },
    { key: "TTS_URL", kind: "tts", type: "url", doc: "TTS endpoint.", set: true, value: "ws://tts.example.lan:8000/v1/audio/speech/stream", source: "store" },
    { key: "TTS_VOICE", kind: "tts", type: "string", doc: "TTS voice.", set: false },
    { key: "TTS_MODEL", kind: "tts", type: "string", doc: "TTS model.", set: false },
    { key: "TTS_API_KEY", kind: "tts", type: "string", doc: "TTS API key.", secret: true, set: false },
    { key: "TTS_SAMPLE_RATE", kind: "tts", type: "int", default: "24000", doc: "Sample rate the TTS server returns.", set: false },
    { key: "TTS_LANGUAGE", kind: "tts", type: "string", default: "Russian", doc: "Language of the stream protocol.", set: false },
    { key: "ALICE_CONVERSATION_IDLE", kind: "llm", type: "duration", default: "10m", doc: "Silence after which a conversation starts over.", set: false },
    { key: "TAVILY_API_KEY", kind: "search", type: "string", doc: "Tavily key for web search; empty turns it off.", secret: true, set: true, source: "env", env_name: "TAVILY_API_KEY", read_only: true, stored_too: true },
    { key: "TAVILY_SEARCH_DEPTH", kind: "search", type: "string", default: "fast", doc: "Tavily search depth.", set: false },
    { key: "ALICE_MAX_SEARCHES", kind: "search", type: "int", default: "3", doc: "Web searches allowed per turn.", set: false },
  ],
};

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

export async function providersMock(input: string, init: RequestInit): Promise<Response> {
  const body = init.body ? (JSON.parse(String(init.body)) as ProviderChange) : {};
  if (input === "/ui/api/providers") return json(view);
  if (input === "/ui/api/providers/save") {
    for (const [k, v] of Object.entries(body.values ?? {})) {
      const s = view.settings.find((x) => x.key === k);
      if (!s) return json({ error: `${k}: not a provider setting` }, 400);
      s.set = v !== "";
      s.source = v !== "" ? "store" : undefined;
      if (!s.secret) s.value = v || undefined;
    }
    for (const k of body.clear ?? []) {
      const s = view.settings.find((x) => x.key === k);
      if (s) Object.assign(s, { set: false, source: undefined, value: undefined });
    }
    view.restart_required = true;
    return json({ ok: true, restart_required: true, configured: view.running });
  }
  if (input === "/ui/api/providers/test") {
    await new Promise((r) => setTimeout(r, 500));
    const kind = body.kind ?? "llm";
    if (kind === "search") return json({ error: "kind: want llm, stt or tts (search has no test)" }, 400);
    const res: TestResult = kind === "llm"
      ? { kind, provider: "anthropic", ok: true, steps: [{ name: "check", ok: true, ms: 180 }, { name: "generate", ok: true, ms: 920, detail: "Работаю." }] }
      : { kind, provider: kind === "tts" ? "stream" : "openai", ok: true, steps: [{ name: "tts", ok: true, ms: 640, detail: "2.1s" }, { name: "stt", ok: true, ms: 310, detail: "Проверка связи. Колонка слышит и говорит." }] };
    return json(res);
  }
  return json({ error: "not found" }, 404);
}
