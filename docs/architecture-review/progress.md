# Progress of the refactoring plan

What each landed step of [plan.md](plan.md) moved. Numbers from `scripts/archmetrics.sh`
(`SKIP_AST_METRICS=1`, coverage on darwin/arm64; a linux container gives the same coverage for
the gated packages). The review's own baseline is commit `a4bdbfd` (`raw/`); "main" below is
`76f4062`, the same code after the Spotify accounts merge, which is where this phase started.

## Phase A and the first steps of phase B: steps 1–3 (2026-12-05)

Commits on `ws/refactor`: `e533d6c` (step 1), `8daf0fa` (step 2, golden test before the move),
`4f63c63` (step 2), `de38a3a` (step 3).

| Metric | a4bdbfd | main 76f4062 | step 1 | step 2 | step 3 |
|---|--:|--:|--:|--:|--:|
| Packages outside `gen/` | 87 | 87 | 87 | 88 | 89 |
| Code LOC, whole module | 50 844 | 52 253 | 52 253 | 52 246 | 52 259 |
| Layer violations (archscan) | 5 | 5 | 5 | 4 | **2** |
| depguard issues without exclusions (import sites) | 7 | 7 | 7 | 6 | 4 |
| `internal/hub` code LOC / Ce | 8 413 / 18 | 8 423 / 18 | same | 8 399 / **19** | 8 399 / 19 |
| `internal/agent` code LOC / Ce | 2 071 / 11 | 2 071 / 11 | same | 2 069 / 11 | 2 069 / 11 |
| `internal/speech` code LOC / Ca / Ce / D | 1 788 / 7 / 0 / 0.84 | same | same | 961 / 4 / 1 / 0.61 | same |
| `internal/speech` functions cognitive > 15 | 6 | 6 | 6 | 3 | 3 |
| `internal/rutext` code LOC / Ca | — | — | — | 875 / 12 | 875 / 12 |
| `internal/station/clock` code LOC / Ca | 722 / 2 | same | same | same | 653 / 1 |
| `internal/displayspec` code LOC / Ca | — | — | — | — | 82 / 2 |
| `agent/stationtools` level / imports speaker code | 2 / yes | same | same | 2 / yes | 1 / no |
| Production functions cognitive > 15 | 106 | 112 | 112 | 112 | 112 |
| dupl clone groups (t80) | 6 | 6 | 6 | 6 | 6 |
| `Hub` methods / largest interface | 166 / 23 | 166 / 23 | same | same | same |
| ё-fold definitions | 10 (+1 in `tools/`) | same | same | 2 | 2 |
| Month / weekday tables, plural rules, wake-word lists | 5, 2, 2 | same | same | 1, 1, 1 | same |

Edges gone: `agent → speech`, `anekdot → speech` (V3), `cmd/alice-agent → speech`,
`hub → providers.WordMatch` copy, `agent/stationtools → station/clock` (V5); `hub → audio/vad`
(V4) is now an allowed edge into the `shared` layer. New edges into `rutext`: hub, agent,
providers, speech, anekdot, todo, weather, currency, spotify, stationtools, cmd/alice-agent,
tools/speech-eval (that is why several of them show Ce + 1).

### Step 1. Metrics and layer rules in CI — done

- `.golangci.yml` at the root replaces `depguard.yml` (one copy of the rules). The baseline
  violations are `linters.exclusions.rules`, each naming the step that removes it; without them
  the config reports exactly the baseline. `make lint`, `make archmetrics`;
  `.github/workflows/architecture.yml` runs golangci-lint v2.15.0 and
  `SKIP_AST_METRICS=1 make archmetrics`. The scripts stay in `docs/architecture-review/scripts/`.
- `gate.json` was written against `a4bdbfd` and failed on main (hub 8 423 > 8 413 LOC, store
  2 286 > 2 096 LOC, `store.Conn` 83 > 78 methods, 112 > 106 complex functions, all from the
  Spotify merge). It was set to main's numbers so the CI job can pass where it starts.
- The CI test set (`go vet`, `go test -cover ./cmd/... ./internal/...`) was run once in a
  `golang:1.27` linux container: green, same coverage for the gated packages.

### Step 2. `internal/rutext` — done, one exception

- Moved: `Normalize`, `SpellNumbers`, `Num2WordsInt`, `Speech`, `SplitSentences` with their
  tests. Added: `Fold`, `Words`, `WordMatch` (from `providers`, identical to the hub's
  `wordMatch`, both replaced), `MonthGenitive`, `Weekday`, `WeekdayShort`, `PluralForm`,
  `WakeWords`. Guard: `TestGolden` (1 992 Cyrillic string literals of the tests of speech,
  agent, anekdot, hub, providers, speech-eval through `Normalize` and `SplitSentences`) was
  committed with the old code first and passes unchanged after the move.
- Not replaced: `hub/alarmroute.go` `normPhrase`. It replaces `ё` *before* lower-casing, so an
  upper-case `Ё` stays `ё`; `Fold` would change what `asksSnooze`, `asksAlarmOff`, `asksDND`,
  the speaker-ID phrases and `isEverywhere` match for input with `Ё` (e.g. "ВСЁ"). Switching it
  is a one-line behaviour fix for its own PR.
- `speech` keeps its own extra wake-word spellings ("лиса", "алисса") on top of `WakeWords`, and
  the hub its stop fillers; both sets are the same as before.

### Step 3. Shared pure packages — done

- `internal/displayspec`: segment names, `IsSegment`, `DigitSegments`, colon segments and the
  glyph table (`Glyph`, `HasGlyph`), out of `station/clock/glyphs.go`. The plan also listed
  `Hour`/`Minute`; those are `time.Time` methods on a local variable in
  `stationtools/repeat.go`, not clock identifiers, so there was nothing to move.
- `internal/audio/vad` stays where it is and is classified `shared` (first match in
  `rules.json`; in depguard an `allow` of that exact path beats the `internal/audio` deny).
- `make device VERSION=dev` builds.

### Gate (`scripts/archscan/gate.json`) after these steps

Tightened: `max_violations` 5 → 2, `internal/hub` code LOC 8 423 → 8 399, `internal/agent`
2 071 → 2 069. Unchanged: complex functions 112, dupl groups 6, largest interface 23, store LOC
2 286, struct method limits, coverage floors (no step moved coverage).

**Open: `make archmetrics` fails on `internal/hub: Ce 19 > 18`.** Step 2 gives the hub a new
direct edge (`rutext`, next to `speech`, which it still needs for STT/TTS). plan.md expects the
hub's Ce to rise during phase B (target table: about 20) and step 4 to remove two edges
(`providers`, `agent/llm`), which brings it to 17. Raising the threshold to 19 until then is a
maintainer's decision and was not made here; `make lint` and the tests are green.

### For the next steps

- Step 4: delete the V1/V2 exclusions in `.golangci.yml` and set `max_violations` to 0. The
  self-test's word matcher is already `rutext.WordMatch` (`providers.WordMatch` is gone); the
  duplicated WAV encoder (`hub/selftest.go` `wavPCM`, `providers/probe.go` `WAV`) is still there
  and is the dupl group step 4 removes.
- `proto/cheshire/station/v1/station.proto` (and the generated comment) still say
  `clock.Segments`; it is `displayspec.Segments` now. Fix with the next proto change.
- `rutext/testdata/golden.jsonl` pins every rule of `Normalize`/`SplitSentences`: a deliberate
  change of the text rules re-records it with `go test ./internal/rutext -run TestGolden -update`
  and reviews the diff.
- Step 16's `speech.spellNumberAt` is now `rutext.spellNumberAt`.

## Phase B, steps 4–7 (2026-12-05)

Commits on `ws/refactor`: `13b50a3` (step 4), `1e5d546` (step 5), `4a5931c` (step 6, golden test
before the move), `5250b60` (step 6), `1d6b0c8` (step 7). Numbers: `SKIP_AST_METRICS=1`
`scripts/archmetrics.sh` after each commit; "start" is the state after step 3 (`1c01b18`).

| Metric | start | step 4 | step 5 | step 6 | step 7 |
|---|--:|--:|--:|--:|--:|
| Packages outside `gen/` | 89 | 90 | 90 | 90 | 91 |
| Code LOC, whole module | 52 259 | 52 234 | 52 214 | 52 093 | 52 030 |
| Layer violations (archscan) / depguard exclusions | 2 / 2 | **0 / 0** | 0 / 0 | 0 / 0 | 0 / 0 |
| dupl clone groups (t80) | 6 | 5 | 5 | 4 | **3** |
| `internal/hub` code LOC / Ce / exported | 8 399 / 19 / 94 | 8 356 / 18 / 95 | 8 358 / 20 / 95 | same | 8 320 / 21 / 94 |
| `internal/agent` code LOC / Ca / Ce / exported | 2 069 / 5 / 11 / 56 | 2 043 / 5 / 10 / 55 | 1 994 / 3 / 10 / 29 | 2 009 / 3 / 10 / 29 | same |
| `internal/providers` Ca / Ce | 3 / 5 | 2 / 6 | same | same | 2 / 7 |
| `internal/hub/hubtools` level / Ce | 4 / 1 | 3 / 1 | 0 / 0 | same | same |
| `internal/store/admin` level / Ce | 6 / 4 | 5 / 4 | 4 / 4 | same | 4 / 5 |
| `cmd/cheshire-mcp` linked packages / ADK, genai, Anthropic | 620 / 64 | 610 / 64 | 514 / 18 | **262 / 0** | same |
| External modules of each integration (calc … weather) | 2–3 | same | same | 0–1 (−2 each) | same |
| JSON helper functions (`writeJSON`, `writeError`, `readJSON`, `writeUIOK`, the POST guard) | 21 in 6 packages | same | same | same | 7 in `httpjson` |
| Production functions cognitive > 15 | 112 | 112 | 112 | 112 | 112 |
| `Hub` fields / methods, largest interface | 41 / 166, 23 | same | same | same | same |
| Coverage `internal/hub` / `internal/agent` | 85.6 / 91.3 | 85.5 / 91.3 | 85.5 / 91.6 | same | 85.4 / 91.6 |

New packages: `internal/provider` (step 4, kernel: `ErrNotConfigured`, `ErrModelNotListed`),
`internal/netx` (step 5, kernel), `internal/httpjson` (step 7, kernel). Deleted: `internal/envcfg`.

### Step 4. The hub and the agent stop building providers — done

- `hub.ConfigFrom` no longer resolves providers; `cmd/cheshire-hub/providers.go`
  (`providerSet.hubConfig`) fills the speech addresses, the phrase-cache voice, the models the UI
  shows, `hub.ProviderStatus` (provider of the model + what is missing; all the hub ever read of
  `providers.Info`) and `LLMCheck` (its own client, as before). `checkProviders` keeps a bad
  provider value failing the start with the same "bad hub configuration" log line.
- `hub.New` no longer builds speech clients from `SpeachesURL`/`TTSURL`: STT and TTS are required
  (main always sets them). Hub tests go through `newTestHub`, which builds exactly the clients
  `New` used to.
- `agent.ConfigFrom` builds no model. `cmd/alice-agent/model.go` resolves it before
  `ConfigFromEnv` and rejects a not-configured model after it, so errors and warnings come in the
  same order as before (checked: same log lines and exit code 2).
- `speech.WAV` replaces `providers.WAV` and the hub's `wavPCM`.
- `store/admin` still validates settings with `hub.ConfigFrom`, which no longer checks provider
  keys. No change for users: provider keys are edited only on the providers page (the settings
  and integrations pages reject them with 409), and that page validates them itself.
- Checked: `cheshire-hub` before and after, empty environment and SQLite in a temp dir, auth off:
  `/ui/api/overview` (self-test included) and `/ui/api/providers` are identical, also with
  dead provider addresses and an Anthropic key.
- The hub's Ce went 19 → 18, not −2: the self-test needs the sentinel errors, now from the new
  kernel package `internal/provider` (+1) instead of `providers` and `agent/llm` (−2).

### Step 5. Dead code and misplaced helpers — done

- `internal/envcfg` deleted; `agent.IPv4HTTPClient` → `netx.IPv4Client`; the depguard rule
  `cheshire-mcp` (no `internal/agent`) is on.
- `hubtools.MemoryTool` owns the tool name; `agent.Config.MemoryTool` gets it from
  `cmd/cheshire-hub/tools.go`. `hubtools` imports nothing of the module.
- `agent/compat.go` (23 aliases) and `agent.Anekdot` are gone. The hub's direct weather route
  takes "now" from `h.localTime()` instead of `stationtools.HomeNow()`: in the hub both are the
  `HOME_TIMEZONE` zone main hands to the hub and to the agent (with the same `time.Local`
  fallback), and the hub gets no edge to `stationtools`.
- As plan.md predicted, `internal/hub` Ce +2 (`hass`, `weather` instead of the aliases), plus
  2 code lines for those imports. plan.md says to raise the gate's hub `max_ce` by exactly that;
  editing `gate.json` upward was refused by this session's permission system, so it is left to
  the maintainer (see "Gate" below).

### Step 6. Framework-free integrations — done

- The golden test `internal/mcpserver/testdata/tools.golden.json` (every built-in tool: name,
  description, annotations, input and output schema, server info) was committed first and passes
  unchanged after the move.
- Integrations export `ToolName`, `Description`, `Args`, `Result`, `Run` (weather: `Get`) only;
  six ADK bindings without a production caller are deleted; get_weather for alice-agent is
  `agent.weatherTool` (a test checks it matches the MCP server's schema). The seven `mcp.go` are
  one generic `addTool[A, R]` (+ `answers` for `Run` without an error) in
  `internal/mcpserver/tools.go`. depguard: integrations import neither ADK nor the MCP SDK.
- `internal/agent` grows by the 15 code lines of `weather.go` (2 009 > 1 994 set at step 5).

### Step 7. One set of HTTP JSON helpers — done, one part skipped

- `internal/httpjson`: `Write`, `Error`, `OK`, `Read(w, r, v, limit)`, `ReadWith` (own error
  prefix), `Guard` (was `hub.GuardAPI` + `sameSiteJSON`). Replaced in `auth`, `providers`,
  `mcpclient`, `hub`, `store/admin` and also `hub/music` (same helper, same dupl group).
  `hub.GuardAPI` is gone.
- **Skipped: one wording of the bad-JSON error.** The providers page answers
  `bad request body: …` and the MCP page `плохое тело запроса: …`; unifying them changes response
  bodies, so they keep their text through `ReadWith`. A one-line change per package when wanted.
- Checked: hub before/after, POST with unknown fields, broken JSON, cross-site and form bodies
  on providers, MCP, admin, announce, auth and Spotify routes: identical bodies, codes, types.

### Gate after these steps

Tightened: `max_violations` 2 → 0 (and no depguard exclusions), `max_dupl_groups` 6 → 3,
`internal/hub` code LOC 8 399 → 8 320, `internal/agent` code LOC 2 069 → 1 994 (step 5),
`internal/agent` Ce 11 → 10, new `max_ce` `internal/hub/hubtools` 0. Enabled depguard rules:
`cheshire-mcp` (step 5), integrations without ADK/MCP SDK (step 6).

**`make archmetrics` fails on two numbers** that the planned moves raise and that this session
could not raise in `gate.json` (the permission system treats any increase as loosening):

- `internal/hub: Ce 21 > 18`. Start of the phase: 19 (already failing, see steps 1–3).
  Step 4 −1 (`provider` instead of `providers` + `agent/llm`), step 5 +2 (`hass`, `weather`, as
  plan.md says: "raise the gate's max_ce for the hub by exactly that"), step 7 +1 (`httpjson`
  instead of the hub's own helpers). plan.md's target after phase B is "≈ 20". Proposed:
  `max_ce` hub 21.
- `internal/agent: code LOC 2009 > 1994`. Step 5 tightened to 1 994; step 6 moves `weather.Tool`
  into the agent as plan.md asks (+15). Proposed: 2 009 (still below 2 043/2 069 of earlier steps).

Everything else in the gate passes (`go vet`, `go test -race ./...`, `make lint` with 0 issues).

### For the next steps

- Step 8 onward: `store/admin` still imports the hub for `ConfigFrom`, `State` and
  `StationRecord`; it no longer needs `GuardAPI`. Its `checkConfig` no longer sees provider
  errors (see step 4): when step 10 injects the validator, keep provider keys out of it or add
  `providers.Resolve`, whichever the settings pages then need.
- Step 12 (`speechout`): STT/TTS are required `Config` fields now; `Config.SpeachesURL`/`TTSURL`/
  `SpeachesModel`/`TTSVoice`/`LLMModel`/`LLMEffort` are display and cache-key values filled by main.
- Step 17: the hub's weather route already uses the hub's own zone; `stationtools.HomeNow` is
  still used by `cmd/cheshire-hub/tools.go` (`Now` of the MCP deps) and the agent.
- `mcptest.SameAsADK` has one user left (agent's get_weather).

## Phase C, steps 8–10 (2026-12-05)

Commits on `ws/refactor`: `75793a5` (step 8), `99304c2` (step 9), `7a45133` (step 10). Numbers:
`SKIP_AST_METRICS=1 scripts/archmetrics.sh` after each commit; "start" is the state after step 7
(`dc5c33f`). The plan text predates the Spotify multi-account merge; the steps were done on the
code as merged (`hub/music` accounts, `music.AccountStore` in `store/hubstate`).

| Metric | start | step 8 | step 9 | step 10 |
|---|--:|--:|--:|--:|
| Packages outside `gen/` | 91 | 92 | 94 | 94 |
| Code LOC, whole module | 52 030 | 52 043 | 52 071 | 52 091 |
| Layer violations (archscan) / depguard issues | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 |
| `internal/hub` code LOC / exported | 8 320 / 94 | 8 069 / 70 | 7 258 / 61 | **7 255** / 59 |
| `internal/hub` Ca / Ce | 4 / 21 | 4 / 22 | 3 / 24 | **1** / 24 |
| `Hub` fields / methods | 41 / 166 | 41 / 166 | 39 / 166 | 42 / 163 |
| Setters on `Hub` (`SetAgent`, `SetMetrics`, `SetTurnJournal`, `SetMusic`) | 4 | 4 | 4 | **1** |
| Hub identifiers used by the store adapters (production) | 17 | 10 | 10 | **0** |
| Store adapters importing `internal/hub` (production) | 3 | 3 | 2 | **0** (only `hub/music`) |
| `store/admin` level / Ce / transitive deps | 4 / 5 / 31 | 4 / 6 / 32 | 4 / 6 / 34 | 3 / 5 / **7** |
| `store/hubstate` level / Ce / transitive deps | 4 / 3 / 31 | 4 / 4 / 32 | 4 / 5 / 34 | 3 / 4 / 15 |
| `store/legacy` level / Ce / transitive deps | 4 / 4 / 31 | 4 / 5 / 32 | 3 / 5 / 15 | 3 / 5 / 15 |
| `cmd/cheshire-hub.stateSource` implements | 6 | 6 | 6 | 5 |
| Production functions cognitive > 15 | 112 | 112 | 112 | 111 |
| Interfaces / with 6+ methods | 79 / 8 | 79 / 8 | 79 / 8 | 79 / 8 |
| dupl clone groups (t80) | 3 | 3 | 3 | 3 |
| Coverage `internal/hub` | 85.4 | 85.2 | 85.6 | 85.7 |

New packages: `internal/stations` (step 8, layer domain, 262 code LOC, 89.0 %), `internal/people`
(step 9, layer domain, 810 code LOC, 92.3 %), `internal/fsx` (step 9, kernel: `WriteFileAtomic`).

### Step 8. `internal/stations` — done

- `hub/registry.go` and its test moved to `internal/stations`. Names lose the stutter:
  `stations.Registry`, `Station` (with `DisplayName`, was the hub's `displayName`), `Record`,
  `Backend`, `ParseRegistry`, `ParseRecords` (was `ParseStations`), `HashToken`, `NewToken`,
  `From`, `NewRegistry`, `ManagedByEnv`/`ManagedByStore`, `ErrReadOnly`, `ErrNoStation`. The
  unused `RegistryFromEnv` is dropped. Error texts and the `"env"`/`"store"` values the UI shows
  are unchanged.
- New layer `domain` (rules.json and the depguard rule `domain`) between hub-core and the kernel.
  depguard matches `pkg` as a string prefix, so the speaker's `…/internal/station` is now denied
  as `…/internal/station/` (with the slash): without it every rule that keeps the speaker's code
  out also refused `internal/stations`.
- The hub's identifiers used by the store adapters: 17 → 10 (the plan counted 18 with `GuardAPI`,
  which step 7 removed).

### Step 9. `internal/people` — done

- `voices.go`, `memory.go` and the storage half of `owners.go` moved to `internal/people`, with
  the ports and records of `persist.go` (`VoiceBackend`, `MemoryBackend`, `OwnerBackend`,
  `MemoryRecord`), the thresholds (`DefaultThreshold`, `DefaultMargin`), fact limits and rules,
  and the file backends (`people.Files`, was `hub.FileState`). `people.New` builds the three stores
  and owns the rule "memory only for living profiles" with the orphan clean-up that `hub.New`
  wired by hand. The hub keeps the turn-level parts (`speaker.go`, `persona.go`, the memory tool
  port, the schedule-owner side of turns in `hub/owners.go`); its fields `voices`, `memory`,
  `owners` became `people` (41 → 39).
- `Owners.Prune` takes the hub's `ringStale` as an argument. `writeFileAtomic` (phrase cache and
  the file backends) moved to `internal/fsx` instead of being copied.
- The store-level tests moved with the code (`TestVoiceStore`, `TestMemoryStore`,
  `TestScheduleOwners`, …); `TestVoiceRewrite` was split (store part in `people`, phrase part
  `TestVoiceRewritePhrases` in the hub). The moved code had been carrying the hub's coverage: it
  fell to 84.6 %, under the 85 % floor. New hub tests for two ports that had no test at all (the
  memory tool port, the music view of the stations) bring it to 85.6 %; new `people` tests cover
  `New`, `Files`, `ByName`/`HasChild`, `Owners.Get`/`Drop`; `fsx` has its own test.

### Step 10. Explicit dependencies — done

- `hub.New(log, cfg, hub.Deps{Stations, People, STT, TTS, Metrics, TurnSink, Turns, Recorder,
  Music, Weather, Home, Location})`. `hub.Config` holds settings only; `ConfigFrom` no longer
  type-asserts its source to `StateSource` and no longer builds the station registry; `StateSource`
  and `hub.State` are deleted (`persist.go` → `deps.go`). `hubstate.Adapter` exposes `People()` and
  `Registry(env)`; `cmd/cheshire-hub/state.go` keeps them in `state` and main builds `Deps`.
- `turnlog.Recorder` is passed (`Deps.Recorder`), not discovered by a type assertion.
- `SetMetrics`, `SetTurnJournal`, `SetMusic` are gone (setters 4 → 1, `SetAgent` until step 13).
  `MediaStopped`/`VoiceCmd` became the port `hub.Music` (`Status`, `OnMediaStopped`,
  `OnVoiceCommand`) in `Deps`. To be in `Deps`, music must exist before the hub, so
  `music.New` no longer takes the stations: `Spotify.Start(ctx, stations)` gets `h.MusicStations()`
  after `hub.New` (main calls it before the hub listens, as before). `startSpotify` is split into
  `newSpotify` (before the hub) and `startSpotify`.
- `store/admin` validates settings with an injected `func(settings.Source) error` (main passes
  `hub.ConfigFrom`) and imports no hub package. The depguard rule `store-adapters` is on: no
  `internal/hub` under `internal/store` except `hub/music` (the Spotify account store); tests are
  exempt, so `store/admin`'s test checks settings with the real `hub.ConfigFrom` as main does.
- One contract change without a production effect: `hub.ConfigFrom` alone no longer rejects an
  empty `CHESHIRE_STATIONS`. Every caller (main, the settings pages) always passed the store's
  registry, so that branch never ran; `stations.ParseRegistry` (used by `NewRegistry` when
  `CHESHIRE_STATIONS` is set) keeps the check. (Corrected in the review pass: this said
  `stations.From`, which had no production caller and was deleted.)
- Checked: `cheshire-hub` before and after, empty environment, SQLite in a temp dir, auth off:
  every GET of the UI API (overview, voices, providers, settings, integrations, stations, turns,
  telemetry, Spotify status, MCP servers) and POSTs to the settings, integrations, stations and
  voices pages (bad values, a good value, a new station, unknown ids) answer the same bodies and
  codes, and the start logs the same lines in the same order; the same with Spotify configured but
  no Soloist binary.

### Gate after these steps

Tightened: `internal/hub` code LOC 8 320 → 7 255, `internal/hub.Hub` methods 166 → 163, functions
with cognitive complexity > 15 112 → 111, `internal/hub` coverage floor 85.0 → 85.5 (measured
85.7; 0.2 below for run-to-run noise of goroutine-timed paths). New limits: `max_ce`
`internal/people` 2, `internal/stations` 1, `internal/store/admin` 5, `internal/store/hubstate` 4;
coverage floors `internal/people` 92.0, `internal/stations` 88.5.

**`make archmetrics` still fails on the two numbers from steps 4–7 that this session may not
raise** (`gate.json` edits upward are refused as loosening):

- `internal/hub: Ce 24 > 18` (21 after step 7). Steps 8 and 9 add the edges the plan creates on
  purpose: `stations`, `people`, and `fsx` for the shared atomic write. The hub's internal imports
  are now 21 module packages + 3 `gen/` ones. Proposed: `max_ce` hub 24, to fall with steps 11–13
  (the plan's ≤ 16 needs `uiapi` and the `Hub` cut out).
- `internal/agent: code LOC 2009 > 1994` (unchanged since step 6). Proposed: 2 009.

### For the next steps

- Step 11 (`uiapi`): the UI handlers read `h.people` (voices page), `h.music` (overview, a port
  now: `music.Status{}` when nil) and `h.reg`. `uiVoice` embeds `people.VoiceSummary`.
- Step 12: new `Hub` fields from step 10 (`agent`, `weather`, `home`, `loc`, `recorder`) are the
  seams `speechout`/`schedules` will want; `ringStale` is passed to `people.Owners.Prune` and
  stays the hub's (alarms).
- Step 13: `SetAgent` is the last setter; tests call it after `newTestHub`. `Deps` has no agent
  field on purpose.
- Store adapters: level 3, not the plan's 2, and `hubstate`/`legacy` have 15 transitive deps, not
  < 10, because `hub/music` (level 2) holds `music.AccountStore`/`Account`/`FileTokens`. Moving the
  account store and its record into `internal/spotify` or a domain package would reach the
  target.
- `docs/architecture-review/boundaries.md` §2 lists the `domain` layer; rules.json has it too, but
  archscan's layers still let wiring import any hub-core package: the "only `hub/music`" rule lives
  in depguard only.

## Phase C, steps 11–13 (2026-12-05)

Commits on `ws/refactor`: step 11 `f55ab0c` (golden test of the UI API, before the move) and
`d500f11`; step 12 `e29c862` (updates), `6e4e9e8` (speechout), `3bdf8f4` (schedules), `7b5408a`
(quiet); step 13 `265f2d1` (hubtools ports) and `28296eb` (turn router, `hub.New` takes the agent).
Numbers: `SKIP_AST_METRICS=1 scripts/archmetrics.sh` after steps 11, 12 and 13 (reports in
`/tmp/cheshire-arch-s11` … `s13`); "start" is the state after step 10 (`56ae666`).

| Metric | start | step 11 | step 12 | step 13 |
|---|--:|--:|--:|--:|
| Packages outside `gen/` | 94 | 96 | 96 | 96 |
| Code LOC, whole module | 52 091 | 52 290 | 52 370 | 52 398 |
| Layer violations / depguard issues | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 |
| `internal/hub` code LOC / exported | 7 255 / 59 | **6 430** / 58 | 6 510 / 54 | 6 496 / 65 |
| `internal/hub` Ca / Ce | 1 / 24 | 1 / 23 | 1 / 23 | 1 / 23 |
| `Hub` fields / methods | 42 / 163 | 42 / 136 | 36 / 90 | 36 / **80** |
| `Hub` LCOM4 / LCOM-HS | 5 / 0.97 | 5 / 0.97 | 5 / 0.97 | **2** / 0.97 |
| Setters on `Hub` | 1 (`SetAgent`) | 1 | 1 | **0** |
| Interfaces / with 6+ methods | 79 / 8 | 83 / 8 | 83 / 8 | 86 / **6** |
| Production functions cognitive > 15 | 111 | 110 | 110 | 110 |
| dupl clone groups (t80) | 3 | 3 | 3 | 3 |
| Coverage `internal/hub` / `hub/hubtools` / `hub/uiapi` | 85.7 / 14.9 / — | 86.9 / 14.9 / 66.4 | 86.9 / 14.9 / 66.4 | 87.0 / **94.8** / 66.4 |

New packages: `internal/hub/uiapi` (step 11, 1 010 code LOC, Ce 7, 66.4 % on its own fakes;
the hub's tests drive it too) and `internal/hub/ui` (step 11, the embedded build of `web/`, 13
code LOC). New structs inside `internal/hub`: `uiPort` (19 methods), `updates`, `speechOut`,
`schedules`, `quiet` (6, 8, 13, 20 methods) and `TurnRouter` (22 methods).

### Step 11. `internal/hub/uiapi` — done

- `ui.go` and `uiapi_*.go` moved to `internal/hub/uiapi`: the routes and roles, the handlers, the
  static frontend and the view types (`Overview`, `Station`, `Telemetry`, `HistoryPoint`, `LogLine`,
  `SelfTest`, `Enrollment` …). The package declares its ports: `ReadModel` (overview, telemetry
  history, turns, station logs, voice settings), `StationActions` (announce, send, listen, stop,
  offer an update), `Controls` (alarm, DND, sleep timer, noise) and `Enroller` (start/cancel
  enrolment, forget a person); none has more than 5 methods. The people page reads and edits
  `internal/people` directly. A port error may carry its own status (`uiapi.WithStatus`) where
  the handler's default would differ (bad enrolment name 400, bad noise colour 400, all stations
  in DND 409).
- The hub implements the ports on its own adapter type `uiPort` (`uiport.go`, the overview
  assembly moved there); `hub.UI()` returns them and main mounts `uiapi.Handler(log, metrics,
  h.UI())`. The hub keeps its UI-only state in the view types (`uiapi.HistoryPoint`,
  `uiapi.LogLine`, `uiapi.SelfTest`, `uiapi.Enrollment`); the ring length of station logs is
  `uiapi.LogsKeep`.
- The built frontend is embedded by the new package `internal/hub/ui` (`//go:embed dist`), so
  `web/`, `make web` and `internal/hub/ui/dist` are untouched.
- Guard: `TestUIGolden` (committed first, `f55ab0c`) records the code and body of every GET of
  `/ui/api` and the refusals of every POST on one test hub; it passes unchanged after the move.
  New depguard rule `uiapi`: the package imports no hub package but `hub/ui`, and not the agent.
- Plan numbers: `Hub` methods 166 → ~138 (here 163 → 136), `internal/hub` −~1 000 code LOC (here
  −825; 1 010 code LOC are in `uiapi`).

### Step 12. Cut `Hub` along its seams — done, inside `internal/hub`

Each component is a struct with its own state and the functions it needs from the session layer
(session by device, send, the live sessions, the last reported volume) and from the hub (HA face,
announcements, music), set by `New`:

- `updates` (`update.go`): the manifest polling, the bundle (its own mutex instead of `h.mu`) and
  the offers. Field `bundle` → `upd`. The hub keeps `StartUpdatePolling` for main.
- `speechOut` (`speechout.go`; `livestream.go`, `fallback.go`, `phrases.go`, `selftest.go`): the
  live stream of a phrase, the fallbacks, the phrase cache and the self-test, owning the STT and
  TTS clients. Fields `stt`, `tts`, `phrases`, `fallbacks`, `selfTest` → `out`. `stopTTS` and
  `sendStop` never used the hub and are functions of the session now.
- `schedules` (`schedules.go`; `alarms.go`, `timers.go`, `owners.go`): the schedule mirror, the
  ringing alarms with stop/snooze and the schedule owners. Fields `rings`, `timersMirror` → `sched`
  (the owners are in `internal/people` since step 9).
- `quiet` (`quiet.go`; `dnd.go`, `noise.go`, `sleep.go`): do-not-disturb with its cap and
  schedule, noise and the sleep timer. Fields `dnd`, `media` → `quiet`; `StartDNDSchedule` stays
  for main, `stationVolume` stays with the session view.
- Not moved: `ringRoute` (`alarmroute.go`) and `dndRoute` (`dndroute.go`) stay hub methods. They
  are routes of the turn pipeline and answer through the turn's reply (`sayAnswer`,
  `speakAnswer`), like the weather and time routes; the components give them `rings.any`,
  `alarmControl` and `setDND`. `timeroute.go` has no hub method.
- Plan numbers after all four: `Hub` fields 41 → ≤ 22 (here 42 → 36), methods 166 → ≤ 80 (here
  163 → 90, 80 after step 13), LCOM-HS 0.97 → ≤ 0.85 (here unchanged at 0.97; LCOM4 fell from 5 to
  2 with step 13). `internal/hub` ≤ 6 000 code LOC: not reached, 6 496. The components stay in
  the package because each still needs `stationSession` and the hub's tracing helpers.

### Step 13. One-phase construction and small turn ports — done

- `hubtools.Hub` (9 methods) is split into one port per tool: `Intercom`, `DND`, `Sleep`,
  `Noise`, `Memory`, passed as `hubtools.Ports`. Each tool's body is a `run…` function over its
  port, tested on a fake of that port: `hubtools` coverage 14.9 % → 94.8 %. Tool names,
  descriptions and results are unchanged.
- `hub.TurnRouter` (`turnrouter.go`) is the target of the agent's tools: `Command`, `Display`,
  `Draw`, `Timers`, `AlarmControl`, `ScheduleOwners`, `TurnSpeaker`, `RefreshInventory`,
  `KnownDevice`, `TurnMeta` (MCP turn context) and the five hubtools ports. main builds it with
  `hub.NewTurnRouter()` before the agent; `stationtools` and `agent.HomeControl`/`AliasCommander`
  take its methods as their func fields. `hub.New` receives `Deps.Agent` and `Deps.Router` and
  binds the router to itself; a call before `New` is a wiring error and panics (tools run only in
  turns, and turns run only through a built hub).
- Gone: `Hub.SetAgent` (setters 1 → 0), the producer-side `hub.TurnTools` (10 methods), the
  `hubToolsPort` adapter, `Hub.CommandToTurnStation`/`DisplayToTurnStation`/`DrawToTurnStation`/
  `TurnMeta`/`RefreshInventory`/`KnownDevice`/`HubTools`/`Metrics` (the tools take metrics from
  `hub.Deps`). Interfaces with 6+ methods 8 → 6.
- main's order is now: providers, agent config, Spotify, router, tools, agent, `hub.New`, the
  journal's retention, `spot.Start(ctx, h.MusicStations())` (the music tools are built before,
  `spotifyTools`). Checked with a local start (empty environment, SQLite in a temp dir, auth off):
  every UI API GET answers the same and the start logs the same lines in the same order, except
  the order of the three provider warnings, which already varied between runs (map iteration).
  With Spotify configured, `Spotify is running` is logged after `MCP servers` instead of before.

### Gate after these steps

Tightened: `internal/hub.Hub` methods 163 → 136 (step 11) → 80, functions with cognitive
complexity > 15 111 → 110, `internal/hub` coverage floor 85.5 → 86.8 (measured 87.0),
`internal/hub/hubtools` 14.0 → 94.5 (measured 94.8). New limits: `max_ce` `internal/hub/uiapi` 7,
coverage floor `internal/hub/uiapi` 66.0 (measured 66.4). `internal/hub` code LOC was tightened to
6 430 right after step 11.

**`make archmetrics` fails on three numbers**, two inherited and one from this phase; raising a
threshold is refused as loosening, so they are left for the maintainer:

- `internal/hub: code LOC 6496 > 6430`. Step 11 set 6 430; steps 12–13 add the component structs,
  their wiring in `New` and the router (+80 for step 12, −14 for step 13). Proposed: 6 496, still
  759 below the 7 255 this phase started from.
- `internal/hub: Ce 23 > 18` (24 at the start of the phase: step 11 −1, `auth` and `httpjson` out,
  `hub/uiapi` in). Proposed: 23.
- `internal/agent: code LOC 2009 > 1994` (unchanged since step 6). Proposed: 2 009.

### For the next steps

- The components (`updates`, `speechOut`, `schedules`, `quiet`, `TurnRouter`, `uiPort`) can leave
  the package once they stop needing `*stationSession`: a small session interface (send, device,
  name, firmware, the offer bookkeeping of `updates`) would let `updates` and `quiet` go first.
- `TurnRouter` has 22 methods on one struct (the stationtools callbacks and the five hubtools
  ports); the consumers see only their own func fields or one-port interfaces.
- `hubtools.Location` and `stationtools.SetLocation` (step 17) are untouched.
- `uiapi.Ports.People` is the hub's `*people.People`; when people move to main's wiring, the UI
  can get it from there.

## Phase D, part 1: steps 14, 15, 17 and 18 (2026-12-05)

Commits on `ws/refactor`: `f64f258` and `9a6e764` (step 14), `f5e9aa4` (step 15, golden test
before the change), `e0cb134` (step 15), `17616f5` (step 17), `c2dbfd8` (step 18). Step 16 is not
part of this phase. Numbers: `scripts/archmetrics.sh` after each commit (`SKIP_TESTS=1` for the
intermediate columns, so coverage only at the ends); "before" is the state after step 13
(`251daa8`).

| Metric | before | step 14 | step 15 | step 17 | step 18 |
|---|--:|--:|--:|--:|--:|
| Code LOC, whole module | 52 398 | 52 422 | 52 302 | 52 291 | 52 305 |
| Interfaces / with 6+ methods | 86 / 6 | 90 / **7** | same | same | same |
| Largest interface (methods) | 23 (`auth.Backend`) | **12** (`audioclient.Handler`) | same | same | same |
| `internal/auth` code LOC / exported / interfaces | 1 431 / 45 / 1 | 1 446 / 50 / 5 | same | same | same |
| `internal/store` code LOC | 2 286 | 2 292 (2 285 after `9a6e764`) | 2 292 | 2 292 | **2 285** |
| `telemetry.Metrics` fields / methods / LCOM4 | 10 / 54 / 41 | same | 8 / **9** / **1** | same | same |
| `if m == nil` guards in `internal/telemetry` | 50 | 50 | **1** | 1 | 1 |
| `internal/telemetry` code LOC / exported | 1 093 / 54 | same | 973 / 64 | same | same |
| Mutable package-level configuration | 2 | 2 | 2 | **0** | 0 |
| `internal/agent/stationtools` code LOC / exported | 913 / 26 | same | same | 899 / 23 | same |
| `internal/agent` code LOC | 2 009 | same | same | 2 008 | **2 004** |
| `internal/hass` code LOC / Ce | 825 / 0 | same | same | same | 846 / 1 |
| Production files outside `settings` with `"HASS_URL"` | 5 | 5 | 5 | 5 | **0** |
| `internal/hub` code LOC / Ce | 6 496 / 23 | same | same | same | same |
| Functions with cognitive complexity > 15 | 110 | same | same | same | same |
| Coverage `internal/telemetry` | 81.9 | | | | 97.1 |

Coverage elsewhere at the end: `hub` 87.1, `hubtools` 94.9, `stationtools` 87.3 (87.5: the
tested `SetLocation`/`Location`/`HomeNow` are gone), `auth` 78.0, `hass` 81.5, `store` 78.5.

### Step 14. `auth.Backend` by aggregate — done; the optional `auth/web` split is not

- `auth.Backend` (one interface of 23 methods) is now a struct of five ports declared in
  `internal/auth`: `Users` (7), `Sessions` (6), `APITokens` (5), `Identities` (3), `People` (2).
  The service calls each through its field (`s.b.Users.UserByID`, …). `store.Store` implements
  all five; main fills every field with it (`authBackend` in `cmd/cheshire-hub/state.go`), which
  is also the compile-time check, and `store_test.go` asserts each port.
- No store change. The five assertions first lived in `store/users.go` and grew `internal/store`
  past its gate (2 292 > 2 286), so `9a6e764` moved them to the store's tests.
- Plan numbers: largest interface 23 → 7 was the plan's estimate for `auth`; the module's largest
  is now `station/audioclient.Handler` with 12, so the gate is 12, not the plan's 10. Fat
  interfaces went 6 → 7, not −1: `Users` (7) and `Sessions` (6) are both at or above the
  threshold of 6 that the plan's split itself prescribes.
- Not done: moving the HTTP handlers to `internal/auth/web` (marked optional in the plan).
- Guard: `auth` service and OIDC tests on SQLite and on Postgres (a throwaway local
  `postgres:17` container, `CHESHIRE_TEST_POSTGRES_DSN`), `store` tests on both.

### Step 15. `telemetry.Metrics` by feature — done

- Guard first (`f5e9aa4`): `TestSeriesGolden` calls every recording method (two station reports,
  so the counters show deltas, and a station that went offline) and compares the whole `/metrics`
  scrape — HELP, TYPE, names, units, labels and values, only the clock-dependent
  `ha_inventory_age` masked — with `testdata/series.golden.txt` (125 families). It passes
  unchanged after the change.
- The instrument groups are exported types with their own methods: `Turns` (12), `Features`
  (18), `Ops` (10), `Stations` (3), `Spotify` (4). `Metrics` keeps the accessors `Turns()`,
  `Features()`, `Ops()`, `Stations()`, `Spotify()` plus `Handler`, `Shutdown`, `Meter`. The
  snapshots for the observable gauges moved into `Stations` and `Ops`, each with its own mutex
  (one shared lock before; the two never touched the same data).
- A nil `*Metrics` still measures nothing: its accessors return the groups of one lazily built
  set over the no-op `MeterProvider` (`off`), so the 50 nil guards are one, in `orOff`. Its
  `Handler` answers 404 and `Shutdown` returns nil, as before.
- The 79 production call sites were rewritten by type (only selectors whose receiver is
  `*telemetry.Metrics`), e.g. `h.metrics.SetDND(…)` → `h.metrics.Features().SetDND(…)`. The
  consumers still hold `*telemetry.Metrics`; narrowing `hamqtt` to `*telemetry.Ops` or
  `hub/music` to `*telemetry.Spotify` is possible now but was not part of this step.

### Step 17. No configuration in package variables — done

- `stationtools.SetLocation`/`Location`/`HomeNow` (an atomic package variable that `agent.New`
  set) and `hubtools.Location` (a mutable `var` that main assigned) are gone.
  `hubtools.Tools(ports, loc)` passes the zone to `sleep_timer`; the timer, alarm and reminder
  commanders get their existing `Location` field from `cmd/cheshire-hub`; the built-in MCP
  servers' clock is `time.Now().In(home)`. A nil zone means the process zone, the old default.
- Same value as before in the hub: `agent.ConfigFrom` always fills `Config.Location`, main copies
  it into `hub.Deps.Location`, and that is what the tools now receive directly instead of
  through `agent.New`. Hub, agent and `cmd/cheshire-hub` tests pass under `TZ=UTC`,
  `Asia/Tokyo` and `America/Los_Angeles`.

### Step 18. Settings read once per integration — done

- `hass.ConfigFrom(src)` reads `HASS_URL` (trailing slash trimmed) and `HASS_TOKEN` (spaces
  trimmed) and returns `hass.ErrNoURL` for a token without an address. Used by `hub.ConfigFrom`
  (whose `Config` now holds `Hass hass.Config` instead of `HassURL`/`HassToken`),
  `agent.ConfigFrom`, `mcpserver.Registrations` and `mcpserver.DepsFrom`. The key names are
  `settings.HassURL`/`settings.HassToken`, also used by `store/admin`'s address-secret pairs, the
  integrations hook in `cmd/cheshire-hub` and `cmd/alice-agent`.
- Error texts are unchanged in every caller ("HASS_URL: required when HASS_TOKEN is set" from the
  hub, which the settings page shows; the agent's `ErrEnv`-wrapped sentence; the MCP servers'
  sentence is `ErrNoURL`'s text), and so is the order of the checks.
- New edge `hass → settings` (kernel; allowed).

### Gate after these steps

Tightened: largest interface 23 → 12, `telemetry.Metrics` methods 54 → 9, `internal/store` code
LOC 2 286 → 2 285. New limits: `max_ce` `internal/hass` 1 and `internal/telemetry` 1, coverage
floor `internal/telemetry` 96.5 (measured 97.1).

`make archmetrics` still fails on the three numbers inherited from phase C, none of them worse
than before: `internal/agent` code LOC 2 004 > 1 994 (was 2 009), `internal/hub` code LOC 6 496 >
6 430 and `internal/hub` Ce 23 > 18 (both unchanged). Raising them is still left to the maintainer.

### For the next steps

- `auth.Users` and `auth.Sessions` count as fat (≥ 6 methods); splitting them further would be
  splitting for the metric.
- `telemetry.Features` (18 methods) is the largest group; it holds what the hub does by itself
  (fallback, self-test, DND, alarms, notifications, voices, sleep timer, noise) and could split
  by those features if it keeps growing.
- `cmd/cheshire-hub`'s home zone is computed in `wireTools`; `hub.Deps.Location` and
  `agent.Config.Location` are the same value from `agent.ConfigFrom`.

## Phase D, part 2: step 16, complexity hot spots (2026-12-05)

Commits on `ws/refactor`, one function per refactoring commit. Where the function's tests left
paths uncovered, a characterisation test was committed first and checked against the old
code:

| Function | Test first | Split | Cognitive before → after |
|---|---|---|--:|
| `station/input.(*Manager).readDevice` | (92 % covered) | `4b0570e` | 65 → 6 |
| `speech.(*TTSSession).speakOne` | `535b4cd` | `9c2999d` | 63 → 12 |
| `rutext.spellNumberAt` | `6ca1a3d` | `f54038e` | 58 → 12 |
| `agent.(*Agent).runModel` | (92 % covered) | `b9327b1` | 51 → 8 |
| `hub/music.(*Auth).link` | `32b0233` | `c3a4814` | 45 → 9 |
| `audio/rnnt.(*Engine).processChunk` | `78f73f9` | `6d49bc2` | 41 → 7 |
| `speech.(*openAISession).speakOne` | `6605b56` | `384c50d` | 39 → 2 |
| `audio/rnnt.(*Beam).Frame` | (`78f73f9` covers it too) | `098a881` | 39 → 8 |
| `agent/llm.toMessages` | (94 % covered) | `30aab59` | 39 → 11 |
| `store/legacy.Import` | (89 % covered) | `0d300f8` | 38 → 5 |

These are the ten worst production functions under `internal/` at the start of this part
(`hub/music.(*Auth).link`, 45, came in with the Spotify merge and replaced
`providers.ResolveLLM` in the plan's list). The step stopped there, as the task set it: ten
functions. None of the parts a function was split into is over 15. The commit messages of
`9c2999d`, `384c50d` and `0d300f8` give slightly different "after" numbers (12, 3, 7); the
table has the numbers gocognit reports on the final tree.

Numbers: `scripts/archmetrics.sh` before (state after step 18, `a3f6bf9`) and after `0d300f8`.

| Metric | before | after |
|---|--:|--:|
| Production functions with cognitive complexity > 15 | 110 | **99** |
| Worst production function under `internal/` | 65 (`readDevice`) | **36** (`station/state.(*Machine).apply`, `providers.ResolveLLM`) |
| Production functions under `internal/` over 40 | 6 | **0** |
| Code LOC, whole module | 52 305 | 52 549 |
| Interfaces / with 6+ methods | 90 / 7 | 91 / 7 (`rnnt.graph`, 5 methods) |
| `internal/audio/rnnt` coverage / code LOC / funcs > 15 | 34.6 / 942 / 6 | **73.9** / 993 / 3 |
| `internal/speech` coverage / code LOC / funcs > 15 | 90.8 / 984 / 3 | 93.1 / 1 040 / 1 |
| `internal/rutext` cognit max / code LOC | 58 / 875 | 25 / 927 |
| `internal/station/input` cognit max / code LOC | 65 / 541 | 13 / 559 |
| `internal/agent` cognit max / code LOC | 51 / 2 004 | 28 / **2 022** |
| `internal/agent/llm` cognit max / code LOC | 39 / 1 156 | 24 / 1 169 |
| `internal/hub/music` cognit max / code LOC / coverage | 45 / 2 525 / 66.8 | 25 / 2 547 / 67.5 |
| `internal/store/legacy` cognit max / code LOC | 38 / 399 | 24 / 413 |
| Layer violations, dupl groups, `internal/hub` | 0, 3, 6 496 LOC / Ce 23 | same |

Splitting adds signatures and small types, so every package touched grew by 13–56 code lines;
`internal/agent` went from 2 004 to 2 022, further over its gate limit of 1 994 (below).

Notes per function:

- **`readDevice`**: the detectors per code, the reader goroutine (`readEdges`, `keyEdgeOf`) and
  the timer of the nearest gesture deadline (`gestureClock`) are separate; the channels and the
  timer handling are the same.
- **`(*TTSSession).speakOne`**: `ttsFlush` holds one flush (audio and event frames), `leadTrim`
  the leading-silence trim. The new test pins a malformed text frame, `audio.done` with
  `"error": false` and an odd-length PCM frame.
- **`spellNumberAt`**: one function per number format (`clockAt`, then methods of `numAt`:
  `decimal`, `ordinal`, `counted`, `span`, `plain`), tried in the old order. The previous word
  is computed once instead of twice (same pure function, same input). The 1 992-string golden
  test of step 2 passes unchanged; the new test pins numbers that look like a time, a decimal
  or an ordinal and fall through (`25:30`, `3,14159`, `3-ххх`), as they read today.
- **`runModel`**: `event` for one runner event, `modelAnswer.partial`/`final`, and `settle`
  for the mood and done labels.
- **`(*Auth).link`**: `linkTarget`/`relinkTarget`, `assignPerson`, `setLinked`. The new test
  pins all six refusals with their exact text; four had no test.
- **`processChunk`**: plan step 16 asked to raise rnnt coverage first, and `processChunk` was
  0 % covered because it needs the TFLite library and the weights. `Engine` and `EOU` now hold
  their graphs as the unexported interface `rnnt.graph` (`SetInput`, `Invoke`, `Output`,
  `ResizeInput`, `Close`), which `*tflite.Model` satisfies; `Open`'s defaults moved into
  `newEngine`. `TestEngineCharacterisation` runs `Engine` on deterministic fake graphs (outputs
  from a hash of the inputs) through chunks, the tail, EOU, `SkipASR`, `EndpointFrame` and
  `EncoderOutput`, plus every error of `processChunk`, and compares a journal (texts, EOU
  results, hash of every graph call with its data) with `testdata/engine.golden.txt`
  (`-update` re-records it). Then `processChunk` became `chunkFeatures`, `encode`, `pushEOU`
  and `decodeFrames`. `make device VERSION=dev` builds after each rnnt and input commit.
- **`(*openAISession).speakOne`**: `request`, `pcmResponse`, `pcmStream.drain`/`write`
  (decoding with `pcmFromLE`, the same loop the WebSocket client used). The new test pins a
  failing receiver, a cut body, a body over 8 MB, a dead server and a cancel before and
  during the stream.
- **`(*Beam).Frame`**: `step`, `scoreBatch`, `extend`; `TestEngineCharacterisation`'s call
  journal covers it on top of the beam tests.
- **`toMessages`**: `currentTurnStart`, `assistantMessage`, `toolCall`, `appendUserMessages`
  (English comments, as the rest of that function's file).
- **`legacy.Import`**: the closures became methods of `importer` (`step`, `dropCopies`, `all`
  for the dry run); the closing log lines are `logRegistryCopy` and `logImportedFiles`.

Nothing was measured on a speaker: `readDevice`, `processChunk` and `Beam.Frame` run there, but
none of them is on the audio tick (input runs in `cheshired`, RNN-T in `cheshire-audiod`'s ASR
worker, once per 400 ms chunk), and the splits add no allocation per event or per chunk beyond what the code
already made (`modelAnswer`, `ttsFlush`, `pcmStream`, `numAt` are one value per call, on the
hub side).

### Gate after this step

Tightened: functions with cognitive complexity > 15: 110 → 99. New: `max_func_cognit_internal`
36 (archscan checks the worst production function of every package under `internal/`; the plan's
phase target is 40, the tree is at 36), coverage floors `internal/audio/rnnt` 73.5 (measured
73.9) and `internal/speech` 92.5 (measured 93.1).

`make archmetrics` still fails on the three numbers inherited from phases C and D1:
`internal/agent` code LOC 2 022 > 1 994 (2 004 before this step; `runModel`'s split added 18),
`internal/hub` code LOC 6 496 > 6 430 and `internal/hub` Ce 23 > 18 (unchanged). Raising them is
left to the maintainer.

### Plan targets

- No production function under `internal/` above 40: **met** (36). The three over 40 left are
  `cmd/alice-models` `main` (59), `cmd/yevil-check` `run` (57) and `cmd/rnnt-check` `run` (53),
  diagnostics outside `internal/`.
- Functions > 15 at most 85: **not met**, 99. Each split removes one function from the count;
  14 more would be needed. Next by score: `station/state.(*Machine).apply` and
  `providers.ResolveLLM` (36), `audio/mixer.(*Mixer).Mix` (35, on the audio tick: measure on
  the speaker), `store.(*Store).CopyTo` (34), `store.(*Conn).ReplaceSpotifyAccounts` (33),
  `providers.(*API).handleSave` (29), `audio/models.(*scanner).walk` and `agent.New` (28).

### For the next steps

- `cmd/cheshire-hub` `TestWireToolsEndToEnd` failed once in a full `go test -race ./...` run
  (`model was not offered transport`) and passed 20 times in a row after. It waits for six MCP
  tools and then expects every one, so a slow MCP server start can lose the race; it is a
  timing flake of the test, not of this step.
- Any deliberate change to what `Engine` sends to its graphs re-records
  `internal/audio/rnnt/testdata/engine.golden.txt` with
  `go test ./internal/audio/rnnt -run TestEngineCharacterisation -update`; review the diff.

## Review pass over phases A–D (2026-12-05)

A review of `ws/refactor` up to `5a018a4` reported 14 findings. Each was checked against the code;
the real ones that fit a refactoring pass are fixed, one commit each. Numbers: `scripts/archmetrics.sh`
(`SKIP_AST_METRICS=1`) on `5a018a4` and on the last commit of this pass.

| Finding | Verdict | Commit |
|---|---|---|
| `rnnt` characterisation test passes only on arm64 (EOU values hashed at `%.6f`) | confirmed (`GOARCH=amd64` failed, values differ by ~2e-6) | `e9d5523`: EOU results in `testdata/engine.eou.txt`, compared with a tolerance of 1e-4; the recorded values re-hash to the old golden hashes. Passes on darwin/arm64, `GOARCH=amd64` and linux/arm/v7 (docker) |
| `alice-agent` reports the LLM error before a bad `HOME_TIMEZONE` | confirmed | `28ec7ff`: `agent.HomeLocation`, `cmd/alice-agent` `agentConfig` checks the zone first; `TestAgentConfigErrorOrder` |
| `bad hub configuration` lists the provider error first | confirmed, and worse than reported: `checkHubConfig` (the settings check of `store/admin` since step 10) ran `hub.ConfigFrom` without the provider check, so a settings save with invalid stored provider values was accepted | `3f93a05`: `hub.ConfigFrom(src, checkProviders)` appends provider errors where `speechConfigFrom` did; main and `checkHubConfig` both pass it; `TestHubConfigProviderErrorOrder` |
| `stations.From` is dead code | confirmed (only a test called it) | `aabbbf3`: deleted, `stations` Ce 1 → 0; the note in the steps 8–10 section is corrected (the empty-registry check is in `ParseRegistry`) |
| `mcptest.SameAsADK` links ADK and genai into every MCP test binary | confirmed | `a940f30`: moved to `internal/agent/weather_test.go` |
| depguard and rules.json drifted apart | confirmed (e.g. `speech → agent`, `people → speech`, `telemetry → calc` passed `make lint`) | `c2b0904`: every rule denies what rules.json's `may_import` leaves out; hass and the store root got their own rule |
| `TurnRouter` is late binding; boundaries.md §5 stale | confirmed | `d0115e4`: §5 has a status line per item; item 1 says the cycle is still broken by `TurnRouter.bind` and that "setters 4 → 0" counts setters on `Hub` only. Making the router independent of `*Hub` is left (below) |
| `uiapi` depends on `*people.People` and `*turnlog.Memory` | confirmed | `dec730d`: ports `VoiceProfiles`, `PersonalMemory`, `TurnMemory`; fake-based tests of the voices and turns handlers; coverage 66.4 → 76.8 % |
| Store adapters reach hub-core through `hub/music` | confirmed (level 3, 15 transitive deps) | `aa96cbc`: `Account`, `AccountStore`, `Tokens`, `FileTokens`, `FileAccounts`, `LegacyAccountID` move unchanged to the domain package `internal/musicaccounts`; depguard no longer allows `hub/music` under `internal/store`; rules.json has a layer `adapters` (wiring without hub-core). Transitive deps 15 → 11; the level stays 3 because `internal/store` itself is at level 2 |
| `Hub` has 36 fields (liveness and turn-journal fields one by one) | confirmed | `3785084`: `liveness` and `turnJournal` value types, `Hub` fields 36 → 28 |
| `internal/hub` misses phase C/D targets (LOC, Ce, LCOM; components still inside the package) | confirmed, not fixed in this pass | Moving `updates`, `quiet` and `speechOut` out needs a session port and moves ~600 lines; it does not lower Ce by itself (each new package is a new edge). Left for the next phase (below) |
| `internal/hub` core files typed by `uiapi` view types | confirmed, not fixed | Hub-owned copies of `SelfTest` (15 fields) and `HistoryPoint` (20 fields) plus conversions would add ~60 lines to a package already over its LOC limit and would not remove the `hub → uiapi` edge (`uiport.go` keeps it). Better done when the log and history rings leave `Hub` with the telemetry view |
| Phase D targets: functions > 15 (99, target 85), fat interfaces (7, target 5), largest interface 12 (plan: 10) | confirmed, not fixed | 14 more function splits, each with a characterisation test, are a step of their own. `audioclient.Handler` (12) is an event sink with one method per protocol event and one implementer: splitting it would move code without removing coupling. `auth.Users` (7) and `auth.Sessions` (6) are the sizes plan.md step 14 itself names |
| `gate.json` stricter than the branch: CI red | confirmed | not changed: the rules of this phase forbid loosening the gate, and an earlier attempt to raise it was refused. See "Gate" below |

### Metrics

| Metric | `5a018a4` | after this pass |
|---|--:|--:|
| Layer violations (archscan / depguard) | 0 / 0 | 0 / 0 |
| Packages / code LOC, whole module | 96 / 52 549 | 97 / 52 572 |
| `internal/hub` code LOC / Ce / `Hub` fields / LCOM-HS | 6 496 / 23 / 36 / 0.97 | 6 499 / 23 / **28** / 0.96 |
| `internal/agent` code LOC | 2 022 | 2 029 (`HomeLocation`, the fix of the error order) |
| `internal/hub/uiapi` coverage | 66.4 | **76.8** |
| `internal/stations` Ce / coverage | 1 / 89.0 | **0** / 89.6 |
| Store adapters (`hubstate`, `legacy`): imports of hub-core / transitive deps | 1 / 15 | **0** / **11** |
| `internal/hub/music` code LOC / Ca | 2 547 / 4 | 2 462 / 2 |
| `internal/musicaccounts` (new) code LOC / Ce / coverage | — | 96 / 0 / 86.5 |
| `internal/mcpserver/mcptest` code LOC / ADK and genai packages in MCP test binaries | 112 / yes | 91 / **none** |
| Interfaces / with 6+ methods / largest | 91 / 7 / 12 | 94 / 7 / 12 (the three new `uiapi` ports have 3–5 methods) |
| Production functions cognitive > 15 / worst under `internal/` | 99 / 36 | 99 / 36 |
| `go test ./internal/audio/rnnt` with `GOARCH=amd64` | fails | passes |

### Gate

Tightened: `max_ce` `internal/stations` 1 → 0; new `max_ce` `internal/musicaccounts` 0 and
`internal/store/legacy` 5; coverage floors `internal/hub/uiapi` 66.0 → 76.5,
`internal/stations` 88.5 → 89.0, new `internal/musicaccounts` 86.0.

**`make archmetrics` still fails on the same three numbers**, so the `architecture` workflow
added in step 1 turns `main` red on its first run if the branch is merged as it is:

- `internal/agent: code LOC 2029 > 1994`. 1 994 was set after step 5; step 6 moved `weather.Tool`
  into the agent as plan.md says, step 16 split `runModel`, and this pass added `HomeLocation` (7
  lines) to restore the old order of errors. Measured: 2 029.
- `internal/hub: Ce 23 > 18`. plan.md step 5 sanctions +2 (`weather`, `hass`); the rest are the
  domain and port packages steps 8–11 introduced. Measured: 23.
- `internal/hub: code LOC 6499 > 6430`. 6 430 was written after step 11, before steps 12–13 added
  the component structs; this pass adds 3 lines (the provider checks in `ConfigFrom`). Measured:
  6 499, still 1 924 below the baseline.

The maintainer has to choose: set these three limits to the measured values in one commit (each
raise is explained above), or keep `.github/workflows/architecture.yml` out of the merge until the
next phase brings the numbers under the old limits. Either way, run
`SKIP_AST_METRICS=1 make archmetrics` before merging.

### For the next phase

- `internal/hub`: a small session port (send, snapshot, volume, firmware, the offer bookkeeping of
  `updates`) lets `updates` and `quiet` leave the package; `speechOut` with `selftest.go` and
  `phrases.go` can then take the `provider` and `fsx` edges with it. Targets: ≤ 6 000 code LOC,
  Ce ≤ 16, `Hub` ≤ 22 fields.
- `TurnRouter`: build the schedule mirror, the inventory and the session lookup before the agent
  and give them to the router, so it no longer holds `*Hub` (and `bind` goes).
- The log and history rings and the self-test result as hub-owned records, so that only
  `uiport.go` names `uiapi`.
- Step 16 continued: `station/state.(*Machine).apply`, `providers.ResolveLLM` (36),
  `store.(*Store).CopyTo`, `store.(*Conn).ReplaceSpotifyAccounts`, `providers.(*API).handleSave`,
  `agent.New`; `audio/mixer.(*Mixer).Mix` only with a measurement on a speaker.
- The store adapters reach level 2 only if `internal/store` drops to level 1 (it imports `auth`,
  which imports `httpjson` and `settings`).

## Phase C, part 2: internal/hub taken apart (2026-12-05)

The CI gate was red on three numbers inherited from phases C and D (`internal/agent` code LOC 2 029 >
1 994, `internal/hub` code LOC 6 499 > 6 430, `internal/hub` Ce 23 > 18). The owner kept the limits;
this part makes `internal/hub` meet them and the plan's phase-C targets, as a refactoring: no
change to the wire, the UI JSON (`TestUIGolden` passes unchanged after every commit), settings or
behaviour. Commits on `ws/refactor`, one step each:

| Commit | Step |
|---|---|
| `7483777` | `hub.ConfigFrom` takes the integration and HA checks from main (`cmd/cheshire-hub/hubconfig.go`), placed where its own were, so the order of errors is the same; `Config.Hass` and the unused `BerlinTransport`/`BerlinEvents` go. −`mcpreg` |
| `b78e8f9` | `internal/hub/inventory`: the HA snapshot, built and started by main, seen through `hub.Devices`; its span keeps the hub's tracer name (`hub.TracerName`). −`hass` |
| `4894995` | `internal/hub/weatherroute`: the direct weather route behind `hub.WeatherFacts`. −`weather` |
| `a0e27cd` | `internal/hub/speechout`: the live stream owner, `Say`/`PlayPCM` with the fallbacks, the phrase cache, the earcons and the self-test with its own record. Session port `speechout.Session` (station, send, live stream, stop). −`provider`, −`fsx`, +`speechout` |
| `dc61cc6` | `internal/hub/updates`: OTA behind `hub.Updates`, started by main over `Hub.UpdateSessions`. Its session port is an alias of an unnamed interface the hub declares too (`otaSession`), so no shared package is needed; the offer bookkeeping stays per session (`OfferDue` with the re-offer period from `updates`) |
| `7358ccb` | The hub's `core` (registry, sessions and their UI views, HA face, schedules, quiet, speech out, people, snapshot, music): `NewTurnRouter(log, cfg, deps)` builds it before the agent, `New` takes it from `Deps.Router`. `TurnRouter.bind`, the `atomic.Pointer[Hub]` and the panic before `hub.New` are gone |
| `9eebf2a` | `internal/hub/quiet`: DND, noise and the sleep timer; session port `quiet.Host` (send by device id, last volume, HA switch, home clock) implemented by the core; built by the core through `Deps.Quiet` from main (`cmd/cheshire-hub/quiet.go`); the hub sees `Quiet{DND, Noise, Sleep}` (5, 4 and 3 methods). The DND schedule is still parsed by `ConfigFrom` (`DNDWindow`), so its errors stay where they were |
| `add704c` | Hub-owned records for the log ring, the history ring and enrolments; only `uiport.go` imports `uiapi` |
| `c9c7d02` | main gives music the stations (`musicStations` over `Hub.Link` and the router's `TurnStation`/`TurnPerson`/`Person`) and builds the MCP turn context (`turnMeta`); the overview's Spotify block comes from a new `uiapi.Ports.Music`. −`music`, −`turnmeta` |
| `92be99f` | `hub.ParseLevel` (a copy of `logging.ParseLevel`) and the unused `Config.LogLevel` go; one unexported trace level held equal to `tracing.LevelTrace` by a test. −`tracing` |
| `3a758e2` | OTA, HA device ids, the log ring and the start time move into the core; the session loop's settings are one field; the drawing end belongs to the session. `Hub` 13 → 7 fields |
| `fb8c705` | `hub.haFace` (10) → three ports in a struct; `hamqtt.Hub` (8) → `Stations` (3) and `Controls` (5) in a struct |
| `ac3368e` … `977f596` | Eleven functions over cognitive 15 split (step 16 continued): `uiPort.stationBlock` 24, `Hub.Connect` 22, `core.resolvePlaces` 21, `speechout.RunSelfTest` 21, `inventory.fetch` 21, `weatherroute.parseWeatherAsk` 17 and `weatherCity` 16, `hamqtt.handleCommand` 17, `wakeArbiter.decide` 16, `Hub.runTurn` 16 and `askAgent` 16, `music.Spotify.Status` 25, `handleAccounts` 23 and `handleLink` 17. Every part is ≤ 14 |

### Imports of `internal/hub` (Ce)

Removed (8): `internal/mcpreg`, `internal/hass`, `internal/weather`, `internal/provider`,
`internal/fsx`, `internal/hub/music`, `internal/turnmeta`, `internal/tracing`. Added (1):
`internal/hub/speechout`. 23 → **16**. Left: the three `gen/` packages, `agent` (the turn's
request and response), `audio/vad` (the end-of-speech floor), `hub/hamqtt`, `hub/hubtools` (the
tool ports the router implements), `hub/speechout`, `hub/uiapi` (only `uiport.go`), `people`,
`rutext`, `settings`, `speech` (the STT/TTS types in `Deps` and the uplink's Ogg muxer),
`stations`, `telemetry`, `turnlog`.

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `ab9a4f3` and on `977f596`.

| Metric | before | after | plan target |
|---|--:|--:|--:|
| `internal/hub` code LOC | 6 499 | **4 735** | ≤ 6 000 |
| `internal/hub` Ce / Ca | 23 / 1 | **16** / 1 | ≤ 16 / 1 |
| `internal/hub` files / exported identifiers / coverage | 53 / 65 / 87.0 | 40 / 61 / **88.2** | |
| `Hub` fields / methods / LCOM-HS | 28 / 80 / 0.96 | **7** / **52** / **0.85** | ≤ 22 / ≤ 80 / ≤ 0.85 |
| `core` (new) fields / methods / LCOM-HS | — | 19 / 31 / 0.95 | |
| `internal/hub` functions over cognitive 15 / worst | 10 / 25 | **0** / 14 | |
| Production functions over cognitive 15 | 99 | **85** | ≤ 85 |
| Interfaces / with 6+ methods / largest | 94 / 7 / 12 | 109 / **5** / 12 | — / ≤ 5 / ≤ 10 |
| New packages: code LOC, Ce, coverage | — | `speechout` 754, 7, 90.9; `quiet` 531, 3, 94.0; `weatherroute` 350, 3, 89.8; `inventory` 254, 1, 86.5; `updates` 209, 3, 92.0 | |
| `cmd/cheshire-hub` code LOC / Ce / coverage | 1 368 / 30 / 52.3 | 1 510 / 36 / 53.6 | |
| Packages / code LOC, whole module | 97 / 52 572 | 102 / 53 075 | |
| Layer violations, dupl groups | 0, 3 | 0, 3 | |

`cmd/cheshire-hub` grows by what the hub stopped doing for others (the config checks, the
quiet factory, the music stations, the Spotify status for the UI, the MCP turn context); its Ce is
the composition root's.

**Correction (review fixes, 2026-12-06).** The `Hub` row above is nominal: `Hub` embedded `*core`,
so its methods used the core's mutex, session table and services directly, and archscan counted the
whole core as one field. Counted together, `Hub` and `core` had 25 fields and 83 methods on one
mutex (targets ≤ 22 / ≤ 80), and `core` alone LCOM-HS 0.95. The fields and LCOM-HS targets were met
only on paper; `f770cbd` (below) makes the split real and the numbers honest. Also: the DND port
had 5 methods at `9eebf2a` (as the table says, not 4 as its commit message says) and has 4 since
`78bc111` (`Start` moved to main).

### Gate

Tightened: `internal/hub` code LOC 6 430 → 4 735, Ce 18 → 16, `Hub` methods 80 → 52, coverage
floor 86.8 → 88.0; functions over cognitive 15: 99 → 85. New: `max_ce` for `internal/hub/hamqtt`
2, `inventory` 1, `quiet` 3, `speechout` 7, `updates` 3, `weatherroute` 3; coverage floors
`quiet` 93.5, `speechout` 90.5, `updates` 91.5, `weatherroute` 89.5, `inventory` 86.0.

**`make archmetrics` still fails on one number: `internal/agent: code LOC 2029 > 1994`.** This
part did not touch `internal/agent` (its task was `internal/hub`); the limit was not raised.

### What is left

- `internal/agent` code LOC (2 029 > 1 994). The tools that are not the agent itself are the
  candidates to leave the package: `homecontrol.go` and `alias.go` (HA tools, ~250 lines, used
  only by `cmd/cheshire-hub`) or `tavily.go` (web search, ~100).
- Largest interface 12 > 10: `station/audioclient.Handler` (speaker side, one method per protocol
  event; see the review pass).
- `core` is cohesive by LCOM4 (2) but has LCOM-HS 0.95: it holds the stations' data and
  services, each used by a few methods. Splitting it further (the session table with the UI views,
  the HA face) would be the next seam if it grows.
- `internal/hub` Ce 16 could go down by two more only with contrived ports: `speech` (the uplink's
  Ogg muxer and the STT/TTS types in `Deps`) and `audio/vad` (one pure function of the end-of-speech
  detector).
- The quiet factory (`Deps.Quiet func(QuietHost) Quiet`) remains because quiet needs the core's
  sessions; building the session table before the core would let main build quiet directly.

## Phase D, part 3: step 16 continued and the interface targets (2026-12-05)

Commits on `ws/refactor` after `bce33ed`, one function per refactoring commit, a characterisation
test first where the function's tests left paths uncovered (checked against the old code):

| Function | Test first | Split | Cognitive before → after (largest part) |
|---|---|---|--:|
| `station/state.(*Machine).apply` | `6c905e4` | `91c56d6` | 36 → 5 (4) |
| `providers.ResolveLLM` | `4e16135` | `9f596e2` | 36 → 11 (10) |
| `store.(*Store).CopyTo` | `8440380` | `bddc20a` | 34 → 5 (6) |
| `store.(*Conn).ReplaceSpotifyAccounts` | `d69e82c` | `79f302f` (+ `189c795`) | 33 → 10 (7) |
| `providers.(*API).handleSave` | `8c6d088` | `606032f` | 29 → 11 (7) |
| `providers.(*API).candidate` | `15472dd` | `5a8bbde` | 27 → 9 (13) |

- **`apply`**: one method per event (`startTurn`, `speechEnded`, `playbackFinished`, `muteChanged`,
  `tick` with `giveUpAfter` and `toIdle`). `TestApplyCharacterisation` applies every event kind with
  every turn id, timestamp and flag to every phase, muted or not (9 600 transitions), and compares a
  hash of the resulting machines with the one taken on the old code; coverage of the package
  61.5 → 94.7 %. `make device VERSION=dev` builds.
- **`ResolveLLM`**: `llmProvider`, `autoProvider`, `LLMConfig.resolveAnthropic`, `resolveOpenAI`,
  `openAIBaseURL`. The new test pins each error with the partial config returned next to it.
- **`CopyTo`**: `copyAll` and `copyCounted` (plain functions). The result returned with an error
  still lists the tables written before it; the test pins that and both refusal texts.
- **`queryAll` (`07c393e`)**: `internal/store` was exactly at its code-LOC limit (2 285), and each
  split adds signatures. `ListUsers`, `ListAPITokens`, `ListIdentities`, `Stations` and
  `ScheduleOwners` repeated the same query/Next/Scan/append loop; one generic helper holds it with
  the same results (nil without rows, nil and the error on a failed Scan). −36 code lines, which
  paid for both store splits; the package ends 22 lines under where it started.
- **`ReplaceSpotifyAccounts`**: `checkSpotifyAccounts` and `dropSpotifyAccountsBut` (which reads the
  ids with `queryAll`, so the rows are closed before the deletes as before). `189c795` made the
  latter a function: as a method it was the 84th of `store.Conn` (gate 83).
- **`handleSave`**: `saveWrites`, `staleKeys`, `API.write`. The new test pins the order of the
  writes, the response and the log line of a save, a key typed again when its address changes, and
  a failing write.
- **`candidate`**: `parseChange`, `dropSavedKeys`. The new test pins every refusal text.

Skipped on purpose:

- **`agent.New` (28)**: `internal/agent` is over its code-LOC limit (2 029 > 1 994), and splitting
  `New` (the instruction provider and the weather tool out) adds about 8 lines to it. It is the
  next one once the HA tools leave the package.
- **`audio/mixer.(*Mixer).Mix` (35)**: on the audio tick; needs a measurement on a speaker.

### Interfaces

Interfaces with 6+ methods: 5 (target ≤ 5, met). Largest: 12 (target ≤ 10, **not met, on
purpose**). Each of the five was checked for a consumer that uses a subset (ISP); none has one
where a split would lower the count:

| Interface | Methods | Consumer | Why it stays |
|---|--:|---|---|
| `station/audioclient.Handler` | 12 | `audioclient.Client` (`Run`, `dispatch`), one implementer (`cmd/cheshired.audioEvents`) | The only consumer calls every method: one per `FromAudio` oneof variant plus `Connected`. Splitting it into a struct of ports would move the switch's targets around without any consumer needing less |
| `cmd/cheshired.audioLink` | 10 | `daemon` | The daemon calls all ten (commands, buttons, ringing, offline, update flow); the narrow users already declare their own ports (`audiodRestarts`: `Disconnects`; the alarm controller: `alarm.Output`, 3 methods) |
| `auth.Users` (7), `auth.Sessions` (6) | | `auth.Service` | Aggregate ports of plan step 14, each used whole by the login service |
| `hub/music.WebAPI` | 7 | `music.Spotify` and `music.Accounts` | `Accounts` calls only `Me`, `Spotify` the other six, but `Accounts` stores the handle and hands it to `Spotify`, so the stored type must be the union: a split would be an embedding with the same method count |

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `bce33ed` and on `189c795`.

| Metric | before | after |
|---|--:|--:|
| Production functions with cognitive complexity > 15 | 85 | **79** |
| Worst production function under `internal/` | 36 (`apply`, `ResolveLLM`) | **35** (`mixer.Mix`) |
| Interfaces / with 6+ methods / largest | 109 / 5 / 12 | 109 / 5 / 12 |
| `internal/store` code LOC / coverage / cognit max / funcs > 15 (with subpackages) | 2 285 / 78.5 / 34 / 10 | **2 263** / **80.6** / 25 / 8 |
| `internal/providers` code LOC / coverage / cognit max / funcs > 15 | 941 / 88.1 / 36 / 5 | 986 / **90.5** / 17 / 2 |
| `internal/station/state` code LOC / coverage / cognit max | 186 / 61.5 / 36 | 196 / **94.7** / 3 |
| `store.Conn` methods | 83 | 83 |
| Code LOC, whole module | 53 075 | 53 108 |
| Layer violations, dupl groups | 0, 3 | 0, 3 |

### Gate

Tightened: functions over cognitive 15: 85 → 79; `max_func_cognit_internal` 36 → 35;
`internal/store` code LOC 2 285 → 2 263, coverage floor 75.0 → 80.0. New coverage floors:
`internal/providers` 90.0, `internal/station/state` 94.0. `max_interface_methods` stays 12.

**`make archmetrics` still fails on one number: `internal/agent: code LOC 2029 > 1994`**, untouched
by this part (no line of `internal/agent` changed).

### What is left

- `internal/agent` code LOC, as in the previous part: moving `homecontrol.go` and `alias.go` (HA
  tools, used only by `cmd/cheshire-hub`) or `tavily.go` out of the package; after that, `agent.New`.
- Next functions over 15 by score: `audio/models.(*scanner).walk` 28, `station/session.(*Client).runOnce`
  27, `mcpclient.(*Manager).Apply` 27, `cmd/cheshire-hub` `storeCopy` 26, `store/admin.(*Handler).save` 26.
- `cmd/cheshire-hub` `TestWireToolsEndToEnd` failed twice in about a dozen full `go test -race ./...`
  runs of this part (the same `model was not offered transport` race as noted in part 2) and passed
  on the rerun and 10 times in a row with `-count=10`.

## Phase D, part 4: `internal/agent` under its limit, the gate green (2026-12-05)

`make archmetrics` was red on one number, `internal/agent: code LOC 2029 > 1994`. No threshold was
raised; the code moved instead. Commits on `ws/refactor` after `8b7b38d`:

| Commit | Step |
|---|---|
| `bfba2dc` | `home_control` and `device_alias` (`homecontrol.go`, `alias.go`) leave `internal/agent` for the new package `internal/agent/hometools` (layer agent, next to `stationtools`; `rules.json` and the depguard `agent` rule list it). Only `cmd/cheshire-hub` registers them (the Alice skill has HA only as Assist's MCP server) and nothing in the agent used them. Same tool names, descriptions, schemas and results; the types are `hometools.Control` (was `agent.HomeControl`) and `hometools.AliasCommander`. The end-to-end test through the agent (`TestHomeControlThroughTheAgent`) stays in `internal/agent` |
| `9496735` | Duplication: Tavily's `truncate` was a copy of `truncateRunes`; `homeTools` (the Alice skill's HA toolset filter) repeated `HomeTool` and now calls it |
| `945a628` | Characterisation test `TestSystemPromptParts`: the parts of the turn's system prompt and their order (base prompt of the room, person with the memory tool only when registered, done sound, ring colours, device snapshot) and the built-in prompt in the weather's city; passes on the old `New` |
| `ea72300` | `agent.New` split: `instructionOf`, `memoryToolOf`, `withWeather`, `instructionProvider` with `devicesOf`, `newAgent`. Cognitive complexity 28 → 5 (largest part 4) |
| `1df93f3` | `hometools.(*AliasCommander).run` 16 → 7: the list edit is the function `nextAliases` |
| `dfc4378` | `agent.anyString` (the child-mode argument walk) 18 → 10: the security kinds are the function `securityKind`, the list case `slices.ContainsFunc` |

Considered and left: `agent.HomeLocation` and `cmd/cheshire-mcp`'s `build` both parse
`HOME_TIMEZONE`, but a shared `settings` reader would either change the error texts (the readers of
`settings` name the key and value) or break that convention; the two stay.

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `8b7b38d` and on `dfc4378`.

| Metric | before | after |
|---|--:|--:|
| `internal/agent` code LOC / files / exported | 2 029 / 25 / 30 | **1 783** / 23 / 26 |
| `internal/agent` Ce / Ca / coverage | 10 / 3 / 91.5 | 10 / 3 / **91.8** |
| `internal/agent` cognit max / funcs > 15 | 28 / 3 | **14** / **0** |
| `internal/agent/hometools` (new) code LOC / Ce / coverage / cognit max | — | 259 / 1 / 90.7 / 15 |
| Production functions with cognitive complexity > 15 | 79 | **76** |
| Interfaces / with 6+ methods / largest | 109 / 5 / 12 | 109 / 5 / 12 |
| `internal/hub` code LOC / Ce | 4 735 / 16 | 4 735 / 16 |
| Packages / code LOC, whole module | 102 / 53 108 | 103 / 53 122 |
| Layer violations, dupl groups | 0, 3 | 0, 3 |

### Gate

**`make archmetrics` passes.** Tightened: `internal/agent` code LOC 1 994 → 1 783, coverage floor
90.0 → 91.5; functions over cognitive 15: 79 → 76. New: `max_ce` for `internal/agent/hometools` 1,
coverage floor 90.5. The commands of `.github/workflows/architecture.yml` (golangci-lint v2.15.0 and
`SKIP_AST_METRICS=1 make archmetrics` on a fresh full clone) were run in a `golang:1.27`
linux/amd64 container.

### What is left

- Largest interface 12 > 10 (target), kept on purpose: `station/audioclient.Handler`, see part 3.
- Next functions over 15 by score: `audio/mixer.(*Mixer).Mix` 35 (needs a measurement on a
  speaker), `audio/models.(*scanner).walk` 28, `station/session.(*Client).runOnce` 27,
  `mcpclient.(*Manager).Apply` 27, `cmd/cheshire-hub` `storeCopy` 26, `store/admin.(*Handler).save` 26.

## Review fixes after phase D, part 4 (2026-12-06)

An architecture review of phases C (part 2) and D (parts 3, 4) found the `Hub` targets met only
nominally (the embedded core), gate holes, a test-only construction path, the largest interface
above its target, and small leftovers. Pure refactoring: no change to the wire, the UI JSON
(`TestUIGolden` unchanged), settings or behaviour. Commits on `ws/refactor` after `55ecd29`:

| Finding | Verdict | Commit |
|---|---|---|
| `Hub` embeds `*core`: fields/LCOM targets met only on paper | Confirmed | `f770cbd`: `Hub` holds `c *core` by name. The session table, HA face and device snapshot are reached through `c`; schedules, quiet, speech out, people, registry, log and metrics are `Hub`'s own fields taken from the core in `New` (all set once in `newCore`); music, updates and the start time left the core (only the turn and the UI port used them). The session loop's view updates (`touch`, `setStationState`, `setVolume`, `recordTelemetry`, `rememberLastTurn`) are core methods; `noPrintPhrase`, `ultrasoundAt` and `ListStations` read through `core.telemetryOf` / `core.lastTurnOf`. `Hub.Link` and `Hub.StartMQTT` forward to the core, so main is unchanged |
| No gate entry for `core`; fat interfaces, struct fields, `cmd/cheshire-hub`, `hub/music`, coverage of `hamqtt` and `music` ungated | Confirmed | this commit: archscan reads `max_fat_interfaces` and `max_struct_fields`; see Gate |
| `newCoreOf`: a second construction path only tests used | Confirmed | `f770cbd`: `New` panics without `Deps.Router`; `newTestHubWith` builds the router first, as main does; `Deps` says which fields `New` itself reads |
| `audioclient.Handler` 12 methods > 10 | Confirmed | `ee4640d`: `Run` takes `Handlers{Link: Lifecycle (2), Turn: TurnEvents (7), Diag: Diagnostics (3)}`; same switch, same calls in the same goroutine; `make device VERSION=dev` builds |
| Store adapters at level 3 with 7/11/11 transitive deps (plan: level 2, < 10) | Confirmed, not fixed | needs `internal/store` to stop importing `auth` (see What is left) |
| Quiet wiring: `hub.QuietHost` copy of `quiet.Host`, `DNDSwitch.Start` only for `StartDNDSchedule`, nil `Deps.Quiet` panics without a name, redundant nil check | Confirmed | `78bc111`: main keeps the `*quiet.Quiet` it builds and starts the schedule; `DNDSwitch` loses `Start` (4 methods), `core.StartDNDSchedule` goes; `hub.QuietHost` is the core's adapter struct (the hub cannot name `quiet.Host` without importing `quiet`), so the interface clone is gone (dupl t50 no longer pairs `deps.go` with `quiet.go`); a nil `Deps.Quiet` panics with its name |
| Mirror records in `rings.go` | Confirmed | `3840aad` (previous run): the rings hold `uiapi.HistoryPoint` / `uiapi.LogLine`, size `uiapi.LogsKeep`; `speechout.SelfTest` stays a mirror on purpose (speechout must not import uiapi) |
| `attrString` dead | Confirmed | `1beba3e` (previous run), with `unused` enabled in `.golangci.yml` |
| `weatherroute.Asks` exported for one hub test | Confirmed | `47789f6` (previous run) |
| `speechout` carries the turn's STT | Confirmed | `d6d8c9f`: `Out.Transcribe` and `Out.STTProvider` go; `Hub.stt` (`Deps.STT`) transcribes the turn and names the provider; speechout keeps STT for its TTS → STT self-test only. The self-test stays in speechout: it is a round trip over speechout's phrase cache, and the LLM check is a function main passes in, so a separate package would add an edge and gain none |
| `TestWireToolsEndToEnd` flake | Confirmed | `ea51de6` (previous run): waits for every expected MCP tool by name; the commit gate script has no rerun |
| progress.md accuracy; `main()` cognitive 25 | Confirmed | correction note under Phase C part 2's metrics; total coverage below; `cd20061`: `buildHub` (build.go) and `hubMux` out of `main`, 26 → 14; old and new binaries started on an empty data dir log the same lines |

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `3840aad` (with the quiet change of `78bc111` in
the tree) and on `cd20061`; the original baseline of this round is `ab9a4f3`.

| Metric | `ab9a4f3` | before | after | plan target |
|---|--:|--:|--:|--:|
| `internal/hub` code LOC / Ce | 6 499 / 23 | 4 669 / 16 | 4 690 / 16 | ≤ 6 000 / ≤ 16 |
| `internal/hub` coverage | 87.0 | 88.1 | **89.0** | |
| `Hub` fields / methods / LCOM-HS | 28 / 80 / 0.96 | 7 / 52 / 0.85 (nominal: + embedded core) | **18** / **49** / 0.93 | ≤ 22 / ≤ 80 / ≤ 0.85 |
| `core` fields / methods / LCOM-HS | — | 19 / 30 / 0.95 | 16 / 37 / 0.93 | |
| `internal/agent` code LOC | 2 029 | 1 783 | 1 783 | |
| Interfaces / with 6+ methods / largest | 94 / 7 / 12 | 108 / 5 / 12 | 110 / **5** / **10** | — / ≤ 5 / ≤ 10 |
| Production functions with cognitive complexity > 15 | 99 | 76 | **75** | ≤ 85 |
| `cmd/cheshire-hub` code LOC / Ce / coverage / cognit max | 1 368 / 30 / 52.3 / — | 1 516 / 37 / 53.6 / 26 (`main`) | 1 554 / 37 / 53.3 / 26 (`storeCopy`; `main` 14) | |
| `internal/hub/speechout` code LOC / coverage | — | 754 / 90.9 | 749 / 91.1 | |
| Total statement coverage, `./cmd/... ./internal/...` | | | **80.9 %** | ≥ 80 % after phase D |
| Packages / code LOC, whole module | 97 / 52 572 | 103 / 53 075 | 103 / 53 139 | |
| Layer violations, dupl groups | 0, 3 | 0, 3 | 0, 3 | |

`Hub` now counts what it really holds: 18 fields (≤ 22, met), 49 methods (≤ 80, met). LCOM-HS 0.93
misses ≤ 0.85: the turn's 37 methods share `agent`, `stt`, `turns`, `weather`, `out`, `sched`,
`quiet` and `music`, the session loop (`Connect`, `handshake`, `keepWelcome`, `disconnected`,
`enrollmentStatus`) touches `loop`, `reg` and `upd`, and seven entry points only the cross-cutting
fields (`c`, `cfg`, `enroll`, `log`, `metrics`, `people`); the next seam is the turn itself (a `turn` type over `agent`,
`turns`, `weather`, `stt`, `out`) apart from the session loop.

### Gate

**`make archmetrics` passes.** archscan reads two new keys: `max_fat_interfaces` (5) and
`max_struct_fields` (`internal/hub.Hub` 18, `internal/hub.core` 16; the review proposed 7 for `Hub`,
the nominal number). Tightened: functions over cognitive 15: 76 → 75; `max_interface_methods` 12 → 10;
`internal/hub` code LOC 4 735 → 4 690, coverage floor 88.0 → 88.5; `Hub` methods 52 → 49;
`speechout` coverage floor 90.5 → 91.0. New: `internal/hub.core` methods 37 (30 before the view
updates moved in from `Hub`); code LOC and Ce for `cmd/cheshire-hub` (1 554 / 37) and
`internal/hub/music` (2 477 / 7); coverage floors `hamqtt` 74.5, `music` 67.0.

### What is left

- `Hub` LCOM-HS 0.93 > 0.85: the turn apart from the session loop (above).
- Store adapters at level 3 with 7/11/11 transitive dependencies (plan: level 2, < 10): only if
  `internal/store` stops importing `auth` (which imports `httpjson` and `settings`).
- Next functions over 15 by score: `audio/mixer.(*Mixer).Mix` 35 (needs a measurement on a speaker),
  `audio/models.(*scanner).walk` 28, `station/session.(*Client).runOnce` 27,
  `mcpclient.(*Manager).Apply` 27, `cmd/cheshire-hub` `storeCopy` 26, `store/admin.(*Handler).save` 26.

## The last two plan targets: Hub and core cohesion, store adapters at level 2 (2026-12-06)

The review fixes left two targets of the plan missed: LCOM-HS of `internal/hub.Hub` and
`internal/hub.core` (0.93 each, plan ≤ 0.85) and the store adapters at level 3 with 7/11/11
transitive dependencies (plan: level 2, < 10). Pure refactoring: no change to the wire, the UI
JSON (`TestUIGolden` unchanged), settings, firmware or behaviour. Commits on `ws/next` after
`957430b`:

| Commit | Step |
|---|---|
| `9d4a521` | `rutext.Seconds` and `rutext.Minutes`: the stopwatch phrase and "alarm snoozed for N minutes" (Russian number words with case) leave `internal/hub` (`ruDuration`, `femNoun`). Same code and output; room under the hub's code-LOC limit for the split below |
| `05332a9` | `people.Owners.Prune` takes the timer ids instead of `[]*stationv1.TimerInfo`: the domain package stops importing the wire protocol (`internal/people` Ce 2 → 1) |
| `089bfdd` | The account records (`Account`, `Role`, `Session`, `APIToken`, `Identity`, `PersonRef`, `ErrNotFound`) move to the new kernel package `internal/accounts`, which imports nothing. `auth` keeps its ports and names the records by aliases (no consumer changes; `Account.User` and `Role.covers` become functions of `auth`). `internal/store` imports `accounts` instead of `auth`, so the login service and `httpjson` leave the store's dependencies; the check that the store implements `auth`'s ports stays where they are wired (`cmd/cheshire-hub` `authBackend`, `auth`'s tests). depguard rule `hass-store` denies `internal/auth` for the store; the gate reads `max_level` and `max_transitive_deps` |
| `d40e285` | Three helpers to the packages that own their data: `people.Backends.OrFiles` (was `hub.peopleBackends`), `uiapi.Station.SetReport` (was `telemetryRow`), and the rings hold `uiapi.Ringing` (`RingingTimer` was a field-for-field mirror; `ringingView` copied one into the other) |
| `f5fbe3c` | The split below; the gate reads `max_struct_lcom_hs` |

### Hub and core

Both had LCOM4 1–2 but LCOM-HS 0.93: each held several responsibilities that share no state, so
each field was used by a few methods only. The seams:

- **`core` is the session layer**: registry, live sessions, what the UI knows of them, the HA
  face and the stations' HA device ids (`mu`, `sessions`, `views`, `ha`, `haDev`). The UI's
  overview row and telemetry history, which `uiPort` read by taking `core.mu` itself, are core
  methods now (`viewRow`, `history`). `detach` takes a `gone` func that runs under the same lock,
  so the order of offline/online in HA is what it was.
- **The station services move next to it, onto `TurnRouter`**, which builds them before the
  agent as before: `announcer` (phrases outside a turn: announce.go, notify.go), schedules,
  quiet, speech out, people, the HA snapshot, `hubSpans` (the tracer tests swap) and `homeClock`
  (the home time zone). The intercom's place matching is functions over the registry.
- **`turnRunner` is the turn** (STT, routes without the model, agent, answer, journal; 18
  methods), **`voices`** the speaker (identification, enrolment, child mode, the person in the
  agent request; 18), **`answers`** the spoken answer both use.
- **`Hub` is the station server**: `Connect`, `handshake`, `keepWelcome`, `disconnected`, and what
  main starts (`StartMQTT` now builds the HA command adapter itself, `StartHADevices`,
  `UpdateSessions`, `Link`, `StartSelfTest`, `UI`). Each session loop gets `connParts` (the hub
  parts it works with) instead of `*Hub`; the station log ring is the Hub's. `uiPort` holds its
  collaborators, built by `UI()`.

Not done on purpose: grouping the services into one struct for `Hub` to hold. That would lower
the field count without changing who uses what, the same nominal improvement the review found
in the embedded core.

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `957430b` and on `f5fbe3c`.

| Metric | before | after | plan target |
|---|--:|--:|--:|
| `Hub` fields / methods / LCOM-HS | 18 / 49 / 0.93 | **15** / **11** / **0.81** | ≤ 22 / ≤ 80 / ≤ 0.85 |
| `core` fields / methods / LCOM-HS | 16 / 37 / 0.93 | **8** / **23** / **0.79** | — / — / ≤ 0.85 |
| New structs: fields / methods / LCOM-HS | — | `turnRunner` 16 / 18 / 0.91, `voices` 9 / 18 / 0.84, `announcer` 6 / 8 / 0.93 | |
| `TurnRouter`, `uiPort`: fields / methods / LCOM-HS | 1 / 22 / 0.24; 1 / 21 / 0.00 | 11 / 22 / 0.94; 13 / 20 / 0.91 | |
| `internal/hub` code LOC / Ce / coverage | 4 690 / 16 / 89.0 | **4 681** / 16 / **89.5** | ≤ 6 000 / ≤ 16 |
| `store/admin`, `store/hubstate`, `store/legacy`: level / transitive deps | 3 / 7, 3 / 11, 3 / 11 | **2 / 8**, **2 / 9**, **2 / 9** | 2 / < 10 |
| `internal/store` level / Ce / transitive deps | 2 / 4 / 5 | **1** / 4 / **4** | |
| `internal/people` Ce / transitive deps | 2 / 2 | **1** / **1** | |
| `internal/accounts` (new) code LOC / Ce / coverage | — | 56 / 0 / 100 | |
| Production functions with cognitive complexity > 15 | 75 | 75 | ≤ 85 |
| Interfaces / with 6+ methods / largest | 110 / 5 / 10 | 110 / 5 / 10 | — / ≤ 5 / ≤ 10 |
| Total statement coverage, `./cmd/... ./internal/...` | 80.9 % | **81.0 %** | ≥ 80 % |
| Packages / code LOC, whole module | 103 / 53 139 | 104 / 53 223 | |
| Layer violations, dupl groups | 0, 3 | 0, 3 | |

`TurnRouter` and `uiPort` show what used to hide behind one pointer each (`c *core`, `h *Hub`):
both are mediators that hand each request to one service, so their LCOM-HS is high by nature;
they are not gated. `turnRunner` and `announcer` are similar on a smaller scale.

### Gate

**`make archmetrics` passes.** archscan reads three new keys: `max_struct_lcom_hs`
(`internal/hub.Hub` 0.81, `internal/hub.core` 0.79), `max_level` (`internal/store` 1, the three
adapters 2) and `max_transitive_deps` (`internal/store` 4, `store/admin` 8, `store/hubstate` and
`store/legacy` 9). Tightened: `internal/hub` code LOC 4 690 → 4 681, coverage floor 88.5 → 89.0;
`Hub` fields 18 → 15, methods 49 → 11; `core` fields 16 → 8, methods 37 → 23; `internal/people`
Ce 2 → 1; `internal/hub/uiapi` coverage floor 76.5 → 77.0. New: `max_ce` for `internal/store` 4
and `internal/accounts` 0, coverage floor `internal/accounts` 100.

### What is left

- Every target in the table "Targets after each phase" of plan.md is met (`cmd/cheshire-mcp`
  links 262 packages, none of ADK, genai or Anthropic).
- Next functions over 15 by score: `audio/mixer.(*Mixer).Mix` 35 (needs a measurement on a
  speaker), `audio/models.(*scanner).walk` 28, `station/session.(*Client).runOnce` 27,
  `mcpclient.(*Manager).Apply` 27, `cmd/cheshire-hub` `storeCopy` 26, `store/admin.(*Handler).save` 26.
- `internal/hub` Ce 16, as in phase C part 2: `speech` and `audio/vad` would need contrived ports.
- `normPhrase` (hub) and `rutext.Words` differ in one detail (an upper-case «Ё» stays «ё» in
  `normPhrase`); unifying them is a behaviour change, so it was left.

## The old auth retired: OIDC-only login, Spotify on the public URL, no alice-agent (2026-12-06)

Three decisions of the owner about what was left of the old auth and the Yandex skill. Unlike
the plan's steps these change behaviour on purpose; everything else (wire, UI JSON other than the
new `password_login` field, station firmware) is unchanged. Commits on `ws/next` after `6640708`:

| Commit | Step |
|---|---|
| `74cb8bc` | **OIDC is the only login when it is configured.** `auth/login`, `auth/setup`, `auth/password` and a password in `users/save` answer 403, no setup token is made or logged, `CHESHIRE_ADMIN_USER`/`CHESHIRE_ADMIN_PASSWORD` are ignored with a WARN, and password sessions opened before OIDC no longer pass. The first admin is the first user who signs in with `OIDC_ADMIN_ROLE`. `GET /ui/api/auth/me` and `GET /ui/api/users` carry `password_login`; the login page shows only the provider button, the profile and user pages hide the password fields. Break-glass: `CHESHIRE_PASSWORD_LOGIN=true` (bootstrap, env only, group `auth`), with a WARN at every start; `cheshire-hub user passwd` works in every mode. Without OIDC nothing changes. The login settings are read by `auth.ConfigFrom` (as `hass.ConfigFrom`), which takes `oidcFrom` out of main and makes the room the feature needed under the `cmd/cheshire-hub` LOC limit; `Bootstrap` is split so it stays under cognitive 15 |
| `77e253e` | **Spotify's callback is `CHESHIRE_PUBLIC_URL` + `/spotify/callback`.** `SPOTIFY_AUTH_HOST` leaves the catalog; when it is still set (env or database) the hub logs once that it is ignored (`settings.Retired`, a list of removed keys). `golang.org/x/oauth2` (libraries.md ADOPT #1) builds the authorize URL, exchanges the code and refreshes the token (`spotify.OAuthConfig`, Basic auth, the 60 s margin kept with `ReuseTokenSourceWithExpiry`, the Bearer header from `oauth2.Transport`). A rotated `refresh_token` in a refresh response was dropped (audit bug); now `music.Accounts` stores it in the account and keeps the cached client, and a late rotation never overwrites a relink. `cmd/spotify-auth` is deleted. `/spotify/login`'s admin guard is `auth.Service.Admin` passed to `newSpotify` instead of a package variable, and `stateSource`'s two snapshots share a helper |
| `c5e9dc8` | **`cmd/alice-agent` is deleted** (the Yandex Dialogs webhook is retired), with what only it used: `agent.Agent.Ask`, `agent.ConfigFromEnv`, the in-process HA toolset of `agent.ConfigFrom` (`homeToolsets`, `optional`, `WithoutHomeToolsets`), the in-process `get_weather` (`agent.Config.Weather`, `withWeather`, `weatherTool`), `hass.Client.Active` and `hass.Client.Command`; `agent.HomeLocation` and `agent.ErrEnv` become unexported. main sets the weather instance's home zone where it builds it and names `WEATHER_CITY` in the prompt directly. Makefile, README, design.md, plan.md, architecture.md, providers.md, boundaries.md and the agent proto's comments (generated code regenerated, comments only) follow |

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `6640708` and on `c5e9dc8`.

| Metric | before | after |
|---|--:|--:|
| `cmd/cheshire-hub` code LOC / coverage | 1 554 / 53.3 % | **1 510** / 52.5 % |
| `internal/agent` code LOC / Ce | 1 783 / 10 | **1 683** / **9** |
| `internal/auth` code LOC / Ce / coverage | 1 413 / 2 / 78.0 % | 1 513 / 3 (`settings`) / **79.9 %** |
| `internal/spotify` code LOC / coverage | 496 / 78.7 % | **473** / **80.8 %** |
| `internal/hub/music` code LOC / coverage | 2 477 / 67.5 % | **2 473** / **67.7 %** |
| `internal/hass` code LOC / coverage | 846 / 81.5 % | **811** / 80.5 % |
| `cmd/alice-agent`, `cmd/spotify-auth` code LOC | 509, 125 | removed |
| Interfaces (with 6+ methods) | 110 (5) | **108** (5) |
| Production functions with cognitive complexity > 15 | 75 | 75 |
| Total statement coverage, `./cmd/... ./internal/...` | 81.0 % | **81.3 %** |
| Packages / code LOC, whole module | 104 / 53 223 | **102** / **52 500** |
| Layer violations, dupl groups | 0, 3 | 0, 3 |

`internal/auth` grows by the login configuration that moved out of main (`config.go`) and the
break-glass paths; `cmd/cheshire-hub` loses more than that.

### Gate

**`make archmetrics` passes.** Tightened: `cmd/cheshire-hub` code LOC 1 554 → 1 510,
`internal/agent` 1 783 → 1 683 and Ce 10 → 9, `internal/hub/music` code LOC 2 477 → 2 473 and
coverage floor 67.0 → 67.5. New coverage floors: `internal/auth` 79.5, `internal/spotify` 80.5.
Nothing loosened.

### Deployment

- The Spotify app needs the redirect URI `<CHESHIRE_PUBLIC_URL>/spotify/callback` (Developer
  Dashboard → the app → Settings → Redirect URIs) before the next link; existing linked accounts
  keep working without it. `SPOTIFY_AUTH_HOST` can be removed from the deployment and the
  database (until then: one WARN at start).
- With OIDC configured, password accounts stop working at the UI; their sessions end at the first
  request. Break-glass: `CHESHIRE_PASSWORD_LOGIN=true` plus `cheshire-hub user passwd`.
- An `alice-agent` image or Deployment, if any is still running, is no longer built from this
  repository.

### What is left

- `docs/architecture-review/libraries.md` lives on its own branch; its ADOPT #1 is done here.
- `ALICE_CONVERSATION_IDLE` and `ALICE_MAX_SEARCHES` keep their names (hub settings in
  deployments); a rename would need an alias in the catalog.
- The settings page still lists `CHESHIRE_ADMIN_USER`/`CHESHIRE_ADMIN_PASSWORD` under OIDC (they
  are read-only bootstrap keys there); hiding them when they cannot apply is a UI nicety.

## Station pairing from the UI (2026-12-06)

Stations are added from the web UI instead of tokens typed into their identity files. A station
without a token the hub accepts asks to be paired, shows a six-digit code on its clock (the hub's
voice says it), and gets a random per-station token over its stream once an admin approves the
code; the hub keeps only the token's hash. Existing stations with their tokens and old firmware
are unchanged. Design: `docs/architecture.md` §4.8; operator's view: `docs/operations.md`,
"Station pairing". Commits on `ws/next` after `609d27c`:

| Commit | Step |
|---|---|
| `7e28dad` | `fsx.WriteFileAtomic` fsyncs the file and the parent directory (libraries.md ADOPT #2); `station/timers` (alarms) and `station/update` (the `.pending` boot counter) use it instead of their own tmp + rename |
| `2de3367` | Proto, additive: `Hello.pairing`, `Hello.model`, `Downlink.pairing` (`PairingCode`: code, `valid_for`, spoken PCM), `Downlink.token` (`StationToken`); `buf breaking` against `main` passes |
| `3f0cc22` | `rutext.CollapseRepeats` (the whisper loop cleanup) leaves `internal/hub`: room for the hand-off below |
| `207b466` | `stations.Pairings` (requests, codes, limits; memory only), `Registry.RevokeStationToken` (empty hash), `Registry.Pair` |
| `54a4161` | The hub hands a station that asks for pairing to `Deps.Pairing` (`internal/hub/pairing.Server`); the admin API gains `pending`, `token`, `/stations/pair`, `/stations/revoke`, and `/stations/rotate` pushes the token to a live station (`pairing.Sessions`, `StationLink.Pairing`). `Hub.reg` (a copy of `core.reg`) goes; main keeps the hubstate adapter and stops importing `internal/people` |
| `0480ed8` | The pairing stream repeats the code every 30 s (the station drops a silent stream after 100 s); `Serve` and its wait split |
| `d4c2d06` | Station: `session.Config.Pairing`, the token kept by the client, `runOnce` split into dial/watch/handshake/serve/dispatch/pair (cognitive 27 → under 15); `cheshired` shows and says the code, the action button repeats it, the token goes to `internal/station/identity` (fsx); the token file defaults to `/data/cheshire/identity/token` and wins over `-token` |
| `3f24be4` | Web: «Ожидают привязки» with the approval form, revoke, the rotation result; `internal/hub/ui/dist` rebuilt |
| `b3e0383` | The station's address for the list and the per-address limit follows `CHESHIRE_TRUSTED_PROXIES` (`auth.ClientAddr`, the login limit's rule) instead of the leftmost `X-Forwarded-For` |

### Room under the gate

The feature added code to the two packages at their limits and was paid for by refactoring:
`internal/hub` got the hand-off (a port, one field, one `if`) and lost `collapseRepeats` to
`rutext` (−22 lines) and `Hub.reg` (the field the pairing port took); `cmd/cheshire-hub` got the
two wiring lines and lost the `people`/`spotify` views of the hubstate adapter in its `state`
(and with them the import of `internal/people`, which kept main's Ce at 37 with the new
`internal/hub/pairing`).

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `609d27c` and on `b3e0383`.

| Metric | before | after |
|---|--:|--:|
| `internal/hub` code LOC / Ce / coverage | 4 681 / 16 / 89.5 % | **4 661** / 16 / 89.5 % |
| `Hub` fields / methods / LCOM-HS | 15 / 11 / 0.81 | 15 / 11 / 0.81 |
| `cmd/cheshire-hub` code LOC / Ce | 1 510 / 37 | **1 509** / 37 |
| `internal/hub/pairing` (new) code LOC / Ce / coverage | — | 176 / 4 / 96.4 % |
| `internal/stations` code LOC / Ce / coverage | 258 / 0 / 89.6 % | 462 / 0 / **93.8 %** |
| `internal/station/session` code LOC / coverage / max cognitive | 322 / 82.4 % / 27 | 411 / 82.2 % / **15** |
| `internal/station/identity` (new) code LOC / coverage | — | 24 / 100 % |
| `internal/store/admin` code LOC / transitive deps | 506 / 8 | 576 / 8 |
| Production functions with cognitive complexity > 15 | 75 | **74** |
| Interfaces (with 6+ methods) | 108 (5) | 112 (5) |
| Total statement coverage, `./cmd/... ./internal/...` | 81.3 % | **81.5 %** |
| Packages / code LOC, whole module | 102 / 52 500 | 104 / 53 188 |
| Layer violations, dupl groups | 0, 3 | 0, 3 |

### Gate

**`make archmetrics` passes.** Tightened: functions over cognitive 15 75 → 74; `internal/hub`
code LOC 4 681 → 4 661; `cmd/cheshire-hub` 1 510 → 1 509; `internal/stations` coverage floor
89.0 → 93.0. New: `max_ce` for `internal/hub/pairing` (4) and `internal/station/identity` (1);
coverage floors `internal/hub/pairing` 95.5, `internal/station/identity` 100, `internal/station/session`
81.5, `internal/fsx` 83.5. Nothing loosened.

### Deployment

- Hub and station firmware both need the new build for pairing; either alone is harmless: an old
  hub refuses a new station without a token exactly as before, and a new hub treats old stations
  exactly as before.
- Pairing needs the station registry in the database: with `CHESHIRE_STATIONS` set it is refused.
- Behind a proxy, `CHESHIRE_TRUSTED_PROXIES` (already used by the login limit) decides whether the
  pairing list shows the station's address or the proxy's.
- Speakers keep their token files; new firmware reads `/data/cheshire/identity/token` by default
  (the path `S98cheshire` passes), so no change to `cheshired.env`, `S98cheshire` or `launch.json`.

### What is left

- A rejected request has no "dismiss" button: the station comes back with a new code after its
  limits. A block list would be the next step if a stranger ever appears there.
- Old-firmware stations cannot be paired; rotating their token still shows it once.
- The station does not light a "pairing" LED scene; the Mini relies on the hub's voice.

## Libraries and the audit fixes (2026-12-06)

What [libraries.md](libraries.md) recommended and the owner accepted: ADOPT #2 and #3, the bugs the
audit found on the way, the duplicate merges of its §5, and three CONSIDER items (`testing/synctest`,
one golden helper, tygo). Its "Status" section lists each item. Characterisation tests went in
first wherever behaviour had to stay: the IPC frame format, the preroll window, polling, the MCP
cache and the turns list (the web ones pass against both the old and the new implementation).

### Commits (`8a8f31f` → `c8e518f`, plus the docs commit)

| Commit | What |
|---|---|
| `1e76a2c` | libraries.md onto this branch (it was only on the review's detached worktree) |
| `357f0b3`, `48fe18a` | IPC: characterisation tests, then framing through `protodelim` (read 2 → 1 allocation per 2 KB frame, write 1 → 0, one `Write` per frame); `unix.Reboot` |
| `63b52fd` | `logforward.Tee` qualifies keys with their slog groups |
| `05fe12e` | `internal/pcmle` (shared layer): the little-endian sample helpers once; `SynthSession.Speak` delivers S16LE bytes, the hub's chimes are rendered straight into S16LE |
| `c62a0a1` | `output`: a per-stream half-band interpolator replaces the 24 → 48 kHz sample repetition |
| `dc8e31d`, `eb5a28a` | audiod: characterisation tests, then the preroll PCM as a ring |
| `9d25d47` | `rutext`: one plural rule |
| `ecebaf6` | events: per-entry cache expiry; weather: the geocode cache keeps 256 cities |
| `6b89790` | `internal/golden`: one snapshot helper and one `-update` flag |
| `ba95a9d`, `9e33b1d` | timers and supervisor tests on `testing/synctest` beside the fakes, then the Clock interfaces removed |
| `ba0b286` | web: ESLint with the hooks rules (`npm run lint`, `make web`, a web CI workflow) |
| `fc5ea1b` | web: one API client for all of `/ui/api` |
| `463bf8e` | web: `ConfirmButton` / `ConfirmPrompt` instead of seven copies; component tests in jsdom |
| `173ad02`, `01fafc4` | web: characterisation tests, then TanStack Query for polling, the MCP cache and the turns head |
| `7403d06` | web: the full recommended react-hooks rule set; "who am I" on the query cache, which a 401 or logout clears |
| `2bac65d` | web: overview, telemetry, history and log types generated by tygo (`make ui-types`) |
| `c8e518f` | `web/go.mod`, so that the Go package npm ships inside `node_modules` stays out of `./...` |

### Behaviour changes to know about

- **Speech on the speaker** (`c62a0a1`): 24 kHz speech, chimes and the pairing code are
  interpolated instead of repeated; output starts 0.67 ms later and ends with the filter's tail.
- **TTS callback** (`05fe12e`): `SynthSession.Speak` hands out bytes; a custom
  `speech.Synthesizer` outside this repository would need the same change.
- **Preroll window of 0 ms** keeps nothing instead of growing without bound (no configuration
  sets 0).
- **UI**: a confirm button closes after the action whether it worked or not; an expired session on
  the MCP or providers pages now brings up the login; the Home Assistant row shows the entity count
  only once the hub has read the inventory; logout and a 401 drop every cached response.

### Metrics

`scripts/archmetrics.sh` (`SKIP_AST_METRICS=1`) on `8a8f31f` and on `c8e518f`.

| Metric | before | after |
|---|--:|--:|
| Packages / code LOC, whole module | 104 / 53 188 | 106 / 53 264 |
| Interfaces (with 6+ methods) | 112 (5) | **109** (5) |
| Production functions with cognitive complexity > 15 | 74 | 74 |
| Total statement coverage, `./cmd/... ./internal/...` | 81.5 % | **81.7 %** |
| `internal/station/ipc` code LOC / coverage | 126 / 75.0 % | **99** / **82.9 %** |
| `internal/station/supervisor` code LOC / coverage | 256 / 81.8 % | **245** / **83.6 %** |
| `internal/station/timers` code LOC / coverage | 348 / 93.0 % | **340** / 93.0 % |
| `internal/audio/rnnt` code LOC / coverage | 993 / 73.9 % | **970** / **75.3 %** |
| `internal/audio/ecapa` code LOC | 445 | **423** |
| `internal/audio/output` code LOC / coverage | 579 / 90.5 % | 651 / **91.8 %** (the interpolator) |
| `internal/hub/speechout` code LOC / Ce / coverage | 749 / 7 / 91.1 % | **743** / 7 / **94.2 %** |
| `internal/pcmle`, `internal/golden` (new) code LOC / coverage | — | 44 / 100 %, 38 / 87.5 % |
| Hand-written TypeScript outside tests (lines) | 8 115 | **7 797** (+361 generated) |
| UI bundle, JS (gzip) | 414.7 KB (123.1 KB) | 447.9 KB (133.0 KB): TanStack Query |
| `cheshired` / `cheshire-audiod` (armv7, `make device`) | 10 354 848 / 8 728 420 B | 10 354 848 / 8 745 880 B |

Layer violations stay at 0, dupl groups at 3. The speaker-side packages that now import `pcmle`
(`rnnt`, `ecapa`, `biotraits`, `output`, `ringtone`, the check commands) each gained one in Ce.

### Gate

**`make archmetrics` passes.** Tightened: coverage floors `internal/audio/rnnt` 73.5 → 75.0,
`internal/hub/speechout` 91.0 → 94.0. New: `max_ce` 0 for `internal/pcmle` and `internal/golden`;
coverage floors `internal/pcmle` 100, `internal/golden` 87.0, `internal/station/ipc` 82.5,
`internal/station/supervisor` 83.5, `internal/station/timers` 92.5, `internal/audio/output` 91.5.
Nothing loosened. Room was made where the merges pushed a package over its Ce limit: instead of
`hub/pairing` and `hub/speechout` importing `pcmle`, the TTS callback delivers bytes.

### Deployment

- No env, settings, manifests, DB schema or migrations change. New hub image and new firmware
  bundle, in either order: the IPC wire format is byte-for-byte the same.
- Firmware: listen to speech, a chime, an alarm ringtone and a pairing code on a Midi and a Mini;
  check `audio: window` (tick_ms, chunks_per_sec) with ASR on, before and after (the preroll ring
  should lower the audio thread's work between turns; the interpolator costs 16 multiplies (32 taps) per
  24 kHz sample on the IPC goroutine, not the audio thread).

### What is left

- tygo covers only the overview family; auth, users, settings, the station registry, Spotify
  accounts, voices, turns, MCP and providers need exported response structs first.
- `useAction` is not a TanStack mutation (it is a busy flag and a toast); not worth the churn.
- libraries.md §5 leftovers: the truncate helper (3 copies in `internal/agent`), the line-splitting
  writer (2), naming the window functions.
- The rutext golden file (`internal/rutext/testdata/golden.jsonl`) lags behind the test literals
  of the last rounds (it only checks the cases it has); regenerating it is a separate review.

## Review of the pairing, auth and libraries rounds (2026-12-06)

A security, behaviour and architecture review of `ws/next` after `11e73d5` found 26 items. Each was
checked against the code; the real ones are fixed with tests, the rest are explained below.
Commits on `ws/next` after `11e73d5`:

| Commit | Step |
|---|---|
| `e94480b` | `internal/hub/endspeech` (the end-of-phrase detector) leaves the hub; `stationServices`, built once by `NewTurnRouter`, is shared by `TurnRouter` (embedded) and `Hub` instead of `hub.New` copying ten router fields; `uiPort` splits into `uiRead` and `uiActions`; no second registry pointer in `uiPort`, `voices`, `haHub`; `hub.ConfigFromEnv` is a test helper |
| `a7218f6` | Pairing hardening (a re-request gets a new code; no pairing while the device id is online; synthesis bound; Hello fields clipped; 1 MiB StationService messages; `RevokedHash` readable by old hubs); the registry page moves to `internal/hub/stationsui`; every token change ends the old session; rotation never goes over the stream; `stations.NewPairings` built by main; `netx.ClientAddr`; non-generic `Sessions` |
| `7d8b544` | With OIDC as the only login, API tokens need an owner with a provider login (WARN at start names the others) |
| `734f5df` | Web: logout drops `["auth","tokens"]`; load-more errors stay at the button; `usePoll` on TanStack's `focusManager` |
| `dc7f442` | `logging.Lines`: one line-splitting writer (music processes, MCP stdio); `store.CopyTables`, `agent.SecurityRequest` deleted |
| `a96f8a2` | Spotify plays without `CHESHIRE_PUBLIC_URL` (only linking answers 409); `SPOTIFY_AUTH_HOST` is the callback fallback while it is empty; a retired key in the database moves into its replacement at start |
| `a2affb7` | `cheshired`: local one-shot PCM in 500 ms frames (the 20 s pairing voice fits the audiod queue) |
| `778d8d2` | depguard: `golden`, `storetest`, `mcptest` only from `_test.go` files |
| `1908aee` | `store`'s voiceprint codec unexported |

### Findings

| # | Finding | Verdict | Commit |
|---|---|---|---|
| 1 | A re-request with a pending device id received the current code | real (high): a new code per request, re-requests counted | `a7218f6` |
| 2 | Unbounded TTS synthesis per pairing stream | real: 2 syntheses at once; re-requests hit the per-address limit before any TTS. Caching per code is moot now that every request has a new code | `a7218f6` |
| 3 | Rotate pushed the new token to whoever held the session; other token changes left the session alive | real: rotate shows the token and drops the session; save with a token, approve, delete drop it too | `a7218f6` |
| 4 | API tokens outlived "password logins stop" under OIDC | real: tokens need an owner with a linked identity; no lifetime cap for OIDC users' tokens (HA needs long-lived ones; disable the user to stop them) | `7d8b544` |
| 5, 13 | A request for an online, token-holding device id looked like a routine re-pair | real: refused while a session is live; `has_token`/`online` in the list, red warning and an extra tick in the UI | `a7218f6` |
| 6 | No read limit on StationService; unauthenticated Hello strings kept and shown | partly: connect's default was already 4 MiB per message; now 1 MiB for StationService and Hello fields clipped to 64 runes | `a7218f6` |
| 7 | `CHESHIRE_TRUSTED_PROXIES` unset behind Envoy: one address bucket for the LAN | deployment: see below; operations.md says it | — |
| 8 | alice-agent's credentials still exist | deployment (outside this repository: HA token, secret store, Yandex webhook): see below | — |
| 9 | `reset()` kept every `"auth"` query | real | `734f5df` |
| 10 | Spotify off entirely without `CHESHIRE_PUBLIC_URL` | real | `a96f8a2` |
| 11 | A revoked row (empty hash) broke a rollback to main | real: `RevokedHash` (64 zeros) loads in old hubs and admits no token | `a7218f6` |
| 12 | A failed load-more error stuck on the Turns page | real | `734f5df` |
| 14 | 20 s of pairing voice overflowed the audiod queue | real (the mixer holds 30 s, the 256-message queue was the limit) | `a2affb7` |
| 15 | TurnRouter, uiPort, turnRunner not gated | real: ceilings added at the new values (TurnRouter back to 1 field, LCOM-HS 0.24) | `e94480b` |
| 16 | TurnRouter as hidden assembly point | real: `stationServices`; `Deps` stays one struct (its comment says which constructor reads what) | `e94480b` |
| 17 | Station routes in the store adapter | real: `internal/hub/stationsui`; store/admin Ce 5 → 4 | `a7218f6` |
| 18 | `hub/pairing` imported `auth` for `ClientAddr` | real: `internal/netx`; pairing transitive deps 9 → 6 | `a7218f6` |
| 19 | Embedding codecs duplicate `pcmle` | real, kept: importing the shared layer raises Ce of `store` (4 → 5) and `people` (1 → 2) against the gate; the store copy is unexported. Whether Ce should leave the shared layer out is a question for the metric | `1908aee` |
| 20 | A retired key in the database could not be removed | real: moved into its replacement and deleted at start | `a96f8a2` |
| 21 | `uiPort` 13 fields, duplicate registry pointer | real: split; `uiRead` still reads schedules and quiet (the station rows show them), so the split follows the uiapi ports, not LCOM4 alone | `e94480b` |
| 22 | Registry and Pairings point at each other | real | `a7218f6` |
| 23 | Generic `Sessions` with `any(l) != nil` | real: a plain type in stationsui; interface-to-interface conversion keeps nil nil | `a7218f6` |
| 24 | Test helpers importable from production | real | `778d8d2` |
| 25 | Dead exported code | real: `music.NewAuth`, `agent.SecurityRequest`, `store.CopyTables` (its test reads `copyTables`), `hub.ConfigFromEnv` → test. `deadcode` in `make archmetrics` not added: it needs an allowlist for the hardware stubs | `e94480b`, `dc7f442`, `a96f8a2` |
| 26 | `usePoll`'s own visibility tracking | real: `focusManager`; `enabled` still waits for a visible tab for the first fetch, which TanStack alone does not do | `734f5df` |

### Behaviour changes to know about

- **Rotate** («Новый токен») always shows the token and ends the station's session; a station with
  pairing then asks for a code on its clock (pair it again). Nothing is pushed over the stream.
- **Any token change** (revoke, rotate, a token typed in, approval, delete) ends the live session.
- **Pairing** is refused for a device id that is online; a second request for a pending device id
  gets a new code (the clock of the first station then shows a new one after it reconnects).
- **API tokens** under OIDC-only work only for users with a linked provider login.
- **Spotify** without `CHESHIRE_PUBLIC_URL`: plays; linking answers 409.
- **Revoked stations** are stored as a hash of zeros (old hubs load it).

### Metrics

`scripts/archmetrics.sh` on `11e73d5` (`SKIP_AST_METRICS=1`) and on `1908aee`.

| Metric | before | after |
|---|--:|--:|
| `internal/hub` code LOC / Ce | 4 661 / 16 | **4 516** / 16 |
| `Hub` fields / methods / LCOM-HS | 15 / 11 / 0.81 | **8** / 11 / **0.80** |
| `TurnRouter` fields / LCOM4 / LCOM-HS | 11 / 8 / 0.94 | **1** / **6** / **0.24** |
| `uiPort` → `uiRead` + `uiActions` fields / methods | 13 / 20 | 11 / 8 + 7 / 12 |
| `internal/hub/endspeech` (new) code LOC / Ce / coverage | — | 163 / 2 / 100 % |
| `internal/hub/stationsui` (new) code LOC / Ce / coverage | — | 189 / 3 / 93.9 % |
| `internal/hub/pairing` code LOC / transitive deps | 174 / 9 | **167** / **6** |
| `internal/store/admin` code LOC / Ce | 576 / 5 | **401** / **4** |
| `internal/auth` coverage | 80.0 % | **81.2 %** |
| `internal/hub/music` code LOC | 2 473 | **2 460** |
| `cmd/cheshire-hub` code LOC / Ce | 1 509 / 37 | **1 508** / 37 |
| Packages / code LOC, whole module | 106 / 53 264 | 108 / 53 382 |
| Functions with cognitive complexity > 15, layer violations, dupl groups | 74, 0, 3 | 74, 0, 3 |
| UI bundle, JS | 447.9 KB | 448.6 KB |
| `cheshired` / `cheshire-audiod` (armv7) | 10 354 848 / 8 745 880 B | 10 354 848 / 8 745 928 B |

### Gate

**`make archmetrics` passes.** Tightened: `internal/hub` code LOC 4 661 → 4 516,
`internal/hub/music` 2 473 → 2 460, `internal/agent` 1 683 → 1 682, `internal/store` 2 263 → 2 262;
`Hub` fields 15 → 8, LCOM-HS 0.81 → 0.80; `internal/store/admin` Ce 5 → 4; coverage floors
`internal/auth` 79.5 → 81.0, `internal/agent` 91.5 → 92.0, `internal/hub/pairing` 95.5 → 96.0,
`internal/stations` 93.0 → 93.5. New: struct ceilings for `TurnRouter`, `uiRead`, `uiActions`,
`turnRunner`; `max_ce`, coverage and transitive-deps entries for `internal/hub/stationsui`,
`internal/hub/endspeech`, `internal/netx`, `internal/logging`, `internal/hub/pairing`. Nothing
loosened. Room was made by refactoring: the endspeech package paid for the hub's pairing guard and
read limit, `logging.Lines` for the Spotify fallback in the music package.

### Deployment

- **Hub env** (the deployment manifest, outside this repository): set
  `CHESHIRE_TRUSTED_PROXIES` to the Envoy pods' CIDR before relying on pairing; without it every
  station shares one address bucket (5 codes / 10 min, 8 pending) and one device can hold pairing
  for all. It also gives the login limit per-client buckets.
- **API tokens**: before rolling out with OIDC-only login, check which users own the `chs_` tokens
  Home Assistant and scripts use (the hub's first start logs a WARN naming each user without a
  provider login who owns tokens). Reissue them under a user who signs in through Keycloak, or
  keep `CHESHIRE_PASSWORD_LOGIN=true` until then.
- **Spotify**: the app's redirect URI stays `<CHESHIRE_PUBLIC_URL>/spotify/callback`. A
  `SPOTIFY_AUTH_HOST` in the database moves into `CHESHIRE_PUBLIC_URL` at the first start (when that
  is not set) and is deleted; one in the environment should be renamed in the manifest.
- **Firmware**: `cheshired` changed (500 ms local PCM frames). Hub and firmware are independent:
  the wire format is unchanged. After the OTA, press the action button of a station waiting for
  pairing: the whole spoken code must play.
- **Rollback** of the hub to `main`: revoked rows written by this build load there; rows revoked
  by the earlier pairing builds of this branch (empty hash) would not, and none exist unless such a
  build ran against the live database.
- **alice-agent leftovers** (deployment, not this repository): revoke its long-lived token in
  Home Assistant, delete its secrets from the secret store, remove the Yandex Dialogs webhook and
  drop alice-agent from the deployment's own docs.

### What is left

- Ce counting the shared layer blocks merging the voiceprint codecs (finding 19).
- `hub.Deps` is one struct read by two constructors; a split would make the router's and the hub's
  halves explicit.
- `deadcode` in `make archmetrics` with an allowlist for hardware stubs and test helpers.
- libraries.md §5: the truncate helper (3 copies in `internal/agent`) and the window functions.

## Integrations moved out (2026-12-06)

Weather, currency rates, to-do lists, Berlin transport, Berlin events and jokes left the repository
before the public release (docs/mcp.md, "Recommended external servers"): `internal/weather`,
`internal/hub/weatherroute`, `internal/currency`, `internal/todo`, `internal/transport`,
`internal/events` and `internal/anekdot` are deleted; transport, events and jokes live on as the
standalone servers `mcp-berlin-transport`, `mcp-berlin-events` and `mcp-anekdot` with the same
tools. The tables above keep their numbers: they describe the tree they measured.

- `gate.json`: the keys of `internal/hub/weatherroute` (`max_ce` 3, `min_coverage` 89.5) are
  removed with the package; no threshold changed.
- `.golangci.yml`: the depguard entries of the deleted packages are removed.
- `internal/agent` coverage went below its floor with the prompt-hint code gone (91.9 < 92.0); new
  tests (`ToolSpanContext`, `truncateRunes`, the Tavily tool, the city in the prompt) bring it back.

## Problem reports (2026-12-12)

Voice complaints and «Сообщить о проблеме» on a turn page become GitHub issues
(docs/operations.md, "Problem reports"). New packages and their layers: `internal/reports`
(kernel: the record and its store port), `internal/redact` (text: the personal-data scrubber),
`internal/github` (clients), `internal/store/reportstore` (adapters), `internal/hub/reporting`
(hub-core); `.golangci.yml` and `rules.json` list them, and the layers that deny `rutext` or
`spotify` deny `redact` or `github` too.

- The reports table is kept by `store/reportstore` over `store.Store.DB` and `Rebind`, not by more
  methods on `store.Conn` (83, at its ceiling). Room in `internal/store` was made by refactoring:
  `Store.InTx` now runs on `atomically` instead of repeating its begin/rollback/commit.
- `gate.json`: tightened `internal/store` code LOC 2 262 → 2 252; new `max_ce`, `min_coverage`,
  `max_level` and `max_transitive_deps` entries for the new packages. Nothing loosened.
