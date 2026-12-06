# Providers: LLM, speech recognition, speech synthesis

The hub needs three services for a voice turn: a **model** that answers (LLM), a **recogniser**
that turns the speaker's audio into text (STT) and a **synthesiser** that speaks the answer
(TTS). Each is chosen by settings: environment variables, or the **Providers** page of the web
UI when the hub has a settings store ([architecture.md §3, §6](architecture.md)).

| Kind | Providers | Protocol |
|---|---|---|
| LLM | `anthropic` | Anthropic Messages API (Claude), effort, thinking replay |
| LLM | `openai` | OpenAI-compatible Chat Completions with streaming and tool calls: OpenAI (default), Ollama, vLLM, LiteLLM, Nebius Token Factory, … |
| STT | `openai` | OpenAI-compatible `POST /audio/transcriptions` that accepts Ogg/Opus: speaches, faster-whisper-server, OpenAI |
| TTS | `stream` | WebSocket `…/v1/audio/speech/stream` (vLLM-Omni protocol, e.g. Qwen3-TTS), one session per answer |
| TTS | `openai` | OpenAI-compatible `POST /audio/speech` with `response_format: pcm`, read as a stream: OpenAI, speaches (Kokoro), Kokoro-FastAPI, LocalAI |

The hub works with PCM s16 mono at 24 kHz. A TTS server that returns another rate is resampled
(`TTS_SAMPLE_RATE`).

## Settings

Values come from the environment first, then from the settings store, then from the defaults
below. A key set in the environment is read-only in the UI. Settings are read when the hub
starts: a change saved in the UI applies after a restart.

### LLM

| Key | Default | Meaning |
|---|---|---|
| `LLM_PROVIDER` | empty = auto | `anthropic` or `openai` |
| `LLM_API_KEY` | — (secret) | API key; optional for `openai` with your own `LLM_BASE_URL` |
| `LLM_MODEL` | `claude-haiku-5-5` (anthropic); none for openai, except `deepseek-ai/DeepSeek-V4.1-Flash` on the legacy Token Factory path | model name |
| `LLM_EFFORT` | `low` | effort of Claude models: `low`, `medium`, `high`, `xhigh`, `max`; old name `CLAUDE_EFFORT` |
| `LLM_BASE_URL` | the provider's own (`https://api.openai.com/v1` for openai) | `…/v1` of an OpenAI-compatible server, or an Anthropic-compatible proxy |

Older names keep working, each for its own provider; the new name wins when both are set:

| Provider | API key | Model | Base URL |
|---|---|---|---|
| `anthropic` | `LLM_API_KEY`, then `ANTHROPIC_API_KEY` | `LLM_MODEL`, then `CLAUDE_MODEL` | `LLM_BASE_URL` |
| `openai` | `LLM_API_KEY`, then `NEBIUS_API_KEY` | `LLM_MODEL`, then `MODEL` | `LLM_BASE_URL`, then `TOKENFACTORY_BASE_URL`; then Token Factory if the key is `NEBIUS_API_KEY`, otherwise `https://api.openai.com/v1` |

**Auto selection** (`LLM_PROVIDER` empty), first match wins:

1. `LLM_API_KEY` starting with `sk-ant-` → `anthropic`; any other `LLM_API_KEY` → `openai`;
2. `ANTHROPIC_API_KEY` → `anthropic` (this is how the hub always chose Claude);
3. `NEBIUS_API_KEY` or `LLM_BASE_URL` → `openai`;
4. nothing → the model is **not configured**.

With `openai`, a key never leaves for a third party by default: `LLM_API_KEY` without
`LLM_BASE_URL` goes to `https://api.openai.com/v1`. Nebius Token Factory is used only on the
legacy path, i.e. when the key is `NEBIUS_API_KEY` or `TOKENFACTORY_BASE_URL` is set. A base URL
of your own server needs no key (Ollama, vLLM on your network). Every `openai` setup outside
that legacy path needs `LLM_MODEL`: there is no default model to guess.

### Speech recognition

| Key | Default | Meaning |
|---|---|---|
| `STT_URL` | — | base URL (`…/v1`) of `/audio/transcriptions`; old name `SPEACHES_URL` |
| `STT_MODEL` | `deepdml/faster-whisper-large-v3-turbo-ct2` | model; `whisper-1` for OpenAI; old name `SPEACHES_MODEL` |
| `STT_API_KEY` | — (secret) | sent as `Authorization: Bearer` |
| `STT_LANGUAGE` | `ru` | language hint; `auto` lets the server detect it |
| `STT_PROMPT` | built-in | initial prompt; empty = the built-in Russian command vocabulary, `off` = none |

The hub sends the turn's Ogg/Opus as is, with `vad_filter` and `response_format=verbose_json`
(speaches: segment scores clean up decoder loops). A server that answers 400 to those fields
gets the same request with only `model`, `language`, `prompt` and `response_format=json`, and
the hub keeps talking to it that way.

### Speech synthesis

| Key | Default | Meaning |
|---|---|---|
| `TTS_PROVIDER` | by `TTS_URL` | `stream` for `ws://`/`wss://` URLs or paths ending in `/speech/stream`, otherwise `openai` |
| `TTS_URL` | — | `stream`: the full `…/v1/audio/speech/stream`; `openai`: `…/v1` or the full `…/audio/speech` |
| `TTS_VOICE` | server's default; `alloy` for `openai` | voice |
| `TTS_MODEL` | `tts-1` for `openai`; not sent for `stream` | model |
| `TTS_API_KEY` | — (secret) | `Authorization: Bearer` (on the WebSocket handshake for `stream`) |
| `TTS_SAMPLE_RATE` | `24000` | rate of the PCM the server returns; anything else is resampled to 24 kHz |
| `TTS_LANGUAGE` | `Russian` | `language` of the `stream` session config (`openai` has no such field) |

The fixed-phrase cache of the hub ([operations.md](operations.md), "When synthesis is down") is
keyed by the voice; with `openai` the key also includes the model, so a change of either never
plays old audio.

## Examples

Claude (what the hub has always done with `ANTHROPIC_API_KEY`):

```sh
LLM_API_KEY=sk-ant-…            # or ANTHROPIC_API_KEY
LLM_MODEL=claude-sonnet-5-5     # optional
```

OpenAI:

```sh
LLM_API_KEY=sk-…               # without LLM_BASE_URL an openai key goes to api.openai.com
LLM_MODEL=gpt-5-mini
STT_URL=https://api.openai.com/v1
STT_MODEL=whisper-1
STT_API_KEY=sk-…
TTS_URL=https://api.openai.com/v1
TTS_MODEL=gpt-4o-mini-tts
TTS_VOICE=alloy
TTS_API_KEY=sk-…
```

Ollama on the same machine (a model with tool calling):

```sh
LLM_BASE_URL=http://host.docker.internal:11434/v1
LLM_MODEL=qwen3:8b
```

vLLM: the same with its `…/v1` and the served model name. Nebius Token Factory: `NEBIUS_API_KEY`
alone (legacy path), or `LLM_API_KEY` and `LLM_MODEL` with
`LLM_BASE_URL=https://api.tokenfactory.nebius.com/v1`.

speaches for both speech directions: the compose profiles `whisper` and `tts` in
[docker-compose.yml](../docker-compose.yml), set up as described in
[self-hosting.md](self-hosting.md#speech). Its Piper voices include Russian ones (the profile's
default is `speaches-ai/piper-ru_RU-irina-medium`, `TTS_SAMPLE_RATE=22050`); Kokoro has no
Russian voice. For another language than Russian also set `STT_LANGUAGE` and `STT_PROMPT=off`.

## When a provider is not configured

The hub starts anyway. Calls to the missing provider fail with "provider not configured: set
`<KEY>`", and the hub's fallbacks answer: a cached or generic phrase, or an earcon. The start
log has a WARN per missing provider, the self-test reports it in `not_configured`, and the
Providers page shows a banner. Only a value that cannot be understood (an unknown provider, a
bad URL, a sample rate that is not a number) stops the hub with exit code 2 and the key's name.

## Health

The hub's self-test ([operations.md](operations.md), "Self-test") synthesises a phrase,
recognises it, and also checks the model without spending tokens: `GET /v1/models/{model}`
for Anthropic, `GET /models` for OpenAI-compatible servers (a model missing from that list is
a warning, not a failure: not every server lists everything it serves). The result is in
`overview.hub.selftest` (`tts_provider`, `stt_provider`, `llm_provider`, `llm_ok`, `llm_ms`,
`not_configured`, `warning`) and in `cheshire_hub_selftest_ok{stage="llm"}`.

Spans `stt`, `tts` and `llm.call` carry `cheshire.provider`; the metrics `hub.stt.*` and
`hub.tts.*` have a `provider` label (`openai`, `stream`, `none`; `station` for recognition on
the speaker).

## UI and its API

The **Providers** page (admin only) shows what the hub runs with, where every value comes from
(environment, store, default) and the last self-test; it edits the new keys and lists the old
names that are still in use (only those that are set; a stored one can be erased there). A fourth
card, **Web search** (kind `search`), holds `TAVILY_API_KEY`, `TAVILY_SEARCH_DEPTH` and
`ALICE_MAX_SEARCHES`; the model card also has `ALICE_CONVERSATION_IDLE`. These have no test and
no "running" block, and a change of them also sets `restart_required`.

- `GET /ui/api/providers` → `{writable, running, configured, error, restart_required, settings}`.
  `running` and `configured` are the provider info (provider, model, effort, URL, voice, which
  key supplied the model and the API key, what is missing); `settings` lists every provider key
  with `type`, `options`, `default`, `doc`, `secret`, `set`, `source` (`env` | `store`),
  `env_name` (the name it has in the environment, an old one included), `read_only`,
  `stored_too` (set in the environment and also stored: the stored value takes over once the
  variable is removed) and, for non-secrets, `value`. **Secret values are never returned**, only
  `set`. `kind` is `llm`, `stt`, `tts` or `search`.
- `POST /ui/api/providers/test {kind: "llm"|"stt"|"tts", values?, clear?}` runs one round trip
  with the given values over the current ones, without saving: for the LLM the key check and a
  one-word answer, for speech the test phrase synthesised and recognised. Answer:
  `{kind, provider, ok, steps: [{name, ok, ms, detail, error}], warning}`.
- `POST /ui/api/providers/save {values, clear}` writes into the settings store (409 without one,
  or for a key set in the environment; 400 for a value that cannot be understood). An empty
  string for a secret means "unchanged"; an empty non-secret erases it. Answer:
  `{ok, restart_required, cleared, configured}`.

**Keys only go where they were typed.** When the address or provider of a kind changes and its
API key is not typed again, the saved key is not sent to the new address by a test, and a save
erases it (`cleared`). A key from the environment cannot be erased that way: the save is refused
until the address is changed in the environment too. Otherwise anyone with access to the page
could read a saved key by pointing its provider at their own server.

The store implements `providers.SettingsWriter` (`SetSetting(ctx, key, value)`, empty value =
delete) and `providers.SettingsReader` (the stored values as they are now) on the settings source
it gives the hub; without it the page shows and tests but does not save. The hub itself reads
settings once at start, so the page shows a saved change together with "restart required".
