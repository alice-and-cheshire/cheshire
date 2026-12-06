# Hand-written code vs. libraries (2026-12-05)

Commit `dc61cc6` (`ws/refactor`, detached). The question: "a lot of code here is hand-written; which
libraries could be integrated?" No production code was changed. Every candidate library was looked up
on the Go module proxy, GitHub and npm on 2026-12-05. It was fetched into a throw-away module cache to
count its dependencies and to build size probes for the speaker. None was added to `go.mod`.

## Status (2026-12-06, `ws/next`)

What was done from this review; commits and numbers in [progress.md](progress.md), "Libraries and
the audit fixes".

| # | Item | Status |
|--:|---|---|
| 1 | `x/oauth2` for Spotify | done earlier (`77e253e`), `cmd/spotify-auth` deleted |
| 2 | `protodelim` IPC framing, `unix.Reboot` | done: a 2 KB read allocates once instead of twice, a write not at all; the empty-frame error is kept |
| 3 | ESLint (`react-hooks`), then TanStack Query | done: the full recommended rule set, zero findings and zero disables; polling, the MCP cache, the turns head and "who am I" on the query cache. `useAction` stays as it is (a busy flag and a toast) |
| 4 | tygo | partly: the overview, telemetry, history and log types are generated (`make ui-types`); auth, users, settings, the station registry, Spotify accounts, voices, turns, MCP and providers are still hand-written (their response structs are unexported or anonymous) |
| 5 | `openai-go` | not done (CONSIDER, not accepted) |
| 6 | `testing/synctest` | done: both Clock interfaces are gone; the timer scheduler keeps an injectable `now` for its dated tests |
| 7 | gonum FFT | not done (needs a speaker) |
| 8 | one golden helper | done: `internal/golden` (in-house, go-cmp's diff) |
| 9 | `ttlcache` | not adopted; the two defects fixed by hand (events per-entry expiry, geocode bound of 256) |
| §3.5 | fsync of atomic writes | done earlier (`7e28dad`): file and directory fsync in `fsx`, used by the alarms and the `.pending` marker |
| §3.6 | `Upsample24kMono` | done: a half-band interpolator per stream (images of tones up to 8 kHz 78 dB down), no allocation per frame |
| §3.6 | `pushPrerollPCM` | done: a ring |
| §3.6 | `logforward.Tee.WithGroup` | done: keys qualified like the local log |
| §4 | the two UI clients without `onUnauthorized` | done: one `Client` for all of `/ui/api`; the providers poll is cancellable too |
| §5 | float32/int16 LE helpers | done: `internal/pcmle` (shared layer); `SynthSession.Speak` delivers S16LE bytes |
| §5 | Russian plural rule | done: everything uses `rutext.PluralForm` |
| §5 | confirm buttons | done: `ConfirmButton` / `ConfirmPrompt` |
| §5 | line-splitting writer | done: `logging.Lines` for the music's processes and the MCP stdio servers |
| §5 | truncate helper, window functions | not done |

## Summary

Most of the hand-written code is **domain logic that no library covers**:

- Russian number spelling with case and gender (`internal/rutext`)
- the calculator's percent semantics (`internal/calc`)
- the whisper hallucination filters (`internal/speech/speaches.go`)
- the reversed `libyandex_evil` ABI
- the Kaldi-exact fbank
- the mixer on the audio tick
- the OTA trial and rollback
- the HA MQTT discovery maps

The module also already uses libraries where they matter most:

- `go-oidc` and `x/oauth2` for login
- `x/crypto/argon2` for passwords
- the OTel SDK and the Prometheus exporter
- `paho`, `gorilla/websocket`, the MCP SDK and the Anthropic SDK
- `pgx` and `modernc.org/sqlite`
- stdlib `ServeMux` method patterns for routing

So the list of real replacements is short, and several of the obvious ones are a bad trade:

- **Migrations (goose / golang-migrate)** would need a bookkeeping migration of their own, and the refuse-a-newer-database check would stay hand-written, all to delete about 80 lines.
- **procfs and mdlayher/wifi on the speaker** would add 640 KB and 512 KB to save about 150 lines each. procfs would not reproduce the strongest-chain wifi signal either.
- **Link-time opus or tflite** would break the dlopen design.
- **The ADK backoff loops** are about 4 lines of arithmetic inside loops whose real logic (reset after a healthy lifetime, one warning per outage) stays either way.

What is worth doing:

| # | Verdict | What | Hand-written code it replaces | Removable lines (net) | New modules / weight |
|--:|---|---|---|--:|---|
| 1 | **ADOPT** | `golang.org/x/oauth2` (+ `x/oauth2/spotify` endpoint) for the Spotify token exchange and refresh | `internal/spotify/spotify.go:245-281, 345-360`, `internal/hub/music/auth.go:337-371`, `cmd/spotify-auth/main.go:107-140` | ~110 (+~250 if the superseded `cmd/spotify-auth` is deleted) | 0: already in the hub binary |
| 2 | **ADOPT** | `google.golang.org/protobuf/encoding/protodelim` for station IPC framing (+ `unix.Reboot`) | `internal/station/ipc/ipc.go:61-110`, `cmd/cheshired/reboot_linux.go:11-18` | ~40 | 0: protobuf and x/sys are already linked into the speaker; size delta below the 64 KB page granularity |
| 3 | **ADOPT** | `@tanstack/react-query` for UI polling, the infinite turn list and mutations (with `eslint-plugin-react-hooks` first) | `web/src/lib/hooks.ts:19-64`, `web/src/context.tsx`, `web/src/pages/Turns.tsx:58-136`, `web/src/lib/turns.ts`, `web/src/pages/integrations/data.ts:15-26` | ~180 TS | 1 runtime dep (+query-core), ~13 KB gzip |
| 4 | **CONSIDER** (after `ws/refactor`) | `tygo` (Go → TypeScript, a dev-time generator) for UI API types | `web/src/api/types.ts` (574), types in `web/src/api/mcp.ts:7-76`, `web/src/api/providers.ts:8-114` | ~600 TS | dev-only Go tool, nothing at runtime |
| 5 | **CONSIDER** | `github.com/openai/openai-go/v3` for the Chat Completions adapter (and later the HTTP TTS/STT transport) | `internal/agent/llm/chat.go`, `chatstream.go:75-219`; later `internal/speech/openai_tts.go:84-183`, `speaches.go:146-235` | ~300 (+~150 speech) | +1 module (`coder/websocket`); gjson/sjson already present |
| 6 | **CONSIDER** | stdlib `testing/synctest` instead of the two Clock interfaces and their fakes | `internal/station/timers/scheduler.go:19-32` + fake, `internal/station/supervisor/supervisor.go:35-44` + fake | ~100 (mostly tests) | 0: stdlib |
| 7 | **CONSIDER** | `gonum.org/v1/gonum/dsp/fourier` for the speaker's three radix-2 FFTs (fbank and ultrasound only) | `internal/audio/fbank/fft.go:8-60`, `internal/audio/ultrasound/ultrasound.go:171-200` | ~80 | +1 module, < 64 KB on armv7, no cgo; needs a CPU measurement on the speaker |
| 8 | **CONSIDER** | one golden-file helper (`gotest.tools/v3/golden`, or in-house with `go-cmp`'s diff) | 3 copies: `internal/telemetry/golden_test.go:33-48`, `internal/hub/uiapi_golden_test.go:140-157`, `internal/mcpserver/golden_test.go` | ~45 test lines, plus readable diffs on failure | test-only; gotest.tools +1 module, go-cmp already in the graph |
| 9 | **CONSIDER** | `github.com/jellydator/ttlcache/v3` (per-item TTL, capacity, singleflight loader) for the integration caches | `internal/transport/bvg.go:66-121`, `internal/events/sources.go:68-119`, `internal/weather/openmeteo.go:140-173` | ~60, and the geocode cache gets a bound | +1 module, no transitive deps |
| 10 | **KEEP** | migrations, query layer, password hashing, sessions, backoff loops, `/proc` and wifi parsing, evdev, cgo bindings, OTA signing, supervisor, `rutext`, `calc`, Ogg muxer, HA WebSocket/MQTT, the UI chart and router | see §2–§4 | 0 | — |

**Lines removable:**

- **ADOPT items:** about **330 Go/TS lines** net (110 + 40 + 180). Deleting the superseded `cmd/spotify-auth` adds about 250 more, so roughly **580**.
- **CONSIDER items, if all were done:** about **1,400 more** (600 TS types, 450 Go of OpenAI transport, 100 of test clocks, 80 FFT, 60 cache, 45 golden helper, plus the smaller items in §2).
- **Total:** at most about 2,000 lines. For scale, the module has about 52,600 Go code lines (outside `gen/`) and about 8,800 TS lines.

The larger, cheaper wins in this tree are consolidations that need no library at all (§5). Examples:

- five copies of float32/int16 little-endian helpers
- three plural rules
- three UI API clients, two of which miss `onUnauthorized`
- seven confirm-button copies

## 0. How this was measured

- **New modules:** a probe module imports the candidate package and lists `go list -deps` modules. Those are subtracted from `go list -m all` of this module (223 modules), so modules already in the graph count as zero.
- **Speaker size:** probe binaries built with `GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w'` (the `make device` flags). Each is compared with a baseline that does the same stdlib work. The linker pads to 64 KB, so "0" means under 64 KB.
  - Today `cheshired` is 10,354,848 bytes and links 3 external modules (connect, x/sys, protobuf).
  - `cheshire-audiod` (cgo off) is 5,767,328 bytes and links only protobuf.
- **Maintenance:** GitHub stars and open issues, last push, and the date of the latest version on the module proxy, all as of 2026-12-05.

| Probe on armv7 | Size delta | Modules it brings |
|---|--:|---|
| `prometheus/procfs` (meminfo, stat, loadavg, proc stat/status) | **+640 KB** | procfs, x/sys (would need x/sys 0.49) |
| `mdlayher/wifi` | **+512 KB** | wifi, genetlink, netlink, socket, x/net, x/crypto, x/sync, x/sys |
| `holoplot/go-evdev` | +128 KB | go-evdev (no tagged release, pseudo-version) |
| `cenkalti/backoff/v5` | +64 KB | backoff |
| `google/renameio/v2` | +64 KB | renameio |
| `gonum/dsp/fourier` | < 64 KB | gonum |
| `encoding/protodelim`, `unix.Reboot` | 0 (already linked) | — |

## 1. What is already a library (no action)

| Concern | Library in use | Where |
|---|---|---|
| OIDC login, PKCE | `coreos/go-oidc/v3`, `x/oauth2` | `internal/auth/oidc.go` |
| Password hash | `x/crypto/argon2` (PHC string formatted by hand, 50 lines) | `internal/auth/password.go` |
| Secrets at rest | stdlib AES-GCM | `internal/store/secret.go` |
| SQL | `database/sql` + `pgx/v5/stdlib` + `modernc.org/sqlite` (pure Go, so the hub image has no cgo) | `internal/store` |
| HTTP routing | stdlib `ServeMux` with method patterns (Go 1.22+) | everywhere; chi or similar would add nothing |
| Traces, logs, metrics | OTel SDK, OTLP exporters, Prometheus exporter | `internal/tracing`, `internal/telemetry` |
| MQTT, WebSocket | `eclipse/paho.mqtt.golang`, `gorilla/websocket` | `internal/hub/hamqtt`, `internal/hass/ws.go`, `internal/speech/tts.go` |
| MCP, Claude, ADK | `modelcontextprotocol/go-sdk`, `anthropic-sdk-go`, `adk/v2` | `internal/mcp*`, `internal/agent` |
| RPC to stations | `connectrpc.com/connect/v2` + protobuf | `internal/station/session`, hub |
| Windows-1251 | `x/text/encoding/charmap` | `internal/currency/sources.go` |
| Logging | stdlib `log/slog` | everywhere |
| CLI flags | stdlib `flag` | every `cmd/` |

## 2. Hub side

Hub binaries already link about 80 external modules, so a small library costs little there. The question is only API fit and behaviour.

### 2.1 Spotify OAuth: ADOPT `golang.org/x/oauth2`

**Hand-written code:** the token request is written three times.

| Where | What it does | Lines |
|---|---|--:|
| `internal/spotify/spotify.go:245-281` `RefreshToken` | form POST, Basic auth, expiry set to `expires_in − 60` | ~37 |
| `internal/spotify/spotify.go:345-360` `ensureToken` | | ~16 |
| `internal/hub/music/auth.go:337-371` `exchange` | authorization code → refresh token | ~35 |
| `cmd/spotify-auth/main.go:107-140` | the same exchange again | ~34 |

The authorize URL is built by hand in `music/auth.go:143-170`, which also holds the state, `show_dialog` and a 10-minute single-use state with a cap.

**Library:**

- `x/oauth2` is BSD-3, from the Go team, and already in `go.mod` and in the hub binary. Its `golang.org/x/oauth2/spotify` package provides `Endpoint`.
- `Config.AuthCodeURL(state, oauth2.SetAuthURLParam("show_dialog","true"))`, `Config.Exchange` and `Config.TokenSource(ctx, &Token{RefreshToken: …})` give the exchange, the refresh, the expiry margin and an `*http.Client` that sets the bearer header.
- The bearer header would let `get`/`reqBody` drop their `Authorization` lines (`spotify.go:284-327`).

**Fit and behaviour to keep:**

- State storage, the result page and account linking stay as they are. Only the token traffic moves.
- `x/oauth2` refreshes 10 s before expiry, not 60 s. `oauth2.ReuseTokenSourceWithExpiry(…, 60*time.Second)` keeps today's margin.
- The refresh response may carry a **new** `refresh_token`. Spotify's documentation allows it. Today it is silently dropped (`spotify.go:268-271` decodes only `access_token` and `expires_in`).
  - With `x/oauth2` the new token is visible in the returned `Token`.
  - Persist it through `musicaccounts.AccountStore`, or log when it changes. This is a latent bug fix, not only a deletion.
- `ensureToken`'s comment says two concurrent refreshes are harmless. `ReuseTokenSource` serialises them anyway.

**`cmd/spotify-auth`** (250 lines) predates the hub's own linking flow (`music/auth.go`).

- Nothing outside the file refers to it except a stale comment in `internal/spotify/spotify.go:37`.
- It has no `state` parameter on its callback.
- Its handlers write package globals (`refreshToken`, `authError`) without a lock.

Delete it if the owner agrees. Otherwise port it to the same `oauth2.Config`.

**Web API:** `zmb3/spotify/v2` is Apache-2.0 with 1.6k stars, but its last release is v2.4.3 from 2024-11 and it has 50 open issues. **KEEP the hand-written Web API client** (`spotify.go:61-241`, `play.go`), because:

- It uses the 2026 `/v1/me/library?uris=` endpoint (`spotify.go:202-207`).
- It treats a 403 on pause as "already paused".
- It sequences transfer and play by hand.

`zmb3` would replace only the trivial calls.

**Verdict: ADOPT** (about 110 lines net, plus 250 if the CLI goes). Guard:

- the existing `music/auth` tests that pin all six refusals (step 16)
- a new `httptest` token endpoint test that pins:
  - the form fields and Basic auth
  - the 60 s margin
  - behaviour when the refresh returns a new `refresh_token`

### 2.2 OpenAI-compatible transport: CONSIDER `openai-go/v3`

**Hand-written code:** `internal/agent/llm/chat.go` (383) + `chatstream.go` (219) + `schema.go` (58).

- An ADK `model.LLM` over Chat Completions for Token Factory and vLLM, the fallback when `ANTHROPIC_API_KEY` is unset.
- It has a hand-written SSE scanner (`chatstream.go:81-111`: `data:`, `[DONE]`, comments, a 4 MB line buffer, a non-stream fallback) and a tool-call delta accumulator (`chatstream.go:120-219`).

Speech has the same kind of transport:

- `internal/speech/openai_tts.go:84-183`: `/audio/speech`, PCM, a streamed body, an odd-byte carry and an 8 MB cap.
- `internal/speech/speaches.go:146-235`: multipart `/audio/transcriptions`, `verbose_json`, a retry without `vad_filter` on 400, remembered in an atomic flag.

**Library:** `github.com/openai/openai-go/v3` v3.111.0 (2026-12-01).

- Apache-2.0, official, 3.6k stars, 83 open issues, pushed daily.
- It adds one module (`coder/websocket`); `tidwall/gjson` and `sjson` are already here through the Anthropic SDK.
- It covers streaming with `ChatCompletionAccumulator`, tool-call deltas and multipart audio.
- `reasoning_content` (DeepSeek) is reachable through `JSON.ExtraFields`, and `vad_filter` through `option.WithJSONSet`.

**Behaviour to keep:**

- The SDK **retries twice by default** and has its own timeouts. Set `option.WithMaxRetries(0)`, or a voice turn would silently wait through retries.
- The error texts the agent shows ("chat completions: …") change.
- The adapter's ADK half stays hand-written: message conversion, `schema.go`, tracing. Only the HTTP/SSE half, about 300 lines, goes.
- The whisper filters in `speaches.go:239-429` stay as they are.

**Verdict: CONSIDER.** Do it if the fallback path is expected to live. With Claude as the primary since 2026-10-30, the adapter is the rollback path, and rewriting it buys little until it breaks.

Guard: `chat_test.go` / `chatstream_test.go`, plus a recorded SSE transcript with tool calls and `reasoning_content` replayed through `httptest` before and after.

### 2.3 Caches: CONSIDER `jellydator/ttlcache/v3` (and `x/sync/singleflight`)

| Cache | Where | TTL logic |
|---|---|---|
| BVG responses | `internal/transport/bvg.go:66-121` | per-entry TTL (30 s or 24 h), swept on write |
| berlin.de / kulturdaten | `internal/events/sources.go:68-119` | 6 h / 1 h, but the sweep always uses `listsTTL` |
| Geocode | `internal/weather/openmeteo.go:140-173` | **no TTL and no bound** |
| Currency tables | `internal/currency/sources.go:53-80` | 1 h / 5 min, stale on error, lock held during fetch |
| HA registry | `internal/hass/registry.go:14-75` | 5 s, stale on error |
| Spotify clients | `internal/hub/music/accounts.go` | keyed by refresh token |
| Conversations | `internal/agent/conversation.go:39-92` | idle sweep |
| Parked Alice answers | `cmd/alice-agent/alice.go:297-333` | 2 min |
| Anekdot stock | `internal/anekdot/anekdot.go:109-142` | reset after 64 topics |

**Library:**

- `jellydator/ttlcache/v3` v3.4.1: MIT, 1.3k stars, 25 open issues, no transitive deps. It has per-item TTL, capacity, and `NewSuppressedLoader` (singleflight on misses).
- `hashicorp/golang-lru/v2/expirable` is already in the module graph. It has one TTL per cache, so BVG would need two caches.

**Fit:**

- It fits transport, events and geocode well, saving about 15–20 lines each. It also fixes the events sweep and bounds the geocode map.
- Currency and the HA registry want "serve the last value if the refresh fails". ttlcache does not do stale-on-error, so those two stay hand-written (≈20 lines each and correct).
- The others are domain state, not caches.

**Verdict: CONSIDER**, low priority. The real defects are small and fixable in place: the unbounded geocode map and the events sweep TTL. A library is justified only if more integrations arrive.

### 2.4 Retry, backoff, rate limiting, circuit breaking: KEEP

**Backoff loops:**

| Loop | Where | Policy |
|---|---|---|
| MCP reconnect | `internal/mcpclient/conn.go:127-186` | 1 s → 1 min; reset only after the session has lived `MaxBackoff`; one warning per outage |
| Hub session | `internal/station/session/session.go:180-206` | jitter |
| Supervisor | `internal/station/supervisor/supervisor.go:143-192` | reset after `StableAfter` |
| Input reopen | `internal/station/input/device.go:27-90` | |
| audiod socket listen | `cmd/cheshire-audiod/ipcsrv.go:196` | linear |

- `cenkalti/backoff/v5` (MIT, already an indirect dependency of the hub through OTel) would replace only the `backoff = min(backoff*2, max)` line and the jitter expression in each.
- The reset-after-healthy-lifetime logic and the logging stay hand-written in every loop.
- Its `RandomizationFactor` defaults to 0.5, so the no-jitter loops would need it set to 0 explicitly.
- On the speaker it costs 64 KB for about 4 lines per loop.

If the policies should be unified, a 20-line `internal/backoff` (min, max, factor, optional jitter, `Reset`) shared by hub and speaker is the better trade. **KEEP.**

**No retries on external HTTP APIs** (Open-Meteo, BVG, berlin.de, CBR/ECB/CoinGecko, Tavily, Spotify). This is right for a voice turn with a latency budget; the stale-on-error caches are the resilience.

- `failsafe-go` (MIT, 2.3k stars), `sony/gobreaker/v2` and `hashicorp/go-retryablehttp` (MPL-2.0) are not needed.
- The one gap worth closing by hand is Spotify 429 / `Retry-After`.

**Login limiter** (`internal/auth/limiter.go`, 75 lines): a sliding window of *failures* per key (user and client address), with a map bound.

- `golang.org/x/time/rate` is a token bucket over *requests* and has no reset-on-success. Different semantics. **KEEP.**
- The same holds for the fault throttle in `cmd/cheshire-audiod/faults.go:19-50` and the OTel error throttle in `internal/tracing/tracing.go:166-195`, which count suppressed events.

### 2.5 HTTP, CSRF, sessions, passwords

**`internal/httpjson`** (75 lines, already consolidated in plan step 7). **KEEP.**

**`Guard` CSRF check: CONSIDER the stdlib `net/http.CrossOriginProtection`** (Go 1.25+), behind `SetDenyHandler` so the body stays `{"error": …}`.

- Today's check (`httpjson.go:54-75`) rejects only `Sec-Fetch-Site: cross-site` and requires a JSON content type.
- The stdlib check also:
  - rejects `same-site` (sibling subdomains)
  - falls back to `Origin` vs `Host` for browsers without Fetch Metadata
  - covers PUT, DELETE and PATCH (all routes are POST today, so no effect yet)
- Keep the 415 content-type check; it is a separate guard.
- About 5 lines change.
- Guard: the API tests of `auth`, `providers`, `mcpclient`, `uiapi`, `store/admin`, plus one new test with `Sec-Fetch-Site: same-site` documenting the stricter rule.

**Sessions** (`internal/auth/service.go`, `internal/store/sessions.go`): hashed tokens in the database, an OIDC session cap, trusted-proxy client address. `alexedwards/scs` would need its own store adapter and would not know the OIDC cap. **KEEP.**

**Password hashing:** `alexedwards/argon2id` (MIT, last release 2025-10) would replace about 50 lines of PHC formatting. Its defaults differ (64 MiB vs 19 MiB, the OWASP minimum chosen here), and the hand-written parser already bounds `m`, `t` and the key length against hostile hashes. **KEEP.**

### 2.6 Store: migrations and query building: KEEP

**`internal/store/migrate.go`** (129 lines):

- embedded `migrations/{sqlite,postgres}/NNNN_name.sql`, with a test that both dialects carry the same numbers
- one transaction per file
- `schema_migrations`
- **refuses a database newer than the binary**
- a 20-line statement splitter

**Candidates:**

- `pressly/goose/v3` v3.30.2: MIT, 11.9k stars, adds 3 modules. Supports `embed.FS` and both dialects.
- `golang-migrate/migrate/v4` v4.20.1: MIT, 19.2k stars, adds 2 modules (pulls 18 in total with the drivers).

**Why not:**

- Either library keeps its own version table, so the first PR would be a hand-written bridge from `schema_migrations` that every deployed hub runs once.
- The "newer database stops the hub" rule would remain our own code, a version check before `Up`; I did not find it as a documented option of either library.
- The splitter's weakness (a `;` at the end of a line inside a function body) has not bitten in 4 migrations.
- Net deletion would be about 80 lines.

**KEEP.** Revisit only if the schema needs PL/pgSQL functions; then the cheap fix is goose-style `-- +statement begin/end` markers in the splitter.

**Query layer** (`rebind` `?` → `$n`, `store.go:194-211`):

- `sqlc` generates per dialect and would double every query.
- `sqlx` would replace 15 lines.
- `copy.go` / `copyverify.go` (SQLite ↔ Postgres copy and verify, 631 lines) is unique to this store.

**KEEP.**

### 2.7 Config and CLI: KEEP

- **`internal/settings`** (703 lines) has per-key aliases, "empty means unset" layering over env and the database, and UI metadata (`catalog.go`). `caarlos0/env/v11` (MIT, 6.4k stars), koanf and viper offer none of the three. **KEEP.**
- **`cmd/alice-agent/env.go:21-67`** is a second set of env helpers next to `internal/settings`. Fold it in (no library).
- **Hub subcommands** (`cmd/cheshire-hub/usercmd.go`, `settingscmd.go`, `storecmd.go`) use `flag.NewFlagSet` dispatch. `kong` / `ff` / cobra would add a dependency for a handful of commands. **KEEP.**

### 2.8 Telemetry and tracing: KEEP

**`internal/tracing/tracing.go:71-164`** selects exporters by hand. `go.opentelemetry.io/contrib/exporters/autoexport` would do it, but would change two deliberate defaults:

- gRPC rather than the spec's http/protobuf (deployed hubs send to :4317)
- a signal is off unless an endpoint is set for it (autoexport would send to localhost)

**KEEP.**

Other pieces:

- The `trace_id`/`span_id` slog handler (`tracing.go:207-225`, 20 lines) is exactly what `samber/slog-otel` does, but that has 9 stars. **KEEP.**
- The `gen_ai.*` attribute strings (16 literals, `internal/agent/llm/trace.go:79-138`) could use `go.opentelemetry.io/otel/semconv/v1.3x` constants, which are in the already-linked `otel` module. The code deliberately emits both `gen_ai.system` and `gen_ai.provider.name` for old and new dashboards, so constants would cover only part of it. Optional.

### 2.9 Russian text, dates, calculator, units: KEEP (with consolidation)

- **`internal/rutext`** (about 1,150 lines; `normalize.go` alone is 876):
  - numbers with case and gender, ordinals in 11 forms, decimals, clock times, units and currencies
  - abbreviations, acronyms read letter by letter
  - No Go library does this; Python's num2words and ruNorm are the references.
  - `x/text/feature/plural` (already a dependency) could own the plural rule, but the rule is 14 lines.
  - The real issue is that it exists three times (`rutext/plural.go:6-19`, `normalize.go:612-629`, `normalize.go:715-738`) plus currency forms (`currency/names.go:18-47`). Consolidate in `rutext`.
- **Number formatting with space grouping** (`currency/names.go:137-158`): `x/text/message` with `language.Russian` groups with U+00A0. That changes what TTS reads, so **KEEP**.
- **Natural-language dates** (`internal/hub/weatherroute/ask.go:23-185`, `internal/events/period.go:21-57`):
  - `olebedev/when` (Apache-2.0, last release 2024-11, has `rules/ru`) knows "завтра" and weekdays.
  - `markusmobius/go-dateparser` (69 stars) carries large locale tables.
  - Neither knows the whisper-specific forms the parser handles ("на 10." with "дней" swallowed, "13-го"), which would stay hand-written. **KEEP.**
- **Stemming:** five ad-hoc prefix "stemmers":
  - `todo/match.go:35-45`
  - `hub/intercom.go:51-62`
  - `hub/music/tools.go:36-61`
  - `speech/speaches.go:409-429`
  - `calc/units.go:80-113`

  `kljensen/snowball/russian` (MIT, last release 2024-08, no deps) is real Porter2 for Russian. It would change matching (it strips more and differently), and the speaches one is tuned against whisper loops. **CONSIDER** only for `todo` and `music` matching, behind tests of the phrases that must match.
- **Levenshtein:** `todo/match.go:101-120`, 20 lines. `agnivade/levenshtein` adds a module for nothing. **KEEP.**
- **`internal/calc`:** a recursive-descent parser with calculator-style percent ("200+15%" = 230), decimal comma, depth and length limits, and Russian errors. `expr-lang/expr` cannot express that percent. **KEEP.**
  - `calc/units.go`: Russian stems and kitchen measures. **KEEP.**
  - `weather/wind.go:10-23` duplicates a unit conversion. Consolidate.
- **Sunrise:** `internal/weather/sun.go`, 56 lines, the standard sunrise equation. `nathan-osman/go-sunrise` has not had a release since 2022. **KEEP.**
- **HTML scraping:** `internal/anekdot/anekdot.go:207-285` walks the `x/net/html` tree in about 80 lines. `PuerkitoBio/goquery` v1.14.0 (BSD-3, 15k stars, +2 modules) would shrink it to selectors, about 40 lines saved. **CONSIDER**, low priority.

### 2.10 Home Assistant, MQTT, Ogg, speech protocol: KEEP

- **`internal/hass/ws.go:47-150`:**
  - one connection per operation
  - out-of-order reply correlation by id (HA 2026 answers out of order)
  - partial results on error

  The Go HA libraries (`gome-assistant`) are app frameworks. **KEEP.** The `wsURL` duplicate in `speech/tts.go:93-103` can be shared.
- **`internal/hub/hamqtt`:** paho plus hand-built discovery maps and a bounded publish queue. There is no maintained Go library for HA MQTT discovery. **KEEP.**
- **`internal/speech/ogg.go`** (232 lines): an Ogg/Opus muxer. pion's `oggwriter` lives inside the whole `pion/webrtc/v4` module and has different page and flush semantics. **KEEP.**
- **The `tts-ru-prep` WebSocket protocol** (`speech/tts.go:118-380`) is our own protocol. **KEEP.**
- **`speech/resample.go`** (linear, chunk-seamless) and **`speech/wav.go`** (28 lines): `go-audio/wav` is archived. **KEEP.**

## 3. Speaker side (armv7, tight memory, 1–3 external modules today)

Rule applied: a dependency must pay for itself in bytes on a device with 89 MB of `/data`, and must not add cgo or link-time native libraries. The dlopen design lets the binary start without the vendor libraries.

### 3.1 IPC framing: ADOPT `encoding/protodelim` (no new module)

**Hand-written code:** `internal/station/ipc/ipc.go:61-110`.

- a uvarint length prefix and a protobuf body, 1 MB cap
- hand-written `putUvarint` and `binaryReadUvarint` (79-110)
- `make([]byte, size)` for every message (`ipc.go:68`); this connection carries audio frames

**Library:** `protodelim.UnmarshalOptions{MaxSize: MaxMessage}.UnmarshalFrom(c.br, m)` reads exactly this format.

- When the reader is a `*bufio.Reader` it parses from `Peek` and avoids the body allocation. The 64 KB reader already exists, and the default `proto.Unmarshal` copies `bytes` fields, so nothing aliases the buffer.
- The write side becomes `binary.AppendUvarint` + `proto.MarshalAppend` into a reused buffer (one `Write` instead of two), or `protodelim.MarshalTo`, keeping the size check.

**Differences to pin:**

- A zero-length frame is an error today; protodelim accepts an empty message. Keep the check, or confirm no peer sends empty messages.
- Error texts change from Russian `ipc: …` to protobuf's. Callers only test `io.EOF`, which is preserved for a clean close.
- A truncated header becomes a parse error instead of `ipc: read hdr`.

**Verdict: ADOPT** (about 35 lines). Guard:

- a round-trip and truncation test in `ipc` written first against the old code: frames at 0, 1, 127, 128, 64 KB−1, 64 KB+1 and 1 MB+1 bytes, EOF mid-varint and mid-body
- an allocation count (`testing.AllocsPerRun`) on `ReadMessage` for a 2 KB frame, showing the drop

**In the same small PR:** `cmd/cheshired/reboot_linux.go:11-18` becomes `unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)`; x/sys is already linked there and supplies the magic numbers. `cmd/cheshire-audiod/priority_linux.go` stays on `syscall`, because audiod does not link x/sys today.

### 3.2 FFT: CONSIDER `gonum.org/v1/gonum/dsp/fourier`

**Hand-written code:** three radix-2 FFTs.

| FFT | Size | Path | Notes |
|---|---|---|---|
| `internal/audio/fbank/fft.go:8-60` | 512/1024 complex on real input | background (ASR and voiceprint workers) | |
| `internal/audio/ultrasound/ultrasound.go:171-200` | 2048 | background | |
| `internal/audio/spectrum/spectrum.go:110-128` | 1024, fixed arrays | output tick, allocation-free | |

**Library:** gonum v0.17.0. BSD-3, 8.5k stars, 277 open issues, active. Under 64 KB on armv7, no cgo.

- `fourier.NewFFT(n).Coefficients(dst, src)` is a real FFT, about half the arithmetic of a full complex transform, and allocation-free with a reused `dst`.

**Fit:**

- fbank must stay Kaldi-exact up to rounding. `fft_test.go` already compares against a naive DFT (1e-8), which is the right guard.
- The RNN-T characterisation golden (`internal/audio/rnnt/testdata/engine.golden.txt`) hashes graph inputs, so it will need `-update` and a reviewed diff. The EOU values are tolerance-checked.
- Leave `spectrum` alone: it sits on the output tick and is 20 lines over fixed arrays.

**Verdict: CONSIDER** (about 80 lines, one FFT for all background DSP). Only with a CPU measurement on a Mini and a Midi: the ASR worker's chunk time before and after, and `audio: window` / `tick_ms`, per the station audio-thread budget practice.

### 3.3 `/proc`, wifi, evdev, I2C: KEEP

- **`internal/station/sysinfo`:** `sysinfo.go:55-108` and `proc.go:39-193`, about 150 lines of `/proc` parsing every 30 s.
  - `prometheus/procfs` v0.23.0 (Apache-2.0) costs **+640 KB** and an x/sys bump. **KEEP.**
- **`sysinfo/wifi.go:37-195`:** shells out to `iw` and picks the strongest chain, because the Mini driver reports a bogus −2 dBm aggregate.
  - `mdlayher/wifi` v0.10.0 (MIT) costs **+512 KB**, 7 modules, and returns the same aggregate. **KEEP.**
- **`internal/station/input/event.go:53-76`:** 25 lines of `input_event` decoding.
  - `holoplot/go-evdev` costs +128 KB, has 64 stars and no tagged release; the gesture logic stays. **KEEP.**
- **`internal/station/bct3236/bct3236.go:63-124`:** I2C_RDWR through x/sys with chip quirks (separate frame and latch transactions).
  - `periph.io` is a large dependency for 60 lines. **KEEP.**

### 3.4 cgo bindings: KEEP

All four (`internal/audio/{opus,alsa,tflite,yevil}`) dlopen at runtime behind `cgo && linux && arm`.

- **`gopkg.in/hraban/opus.v2`:** MIT, cgo, links libopus through pkg-config. It would add a `DT_NEEDED` entry and headers at build time, and lose "the binary starts without libopus".
- **`pion/opus`:** a SILK-only decoder with no encoder.
- **`yobert/alsa`:** pure Go ioctls; it cannot open the `"speakers"` alsa-lib plugin chain (plug → softvol → dmix) that the AEC loopback and stock-firmware sharing need.
- **`gen2brain/malgo`:** its callback model fights the locked-thread `readi` design.
- **`mattn/go-tflite`:** links at build time and has no custom-op-resolver ABI.

**KEEP** all four.

### 3.5 OTA, atomic writes, supervision, logs: KEEP (one fix)

- **OTA signing** (`internal/station/update/signature.go`): raw ed25519 with a v2 message binding the version, and a downgrade marker. **KEEP.**
  - `minisign` (`aead.dev/minisign`, `jedisct1/go-minisign`) would change the signature format that deployed speakers verify, for no new property.
  - `minio/selfupdate` is single-binary and has no boot-count trial.
- **Atomic writes:** tmp + rename **without fsync** in:
  - `internal/station/update/rollback.go:70-80` (the `.pending` boot counter)
  - `internal/station/timers/store.go:75-94` (alarms)
  - `internal/fsx/fsx.go:12-33` (hub)

  Speakers lose power without a shutdown. `google/renameio/v2` (Apache-2.0, +64 KB) fsyncs the file but **not the parent directory**. **KEEP HAND-WRITTEN, but fix:** add file and directory fsync to `fsx.WriteFileAtomic` and use it from `update` and `timers`, which do not import `fsx` today. About 10 lines; renameio would not save them.
- **Supervisor** (`internal/station/supervisor`): `Pdeathsig` with a locked thread, process groups, and stepping aside for an external instance. No library combines these. **KEEP.**
- **`cmd/cheshire-logrotated`:** copytruncate for files another process holds open. `lumberjack` only rotates its own writer. **KEEP.**
- **`cmd/cheshire-audiod/config.go:220-391`:** about 45 `CHESHIRE_*` overrides with warn-and-default on garbage. `caarlos0/env` fails hard instead. **KEEP.**

### 3.6 Not library questions, found while looking (speaker)

These are not library questions:

- **`output.Upsample24kMono`** (`internal/audio/output/decode.go:60-73`) is a zero-order hold, 24 → 48 kHz by sample repetition.
  - The device is opened at 48 kHz, so ALSA plug does no rate conversion. Images above 12 kHz reach the speaker, and the function allocates per frame.
  - No pure-Go resampler fits the speaker: `zaf/resample` is cgo (soxr), and `gopxl/beep` allocates in float64.
  - Fix by hand: a small half-band FIR into a reused buffer, or render ringtones at 48 kHz.
- **`pushPrerollPCM`** (`cmd/cheshire-audiod/pipeline.go:330-339`) shifts up to 24,000 samples on every tick between turns when ASR or voiceprints are on. A ring like `turndump`'s would remove the O(N) copy. Measure before and after on the speaker.
- **`logforward.Tee.WithGroup`** (`internal/station/logforward/logforward.go:168-170`) does not qualify the tee's own attributes with the group name, so grouped attributes reach the hub unqualified.

## 4. Web UI (`web/`)

Today the UI has two runtime dependencies, `react` and `react-dom` 19.3.1. Tooling is Vite 8, TypeScript 7 strict, and Vitest 5 on pure logic only (16 test files, no component tests). The bundle is about 408 KB of JS and 26 KB of CSS, embedded in the hub binary.

| Area | Hand-written code | Candidates | Verdict |
|---|---|---|---|
| Polling, caching, infinite list, mutations (~330 lines) | `lib/hooks.ts:19-64` `usePoll`: AbortController, pause while hidden, refresh. `context.tsx` (5 s overview poll). `pages/Turns.tsx:58-136` (cursor paging, 10 s head refresh, race guard) with `lib/turns.ts`. `pages/integrations/data.ts:15-26` (patches the poll cache with a POST response). `components/toast.tsx:39-59` `useAction`. | **`@tanstack/react-query` 5.108.5**: MIT, 51k stars, released today, ~13 KB gzip. `refetchInterval` plus the default no-refetch in background covers the hidden-tab pause; `useInfiniteQuery`, `setQueryData`, `useMutation`. SWR is the lighter alternative but has no infinite-query cursor model as complete. | **ADOPT** (~180 lines net) |
| Lint for hooks | `// eslint-disable-next-line react-hooks/exhaustive-deps` in 5 places, but no ESLint installed | `eslint` + `eslint-plugin-react-hooks` (dev only) | **ADOPT**, first, because the query migration rewrites exactly those effects |
| API types (~750 lines) | `api/types.ts` (574, "types repeat docs/ui-api.md"), plus types in `api/mcp.ts:7-76` and `api/providers.ts:8-114`. They mirror `internal/hub/uiapi/views.go`, `telemetry.go`, `actions.go`, `voices.go`, `auth/service.go` `meResponse`, and `/ui/api` structs in `cmd/cheshire-hub/providers.go` and `tools.go`. Nothing checks they agree. | **`tygo`** v0.2.21 (MIT, 943 stars, Go → TS from Go packages, a dev tool). An OpenAPI spec + `openapi-typescript` / `openapi-fetch` is the heavier path. | **CONSIDER**, after `ws/refactor` (see below) |
| Three API clients (~110 lines of duplicated request, error and timeout code) | `api/client.ts:62-104`, `api/mcp.ts:78-115`, `api/providers.ts:157-179`. **The mcp and providers clients never call `onUnauthorized`** (an expired session does not bring up the login), and `providersApi` ignores the `AbortSignal` that `usePoll` passes. | `ky` 2.2.0 (MIT) or `ofetch` | **KEEP hand-written, consolidate** into `Client`; a library adds nothing over 40 lines of `fetch` |
| Line chart (~390 lines) | `components/LineChart.tsx` (187): ResizeObserver, gaps on null, pointer *and keyboard* crosshair, aria summary. `lib/series.ts` (161): downsampling, `niceTicks`, Berlin-offset time ticks. | `uplot` 1.6.32 (MIT, 10.7k stars, last release 2025-03), Recharts, visx | **KEEP**: uPlot has no keyboard crosshair or aria summary, and one chart type does not justify it. `d3-scale` could own `niceTicks` if the chart grows |
| Hash router (~155 lines) | `lib/router.ts` (50), `lib/nav.ts` (105), dispatch in `App.tsx:138-158` | `wouter` 3.13 (Unlicense, ~2 KB) with `useHashLocation`; TanStack Router | **KEEP**: 50 lines and tested; `nav.ts` is navigation data, not routing |
| Forms (~700 lines) | `lib/settingsForm.ts`, `components/SettingField.tsx` (secret keep, replace or clear; dirty diff; `beforeunload` guard), `pages/integrations/McpForm.tsx`, small forms in several pages | `react-hook-form` 7.92 + `zod` 4.6 (both MIT) | **KEEP**: the secret keep/replace/clear semantics and the dirty-diff-to-`unset` body are project-specific and would remain; the forms are small |
| Formatting | `lib/format.ts`: `plural`, `fmtRel` ("3 мин назад"), `fmtDuration`, `fmtBytes` | built-in `Intl.PluralRules("ru")`, `Intl.RelativeTimeFormat`, `Intl.DurationFormat` | **KEEP**: `Intl.RelativeTimeFormat("ru",{style:"short"})` prints "3 мин. назад" (with a dot); the terse forms are deliberate |
| Toasts (59 lines), confirm buttons (7 copies, ~80 lines) | `components/toast.tsx`; `confirm` state in RestartBar, SpotifyAccounts, StationRegistry, Account, People, Users, McpServerPage | `sonner` | **KEEP** toasts; **consolidate** confirm into one `<ConfirmButton>` (no library) |
| i18n | Russian inline in 34 of 35 `.tsx` files; label maps in `lib/labels.ts` and `lib/settingText.ts` | i18next, Lingui | **KEEP** until a second language is planned |

**Why tygo waits:**

- The response structs are partly in `package main` (`cmd/cheshire-hub/providers.go`, `tools.go`). tygo maps Go packages, so those structs have to move into importable packages first.
- `uiapi` is being reshaped by the refactor.
- The TS types are optional by design, almost every field with `?`. Generated types follow `omitempty`, so the first generation will turn up real mismatches. That is the point, but it makes it a PR of its own after the API settles.

## 5. Consolidations that need no library (cheaper than most of the above)

| Duplicate | Copies | Where to put it |
|---|---|---|
| float32 ↔ LE bytes (+ int32) | 5: `audio/ecapa/convert.go:9-26`, `audio/rnnt/convert.go:9-32`, `audio/biotraits/biotraits.go:181-199`, `cmd/cheshire-audiod/voiceprint.go:230-236`, `turndump.go:213-215` | `internal/audio/dsp` (shared layer) |
| S16LE decode | 4: `audio/output/decode.go:49-58`, `cmd/fbank-dump`, `cmd/ecapa-check`, `cmd/rnnt-check`; hub side 3: `speech/tts.go:374-380`, `hub/speechout/live.go:314-322`, `cmd/alice-models/main.go:229-242` | `internal/audio/dsp` |
| Russian plural rule | 3 (+ currency forms) | `rutext.PluralForm` |
| Truncate helper | 3: `agent/tavily.go:113`, `agent/calls.go:247`, `agent/reply.go:52` | `internal/agent` |
| Line-splitting writer | 2: `hub/music/proclog.go:39-56`, `mcpclient/transport.go:80-111` | a shared helper |
| Clock interfaces | 2 incompatible: `station/timers` (`Now`, `AfterFunc`), `station/supervisor` (`Now`, `After`), plus about 15 `now func() time.Time` | see §6.4 (`testing/synctest`) |
| Window functions | 3 definitions (Kaldi Hamming, periodic Hann, symmetric Hann) | keep separate (different on purpose), but name them |
| UI API clients, confirm buttons | 3, 7 | `web/src/api/client.ts`, one component |

## 6. Adoption plan

One PR each, in this order (most deleted code or risk removed per unit of effort first). "Now" means independent of `ws/refactor`'s remaining work (session port, `updates`/`quiet`/`speechOut` leaving `internal/hub`, `TurnRouter`, the log and history rings). Those PRs can still be based on `ws/refactor` and merged after it. "After" means wait until it is merged.

| # | PR | When | Size | Characterisation tests first (committed against the old code) |
|--:|---|---|---|---|
| 1 | **IPC framing on protodelim** + `unix.Reboot` (§3.1) | now | S, speaker | `ipc`: round trip at boundary sizes (0, 1, 127, 128, 64 KB±1, `MaxMessage`, `MaxMessage+1`), EOF before, inside the varint and inside the body; `AllocsPerRun` on read. Then `make device VERSION=dev` and a turn on a speaker |
| 2 | **Atomic writes with fsync** in `fsx` and their use in `station/update` and `station/timers` (§3.5; no library, but the risk is real on power loss) | now | S | `fsx`: content, mode and no leftover temp file on success; temp file removed on write error. `update`: the existing rollback and trial tests |
| 3 | **ESLint with `react-hooks`** in `web/` (`npm run lint`, CI) | now | S, web | none; fix or justify the 5 existing disables |
| 4 | **TanStack Query** for `usePoll`, the overview context, Turns paging, MCP cache patching and `useAction` (§4) | now (web only; UI API responses are pinned byte-for-byte by `uiapi.golden.txt` on the Go side) | M, web | Add `@testing-library/react` + `jsdom` (dev) and tests of today's behaviour: no request while `document.hidden`; refetch on `visibilitychange`; the previous request is aborted when deps change; the POST result is visible before the next poll (`integrations/data.ts`); Turns head merge and cursor (`lib/turns.test.ts` exists, keep it). The same PR fixes the `onUnauthorized` and `AbortSignal` gaps by folding `mcp.ts` and `providers.ts` into `Client` |
| 5 | **Spotify tokens through `x/oauth2`** (§2.1); delete `cmd/spotify-auth` or port it | after (touches `internal/hub/music`, which the refactor edited in steps 16 and the review pass) | M | `httptest` token endpoint: form fields and Basic auth of exchange and refresh; the 60 s expiry margin; concurrent `ensureToken` calls; a refresh that returns a new `refresh_token` (decide: persist it, and pin that). The existing six-refusal test of `(*Auth).link` |
| 6 | **Golden helper** (gotest.tools/v3/golden or in-house with `cmp.Diff`) for telemetry, uiapi and mcpserver (§1 table, #8) | after (`internal/hub/uiapi_golden_test.go` moves with the refactor) | S, tests only | none: the goldens are the tests. Check that `-update` still regenerates byte-identical files on an unchanged tree |
| 7 | **`testing/synctest`** for `station/supervisor` and `station/timers` tests; drop the injected `After`/`AfterFunc` where only tests need them (keep `Now` where tests need a specific date or DST) | now | M, tests and two small interfaces | run the existing fakes-based tests and the new synctest ones side by side in one commit, then remove the fakes |
| 8 | **Integration caches** (§2.3): bound the geocode cache and fix the events sweep TTL by hand; adopt `ttlcache` only if a third integration cache appears | now | S | per-entry expiry at 30 s and 24 h (BVG), 6 h and 1 h (events), cap on geocode; with a fake `now` |
| 9 | **openai-go for the Chat Completions adapter** (§2.2), `WithMaxRetries(0)` | after, and only if the Token Factory fallback is kept | M | a recorded SSE stream with text deltas, two interleaved tool calls, `reasoning_content`, a `:` heartbeat, `[DONE]`; a non-stream JSON reply; a 4xx with body. Compare `LLMResponse` sequences before and after |
| 10 | **gonum FFT** for fbank and ultrasound (§3.2) | now, but needs a speaker | M | `fft_test.go` (naive DFT) already exists. Re-record `rnnt` `engine.golden.txt` with `-update` and review; EOU within tolerance. Measure the ASR worker chunk time and `audio: window` on a Mini and a Midi before merging |
| 11 | **tygo** for UI API types (§4) | after (structs out of `package main`; `uiapi` settled) | M, Go + web | `npm run check` must pass with generated types; diff the generated file against `types.ts` and resolve every optional/required mismatch explicitly |
| 12 | **`CrossOriginProtection`** inside `httpjson.Guard` (§2.5) | now | S | the existing API tests, plus `Sec-Fetch-Site: same-site` → 403 and `Origin` ≠ `Host` without Fetch Metadata → 403, each with the `{"error": …}` body |

Not planned, with reasons in the sections above: goose or golang-migrate, sqlc or sqlx, `caarlos0/env`, `alexedwards/argon2id`, `scs`, `cenkalti/backoff`, `failsafe-go` / `gobreaker` / `retryablehttp`, `autoexport`, `procfs`, `mdlayher/wifi`, `go-evdev`, `periph.io`, `hraban/opus`, `yobert/alsa`, `go-tflite`, minisign, `minio/selfupdate`, `lumberjack`, `zmb3/spotify`, `olebedev/when`, `go-dateparser`, `go-sunrise`, `agnivade/levenshtein`, `expr-lang/expr`, pion `oggwriter`, uPlot, wouter, react-hook-form / zod, i18next.

## Appendix: library facts (2026-12-05)

Version and date are the latest version on the Go module proxy or npm. Stars and open issues are from GitHub. "New modules" counts modules not already in this module's graph.

| Library | License | Latest version (date) | Stars / open issues | New modules for the hub |
|---|---|---|---|---|
| golang.org/x/oauth2 | BSD-3 | in go.mod v0.37.0 | — | 0 |
| google.golang.org/protobuf/encoding/protodelim | BSD-3 | in go.mod v1.36.12 | — | 0 |
| openai/openai-go/v3 | Apache-2.0 | v3.111.0 (2026-12-01) | 3.6k / 83 | 1 (`coder/websocket`) |
| zmb3/spotify/v2 | Apache-2.0 | v2.4.3 (2024-11-11) | 1.6k / 50 | 1 |
| pressly/goose/v3 | MIT | v3.30.2 (2026-11-25) | 11.9k / 153 | 3 |
| golang-migrate/migrate/v4 | MIT | v4.20.1 (2026-09-09) | 19.2k / 505 | 2 (18 total with drivers) |
| jellydator/ttlcache/v3 | MIT | v3.4.1 (2026-06-22) | 1.3k / 25 | 1 |
| hashicorp/golang-lru/v2 | MPL-2.0 | v2.0.7 | 5.1k / 63 | 0 (in graph) |
| cenkalti/backoff/v5 | MIT | v5.0.3 (2025-07-23) | 4.1k / 2 | 0 (indirect) |
| failsafe-go/failsafe-go | MIT | v0.9.8 | 2.3k / 28 | 1 |
| sony/gobreaker/v2 | MIT | v2.4.0 | 3.7k / 31 | 1 |
| hashicorp/go-retryablehttp | MPL-2.0 | v0.7.8 | 2.4k / 100 | 2 |
| gotest.tools/v3 | Apache-2.0 | v3.5.2 (2024-09-05) | 577 / 39 | 1 (test only) |
| sebdah/goldie/v2 | MIT | v2.8.0 | 268 / 4 | 2 (test only) |
| jonboulle/clockwork | Apache-2.0 | v0.5.0 (2024-11-29) | 729 / 15 | 1 |
| coder/quartz | MIT-0 | v0.3.1 | 272 / 14 | 1 |
| caarlos0/env/v11 | MIT | v11.4.2 (2026-11-02) | 6.4k / 32 | 1 |
| alexedwards/argon2id | MIT | v1.0.0 | 727 / 9 | 1 |
| olebedev/when | Apache-2.0 | v1.1.0 (2024-11-03) | 1.5k / 23 | 3 |
| markusmobius/go-dateparser | BSD-3 | v1.4.8 | 69 / 6 | 2 (large locale data) |
| kljensen/snowball | MIT | v0.10.0 (2024-08-13) | 296 / 8 | 1 |
| agnivade/levenshtein | MIT | v1.2.2 (2026-10-17) | 483 / 3 | 1 |
| nathan-osman/go-sunrise | MIT | v1.1.0 (2022-08-28) | 178 / 4 | 1 |
| PuerkitoBio/goquery | BSD-3 | v1.14.0 (2026-11-15) | 15k / 6 | 2 |
| gonum.org/v1/gonum | BSD-3 | v0.17.0 (2025-12-29) | 8.5k / 277 | 1 (< 64 KB on armv7) |
| prometheus/procfs | Apache-2.0 | v0.23.0 (2026-10-22) | 889 / 57 | in graph; +640 KB on armv7 |
| mdlayher/wifi | MIT | v0.10.0 (2026-11-01) | 326 / 11 | 4; +512 KB on armv7 |
| holoplot/go-evdev | MIT | pseudo-version (2026-09-09) | 64 / 5 | 1; +128 KB on armv7 |
| google/renameio/v2 | Apache-2.0 | v2.0.2 (2026-01-10) | 683 / 10 | 1; +64 KB on armv7 |
| hraban/opus | MIT | (gopkg.in v2) | 356 / 0 | cgo, link-time libopus |
| aead.dev/minisign | MIT | v0.3.0 (2024-05-19) | 140 / 4 | 1 |
| minio/selfupdate | Apache-2.0 | v0.6.0 | 939 / 8 | — |
| gzuidhof/tygo | MIT | v0.2.21 (2026-02-03) | 943 / 21 | dev tool |
| @tanstack/react-query | MIT | 5.108.5 (2026-12-05) | 51k / 149 | npm: +query-core |
| uplot | MIT | 1.6.32 (2025-03) | 10.7k / 137 | npm: 0 deps |
| wouter | Unlicense | 3.13.0 (2026-09) | 7.9k / 31 | npm: 2 deps |
| ky | MIT | 2.2.0 (2026-10) | 17.3k / 1 | npm: 0 deps |
| react-hook-form / zod | MIT | 7.92.0 / 4.6.7 | 45k / 45k | npm: 0 deps each |
