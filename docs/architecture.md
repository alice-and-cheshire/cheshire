# Hub architecture: storage, users, MCP, providers

This document is the **contract** for the work that turns the hub from "one home, configured by
Kubernetes env" into something other people can run: a database for its state and settings, web UI
accounts, integrations as MCP servers, and configurable LLM/STT/TTS providers. Three branches
implement it in parallel:

| Branch | Scope |
|---|---|
| **STORE** | storage (SQLite/Postgres), settings in the database, users, sessions, OIDC, one-time import of today's files and station registry, docker-compose base |
| **MCP** | integrations as MCP servers (`cmd/cheshire-mcp`), the hub's MCP client and server registry |
| **PROVIDERS** | LLM, STT and TTS providers chosen by settings, compose profiles for speech and OTel |

The shared scaffolding (§3, §8) is already in the tree. A branch that needs to change anything in
this document changes it **in its own branch, in a separate commit**, and says so in its report.
Sections marked *implemented* describe code that exists; the rest is what the branches build.

Design documents in Russian ([design.md](design.md), [operations.md](operations.md),
[ui-api.md](ui-api.md)) stay the reference for everything this document does not change.

## 1. Where the hub is today

### 1.1 Process

`cmd/cheshire-hub` is one Go binary (`CGO_ENABLED=0`, see `cmd/cheshire-hub/Dockerfile`), one
replica, one HTTP/2 cleartext port (`:9090`) that serves:

- `StationService.Connect` (Connect/gRPC bidi) for the speakers, authenticated by a per-station
  token from the station registry; a station without one is paired from the UI (§4.8);
- `HubService` (`Announce`, `ListStations`) for Home Assistant and people, **no authentication**;
- the web UI (`web/`, embedded from `internal/hub/ui/dist`) and its JSON API under `/ui/api/`
  ([ui-api.md](ui-api.md)), **no authentication**; POSTs only reject cross-site requests
  (`httpjson.Guard`);
- `/metrics` (Prometheus), `/spotify/login` and `/spotify/callback`.

A turn: station audio → end-of-speech on the hub → STT → agent (ADK `llmagent` with tools) →
sentence-by-sentence TTS → PCM back to the station. Details: [design.md §5.1](design.md).

### 1.2 Configuration

Everything comes from the environment and is parsed once at start; a bad value stops the process
with exit code 2 and the variable's name:

- `hub.ConfigFrom` (`internal/hub/config.go`): listen address, Home Assistant, MQTT, home city,
  stations, voices, end-of-speech tuning, do-not-disturb, Spotify, turn retention, updates;
- `providers.FromSettings` (`internal/providers`, called by `cmd/cheshire-hub/providers.go`): the
  model, STT and TTS; main copies what the hub shows into `hub.Config` and injects the model into
  the agent;
- `agent.ConfigFrom` (`internal/agent/env.go`): time zone, conversation, web search and the Home
  Assistant client (its tools come from the MCP registry);
- `tracing.Setup` and the OpenTelemetry SDK read the standard `OTEL_*` variables themselves.

The full list of keys is the settings catalog (§3.2); `go test ./internal/settings` fails if a
key has no group or description.

### 1.3 Persistent state

| What | Code | Where today | Format |
|---|---|---|---|
| Voice profiles (person = profile) | `internal/people/voices.go` | `$CHESHIRE_VOICE_DIR/<id>.json`, default `/data/cheshire/spotify/voices` | `{id, name, count, embedding: [float32], model, child, created_at, updated_at}` |
| Personal memory, last seen | `internal/people/memory.go` | `$CHESHIRE_VOICE_DIR/memory/<id>.json` | `{facts: [{id, text, created_at}], last_seen}` |
| Who set a timer/alarm/reminder | `internal/people/owners.go` | `$CHESHIRE_VOICE_DIR/owners/schedules.json` | `{device_id: {schedule_id: {person, kind, deadline, set_at}}}` |
| Station registry | `internal/stations/registry.go` | env `CHESHIRE_STATIONS` | `id:name:room:token;…`, order matters (UI, Spotify) |
| Spotify link | `internal/hub/music/auth.go` | `$SPOTIFY_DATA_DIR/tokens.json`, default `/data/cheshire/spotify` | `{refresh_token, updated_at}` |
| Soloist working files | `internal/hub/music` | `$SPOTIFY_DATA_DIR` (`<station>/soloist` for the default account's station bundles, `accounts/<id>/soloist` for personal ones, a `paired` marker next to each) | Soloist's own; **stays on disk** |
| Fixed-phrase PCM cache | `internal/hub/speechout/phrases.go` | `$CHESHIRE_PHRASE_DIR` | cache; **stays on disk** |
| Turn journal | `internal/turnlog`, `internal/store/turns.go` | table `turns` in the hub's database (UI reads it), memory ring as fallback and for recordings; OTLP log out | JSON `turnlog.Turn` + index columns (§4.2, §9) |
| Settings and secrets | — | env / Kubernetes Secret | — |

Stations keep their own state (alarms, identity, updates); nothing on the station changes.

### 1.4 Tools

Built in `cmd/cheshire-hub/tools.go`, `internal/agent/env.go` and `agent.New`:

| Tool(s) | Package | Needs the turn's station or hub state | Decision |
|---|---|---|---|
| `timer`, `stopwatch`, `alarm`, `reminder`, `volume`, display, `draw` | `internal/agent/stationtools` | yes: commands go to the turn's station, lists come from its mirror, owners from the voice | **hub-internal** |
| `intercom`, DND, sleep timer, `noise`, `personal_memory`, `report_problem` | `internal/hub/hubtools` | yes: other stations, media pump, the recognised person | **hub-internal** |
| Spotify (`music.Tools`) | `internal/hub/music` | yes: plays into the station's PCM stream via Soloist, per-station devices of the default account and personal devices of the others; the account follows the recognised person (docs/spotify.md) | **hub-internal** |
| `device_alias`, `home_control` | `internal/agent/hometools` | yes: the hub's HA inventory that the prompt shows (`KnownDevice`, `RefreshInventory`, `Describe`) | **hub-internal** |
| `ha_automation` (toolset, only with `CHESHIRE_HA_AUTOMATIONS`) | `internal/agent/hometools` | yes: drafts wait per station for the same recognised person's «да»; actions only on the inventory's exposed entities | **hub-internal** |
| `web_search` (Tavily) | `internal/agent` | per-turn search limit and child guard keyed on the name | **hub-internal** (a provider-like setting) |
| `calc` | `internal/calc` | no | built-in MCP server `calc` |
| `get_weather`, `currency`, `todo`, `transport`, `berlin_events`, `anekdot` | were `internal/weather`, `currency`, `todo`, `transport`, `events`, `anekdot` | no | **removed** (2026-12): external MCP servers ([mcp.md](mcp.md#recommended-external-servers)): `mcp-berlin-transport`, `mcp-berlin-events`, `mcp-anekdot` (same tools), Open-Meteo, Bank of Russia and Frankfurter servers; to-do lists through HA's own MCP server; the hub's direct weather route and the clock temperature went with `internal/weather` |
| Home Assistant Assist tools | HA's own `/api/mcp` | no | **external MCP server** (HA), as today but through the registry |

### 1.5 Providers

| Kind | Code | Protocol |
|---|---|---|
| LLM | `internal/agent/llm.Claude` | Anthropic Messages API (`anthropic-sdk-go`), effort, thinking replay |
| LLM | `internal/agent/llm.Chat` | OpenAI Chat Completions with streaming and tool calls (OpenAI by default, Token Factory on the legacy path; vLLM works) |
| STT | `internal/speech.Speaches` | OpenAI-compatible `POST /audio/transcriptions`, Ogg/Opus as is, language `ru`, a command prompt with echo and loop guards |
| TTS | `internal/speech.TTS` | WebSocket `/v1/audio/speech/stream` (vLLM-Omni protocol), PCM 24 kHz s16 mono, one session per answer |

## 2. Target picture

```
                                 ┌───────────────────────── cheshire-hub ─────────────────────────┐
 browser ── session cookie ────▶ │ auth (internal/auth) ─▶ /ui/api, settings, users, MCP registry │
 HA, scripts ── API token ─────▶ │ HubService                                                     │
 stations ── station token ────▶ │ StationService ─▶ turn ─▶ STT ─▶ agent ─▶ TTS                  │
                                 │                              │                                 │
                                 │        settings.Source = env ▶ store ▶ defaults                │
                                 │        store (SQLite file │ Postgres)                           │
                                 │                              ├─ hub-internal ADK tools         │
                                 │                              └─ MCP client ─┬─ built-in (in-process)
                                 └────────────────────────────────────────────┼───────────────────┘
                                                        stdio / streamable HTTP ─ external MCP servers,
                                                                               HA /api/mcp, cheshire-mcp
```

## 3. Settings (*implemented*: `internal/settings`)

### 3.1 Model

- A setting is a **string under a key**, and the key is the **environment variable name**
  (`SPEACHES_URL`, `HASS_TOKEN`). The same key is the row in the store's `settings` table and the
  field name in the settings UI.
- A `settings.Source` returns raw strings; typed readers (`settings.String`, `Raw`, `Int`,
  `Float`, `Bool`, `Duration`) apply defaults and return errors that start with the key name. An
  empty or whitespace-only value means **unset** (as the old `envcfg` helpers did), so `value: ""` in a
  manifest never hides a stored value.
- Precedence: **environment → store → reader default**, built with
  `settings.Layered(settings.Env, store)`. `Layered` looks at a key and its `Aliases` in each
  source before the next one, so an old name in the environment (`SPEACHES_URL`) wins over the
  new name in the store (`STT_URL`) (fixed by PROVIDERS). A key set in the environment is shown in the UI as
  "set by environment" and is read-only there. This is what keeps Kubernetes deployments working
  unchanged.
- Settings are read **once at start**. The UI marks saved changes "applies after restart" and
  offers `POST /ui/api/admin/restart` (STORE), which shuts the HTTP server down and exits 0; the
  container restart policy (`restart: unless-stopped`, Kubernetes) brings the hub back. Hot
  reload is out of scope for this wave, with one exception: a change of `HASS_URL` or
  `HASS_TOKEN` on the Integrations page rebuilds the built-in `home-assistant` MCP record and
  reconnects it (`mcpclient.Sources.Refresh`, `admin.IntegrationsHook`).
- `hub.ConfigFrom(src)` and `agent.ConfigFrom(log, src)` take any source; tests read the process
  environment with `ConfigFrom(settings.Env)` (`ConfigFromEnv` is a helper in `config_test.go`).

### 3.2 Catalog

`settings.Register(Key{…})` in `init()` of a `keys_*.go` file adds keys; `settings.All()` lists
them by group. A key has `Name`, `Group`, `Type` (`string`, `url`, `int`, `float`, `bool`,
`duration`, `enum` with `Options`, `text`), `Default` (as a string, for UI and docs), `Doc` (one
English sentence), `Secret`, `Bootstrap` and `Aliases`.

- `Secret`: never returned by the API (the UI gets `"set": true`), encrypted in the store (§4.4),
  never logged.
- `Bootstrap`: environment only, never stored: `LISTEN_ADDR`, `CHESHIRE_LOG_LEVEL`,
  `CHESHIRE_HUB_VERSION`, `CHESHIRE_DATA_DIR`, `CHESHIRE_DATABASE_URL`, `CHESHIRE_SECRET_KEY`,
  the directory keys (`CHESHIRE_PHRASE_DIR`, `CHESHIRE_VOICE_DIR`, `SPOTIFY_DATA_DIR`) and
  `OTEL_*`. `settings.BootstrapFrom(settings.Env)` reads them before anything else.
- `Aliases`: old names of a renamed key. Readers try the key, then its aliases; the new name wins.
  **No key is removed in this wave**: every variable that works today keeps working.
- `Key.Page()` says which UI page edits a key: `providers` (groups `llm`, `speech`: model, STT,
  TTS, web search), `integrations` (groups `homeassistant`, `music`, `github`: Home Assistant, MQTT,
  Spotify, problem reports in `keys_github.go`) or `settings` (the rest). A page refuses keys of another page (409); the Settings page
  lists them read-only with `managed_by` and the UI replaces them with a pointer.
- `Key.Importable()` says whether `cheshire-hub settings import-env` may copy a key from the
  environment into the store: not `Bootstrap`, not `EnvOnly`, not the `auth` group (login mode and
  OIDC stay in the deployment), not `CHESHIRE_STATIONS` (its own import, §4.5).
- Each branch registers its keys in its own file: `keys_hub.go` (shared, frozen),
  `bootstrap.go` and a new `keys_auth.go` (STORE), `keys_providers.go` (PROVIDERS),
  `keys_integrations.go` (MCP). A duplicate name or alias panics at start, so a collision between
  branches shows up in the first test after merging.

### 3.3 Bootstrap

| Key | Default | Meaning |
|---|---|---|
| `LISTEN_ADDR` | `:9090` | hub port |
| `CHESHIRE_LOG_LEVEL` | `info` | `trace`, `debug`, `info`, `warn`, `error` |
| `CHESHIRE_DATA_DIR` | `/data/cheshire` | writable volume: SQLite file and `secret.key` |
| `CHESHIRE_DATABASE_URL` | `sqlite://$CHESHIRE_DATA_DIR/cheshire.db` | `sqlite:///abs/path.db` or `postgres://…` / `postgresql://…` |
| `CHESHIRE_SECRET_KEY` | file `$CHESHIRE_DATA_DIR/secret.key` | base64 of 32 bytes (§4.4) |

## 4. Storage, users, OIDC, import (STORE, *implemented*)

### 4.1 Drivers and layout

- SQLite through **`modernc.org/sqlite`** (pure Go; the hub image is built with `CGO_ENABLED=0`
  and must stay so), Postgres through **`github.com/jackc/pgx/v5/stdlib`**. Both behind
  `database/sql`; the dialect is picked by the DSN scheme. No ORM.
- SQLite: WAL, `busy_timeout=5000`, `foreign_keys=ON`, `synchronous=NORMAL`; one connection for
  writes (the hub is a single replica). Postgres: a small pool (4).
- `internal/store`: `Open(ctx, dsn, key) (*Store, error)`, `Close`, migrations, the secret box,
  and one file per aggregate (`settings.go`, `users.go` with OIDC identities, `sessions.go` with
  API tokens, `people.go`, `memory.go`, `owners.go`, `stations.go`, `credentials.go`,
  `mcpservers.go`). Repository methods are declared on `Conn`, shared by `Store` and `Tx`
  (`InTx`, `RollbackTx`). Legacy import in `internal/store/legacy`; the adapter to the hub's
  backends in `internal/store/hubstate`; the admin HTTP API (settings, restart, `/healthz`) in
  `internal/store/admin` (the station registry page is `internal/hub/stationsui`); a test helper for other packages in
  `internal/store/storetest`.
- **Migrations**: embedded SQL, `internal/store/migrations/sqlite/NNNN_name.sql` and
  `internal/store/migrations/postgres/NNNN_name.sql` with the **same numbers** (a test checks it);
  table `schema_migrations(version, applied_at)`; applied at start in one transaction each,
  forward only. A database newer than the binary stops the hub with an error (no silent downgrade).
- Portable column types: ids `TEXT`, times `BIGINT` unix milliseconds, booleans `INTEGER` 0/1,
  JSON and lists `TEXT`, voiceprints `BLOB`/`BYTEA` (little-endian float32). Placeholders are
  written `?` and rebound to `$n` for Postgres in one helper.
- Every repository is tested on SQLite always and on Postgres when `CHESHIRE_TEST_POSTGRES_DSN` is
  set (a local `docker run postgres` is enough).

### 4.2 Schema v1

| Table | Columns (PK first) |
|---|---|
| `meta` | `key`, `value` — schema info, installation id, import markers `import.<source>` |
| `settings` | `key`, `value` (secret ⇒ encrypted), `updated_at`, `updated_by` (user id) |
| `users` | `id`, `username` UNIQUE, `display_name`, `role` (`admin`\|`member`), `password_hash` NULL, `person_id` NULL → `people`, `disabled`, `created_at`, `updated_at` |
| `user_identities` | (`issuer`, `subject`), `user_id` → `users`, `email`, `created_at` — OIDC links |
| `sessions` | `id_hash` (sha256 of the cookie value), `user_id`, `created_at`, `expires_at`, `last_seen_at`, `user_agent` |
| `api_tokens` | `id`, `user_id`, `name`, `token_hash` UNIQUE, `created_at`, `last_used_at`, `expires_at` NULL |
| `people` | `id` (the voice profile id, kept on import), `name`, `child`, `last_seen_at`, `created_at`, `updated_at` |
| `voiceprints` | `person_id` → `people` ON DELETE CASCADE, `model`, `samples`, `embedding`, `updated_at` |
| `memory_facts` | (`person_id` → `people` ON DELETE CASCADE, `id`), `text`, `created_at` — a fact id (`f3`) is unique per person only |
| `schedule_owners` | (`device_id`, `schedule_id`), `person_id` → `people` ON DELETE CASCADE, `kind`, `deadline`, `set_at` |
| `stations` | `device_id`, `name`, `room`, `token_hash` (sha256 hex; empty = token revoked, §4.8), `position`, `created_at`, `updated_at` |
| `credentials` | `name`, `value` (encrypted), `updated_at` — tokens the hub obtains at run time, not settings people type (`spotify.refresh_token` until v4: moved into `spotify_accounts` when the store opens) |
| `spotify_accounts` (v4) | `id`, `spotify_user_id` (unique when known), `display_name`, `device_name` (the personal Connect device, fixed at the first link), `person_id` NULL → `people` ON DELETE SET NULL (unique), `is_default` (at most one by index, exactly one kept by `internal/hub/music`), `refresh_token` (encrypted, place `spotify_accounts/<id>`), `created_at`, `updated_at`. The old single token becomes account `legacy` (`store.Open`, Go: SQL cannot re-encrypt under a new place) |
| `mcp_servers` | `id`, `body` (JSON of `mcpreg.Server`; `env` and `headers` values encrypted), `position`, `created_at`, `updated_at` |
| `reports` (v5) | `id`, `created_at`, `updated_at`, `station`, `source` (`voice` \| `ui`), `turn_id`, `status` (`draft` \| `sent` \| `failed` \| `discarded`), `complaint`, `title`, `body`, `issue_url`, `error`: problem reports, scrubbed text only ([operations.md](operations.md), "Problem reports"). Kept by `internal/store/reportstore` (over `Store.DB`/`Rebind`, not `Conn`), copied by `store copy` |
| `turns` (v3) | `id` (turn ULID), `at` (**nanoseconds**: the list cursor is `at` at full precision), `device_id`, `station`, `route`, `outcome`, `speaker_id`, `speaker`, `private`, `search` (lowercased text and answer, for `q`), `body` (JSON `turnlog.Turn`); indexes on `at`, (`device_id`, `at`), (`route`, `at`), (`speaker_id`, `at`). Written once per id (`ON CONFLICT DO NOTHING`), pruned by `CHESHIRE_TURN_RETENTION` |

Voice profile semantics stay exactly as in `voices.go` (one averaged embedding per person, model
version, "a profile of another model is rewritten, not averaged"); `people` and `voiceprints` are
split so a person can exist without a voice (a user linked before enrolment).

### 4.3 What the hub reads from the store

STORE turns the file-backed types in `internal/hub` into interfaces with two implementations, the
store and an in-memory one for tests: `voiceStore`, `memoryStore`, `scheduleOwners` and `Registry`.
The hub-side logic (thresholds, limits, `reFactRule`, pruning, grace periods, "memory only for
existing people") stays where it is; only persistence moves. The registry becomes live: a station
added in the UI can connect without a restart (`RWMutex` around the maps; order by `position`).
`music.Auth` gets a `TokenStore` (load/save the refresh token) with the file implementation kept
for tests.

As built: the interfaces are `VoiceBackend`, `MemoryBackend`, `OwnerBackend` in
`internal/people` and `Backend` in `internal/stations` (both were in `internal/hub/persist.go`
until steps 8 and 9 of `docs/architecture-review/plan.md`), with today's files as the default
implementation (`people.Files`) and nil as memory only. `main` hands the store to the hub
explicitly: `hubstate.Adapter` provides `People()` and `Registry(env)`, which go into
`hub.Deps` (`hub.New(log, cfg, deps)`, `internal/hub/deps.go`; step 10 of the review plan).
Until then the store rode in on the settings source (`hub.StateSource`, type-asserted by
`ConfigFrom`); that path is gone. `hubstate` preloads everything at start, so a database error
stops the start instead of looking like an empty hub.

### 4.4 Secrets in the database

AES-256-GCM (standard library), value stored as `enc:v1:` + base64(nonce ‖ ciphertext), key from
`CHESHIRE_SECRET_KEY` or `$CHESHIRE_DATA_DIR/secret.key` (created 0600 on first start if missing).
With a Postgres DSN and no `CHESHIRE_SECRET_KEY` the hub refuses to start: the data directory may
not be persistent there. A value that does not decrypt (lost key) is treated as unset, and the hub
logs the key names (never values) once at start; the environment still works.

### 4.5 One-time import of today's data

The owner's live hub must move to the store **without losing anything**. On every start, after
migrations, for each source whose marker `import.<source>` is absent in `meta`:

| Source | From | To |
|---|---|---|
| `stations` | `CHESHIRE_STATIONS` | `stations`: order → `position`, token → sha256 |
| `voices` | `$CHESHIRE_VOICE_DIR/*.json` | `people` + `voiceprints`, **ids kept**; same validation and "skip with WARN" as `newVoiceStore` |
| `memory` | `$CHESHIRE_VOICE_DIR/memory/<id>.json` | `memory_facts` (ids kept), `people.last_seen_at`; orphans dropped like `pruneOrphans` |
| `owners` | `$CHESHIRE_VOICE_DIR/owners/schedules.json` | `schedule_owners` |
| `spotify` | `$SPOTIFY_DATA_DIR/tokens.json` | `spotify_accounts` row `legacy`, default (until v4: `credentials['spotify.refresh_token']`) |

- Each source is one transaction that also writes its marker; a source that cannot be read
  (directory missing) is marked done with nothing imported; a malformed file that today's code
  would refuse stops the hub with the file name, nothing half-written.
- Files are **never modified or deleted**. The log says which sources were imported and that the
  files may be removed after checking the UI.
- Re-importing a source = deleting its marker row: `cheshire-hub import -redo <source>`;
  `cheshire-hub import -dry-run` runs every source in one rolled-back transaction and prints what
  would be imported. A missing directory or variable marks the source done with nothing; an
  unreadable voice or memory directory stops the hub; a malformed `schedules.json` or
  `tokens.json` is skipped with a WARN, as the file code always did.
- Settings from the environment are **not** copied: while a variable is set it wins anyway
  (§3.1), and a copy would outlive its removal, so removing a variable from a deployment would
  silently keep the old value instead of the default (and break rollbacks such as dropping
  `ANTHROPIC_API_KEY`). Copies written by earlier builds (`updated_by = 'import'`) are deleted at
  every start, with a log line naming the keys.
- Moving an env-configured deployment to the UI is an explicit step instead:
  `cheshire-hub settings import-env [-dry-run] [-keys K1,K2]` (`legacy.ImportEnv`) writes the current
  values of importable keys (§3.2) in one transaction, secrets encrypted, with
  `updated_by = 'cli:import-env'`, which the start-up cleanup leaves alone; a value equal to the
  stored one is not rewritten. It prints key names and statuses, never values. The owner then
  removes the variables and restarts. `cheshire-hub settings list [-set]` prints key, page,
  source (`env`, `db`, `default`) and whether it is set.
- Moving a hub from one database to another (SQLite → Postgres) is `cheshire-hub store copy -to <DSN>
  [-dry-run] [-force]` (`store.CopyTo`, `store.VerifyCopy`): it migrates the target, copies every
  table of `copyTables` in `internal/store/copy.go` (FK-safe order; a source table it does not know stops it) in one
  target transaction with primary keys, times and sealed values byte for byte, resets
  serial/identity sequences, then compares row counts, per-table digests and which sealed values
  decrypt. The target must be empty; one that already has the schema needs `-force`.
- `CHESHIRE_STATIONS`, when set, remains the **authoritative registry** (UI shows the stations
  read-only with "managed by environment"); the imported copy is what remains when it is removed.

### 4.6 Users and roles

`internal/auth` (*implemented*: roles, user in context, `Require`, `Open`) is extended by STORE
with password hashing, sessions, API tokens and OIDC; the context API stays as it is. The records
(account, role, session, API token, OIDC identity) live in `internal/accounts`, which imports
nothing: `internal/store` keeps them and implements the ports of `auth` without importing it, and
`auth` names them by aliases.

| Endpoint | member | admin |
|---|---|---|
| `GET /ui/api/overview`, station history | ✓ | ✓ |
| Station actions (`announce`, `volume`, `stop`, `display`, `listen`, `alarm`, `dnd`, `sleep`, `noise`) | ✓ | ✓ |
| `GET /ui/api/voices`, enroll, child flag, memory | own linked person only | all |
| `GET /ui/api/turns*`, `/logs` (transcripts of everyone) | — | ✓ |
| `POST /ui/api/update`, settings, users, stations, MCP registry, providers test, restart | — | ✓ |
| `/spotify/login` | — | ✓ |
| `/ui/api/spotify/accounts`, `link`, `accounts/pair`, `accounts/delete` | own linked person's account only (not the default one for delete) | all |
| `/ui/api/spotify/accounts/save` (person, default) | — | ✓ |
| `HubService` (`Announce`, `ListStations`) | API token | API token |
| `StationService` | station token (unchanged); without a usable one, pairing (§4.8) | |
| `/metrics` | open, as today (protect it at the network level) | |

- Passwords: **argon2id** (`golang.org/x/crypto/argon2`, already in the module graph), m=19 MiB,
  t=2, p=1, 16-byte salt, PHC string format. Login attempts limited per username and per client
  address (5 per minute, then 429). The client address is the connection's, or, when the
  connection comes from `CHESHIRE_TRUSTED_PROXIES` (addresses/CIDRs, env only), the rightmost
  untrusted `X-Forwarded-For` hop: behind a proxy everyone would otherwise share one bucket.
- Sessions: 32 random bytes in cookie `cheshire_session` (`HttpOnly`, `SameSite=Lax`, `Secure`
  when the request came over TLS or `X-Forwarded-Proto: https`, `Path=/`), stored as sha256,
  30 days sliding, deleted on logout and when the user is disabled or deleted. A session opened
  through OIDC also ends 12 hours after login however often it is used (`auth.OIDCSessionMax`,
  `sessions.method`, schema v2): roles are read from the provider only at login, so a role
  removed or an account disabled there closes access within that time.
- API tokens: `chs_` + 32 random bytes base64url, shown once, stored as sha256, sent as
  `Authorization: Bearer …`; accepted on `/ui/api/*` and `HubService` with the owner's role.
- CSRF: the cookie is `SameSite=Lax` and every mutating call stays a JSON POST behind
  `httpjson.Guard` (*implemented*), as today. New endpoints use only GET and POST.
- A user may be linked to a person (`users.person_id`); a member sees and edits only that person's
  voice and memory. Turns stay admin-only; the journal now carries `speaker_id`, so a per-person view
  is possible later.

### 4.7 Login methods

- Local password: `POST /ui/api/auth/login {username, password}`, `POST /ui/api/auth/logout`,
  `GET /ui/api/auth/me` → `{user, id, display_name, role, person_id, auth: "required"|"off",
  oidc: bool, setup: bool, password_login: bool, password: bool}`; not signed in is 200 with
  `user: ""`. Own password
  and API tokens: `POST /ui/api/auth/password`, `GET /ui/api/auth/tokens`,
  `POST /ui/api/auth/tokens/create|delete`; users: `GET /ui/api/users`,
  `POST /ui/api/users/save|delete` (admin). Details in [ui-api.md](ui-api.md).
- OIDC (any provider; the owner uses Keycloak): `github.com/coreos/go-oidc/v3` +
  `golang.org/x/oauth2`, authorization code with PKCE and `state`/`nonce`; `GET /auth/oidc/login`,
  `GET /auth/oidc/callback`. Keys (group `auth`, `keys_auth.go`): `OIDC_ISSUER`,
  `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` (secret), `CHESHIRE_PUBLIC_URL` (base for the redirect
  URI `…/auth/oidc/callback`, and for Spotify's `…/spotify/callback`), `OIDC_SCOPES` (default `openid profile email`),
  `OIDC_ROLES_CLAIM` (dot path, e.g. `realm_access.roles` for Keycloak), `OIDC_ADMIN_ROLE`,
  `OIDC_MEMBER_ROLE`. A user is matched by (issuer, subject); the first login creates the user
  when the role claim maps to a role, otherwise 403. The role is re-evaluated at every login.
  The claim is read from the ID token and, when absent there, from the access token verified
  with the same keys (Keycloak's default mapper puts realm roles only there).
- **With OIDC, password login is off.** When `OIDC_ISSUER` is set, `POST /ui/api/auth/login`,
  `auth/setup`, `auth/password` and a password in `users/save` answer 403, no setup token is made
  or logged, `CHESHIRE_ADMIN_USER`/`CHESHIRE_ADMIN_PASSWORD` are ignored (with a WARN), password
  sessions opened before are not accepted, API tokens (`chs_…`) of users without a linked OIDC
  identity are refused (a WARN at start names such users), and the login page shows only the provider button
  (`me.password_login: false`). The first admin is the first user who signs in with
  `OIDC_ADMIN_ROLE`. Break-glass: `CHESHIRE_PASSWORD_LOGIN=true` (bootstrap, env only, group
  `auth`) turns password login and the setup token back on next to OIDC and logs a WARN at every
  start; `cheshire-hub user passwd` writes the database directly and works in every mode. Without
  OIDC nothing changes.
- First run: when `users` is empty, `CHESHIRE_ADMIN_USER` + `CHESHIRE_ADMIN_PASSWORD` (bootstrap,
  env only) create the admin at start; otherwise the hub logs a one-time setup token and the UI
  shows a setup page that needs it (`POST /ui/api/auth/setup`). `cheshire-hub user add|passwd|list`
  (subcommands against the same DSN) is the recovery path. `CHESHIRE_AUTH`, `CHESHIRE_ADMIN_USER`,
  `CHESHIRE_ADMIN_PASSWORD` and `CHESHIRE_PASSWORD_LOGIN` are `Bootstrap` keys registered in
  `keys_auth.go` (the UI cannot turn login off); `settings.Bootstrap` gained `Auth`, `AdminUser`,
  `AdminPassword`, `PasswordLogin`, `VoiceDir` and `SpotifyDir`.
- `CHESHIRE_AUTH` (`required` | `off`, default `required`): `off` installs `auth.Open` (today's
  behaviour: whoever reaches the port is an anonymous admin) and logs a WARN at every start. It is
  for trusted LANs and for the migration of existing deployments.

### 4.8 Station pairing (*implemented*)

A station is added from the UI instead of a token typed into its identity file. Existing stations
with their tokens sign in unchanged; a registry pinned by `CHESHIRE_STATIONS` cannot pair (the
pairing attempt is refused as an unknown station was before).

1. **Station.** `cheshired` without a token (no `/data/cheshire/identity/token`, no `-token`), or
   with one the hub no longer accepts, connects as always and sets `Hello.pairing` (new firmware
   always sets it: it is a capability) and `Hello.model` (device tree).
2. **Hub.** A Hello whose token does not match, with `pairing` set, goes to `Deps.Pairing`
   (`internal/hub/pairing.Server`) instead of `Unauthenticated`. It registers a request in
   `stations.Pairings` (owned by the registry, memory only) and answers with `PairingCode`
   instead of `Welcome`: six digits from `crypto/rand`, valid for 10 minutes. The same code goes
   again with its spoken form (`voice`, PCM 24 kHz from the hub's TTS: "Код привязки: … Повторяю:
   …") once synthesis is done, and without voice every 30 s as the stream's keepalive. The same
   station reconnecting while its code is alive gets the same code.
3. **Station.** The clock display scrolls the code (`123-456`) for its whole validity; the voice
   plays once per code, the action button repeats it (instead of opening a turn); the code is
   also logged locally (a Mini has no display).
4. **Admin.** Settings → Stations lists the request under "Ожидает привязки" with device id,
   model, platform, firmware (each clipped to 64 runes), address, age and time left; `known` marks
   a device id that is already in the registry, `has_token` and `online` that the registered
   station still has a valid token or a live session (the UI warns and asks for an extra
   confirmation). The admin types the code, a name and a room (`POST /ui/api/admin/stations/pair`).
5. **Hub.** A matching code puts the station in the registry (a known one keeps its place) with
   a fresh random token (24 bytes, base64url; only its sha256 is stored) and sends
   `StationToken` on the waiting stream, then ends it.
6. **Station.** It writes the token to its identity file through `internal/station/identity`
   (`fsx.WriteFileAtomic`: temporary file, fsync, rename, fsync of the directory, mode 0600),
   keeps it in memory even if the write fails, clears the code and reconnects at once with it.

Every change of a token hash ends the live session that authenticated with the old one
(`stationsui.Sessions.Drop` over `hub.Hub.Link`): revoke, rotate, a token typed in on save,
approval of a pairing request and delete. Revoking (`/stations/revoke`) stores `RevokedHash`
(64 zeros: no token hashes to it, and a hub image without pairing still loads the row); the
station (new firmware) comes back as a pairing request marked `known`. Rotating
(`/stations/rotate`) stores a new hash and shows the token to the admin once; it is never sent
over the stream, because rotation answers a leaked token and the live session may be the thief's.
A station with pairing then asks for a code on its own clock.

Who may ask: a request for a device id that has a live authenticated session is refused
(`FailedPrecondition`); a second request for a device id that is already pending gets a **new**
code and ends the first stream (the device id is not a secret, so a stream that only knows it must
never learn the code on the real station's clock); re-requests count against the per-address
limit. At most 2 code syntheses run at once, the rest wait up to 20 s and fall back to the clock.
StationService messages are capped at 1 MiB (`connecthttp.WithReadMaxBytes`).

Limits (`internal/stations/pairing.go`): 8 requests at once; 5 new codes per address per
10 minutes (the address is the connection's, or the rightmost untrusted `X-Forwarded-For` hop on
a connection from `CHESHIRE_TRUSTED_PROXIES`, as for the login limit, `netx.ClientAddr`); 5 wrong
codes drop a request (the station gets a new code when it reconnects); 10 wrong codes per minute
stop approvals for the whole hub (429).

## 5. MCP (MCP)

### 5.1 SDK

**`github.com/modelcontextprotocol/go-sdk`** (v1.8.0, already in `go.mod`) for servers and the
client; **ADK `mcptoolset`** wraps a client session as an ADK toolset, exactly as the HA toolset
does today (`internal/agent/env_mcp.go`, `internal/hass/mcp.go`). No other MCP library.

### 5.2 What stays inside the hub

Everything that addresses the turn's station or hub state (§1.4 "hub-internal"): station tools,
hub tools, Spotify, `device_alias`/`home_control`/`ha_automation`, `web_search`. They keep being ADK tools in
process: an MCP round trip would only add a serialisation layer around a callback into the hub,
and they need the hub's context (`withTurnStation`, `withTurnPerson`) that an external process
cannot have.

### 5.3 Built-in servers

- Each integration package exports `ToolName`, `Description`, `Args`, `Result` and
  `Run(ctx, Args) Result` and imports neither ADK nor
  the MCP SDK; `internal/mcpserver/tools.go` registers them with one generic `addTool` (typed
  `mcp.AddTool` handlers; since plan step 6 of docs/architecture-review, before that each
  integration had its own `mcp.go`). `testdata/tools.golden.json` pins what the model sees.
  Tool names do not change (`calc`): the prompt, the child guard, privacy and the turn journal
  key on them. Weather, currency, to-do lists, transport, events and jokes were built-ins until
  2026-12 and are external servers now (§1.4); `mcp-berlin-transport`, `mcp-berlin-events` and
  `mcp-anekdot` keep the names and schemas of the former built-ins.
- `internal/mcpserver` maps a built-in name to a constructor:
  `calc`.
- **One binary, one server per integration**: `cmd/cheshire-mcp serve <name> [-http :8090]`
  (stdio by default; HTTP on path `/mcp`, `GET /healthz`, bearer `CHESHIRE_MCP_TOKEN` when set)
  and `cheshire-mcp list`. Per-integration servers can be enabled one by one and keep each tool
  list small; one binary keeps one image and one build.
- A built-in whose integration has its own retries can get a longer call ceiling in its
  registration (`Builtin.Timeout`); `calc` uses the default.
- In the hub the built-ins run **in process** over `mcp.NewInMemoryTransports()` and go through the
  same client path as external servers. Their dependencies come from the hub (`mcpserver.Deps`:
  log, the home clock, version).
- Enabled by settings (`keys_integrations.go`): `CHESHIRE_MCP_CALC` (default true). The switches
  and settings of the removed built-ins (`CHESHIRE_MCP_WEATHER`, `CHESHIRE_MCP_CURRENCY`,
  `CHESHIRE_MCP_ANEKDOT`, `CHESHIRE_MCP_TODO`, `CHESHIRE_BERLIN_TRANSPORT`,
  `CHESHIRE_BERLIN_EVENTS`, `BVG_STOPS`, `HOME_LAT`, `HOME_LON`, `WEATHER_LAT`, `WEATHER_LON`) are
  retired keys (`internal/settings/retired.go`): removed from the store at start with an INFO
  line, named in a WARN when set in the environment.
  `CHESHIRE_MCP_SERVERS` (§5.5) and `CHESHIRE_MCP_UI_STDIO` (§5.6) are in the same file. A bad
  value of any of them stops the hub with exit code 2 and the key name, like every setting.

### 5.4 Turn context for MCP tools (*implemented*: `internal/turnmeta`, `turnMeta` in `cmd/cheshire-hub/tools.go`)

An MCP tool that needs to know where the turn came from reads `_meta["io.github.alice-and-cheshire/turn"]`
of the `tools/call` request:
`{device_id, station, room, person_id, person, child, time_zone, language}` (empty fields
omitted). The hub's client adds it with a sending middleware (`mcp.Client.AddSendingMiddleware`
on `tools/call`) from the station and person of the turn (`hub.TurnRouter.TurnStation`,
`TurnPerson`); the ADK tool context carries the turn's values.

- Sent only when the server's registration says `send_turn_context`; the person only with
  `share_person` (`turnmeta.Turn.WithoutPerson`). Built-ins: both true. External servers:
  both false by default.
- Servers must work without it (vanilla MCP clients do not send it); `turnmeta.From` parses it.

### 5.5 Registry (*implemented type*: `internal/mcpreg`)

`mcpreg.Server` is one registration: `id`, `title`, `transport` (`builtin` | `stdio` | `http`),
`builtin`, `command`/`args`/`env`, `url`/`headers`, `disable_sse`, `enabled`, `tools`
(allow-list, server names), `tool_prefix`, `private_tools` (server names), `send_turn_context`,
`share_person`, `timeout_ms`, `arg_defaults` (tool → argument → value, added to a call when the
model left the argument out; [mcp.md](mcp.md#argument-defaults)), and the computed `origin`. `disable_sse` skips the standalone GET
stream for stateless servers (HA); `tool_prefix` (`[A-Za-z][A-Za-z0-9_-]{0,15}`) is prepended to
every tool name of the server, so two servers with the same tool names can both be used.
Registrations come from three places, merged by `id` in this order of authority:

1. `builtin`: computed from the settings above, plus `home-assistant` (transport `http`,
   `HASS_URL + /api/mcp`, bearer `HASS_TOKEN`, `disable_sse`, 30 s per call, the existing
   `homeTools` filter applied by the hub as `Options.Filter`) whenever `HASS_TOKEN` is set: that is
   today's HA toolset, unchanged. Disabled built-ins are listed too (the UI names their setting);
2. `env`: `CHESHIRE_MCP_SERVERS`, a JSON array of `mcpreg.Server`, read-only in the UI;
3. `store`: `mcpreg.Store`, implemented by STORE (`mcp_servers` table), edited in the UI. It
   reaches the hub as `toolDeps.mcpStore` in `cmd/cheshire-hub/main.go`, from the unexported
   `state.mcp` field that `openState` fills with the store. With no store (tests) the registry is
   built-ins plus environment and the UI shows it read-only (`save`/`delete` answer 503).

Registry edits in the UI apply **at once**, not at restart: the client reconnects only the
servers whose registration changed. The exception is `private_tools`: the agent reads its list of
private tools once, so a private tool of a server added later is withheld (status `restart`) until
the next start.

### 5.6 Client behaviour

- `internal/mcpclient` owns one client session per enabled server: in-memory for built-ins,
  `mcp.CommandTransport` for stdio (the hub supervises the process, restarts it with backoff, logs
  its stderr at debug with the server id), `mcp.StreamableClientTransport` for HTTP.
- The tool list is **cached** (ADK lists tools on every model call) and refreshed on
  `notifications/tools/list_changed` and every 5 minutes; a turn never waits on a slow `ListTools`.
- A server that is down contributes no tools to the turn (the `optional` wrapper of today's HA
  toolset) and is shown as failing in the UI; it never fails the turn.
- Per-call timeout `timeout_ms` (default 10 s for built-ins and stdio, 15 s for HTTP).
- Tool names at the model: the server name with `tool_prefix`, every character outside
  `[A-Za-z0-9_-]` replaced by `_`; longer than 64 characters — dropped (`bad_name`). The hub's own
  in-process tools (`Options.Reserved`: station, hub, Spotify, `home_control`, `web_search`,
  display) hold their names first, then servers in registry order; a later tool with a taken name
  is dropped with one WARN and shown in the UI (`collision`, with the owner). Two tools with one
  name would make ADK refuse the turn.
- A call result reaches the model the way an ADK tool result did: a structured object as the
  result map itself (our servers answer that way, so `error` in it still marks the call as failed
  in the journal), anything else as `{"output": text}` like ADK `mcptoolset`; `isError` becomes the
  tool error with the server's text.
- stdio processes get only `PATH`, `HOME`, `LANG`, `LC_ALL`, `TZ`, `TMPDIR`, `SSL_CERT_*` from the
  hub's environment, plus the registration's `env`: the hub's environment holds model keys and the
  HA token. stdio servers can be added in the UI only with `CHESHIRE_MCP_UI_STDIO=true`
  (default false): such a registration is a command the hub runs on its own machine. That
  variable and `CHESHIRE_MCP_SERVERS` are `EnvOnly` catalog keys: never read from the store,
  never saved by the Settings page.
- `private_tools` are added to `agent.Config.PrivateTools`; the child/unverified guards
  (`childmode.go`) already apply to every tool by name.
- The prompt names no tool of an external server: it speaks of weather, currency rate and list
  tools "if connected", and the model picks a tool by its description.
- The hub gets HA from the registry (`agent.HomeTool` filters its tools); `agent.ConfigFrom` builds
  no HA toolset (it did for alice-agent, the Yandex Dialogs webhook deleted in 2026-12).
- The hub sets `agent.Config.Instruction` to `agent.HomeInstruction(WEATHER_CITY)`: the built-in
  prompt with the home city named. There is no direct weather route any more: weather questions go
  to the model like any other.

### 5.7 UI API (admin)

`GET /ui/api/mcp/servers` (registrations with origin, state, tools, last error; secrets as
`"set": true`), `POST /ui/api/mcp/servers/save`, `POST /ui/api/mcp/servers/delete`,
`POST /ui/api/mcp/servers/test` (connect and list tools). Mounted through `toolWiring.Routes`
wrapped in `protect`, `httpjson.Guard` and `auth.Require(admin)`. Only `store` records are saved or
deleted; an empty secret value in `save` keeps the stored one. Full shapes: [mcp.md](mcp.md).

## 6. Providers (PROVIDERS, *implemented*; user guide: [providers.md](providers.md))

### 6.1 Interfaces (*implemented*)

- LLM: ADK `model.LLM`, optionally `Effort() string` (shown in the UI and journal).
- STT: `speech.Transcriber` — `Transcribe(ctx, audio io.Reader) (string, error)`; input is the
  turn's Ogg/Opus (or WAV from the self-test).
- TTS: `speech.Synthesizer` — `Session(ctx) (SynthSession, error)`; `SynthSession.Speak(ctx, text,
  onPCM)` delivers **PCM S16LE mono at `speech.SynthSampleRate` (24 kHz)** as bytes, the way a
  station receives it in `AudioFrame.data`, as it is produced, and `Close()`. A provider whose
  server returns another rate resamples itself. (Until 2026-12-06 `onPCM` took `[]int16`, and every
  consumer turned it back into bytes.)
- `hub.Config.STT` / `hub.Config.TTS` carry them into the hub; nil falls back to today's clients.
- `speech.Named` (`Provider() string`) and `speech.ProviderName(v)` name an implementation for
  span attributes, metric labels and the UI (`openai`, `stream`, `anthropic`, `none`; `custom`
  without the method).

### 6.2 Package and settings

`internal/providers`: `FromSettings(ctx, log, src) (Set, error)` with
`Set{LLM, STT, TTS, Info, Config}` (Info: provider, model, effort, voice, URL and what is missing,
for the UI and the self-test; never a key). `Resolve`/`ResolveLLM`/`ResolveSTT`/`ResolveTTS` only
read settings, `Build`/`NewLLM`/`NewSTT`/`NewTTS` construct; `cmd/cheshire-hub/providers.go`
(`providerSet.hubConfig`) fills what the hub shows (`Config.Providers`, a `hub.ProviderStatus`) and
the model check (`Config.LLMCheck`) from the same resolution. The sentinel errors the self-test
classifies (`ErrNotConfigured`, `ErrModelNotListed`) live in the kernel package
`internal/provider`; `providers` and `agent/llm` export the same values. Settings
in `keys_providers.go`; today's names keep working as aliases or fallbacks:

| Key | Values / default | Today's names |
|---|---|---|
| `LLM_PROVIDER` | `anthropic` \| `openai` \| empty = auto | auto = today: `ANTHROPIC_API_KEY` ⇒ anthropic, else `NEBIUS_API_KEY` ⇒ openai with Token Factory |
| `LLM_API_KEY` | secret; optional for `openai` with a local base URL (Ollama) | `ANTHROPIC_API_KEY` (anthropic), `NEBIUS_API_KEY` (openai) |
| `LLM_MODEL` | provider default | `CLAUDE_MODEL` (anthropic), `MODEL` (openai) |
| `LLM_EFFORT` | `low` (anthropic) | `CLAUDE_EFFORT` (catalog alias) |
| `LLM_BASE_URL` | `https://api.openai.com/v1` for openai; Token Factory only on the legacy path (`NEBIUS_API_KEY` or `TOKENFACTORY_BASE_URL`) | `TOKENFACTORY_BASE_URL` |
| `STT_URL`, `STT_MODEL`, `STT_API_KEY`, `STT_LANGUAGE` (`ru`), `STT_PROMPT` (built-in, `off` disables) | OpenAI-compatible `/audio/transcriptions` that accepts Ogg/Opus | `SPEACHES_URL`, `SPEACHES_MODEL` |
| `TTS_PROVIDER` | `stream` \| `openai`; empty = `stream` for `ws://`/`wss://` URLs or paths ending in `/speech/stream`, else `openai` | — |
| `TTS_URL`, `TTS_VOICE`, `TTS_MODEL`, `TTS_API_KEY`, `TTS_SAMPLE_RATE` (24000), `TTS_LANGUAGE` (`Russian` for `stream`) | `openai` = `POST /audio/speech` with `response_format: pcm`, streamed body | `TTS_URL`, `TTS_VOICE` |

Because the provider-specific legacy keys depend on the provider, `LLM_MODEL` and `LLM_API_KEY`
are **not** catalog aliases: `internal/providers` resolves "new key, then the provider's legacy
key, then the provider default" explicitly, with a test per combination. The STT and TTS renames
are plain catalog aliases: register `STT_URL` with `Aliases: ["SPEACHES_URL"]` (and drop the old
`Key` entry from `keys_providers.go`), so the UI shows one key and both names work.

### 6.3 Behaviour

- A missing provider no longer stops the hub, **with or without a store**: the provider is a
  `NotConfigured…` implementation whose calls fail with `providers.ErrNotConfigured` and name the
  missing key; the hub's existing fallbacks (cached phrase, generic phrase, earcon) answer, the
  start log has a WARN per kind, the self-test reports `not_configured` and the Providers page a
  banner. The `SPEACHES_URL: required` / `TTS_URL: required` checks are gone; only a value that
  cannot be understood stops the hub (exit 2, key name).
- `agent.ConfigFrom` builds no model: the caller injects `Config.Model` (the hub from
  `openProviders`, where nothing set gives `providers.NotConfiguredLLM`).
- UI API (admin, mounted by `openProviders` behind `protect` and `httpjson.Guard`):
  `GET /ui/api/providers`, `POST /ui/api/providers/test {kind, values?, clear?}` (one round trip
  with unsaved values: key check and a one-word answer for the LLM, TTS → STT for speech) and
  `POST /ui/api/providers/save {values, clear}`. Secrets are write-only. A saved key is never sent
  to an address it was not typed for: a changed address drops it from a test and erases it on
  save. Details: [providers.md](providers.md).
- **Saving needs the store**: `state.Settings` (STORE) implements `providers.SettingsWriter`
  (`SetSetting(ctx, key, value string) error`, empty value = delete) and
  `providers.SettingsReader` (`CurrentSettings(ctx)`: environment over what the store holds now,
  so the page shows a saved value and "restart required" before the restart). `openProviders`
  finds both by a type assertion on the source; without a writer the page shows and tests but
  does not save, without a reader it shows the settings the hub started with.
- The self-test also checks the model without generating (`llm.Claude.Check`: `GET
  /v1/models/{model}`; `llm.Chat.Check`: `GET /models`, a model missing from the list is a
  warning) and records stage `llm`.
- Spans keep their names (`stt`, `tts`, `tts.first_audio`, `agent.run`, `llm.call`) and gain
  attribute `cheshire.provider`; `hub.stt.*` and `hub.tts.*` metrics gain a low-cardinality
  `provider` label (`telemetry.Turns.RecordSTT/RecordTTS` take it).

## 7. Deployment

### 7.1 Image

- `cmd/cheshire-hub/Dockerfile` stays `CGO_ENABLED=0`. STORE makes Soloist optional (the image
  must build without `out/soloist`; Spotify then reports "not configured"), creates
  `/data/cheshire` owned by 65534 so named volumes are writable, and adds `GET /healthz`
  (*implemented*; the image checks itself with `cheshire-hub healthcheck`, it has no curl).
- `cmd/cheshire-mcp/Dockerfile` (MCP): distroless static, entrypoint `cheshire-mcp`.

### 7.2 docker compose (*implemented*: `docker-compose.yml`)

The branches built the compose parts as separate files under `deploy/compose/`, one per owner.
The integration merged them into **one `docker-compose.yml` at the repository root** with
`.env.example` next to it, so a stranger runs `cp .env.example .env && docker compose up -d
--build` from a fresh clone ([self-hosting.md](self-hosting.md)). The hub and `cheshire-mcp`
images are built from the repository; nothing in it needs a GPU.

| Service | Profile | Content |
|---|---|---|
| `hub` | default | the hub image, named volume `cheshire-data` at `/data/cheshire` (SQLite + `secret.key`), `.env`, `cheshire-hub healthcheck` |
| `postgres` | `postgres` | Postgres 17 with its own volume; the hub waits for it (`depends_on … required: false`) |
| `speaches` | `whisper`, `tts` | speaches 0.8.3 CPU: OpenAI-compatible STT (faster-whisper) and TTS (Piper, Kokoro); one container for both profiles |
| `whisper-model`, `tts-model` | `whisper` / `tts` | one-shot `curl` that asks speaches to download `STT_MODEL` / `TTS_MODEL` (speaches does not download by itself) |
| `otel-collector` | `otel` | Collector contrib 0.141.0, config from `deploy/otel/`: OTLP gRPC 4317 and HTTP 4318 for traces and the turn journal, the `prometheus` receiver scraping `hub:9090/metrics`, all to the `debug` exporter |
| `jaeger` | `jaeger` | Jaeger 2 all-in-one (UI on 127.0.0.1:16686); the collector forwards traces to it with `OTELCOL_CONFIG=collector-jaeger.yaml` |
| `cheshire-mcp` | `mcp` | `cheshire-mcp serve ${CHESHIRE_MCP_SERVE:-calc} -http :8090`, an example of an external HTTP MCP server to register in the hub |

The built-in MCP servers need no container: they run inside the hub (§5.3). A profile cannot add
environment to the hub, so the hub's side of a profile (`STT_URL`, `TTS_URL`,
`OTEL_EXPORTER_OTLP_ENDPOINT`, …) is a commented block in `.env.example`. `docker compose config`
must pass with every profile.

### 7.3 Kubernetes

Every variable that works today keeps working (§3.2). One replica with `Recreate` stays the model
(SQLite has one writer; station sessions live in memory). An existing deployment whose volume is
mounted somewhere other than `/data/cheshire` sets `CHESHIRE_DATA_DIR` to that mount; the
read-only root filesystem of such deployments makes a wrong data directory fail at start instead of
losing data. Each branch lists in its report the variables an existing deployment has to add.

## 8. Wiring in cmd/cheshire-hub (*implemented*)

`main.go` is the only place where the parts meet, in this order:

1. `settings.BootstrapFrom(settings.Env)` → logger (level from bootstrap), signal context.
2. `openState(ctx, log, boot)` — **state.go (STORE)**: today `settings.Env`, `auth.Open`, no
   routes. Returns `state{Settings, Protect, Routes, Close}`.
3. `hub.ConfigFrom(st.Settings, hubChecks...)` (provider, integration and HA checks:
   **hubconfig.go**); OTLP (`tracing.Setup`) and metrics (`telemetry.New`).
4. `openProviders(ctx, log, st.Settings)` — **providers.go (PROVIDERS)**: LLM, STT and TTS
   from the settings (`providers.FromSettings`) and the Providers page routes. Returns
   `providerSet{LLM, STT, TTS, Routes}`; `prov.hubConfig(&cfg, &deps)` puts STT/TTS into
   `hub.Deps` and the addresses and models the UI shows, `Providers` and `LLMCheck` into `cfg`,
   and main puts LLM into the agent config. `deps.Pairing` = `pairing.New(log, st.stations,
   deps.TTS, st.auth.TrustedProxies())` (station pairing, §4.8).
5. `agent.ConfigFrom(log, st.Settings)`, the HA snapshot (`internal/hub/inventory`), OTA
   (`internal/hub/updates`), `newSpotify` (**spotify.go**, accounts from the store), quiet
   (`internal/hub/quiet`, **quiet.go**: `deps.Quiet`, built by the hub over its sessions), and
   `hub.NewTurnRouter(log, cfg, deps)`: the target of the agent's tools together with the hub's
   session layer (`core`: registry, live sessions and their UI view, HA face) and the station
   services over it (phrases outside a turn, schedules, quiet, speech out, people, the HA
   snapshot), built before the agent and the hub.
6. `spotifyTools` and `wireTools(ctx, log, toolDeps{settings, cfg, deps, router, extra}, &acfg)` —
   **tools.go (MCP)**: today station, hub, Spotify and info tools in process; returns
   `toolWiring{Routes, Close}`.
7. `agent.New`, then `hub.New(log, cfg, deps)` with everything the hub uses in `hub.Deps`
   (stations, people, speech, metrics, turn journal: OTLP emitter + the store's `turns` table; the
   HA snapshot, OTA, time zone, music, quiet, the agent and the router, whose
   session layer and services `hub.New` takes; it builds the turn itself), the journal's retention loop, and `startSpotify` — **spotify.go**:
   `spot.Start(ctx, musicStations{…})` over the registry, `h.Link` and the router's turn context;
   `st.pairs` (`stations.NewPairings`) is shared by the pairing stream (`pairing.New`) and the
   registry page.
8. Connect handlers, mux: `/metrics`, `/` = `st.Protect(uiapi.Handler(log, metrics, ui))` with
   `ui := h.UI()` and `ui.Music` = the Spotify status, Spotify, the station registry page
   (`stationsui.New(log, st.stations, st.pairs, stationsui.NewSessions(h.Link…))`), then `st.Routes`, `prov.Routes`,
   `tw.Routes`, each called as `mount(mux, st.Protect)`. After the hub listens: `inv.Start`,
   `h.StartMQTT`, `h.StartHADevices`, `upd.Start(ctx, url, h.UpdateSessions)`, `h.StartSelfTest`,
   `h.StartDNDSchedule`.

Seam rules:

- A branch changes the **body** of its seam function and its own files; `main.go` itself changes
  only where this list allows: STORE may add a `HubService` auth interceptor at the
  `RegisterHubServiceHandler` line and a subcommand dispatch (`cheshire-hub user …`) as the first
  statement of `main`. As built: `subcommand(os.Args[1:])` dispatches `user`, `import` and
  `healthcheck` (`usercmd.go`), and `st.guardHub(hub.NewService(h))` wraps `HubService` (connect v2
  has no handler options, so it is a wrapper of `HubServiceHandler`, `userhub.go`). `state` gained
  an unexported `auth` field for it; its four exported fields are unchanged. `/spotify/login` is
  admin-only through `music.Auth.Guard`, which main sets to `auth.Service.Admin`.
- Routes a branch mounts are wrapped in `protect` (login) and `httpjson.Guard` (CSRF), and in
  `auth.Require(role, …)` per endpoint.
- Nothing outside `internal/hub` reaches into hub internals; what a branch needs from the hub is an
  exported method added in the branch's own file of `internal/hub` (as `turnmeta.go` did).

## 9. Observability

### 9.1 What exists

- **Traces** (hub): OTLP, only when `OTEL_EXPORTER_OTLP_ENDPOINT` or
  `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set (`internal/tracing`); otherwise no-op providers and
  no connections. gRPC unless `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf` (the integration added
  HTTP and kept gRPC as the default, unlike the OpenTelemetry spec, so deployed hubs do not move
  to another port); `OTEL_SDK_DISABLED=true` turns export off. Export errors (collector down) are
  one WARN a minute in the hub's log, not a line per failed batch. Resource: `service.name`
  (`OTEL_SERVICE_NAME`, default `cheshire-hub`), `service.version`, SDK attributes and
  `OTEL_RESOURCE_ATTRIBUTES`. Spans: `turn`, `stt`, `agent.run`, `llm.call`, `tool <name>`,
  `mcp.call`, `local_intent`, `tts`, `tts.first_audio`, `announce`, `selftest`, `ha.inventory`,
  `ota.offer`. `llm.call`, `tool <name>` and `agent.run` follow the OpenTelemetry GenAI conventions
  and carry Langfuse attributes (generation / tool / agent observations, session = model
  conversation, user = recognised person id, trace name = route); ADK's own instrumentation
  scope `gcp.vertex.agent` is silenced in `tracing.Setup` because it duplicated every model call
  and leaked personal tool arguments. Texts only with
  `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT`, never for personal turns: `llm.call` spans
  are held until the turn ends (`internal/agent/genai.go`). Details: [operations.md](operations.md).
- **Logs**: JSON on stdout; records made with a span's context carry `trace_id`/`span_id`.
  Stations send WARN and above over the stream (`LogBatch`); the hub writes them into its log with
  the device and keeps a ring for the UI.
- **Turn journal**: one OTLP log record per turn, instrumentation scope **`cheshire/hub/turns`**,
  event name `cheshire.turn`, body = JSON `turnlog.Turn`, with the trace/span ids of the turn.
  Exported with the shared endpoint or `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` (a traces-only endpoint
  leaves it off). The UI does not depend on it: every turn is also written to the `turns` table of
  the hub's database, which the UI reads (falling back to the in-memory ring); microphone
  recordings stay in memory only. The hub no longer reads ClickHouse;
  `cheshire-hub import turns-clickhouse` copies an old `otel.cheshire_turns` table once.
- **Metrics**: OpenTelemetry SDK → Prometheus exporter on `/metrics` (namespace `cheshire`),
  always on, no OTLP push (the compose collector scrapes `/metrics`). Station metrics arrive as `Telemetry` messages over the station stream
  and are exported by the hub; stations have no network exporter.
- Privacy: attributes are low-cardinality names only (station, route, model, tool, outcome) — no
  texts, ids, URIs or raw errors; private tools are recorded without content.

### 9.2 Rules for the new work

- Everything must work **without a collector** (no endpoint = no exporter, no buffering, no
  errors) and **with one** (compose profile `otel`, any OTLP gRPC or HTTP endpoint). Checked at
  integration with the compose profiles `otel` + `jaeger` and a fake station: spans, turn
  records and scraped hub and station metrics arrive at the collector, traces in Jaeger.
- STORE: no per-query spans; a span `store.migrate` at start and `store.import` per source;
  counters `hub.auth.logins{method, outcome}` and gauge `hub.users{role}`. *Not built yet*:
  `openState` runs before `tracing.Setup` and `telemetry.New` in the frozen order, and the
  metrics provider is not global, so such spans would go nowhere and the counters have no
  meter; logins and imports are logged instead. Adding them needs a `telemetry` method (or a
  later hook from `main`) in a follow-up.
- MCP: a span per call `mcp.call` (attributes `cheshire.mcp.server`, `cheshire.mcp.tool`,
  `cheshire.mcp.outcome`) under the existing `tool <name>` span (`agent.ToolSpanContext`); counters
  `hub.mcp.calls{server, tool, outcome}` (`ok`, `tool_error`, `error`, `timeout`, `unavailable`),
  gauge `hub.mcp.servers{state}`, through the hub's own provider (`telemetry.Metrics.Meter`).
  Never arguments or results.
- PROVIDERS: §6.3.
- The turn journal format and scope do not change in this wave; MCP tool calls appear in
  `turnlog.Turn.Tools` like local ones.

## 10. Ownership

Merge order: **STORE → PROVIDERS → MCP**; each later branch rebases on the merged result. Conflicts
that are expected and resolved mechanically: `go.mod`/`go.sum` (`go mod tidy`), the built web UI in
`internal/hub/ui/dist` (rebuild with `make web` after rebasing), one nav entry per branch in
`web/src/App.tsx`.

| | STORE | MCP | PROVIDERS |
|---|---|---|---|
| **creates** | `internal/store/**` (incl. `legacy/`, migrations), `internal/settings/keys_auth.go`, `cmd/cheshire-hub/user*.go` | `cmd/cheshire-mcp/**`, `internal/mcpserver/**`, `internal/mcpclient/**`, `internal/<integration>/mcp.go` for weather, currency, calc, todo, transport, events (and a new home for anekdot if it moves out of `internal/agent`: `internal/anekdot`), `docs/mcp.md`; also `internal/telemetry/meter.go` (one exported `Meter` method), `internal/hub/mcp.go` (`Hub.Metrics`), `web/src/test/mcp.test.ts`; deletes `internal/agent/homeloc.go` (moved to `internal/mcpserver`) | `internal/providers/**`, new files in `internal/speech/` and `internal/agent/llm/`, `docs/providers.md` |
| **modifies** | `cmd/cheshire-hub/state.go`, `spotify.go`, `Dockerfile`; `internal/settings/bootstrap.go`; `internal/auth/**` (extend, keep the API); in `internal/hub`: `voices.go`, `memory.go`, `owners.go`, `registry.go`, `uiapi_voices.go`, `ui.go` (per-route roles only), `service.go`, `config.go` (stations and voice-dir parts only), and their tests; `internal/hub/music/auth.go`; `web/src/**` (login, setup, users, settings, stations; `App.tsx`, `api/client.ts`, `api/types.ts`); `internal/hub/ui/dist`; `deploy/compose/compose.yaml`; `docs/ui-api.md`, `docs/operations.md`, `README.md` (run sections), `.gitignore` | `cmd/cheshire-hub/tools.go`; `cmd/cheshire-hub/hubconfig.go` (`checkIntegrations`); `internal/settings/keys_integrations.go`; `internal/mcpreg` (owner; field changes need this doc); `internal/turnmeta`; `internal/agent`: `env_mcp.go`, `infotools.go`, `homeloc.go`, `prompt.go` (`promptToolsOf` only), `anekdot.go`; `internal/weather`, `currency`, `calc`, `todo`, `transport`, `events` (only to expose `Run` to `mcp.go`); `web/src/pages/Integrations.tsx`, `web/src/api/mcp.ts`, one nav/route line in `App.tsx`, `internal/hub/ui/dist`; `deploy/compose/mcp.yaml`; `Makefile` only if `make image SVC=cheshire-mcp` does not already work | `cmd/cheshire-hub/providers.go`; `internal/hub/config_speech.go`, the speech block of `Config` in `config.go` (`Providers`, `LLMCheck`); `internal/settings/keys_providers.go`; `internal/speech/provider.go` (extend, keep the interfaces), `speaches.go`, `tts.go`; `internal/agent/llm/chat.go`, `trace.go`; `internal/agent/env_model.go`; `internal/hub` `selftest.go`, `phrases.go`, `livestream.go`, `turn.go` only to adapt to provider errors/info; `internal/telemetry/turn.go` (`provider` label); `cmd/alice-agent` (model selection), `cmd/tts-probe`, `tools/speech-eval` if signatures change; `web/src/pages/Providers.tsx`, `web/src/api/providers.ts` (+ `providers.mock.ts`), one nav/route line in `App.tsx`, the input rules in `styles.css`, `internal/hub/ui/dist`; `deploy/compose/speech.yaml`, `otel.yaml`; `docs/operations.md` (provider rows and sections only), one docs line in `README.md` |
| **uses, does not change** | `internal/mcpreg` (implements `Store`), `internal/settings` API, `hub.GuardAPI` | `internal/settings` API, `internal/auth` API, `hub.TurnRouter` turn context, `hub.GuardAPI` | `internal/settings` API, `internal/auth` API, `hub.GuardAPI` |

Shared seams, frozen for the wave (a change needs a commit to this document and a note in the
report; PROVIDERS changed `settings.Layered` to resolve aliases per source, §3.1): `internal/settings` (`settings.go`, `catalog.go`, `keys_hub.go`), the context API of
`internal/auth`, `internal/turnmeta`, `mcpreg.Server`/`mcpreg.Store`, the interfaces in
`internal/speech/provider.go`, `hub.GuardAPI`, the turn context of `hub.TurnRouter`, the `routes`/`state`/
`providerSet`/`toolWiring` shapes and the order in `cmd/cheshire-hub/main.go`, and
`internal/agent/env.go` (whose `ConfigFrom` calls `modelFrom` and `homeToolsets`).

Files nobody in this wave touches: station code (`cmd/cheshired`, `cmd/cheshire-audiod`,
`internal/station`, `internal/audio`), `proto/` and `gen/`, `firmware/`.

## 11. Out of scope for this wave

- Hot reload of settings (restart instead, §3.1).
- Per-user views of turns for members (the journal carries `speaker_id` and the API filters by it).
- OTLP metrics push (Prometheus `/metrics` stays the interface).
