# Refactoring plan

Each step is one PR: it compiles, passes `go test ./...` and `go vet ./...`, changes no behaviour
visible to stations, the UI or Home Assistant, and moves the numbers named in its row. After each
step, run `docs/architecture-review/scripts/archmetrics.sh` and tighten
`scripts/archscan/gate.json` to the new values, so the next PR cannot slide back.

**After the Spotify merge** marks steps (or parts) that touch `internal/hub/music`,
`internal/spotify`, `internal/store/**`, `web/`, or the hub files that hold music
(`hub.go` field `music`, `musicstations.go`, `uiapi_overview.go`, `persist.go` `State.Spotify`,
`sleep.go`/`noise.go` media, `cmd/cheshire-hub/spotify.go`). Everything else can start now; the
steps are ordered so that the "now" ones do not create conflicts for the Spotify branch beyond
trivial import changes.

Baseline numbers are from `raw/` (commit `a4bdbfd`).

## Phase A — guard rails (now)

### Step 1. Metrics and layer rules in CI

- Move `docs/architecture-review/scripts/` to `tools/archmetrics/` (or keep it), add the
  Makefile target `archmetrics` (text in the script header) and a CI job that runs it with
  `SKIP_AST_METRICS=1` (ast-metrics is slow and informative only).
- Add `.golangci.yml` with the `depguard` section of `depguard.yml` (rules marked NOW). The five
  baseline violations go into `linters.exclusions.rules` (path + text), each with a comment naming
  the step below that removes it; a new violation fails CI.
- Metric: none moves; the gate (`gate.json`: violations ≤ 5, functions with cognitive complexity
  > 15 ≤ 106, `internal/hub` ≤ 8 413 code LOC and Ce ≤ 18, `Hub` ≤ 166 methods, largest interface
  ≤ 23 methods, dupl groups ≤ 6, coverage floors) stops regressions.
- Risk: none (no production code). Guard: the CI job itself; run it once on `main` to confirm it
  passes.

## Phase B — boundary fixes (small, independent)

### Step 2. `internal/rutext`: one home for Russian text

- Move `speech/normalize.go`, `num2words.go`, `sentence.go` (1 014 lines, 44 % of `speech`) to
  `internal/rutext` (`Normalize`, `SpellNumbers`, `Num2WordsInt`, `SplitSentences`). `speech`
  imports `rutext` for TTS normalisation.
- Add `rutext.Fold` (lower case + ё→е) and replace the ten hand-written copies:
  `agent/done.go:34`, `anekdot/anekdot.go:111`, `hub/alarmroute.go:59`, `hub/selftest.go:230`,
  `hub/transcript.go:84`, `providers/probe.go:170`, `speech/speaches.go:303,386`,
  `todo/match.go:15`; `spotify/play.go:257` **after the Spotify merge**.
- One table of month names (genitive) and weekdays instead of five (`agent/prompt.go:19-20`,
  `speech/normalize.go:186`, `weather/weather.go:110`, `currency/names.go:171`,
  `agent/stationtools/repeat.go:18`); one `Plural` instead of `speech/num2words.go:74` and
  `currency/names.go:100`; one wake-word list for `speech/speaches.go:308` and
  `hub/transcript.go:74`; `WordMatch` from `providers/probe.go` (also used by step 4).
- Metrics: violations 5 → 4 (V3 `anekdot → speech`); `internal/speech` 1 788 → ~1 000 code LOC,
  Ca 7 → 5; `agent → speech` edge gone; ё-fold definitions 10 → 1.
- Risk: low; pure functions. Guard: `normalize_test.go`, `num2words_test.go`,
  `sentence_test.go` move with the code; add a golden test that runs `Normalize` over every string
  literal of the existing tests before and after the move; `todo/match_test`, `anekdot` tests.

### Step 3. Shared pure packages between hub and speaker

- Declare a `shared` layer in `rules.json`/`depguard.yml` for dependency-free packages both sides
  may import. Put `internal/audio/vad` (18 LOC, pure `NextFloor`) in it, and extract
  `internal/displayspec` from `internal/station/clock` (segment names, `IsSegment`, `Hour`,
  `Minute`, glyph vocabulary: the contract of `DisplayShow` frames); `station/clock` and
  `agent/stationtools` both import it.
- Metrics: violations 4 → 2 (V4, V5); `agent/stationtools` no longer depends on speaker code.
- Risk: low. Guard: `station/clock` tests (83.7 %), `stationtools` draw/display tests,
  `hub/endspeech` tests.

### Step 4. The hub and the agent stop building providers

- `hub.ConfigFrom` stops calling `providers.Resolve/NewLLM/CheckLLM` (`config_speech.go`):
  `cmd/cheshire-hub/providers.go` (which already resolves them) fills a hub-owned
  `hub.ProviderStatus` (what the UI shows), `LLMCheck`, `TTSVoice`. Delete the fallback that
  builds `speech.NewSpeaches/NewTTS` inside `hub.New` (`hub.go:144-149`): STT and TTS become
  required dependencies (main always sets them).
- Sentinel errors that the self-test classifies (`providers.ErrNotConfigured`,
  `llm.ErrModelNotListed`, `hub/selftest.go:168-175`) move to a tiny kernel package
  `internal/provider` (`providers` and `agent/llm` alias them, so `errors.Is` keeps working).
- `hub/selftest.go` uses `speech.WAV` (moved from `providers.WAV`) and `rutext.WordMatch`
  instead of its copies (`selftest.go:229-253` duplicates `providers/probe.go:148-170`).
- `agent.ConfigFrom` stops building the model (`agent/env_model.go`); `cmd/alice-agent` and
  `cmd/cheshire-hub` inject it (`agent.Config.Model` exists).
- Metrics: violations 2 → **0** (gate `max_violations: 0`, drop the depguard exclusions);
  `internal/hub` Ce −2 (`providers`, `agent/llm`); `internal/agent` Ce 11 → 10; `internal/providers` Ca 3 → 2 (only
  `cmd/`); dupl clone groups 6 → 5.
- Risk: medium: start-up with missing providers must still bring the hub up and show "not
  configured" in the UI; the self-test must classify the same errors. Guard:
  `hub/config_test.go`, `hub/selftest_providers_test.go`, `agent` env tests, `cmd/cheshire-hub`
  `providers` tests, `cmd/alice-agent` tests; start `cheshire-hub` locally with an empty
  environment and SQLite in a temp dir (no network services) and check `/ui/api/overview`.

### Step 5. Dead code and misplaced helpers

- Delete `internal/envcfg` (no importer; Ca 0).
- `agent.IPv4HTTPClient` → `internal/netx.IPv4Client`; `cmd/cheshire-mcp` stops importing
  `internal/agent` (enable the TARGET `cheshire-mcp` depguard rule).
- `hubtools` owns the memory tool name; `agent.Config` gets it from the wiring instead of
  `hubtools` importing `agent` for one constant (`hubtools/memory.go:22,54`).
- Delete `agent/compat.go` and `agent/anekdot.go` re-exports (23 + 1 aliases): `hub`, `cmd/` and
  `mcpserver` name `hass.Client`, `weather.Service`, `stationtools.*` directly.
- Metrics: packages 87 → 86; `internal/agent` exported identifiers 56 → ~32, Ca 5 → 3;
  `internal/hub` Ce +2 (it now names `weather` and `hass`, which it used through aliases: raise
  the gate's `max_ce` for the hub by exactly that);
  `internal/hub/hubtools` level 4 → 1, Ce 1 → 0; `cmd/cheshire-mcp` no longer links the agent
  (619 packages today; the LLM SDKs leave only after step 6).
- Risk: low (mechanical). Guard: build and the full test suite; `cmd/cheshire-mcp` test.

### Step 6. Framework-free integrations

- Delete the ADK bindings without a production caller: `calc/tool.go:65`,
  `currency/currency.go:237`, `events/tool.go:98`, `transport/tool.go:99`,
  `anekdot/anekdot.go:83`, `todo/todo.go:82` (their tests move to `Run` or MCP tests). Move
  `weather.Tool` (used by `agent.New` for alice-agent) into `internal/agent`.
- Move the seven `mcp.go` (`AddTools`, six of them identical, dupl group of 6) into
  `internal/mcpserver` with one generic `addTool[A, R any](s, name, description, readOnly, run)`.
  Integrations export `ToolName`, `Description`, `Args`, `Result`, `Run` only.
- Enable the TARGET rule "integrations import neither `google.golang.org/adk` nor the MCP SDK".
- Metrics: dupl groups (t80) 5 → 4; external modules of each integration −2;
  `go list -deps ./cmd/cheshire-mcp`: 619 → target < 400 and 0 ADK/genai/Anthropic packages (64
  today).
- Risk: low-medium: tool names, descriptions and JSON schemas must not change (the model sees
  them). Guard: add first, in its own commit, a golden test in `mcpserver` that lists every
  built-in server's tools with schemas (`mcptest`), then move code; existing `*/mcp_test.go`.

### Step 7. One set of HTTP JSON helpers

- `internal/httpjson`: `Read(w, r, v, limit) bool`, `Write`, `Error`, `OK`, and the same-site
  POST guard now in `hub.GuardAPI`/`sameSiteJSON` (`hub/ui.go:69-90`). Replace the copies in
  `auth/service.go:622-638` + `auth/auth.go:86`, `providers/api.go:455-474`,
  `mcpclient/api.go:440-460`, `hub/ui.go:143-167`; `store/admin/admin.go:86-106` **after the
  Spotify merge**. One wording of the "bad JSON" error (three today).
- Metrics: duplicated helper functions 13 → 4 (in one package); `GuardAPI` no longer imported
  from `hub` by `cmd/cheshire-hub` and `store/admin`.
- Risk: low; response bodies stay `{"error": "…"}`. Guard: API tests of `auth`, `providers`,
  `mcpclient`, `hub` (`uiapi_test.go`), `store/admin`.

## Phase C — taking `internal/hub` apart

`internal/hub`: 61 files, 8 413 code LOC (27 % of the hub side), 94 exported identifiers, Ce 18,
116 commits (the hottest package), `Hub` 41 fields / 166 methods, LCOM-HS 0.97. The seams are in
`raw/structs.md` ("Seams of internal/hub.Hub"). Order: data first (people, stations), then
explicit dependencies, then the UI read model, then behaviour.

### Step 8. `internal/stations` — after the Spotify merge (store adapters)

- Move `hub/registry.go` (339 lines): `Registry`, `StationRecord`, `ParseStations`,
  `HashStationToken`, `StationBackend`, `ErrRegistryReadOnly`, `ErrNoStation`, `RegistryFrom`.
  `store/admin`, `store/hubstate`, `store/legacy` import `stations` for them.
- Metrics: `internal/hub` −~280 code LOC; hub identifiers used by the store adapters 18 → 10.
- Risk: low. Guard: `hub/registry_test.go` moves; `store/admin` tests; `hubstate` tests.

### Step 9. `internal/people` — after the Spotify merge

- Move `voices.go`, `memory.go`, `owners.go` (1 051 lines) and the file backends of
  `persist.go`: `VoiceProfile`, `Fact`, `MemoryRecord`, `ScheduleOwner`, the `*Backend` ports,
  thresholds and rules ("memory only for living profiles"). The hub keeps the turn-level parts
  (`speaker.go` enrolment over a session, `persona.go`).
- `store/hubstate` and `store/legacy` implement `people` and `stations` ports; with step 10 they
  stop importing `internal/hub` (enable the TARGET `store-adapters` rule).
- Metrics: `internal/hub` 8 413 → ~7 100 code LOC; `Hub` fields 41 → 39 (`voices`, `memory`,
  `owners` → one `people`); store adapters' level 6 → 2, transitive deps 28 → < 10.
- Risk: medium (persistence). Guard: `voices_test`, `memory_test`, `owners_test` move along;
  `store/hubstate` tests on SQLite and Postgres (`storetest.Each`); `store/legacy` import tests.

### Step 10. Explicit dependencies instead of setters and smuggling — after the Spotify merge

- `hub.New(log, cfg, hub.Deps{State, STT, TTS, Metrics, Journal, Recorder, Music})`;
  `hub.Config` holds settings only (no `Agent`, `STT`, `TTS`, `Weather`, `Home`, `Location`
  mutated by `main`); `ConfigFrom` no longer type-asserts `StateSource` (`config.go:223`), which
  is deleted; `turnlog.Recorder` is passed, not discovered (`turnreport.go:239`).
- `store/admin` validates settings through an injected `func(settings.Source) error` (wired to
  `hub.ConfigFrom` in `cmd/`) instead of importing `hub` (`store/admin/settings.go:307-327`).
- `MediaStopped`/`VoiceCmd` function fields become a `music` port in `Deps`.
- Metrics: `internal/hub` Ca 4 → 1 (only `cmd/cheshire-hub`); `store/admin` Ce 4 → 3; setters on
  `Hub` 4 → 1 (`SetAgent`, removed in step 13); `cmd/cheshire-hub.stateSource` implements 6 → 4
  interfaces.
- Risk: medium: start-up order (`main.go:56-157`). Guard: `cmd/cheshire-hub` tests
  (`TestWireToolsEndToEnd`), hub harness tests, a local start with SQLite.

### Step 11. `internal/hub/uiapi` — after the Spotify merge (overview shows music)

- Move `ui.go` + `uiapi_*.go` (1 172 lines, 28 `Hub` methods) into a package that consumes two
  ports declared there: a read model (`Overview`, `Turns`, `Voices`, `Telemetry` queries) and an
  action port (`uiapi_actions.go`: announce, test sound, enrolment …).
- Metrics: `Hub` methods 166 → ~138; `internal/hub` −~1 000 code LOC; the UI API testable with
  fakes (today `uiapi_test.go` needs a whole hub).
- Risk: medium (many endpoints). Guard: `hub/uiapi_test.go` (moves), `web` contract
  (`docs/ui-api.md`): record the JSON of every GET endpoint from the test hub before the move and
  compare after.

### Step 12. Cut `Hub` along its seams

Each bullet is its own PR; a component is a struct with its own fields and a small interface to
the session layer (`sessionByDevice`, `send`), first inside `internal/hub`, later its own package
when it has no hub-internal deps:

- `updates` (`update.go`; field `bundle`) — now.
- `speechout` (`phrases.go`, `fallback.go`, `selftest.go`, `livestream.go`; fields `phrases`,
  `fallbacks`, `selfTest`, `tts`, `stt`) — now (after step 4).
- `schedules` (`alarms.go`, `timers.go`, `alarmroute.go`, `timeroute.go`; fields `rings`,
  `timersMirror`, `owners`) — now (after step 9 for `owners`).
- `quiet` (`dnd.go`, `dndroute.go`, `noise.go`, `sleep.go`; fields `dnd`, `media`) — after the
  Spotify merge (sleep timer and noise drive music).
- Metrics (after all four): `Hub` fields 41 → ≤ 22, methods 166 → ≤ 80, LCOM-HS 0.97 → ≤ 0.85;
  `internal/hub` remains ≤ 6 000 code LOC once `uiapi`, `people`, `stations` are out.
- Risk: medium-high (concurrency under `h.mu`). Guard: hub tests (85.7 % coverage), the harness
  tests with a real `station/session` client, `go test -race ./internal/hub/...`.

### Step 13. One-phase construction and small turn ports

- Extract the turn-station router (`CommandToTurnStation`, `DisplayToTurnStation`, `Draw…`,
  `TurnTimers`, `AlarmControl`, now on `Hub`) into a component built before the agent; agent tools
  take it; `hub.New` receives the agent. Replace `hub.TurnTools` (10 methods, producer-side) with
  the three ports the tools already declare as func fields.
- Split `hubtools.Hub` (9 methods) into one port per tool (intercom, DND, sleep, noise, memory) —
  DND/sleep/noise parts after the Spotify merge.
- Metrics: `SetAgent` gone (0 setters); fat interfaces 8 → 6; `hubtools` coverage 14.9 % → ≥ 70 %
  (each tool gets a fake of its own port).
- Risk: medium. Guard: `cmd/cheshire-hub/tools_test.go`, `stationtools` tests, hub harness.

## Phase D — interface hygiene and hot spots

### Step 14. `auth.Backend` by aggregate (now)

- Split the 23 methods into `Users` (7), `Sessions` (6), `APITokens` (5), `Identities` (3),
  `People` (2); `auth.NewService` takes a struct of them (`store.Conn` still satisfies all, no
  store change). Optional second PR: move the HTTP handlers (`service.go`, `oidc.go`, `users.go`)
  to `internal/auth/web`, so the kernel part of `auth` (types, context, `Require`) stops changing
  with login pages.
- Metrics: largest interface 23 → 7 (gate `max_interface_methods: 10`); fat interfaces −1.
- Risk: low. Guard: `auth` service and OIDC tests (on SQLite and Postgres).

### Step 15. `telemetry.Metrics` by feature

- `Metrics` has 54 methods whose core LCOM4 is 41 (each touches one instrument): every feature
  edits `telemetry`. Expose the instrument groups that already exist (`turnInstruments`,
  `featureInstruments`, station, ops, Spotify) as small types (`m.Turns()`, `m.Stations()` …) and
  replace the 50 `if m == nil` guards with a no-op `MeterProvider`. Spotify group **after the
  Spotify merge**.
- Metrics: `Metrics` methods 54 → ≤ 10; nil guards 50 → 0.
- Risk: low-medium: metric names, units and labels must not change (Grafana dashboards). Guard:
  first add a test that scrapes `/metrics` of a test registry and snapshots every series name.

### Step 16. Complexity hot spots (one function per PR)

Production functions with cognitive complexity > 40 (`raw/gocognit.txt`):
`station/input.(*Manager).readDevice` 65, `speech.(*TTSSession).speakOne` 63,
`speech.spellNumberAt` 58 (in `rutext` after step 2), `agent.(*Agent).runModel` 51,
`audio/rnnt.(*Engine).processChunk` 41; then > 30: `speech.(*openAISession).speakOne` 39,
`agent/llm.toMessages` 39, `audio/rnnt.(*Beam).Frame` 39, `providers.ResolveLLM` 36,
`station/state.(*Machine).apply` 36, `audio/mixer.(*Mixer).Mix` 35; **after the Spotify merge**:
`store/legacy.Import` 38, `store.(*Store).CopyTo` 34.
- Metrics: no function under `internal/` above 40 (the `cmd/*-check` diagnostics excepted);
  functions > 15: 106 → ≤ 85.
- Risk: per function; guard: the package's tests (speech 90.9 %, agent 91.3 %, input 93 %,
  rnnt 34.6 % — raise rnnt coverage first).

### Step 17. No configuration in package variables (now)

- `stationtools.SetLocation` and `hubtools.Location` become constructor parameters.
- Metric: mutable package-level configuration 2 → 0. Guard: stationtools/hubtools tests (they set
  the zone today).

### Step 18. Settings read once per integration

- `hass.ConfigFrom(src)` (URL, token, validation) used by `hub/config.go`, `agent/env.go`,
  `mcpserver/settings.go`, and `store/admin/settings.go` (**after the Spotify merge**), instead of
  each reading `"HASS_URL"`/`"HASS_TOKEN"` itself; key names as constants in `settings`.
- Metric: production files outside `settings` with the literal `"HASS_URL"`: 4 → 1.
- Risk: low. Guard: config tests of each package.

### Step 19 (optional, speaker side). Engines out of `package main`

- `cmd/cheshire-audiod.engine` (57 fields, 58 methods, package of 3 564 code LOC) and
  `cmd/cheshired.daemon` (41 fields, 55 methods) into `internal/audio/engine` and
  `internal/station/daemon`, using the face interfaces they already have. Low priority: both are
  covered (73 %, 68 %) and cohesive by LCOM4 (1); the gain is size and reuse.

### Not planned (and why)

- **Splitting `store.Conn` (78 methods)**: it is one repository per aggregate file over one
  `querier`; the consumers already see it through small ports (`auth.Backend` after step 14,
  `mcpreg.Store`, `turnlog.Store`, `hubstate`). Splitting the struct adds types without removing
  coupling.
- **Raising abstractness in `internal/*` leaf packages** (`hass`, `speech`, `settings`,
  `turnlog`, `tracing` in the "zone of pain" by D ≥ 0.7): in Go the consumer declares the
  interface, so a concrete, stable leaf package is the intended shape; only the volatile ones
  (`speech` 16 commits, `telemetry` 10) need work, and steps 2 and 15 address exactly those.

## Targets after each phase

| Metric (source) | Baseline | After B (steps 2–7) | After C (8–13) | After D (14–18) |
|---|--:|--:|--:|--:|
| Layer violations (archscan / depguard) | 5 | 0 | 0 | 0 |
| `internal/hub` code LOC (packages.md) | 8 413 | ~8 250 | ≤ 6 000 | ≤ 6 000 |
| `internal/hub` Ce / Ca | 18 / 4 | ≈ 20 / 4 (aliases become direct edges to small packages) | ≤ 16 / 1 | ≤ 16 / 1 |
| `Hub` fields / methods (structs.md) | 41 / 166 | 41 / 160 | ≤ 22 / ≤ 80 | same |
| Store adapters: level / transitive deps | 6 / 28 | 6 / 28 | 2 / < 10 | same |
| Interfaces with ≥ 6 methods / largest | 8 / 23 | 8 / 23 | 6 / 23 | 5 / ≤ 10 |
| Production functions cognitive > 15 | 106 | ~104 | ~100 | ≤ 85 |
| dupl clone groups, t=80 | 6 | 4 | 4 | 4 |
| `cmd/cheshire-mcp` linked packages / LLM SDK packages | 619 / 64 | < 400 / 0 | same | same |
| Coverage `hub/hubtools` / total statements | 14.9 % / 78.8 % | same | ≥ 70 % / ≥ 79 % | ≥ 80 % |
