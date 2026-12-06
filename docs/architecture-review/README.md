# Architecture review of the cheshire module (2026-12-05)

Commit `a4bdbfd` (main). Boundaries, SOLID, KISS, DRY, the interfaces of each module, and
coupling/cohesion measured with tools. No production code was changed; the plan is for a later
phase, sequenced around the multi-account Spotify work.

| File | What |
|---|---|
| [README.md](README.md) | this summary: metrics per package, findings ranked by impact, SOLID/KISS/DRY |
| [boundaries.md](boundaries.md) | target module map, the 5 imports that cross a boundary the wrong way, workarounds around cycles, DSM, fan-in/out |
| [`.golangci.yml`](../../.golangci.yml) | the layer rules as a golangci-lint v2 (depguard) config, `make lint`; the baseline violations are listed as exclusions, each with the plan step that removes it (was `depguard.yml` here until plan step 1) |
| [interfaces.md](interfaces.md) | every module's interfaces, consumers and implementations; fat, leaking and missing ones |
| [plan.md](plan.md) | 19 sequenced steps, one PR each, with metric targets, risks and test guards; Spotify-dependent steps marked |
| [scripts/archmetrics.sh](scripts/archmetrics.sh) | reproduces every number here and checks the CI gate; `make archmetrics`, CI job in `.github/workflows/architecture.yml` |
| [progress.md](progress.md) | what each landed plan step moved, before and after |
| [scripts/archscan/](scripts/archscan) | own analyzer (separate Go module, `golang.org/x/tools/go/packages`): graph, Ca/Ce/I/A/D, layer rules, interfaces, LCOM, gate, before/after delta |
| [raw/](raw) | raw outputs of all tools (baseline for comparisons) |

## How it was measured

| Tool | Version | Used for | Caveat |
|---|---|---|---|
| spm-go | v0.11.1 | Ca, Ce, I, A, D per package; HTML (`raw/spm-go.html`) | **Its Ca is wrong**: `cmd/all.go:40` appends to the wrong map key, so every package gets at most one or two dependants (`internal/settings`: 2 instead of 10, `internal/speech`: 1 instead of 7). Its abstractness counts every struct type as an abstraction. Use archscan's numbers; spm-go stays as a cross-check of Ce |
| archscan (`scripts/archscan`) | this review | Ca/Ce from type-checked production imports, A = interfaces / named types, D, levels, DSM, layer violations, interfaces with implementations and consumers, LCOM4 / LCOM-HS per struct, function length, gate, delta | |
| gocyclo, gocognit | v0.6.0, v1.3.0 | cyclomatic and cognitive complexity per function | test functions excluded from all rankings here |
| ast-metrics | v0.44.0 | maintainability index (MI) per file, aggregated per package (LOC-weighted) | 5 of 446 files could not be parsed (MI 0, ignored); run on a copy without tests and `gen/` |
| dupl | v1.1.0 | clones at 80 and 50 tokens, production code | syntactic only; semantic duplicates found by search (§DRY) |
| golangci-lint (depguard) | v2.15.0 | the layer rules (`.golangci.yml` at the repository root) | |
| `go test -cover` | Go 1.27.4 | coverage per package; 77 packages pass, total 78.8 % of statements | darwin build: cgo files of the speaker are not compiled |
| git log | | commits per package (all 437 commits are in the last 90 days) | |

`go-architect` has no CLI and was skipped; the dependency graph, DSM and fan-in/out come from
archscan (`raw/graph.md`, `raw/dsm.csv`, `raw/hub-graph.dot`).

Size: 87 packages outside `gen/`, 50 844 code lines (65 965 physical) and 40 761 test lines;
35 308 code lines on the hub side.

## Metrics per package

Ca/Ce: packages of this module (production imports). I = Ce/(Ca+Ce). A = interfaces / named
types. D = |A + I − 1|; "pain" = D ≥ 0.7 below the main sequence with Ca ≥ 3. Commits: all
history. Cognit: worst function / functions over 15. MI: maintainability index (higher is better,
< 65 is poor). Biggest struct: methods in parentheses. All columns and all 87 packages:
[raw/packages.md](raw/packages.md).

### Hub side

| package | layer | code LOC | exported | Ca | Ce | I | A | D | commits | cover % | cognit max / >15 | MI | biggest struct |
|---|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| internal/hub | hub-core | 8413 | 94 | 4 | 18 | 0.82 | 0.10 | 0.08 | 116 | 85.7 | 25 / 13 | 62 | Hub (166) |
| internal/store | store | 2096 | 123 | 5 | 4 | 0.44 | 0.05 | 0.51 | 8 | 76.6 | 34 / 4 | 60 | Conn (78) |
| internal/agent | agent | 2071 | 56 | 5 | 11 | 0.69 | 0.00 | 0.31 | 67 | 91.3 | 51 / 4 | 74 | Agent (12) |
| internal/speech | clients | 1788 | 42 | 7 | 0 | 0.00 | 0.16 | 0.84 (pain) | 16 | 90.9 | 63 / 6 | 51 | Speaches (4) |
| internal/auth | kernel | 1450 | 45 | 5 | 0 | 0.00 | 0.05 | 0.95 (pain) | 6 | 78.2 | 21 / 2 | 52 | Service (30) |
| internal/hub/music | hub-core | 1361 | 34 | 4 | 4 | 0.50 | 0.16 | 0.34 | 7 | 64.0 | 20 / 1 | 59 | Spotify (24) |
| internal/mcpclient | agent | 1308 | 33 | 1 | 2 | 0.67 | 0.00 | 0.33 | 6 | 87.6 | 27 / 4 | 56 | conn (13) |
| internal/agent/llm | clients | 1155 | 23 | 3 | 0 | 0.00 | 0.05 | 0.95 (pain) | 5 | 90.5 | 39 / 5 | 61 | Chat (10) |
| internal/telemetry | kernel | 1093 | 54 | 4 | 1 | 0.20 | 0.00 | 0.80 (pain) | 10 | 81.9 | 21 / 1 | 58 | Metrics (54) |
| internal/providers | wiring | 995 | 63 | 3 | 4 | 0.57 | 0.16 | 0.27 | 5 | 88.6 | 36 / 5 | 57 | API (10) |
| internal/agent/stationtools | agent | 913 | 26 | 1 | 2 | 0.67 | 0.00 | 0.33 | 6 | 87.5 | 18 / 1 | 72 | schedules (6) |
| internal/hass | homeassistant | 825 | 33 | 4 | 0 | 0.00 | 0.00 | 1.00 (pain) | 6 | 81.3 | 14 / 0 | 75 | Client (25) |
| internal/calc | integrations | 760 | 14 | 1 | 0 | 0.00 | 0.00 | 1.00 | 4 | 89.4 | 18 / 1 | 55 | parser (11) |
| internal/events | integrations | 692 | 13 | 2 | 0 | 0.00 | 0.00 | 1.00 | 2 | 92.1 | 16 / 2 | 58 | Client (4) |
| internal/transport | integrations | 638 | 23 | 2 | 0 | 0.00 | 0.00 | 1.00 | 2 | 79.5 | 21 / 4 | 56 | Transport (8) |
| internal/hub/hamqtt | hub-core | 635 | 19 | 1 | 2 | 0.67 | 0.20 | 0.13 | 7 | 74.5 | 17 / 1 | 68 | Client (18) |
| internal/currency | integrations | 579 | 13 | 1 | 0 | 0.00 | 0.00 | 1.00 | 2 | 81.1 | 22 / 2 | 59 | Rates (4) |
| internal/weather | integrations | 547 | 16 | 2 | 1 | 0.33 | 0.13 | 0.54 | 5 | 84.7 | 14 / 0 | 77 | Service (12) |
| internal/settings | kernel | 528 | 49 | 10 | 0 | 0.00 | 0.17 | 0.83 (pain) | 12 | 94.7 | 19 / 2 | 86 | Key (3) |
| internal/store/admin | wiring | 522 | 6 | 1 | 4 | 0.80 | 0.00 | 0.20 | 4 | 85.2 | 26 / 3 | 59 | Handler (19) |
| internal/spotify | clients | 487 | 19 | 1 | 0 | 0.00 | 0.00 | 1.00 | 7 | 79.7 | 16 / 1 | 57 | Client (24) |
| internal/todo | integrations | 406 | 8 | 1 | 1 | 0.50 | 0.25 | 0.25 | 3 | 92.2 | 25 / 2 | 56 | Lists (5) |
| internal/store/legacy | wiring | 398 | 24 | 1 | 4 | 0.80 | 0.00 | 0.20 | 4 | 86.5 | 38 / 3 | 53 | — |
| internal/turnlog | kernel | 388 | 35 | 3 | 0 | 0.00 | 0.14 | 0.86 (pain) | 8 | 86.7 | 16 / 1 | 73 | Memory (6) |
| internal/hub/hubtools | hub-core | 296 | 7 | 2 | 1 | 0.33 | 0.08 | 0.59 | 4 | 14.9 | 14 / 0 | 78 | — |
| internal/mcpserver | agent | 267 | 14 | 2 | 10 | 0.83 | 0.00 | 0.17 | 1 | 95.5 | 9 / 0 | 75 | — |
| internal/anekdot | integrations | 257 | 8 | 2 | 1 | 0.33 | 0.00 | 0.67 | 2 | 94.3 | 13 / 0 | 56 | Service (8) |
| internal/mcpreg | kernel | 247 | 25 | 5 | 0 | 0.00 | 0.29 | 0.71 (pain) | 4 | 84.2 | 17 / 1 | 75 | Server (4) |
| internal/tracing | kernel | 224 | 11 | 3 | 0 | 0.00 | 0.00 | 1.00 (pain) | 5 | 91.3 | 19 / 1 | 74 | traceHandler (4) |
| internal/store/hubstate | wiring | 163 | 16 | 1 | 3 | 0.75 | 0.00 | 0.25 | 1 | 93.2 | 6 / 0 | 62 | Adapter (14) |
| internal/mcpserver/mcptest | agent | 112 | 7 | 0 | 0 | 0.00 | 0.00 | 1.00 | 1 | 0.0 | 4 / 0 | 62 | — |
| internal/store/storetest | wiring | 62 | 5 | 0 | 1 | 1.00 | 0.00 | 0.00 | 2 | 0.0 | 3 / 0 | 73 | — |
| internal/turnmeta | kernel | 42 | 6 | 2 | 0 | 0.00 | 0.00 | 1.00 | 1 | 94.1 | 3 / 0 | 92 | Turn (3) |
| internal/logging | kernel | 20 | 2 | 4 | 0 | 0.00 | 0.00 | 1.00 (pain) | 2 | 100.0 | 1 / 0 | 100 | — |
| internal/envcfg | kernel | 12 | 5 | 0 | 1 | 1.00 | 0.00 | 0.00 | 2 | 100.0 | 0 / 0 | 115 | — |

### Entry points

| package | layer | code LOC | exported | Ca | Ce | I | A | D | commits | cover % | cognit max / >15 | MI | biggest struct |
|---|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| cmd/cheshire-audiod | entry | 3564 | 0 | 0 | 19 | 1.00 | 0.25 | 0.25 | 75 | 73.2 | 26 / 5 | 66 | engine (58) |
| cmd/cheshired | entry | 1461 | 0 | 0 | 20 | 1.00 | 0.36 | 0.36 | 39 | 67.6 | 18 / 1 | 69 | daemon (55) |
| cmd/cheshire-hub | entry | 1306 | 0 | 0 | 21 | 1.00 | 0.09 | 0.09 | 63 | 51.4 | 26 / 3 | 58 | stateSource (4) |
| cmd/alice-agent | entry | 473 | 8 | 0 | 2 | 1.00 | 0.29 | 0.29 | 4 | 79.0 | 12 / 0 | 62 | Skill (7) |
| cmd/cheshire-mcp | entry | 147 | 0 | 0 | 3 | 1.00 | 0.00 | 0.00 | 1 | 51.7 | 9 / 0 | 58 | — |

### Speaker side (packages ≥ 300 code LOC)

| package | layer | code LOC | exported | Ca | Ce | I | A | D | commits | cover % | cognit max / >15 | MI | biggest struct |
|---|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| internal/audio/rnnt | audio | 942 | 36 | 2 | 2 | 0.50 | 0.00 | 0.50 | 9 | 34.6 | 41 / 6 | 49 | Engine (9) |
| internal/station/leds | station | 924 | 74 | 2 | 0 | 0.00 | 0.09 | 0.91 | 9 | 97.3 | 23 / 1 | 75 | AutoBrightness (6) |
| internal/station/clock | station | 722 | 36 | 2 | 1 | 0.33 | 0.14 | 0.53 | 8 | 83.7 | 18 / 2 | 69 | Controller (14) |
| internal/audio/models | audio | 684 | 32 | 2 | 0 | 0.00 | 0.00 | 1.00 | 5 | 78.0 | 28 / 1 | 54 | scanner (10) |
| internal/audio/output | audio | 579 | 38 | 1 | 5 | 0.83 | 0.36 | 0.19 | 3 | 90.5 | 10 / 0 | 70 | Player (32) |
| internal/station/input | station | 541 | 31 | 1 | 0 | 0.00 | 0.00 | 1.00 | 3 | 93.0 | 65 / 1 | 79 | Manager (5) |
| internal/station/update | station | 447 | 27 | 2 | 0 | 0.00 | 0.00 | 1.00 | 9 | 78.4 | 23 / 1 | 74 | Updater (18) |
| internal/audio/ecapa | audio | 445 | 20 | 2 | 2 | 0.50 | 0.33 | 0.17 | 6 | 74.8 | 24 / 2 | 58 | Engine (7) |
| internal/station/sysinfo | station | 431 | 14 | 1 | 0 | 0.00 | 0.00 | 1.00 | 1 | 89.9 | 16 / 1 | 62 | Reader (14) |
| internal/station/timers | station | 355 | 32 | 2 | 1 | 0.33 | 0.25 | 0.42 | 3 | 92.2 | 13 / 0 | 66 | Scheduler (11) |
| internal/audio/turn | audio | 324 | 52 | 1 | 3 | 0.75 | 0.09 | 0.16 | 5 | 95.9 | 24 / 1 | 80 | Turn (14) |
| internal/station/session | station | 322 | 14 | 1 | 2 | 0.67 | 0.25 | 0.08 | 10 | 82.4 | 27 / 1 | 58 | Client (11) |
| internal/audio/mixer | audio | 317 | 27 | 1 | 0 | 0.00 | 0.00 | 1.00 | 5 | 95.1 | 35 / 1 | 63 | Mixer (12) |
| internal/audio/fbank | audio | 304 | 5 | 3 | 0 | 0.00 | 0.00 | 1.00 (pain) | 1 | 90.4 | 20 / 2 | 59 | Computer (6) |

Reading the zones: in Go the consumer declares interfaces, so a stable, concrete leaf package
(`hass`, `settings`, `tracing`, `turnlog`) sits in the "zone of pain" by formula without being a
problem. It is a problem when such a package also changes often: `speech` (D 0.84, 16 commits,
44 % of it is Russian text processing used by four other packages) and `telemetry` (D 0.80, 10
commits, every feature adds a method). Nothing is in the zone of uselessness. `internal/hub` sits
on the main sequence (D 0.08) only because it is unstable (I 0.82): the formula cannot see that it
is a god package.

## Findings, ranked by impact

1. **`internal/hub` is a god package with a god struct.** 61 files, 8 413 code LOC (27 % of
   the hub side), 94 exported identifiers, Ce 18, the most changed package (116 commits).
   `Hub` (`internal/hub/hub.go:30`) has 41 fields and 166 methods; LCOM-HS 0.97 (almost no field
   is shared between methods); without the logger, mutex, config and metrics its methods still
   form one blob only because they call each other. It mixes transport (the Connect handler
   `connect.go:56`, the UI JSON API `ui.go` + `uiapi_*.go`, the CSRF guard `GuardAPI`
   `ui.go:69`), the turn pipeline, domain rules (people/voices/memory, schedules, DND, noise,
   sleep timer, child mode) and infrastructure (file backends `persist.go`, phrase cache on disk,
   S3 manifest polling `update.go`, OTLP sink). The per-file seams are measured in
   `raw/structs.md`; plan steps 8–13.
2. **Application code builds infrastructure; composition happens in three places.**
   `hub.ConfigFrom` resolves providers and *creates an LLM client* to have a health check
   (`hub/config_speech.go:20,32`); `agent.ConfigFrom` builds its own model
   (`agent/env_model.go:24-28`); `hub.New` falls back to building STT/TTS clients
   (`hub/hub.go:144-149`). Four of the five layer violations come from this (V1, V2). Then
   `cmd/cheshire-hub/main.go:96-157` patches `Config` after the fact, calls 4 setters and assigns
   function fields, and the store reaches the hub through a type assertion on the settings source
   (`hub/config.go:223`). Plan steps 4 and 10.
3. **The store adapters depend on the god package.** `store/admin`, `store/hubstate`,
   `store/legacy` import `internal/hub` for 18 identifiers that are all data types, ports and
   helpers (`VoiceProfile`, `Registry`, `GuardAPI`, `ConfigFrom` …). They are the deepest
   packages of the module (level 6, 28 transitive internal deps each), so every hub change
   ripples into persistence. Extracting `internal/stations` and `internal/people` cuts this (steps
   8–10).
4. **Capability packages carry two agent frameworks, and binaries link what they do not use.**
   Each integration (`calc`, `currency`, `events`, `transport`, `anekdot`, `todo`, `weather`)
   has an ADK binding *and* an MCP binding; six of the seven ADK bindings have no production
   caller since the tools moved to MCP servers, and six `mcp.go` files are identical (dupl).
   `cmd/cheshire-mcp` imports `internal/agent` for an HTTP client and so links 619 packages,
   64 of them ADK/genai/Anthropic SDK. `agent/compat.go` re-exports 23 identifiers of `hass`,
   `weather` and `stationtools`. Steps 5–6.
5. **Duplication around Russian text and HTTP plumbing.** ё-folding hand-written 10 times,
   month/weekday tables 5 times, `plural` twice, the wake-word list twice; `writeJSON/readJSON/
   writeError` copied into 5 packages with 3 different error texts and 3 body limits; the self-test
   WAV encoder and word matcher duplicated between `hub/selftest.go:229-253` and
   `providers/probe.go:148-170`. Steps 2, 4, 7.
6. **Fat interfaces and an OCP hot spot.** `auth.Backend` has 23 methods (no fake possible, tests
   need a database); `hub.TurnTools` (10, producer-side), `hub.haFace` (10), `hubtools.Hub` (9);
   `telemetry.Metrics` has 54 methods, one per instrument (core LCOM4 41), so every feature edits
   `telemetry`, guarded by 50 `if m == nil` checks. Steps 13–15.
7. **Complexity hot spots.** 106 production functions above cognitive complexity 15; the worst
   are `station/input.(*Manager).readDevice` 65, `speech.(*TTSSession).speakOne` 63,
   `speech.spellNumberAt` 58, `agent.(*Agent).runModel` 51. Longest: `cmd/cheshire-audiod.
   buildEngineParts` 194 lines, `cmd/cheshire-hub.main` 168, `music.(*Spotify).spawn` 153,
   `hamqtt.(*Client).publishDevice` 150. Step 16.
8. **Smaller boundary leaks.** The hub uses speaker code (`audio/vad`, V4) and the agent's display
   tool validates frames with the speaker's clock driver (`station/clock`, V5); configuration in
   package variables (`stationtools.SetLocation`, `hubtools.Location`); `internal/envcfg` has no
   importer. Steps 3, 5, 17.

What is good and should stay: no import cycles and a strictly layered DAG; the speaker side
imports nothing of the hub side; 42 of 79 interfaces are consumer-side and 45 are test seams with
fakes (the speaker side is exemplary: one-method "faces" with fakes for every hardware library);
persistence goes through ports (`VoiceBackend`, `MemoryBackend`, `TokenStore`, `mcpreg.Store`) with
a file and a database implementation; cgo is isolated behind build tags with stubs; total coverage
78.8 %, `internal/hub` 85.7 %, `internal/agent` 91.3 %.

## SOLID

- **SRP, packages.** Two or more reasons to change in: `internal/hub` (see finding 1);
  `internal/speech` (STT client, TTS clients, Ogg muxer, and 1 014 lines of Russian text
  normalisation); `internal/agent` (the ADK agent, plus Tavily search `tavily.go`, home control and
  alias tools `homecontrol.go`/`alias.go`, prompt, re-exports, an HTTP client helper);
  `internal/providers` (settings resolution, factories, live probes, an HTTP API `api.go`);
  `internal/mcpclient` (session manager and HTTP API `api.go`); `internal/auth` (domain types the
  store implements, plus login/OIDC/user-admin HTTP); `internal/turnlog` (journal types, memory
  ring, OTLP emitter, and a ClickHouse importer used once by `cmd/cheshire-hub import`).
- **SRP, structs.** `hub.Hub` 166 methods / 41 fields; `cmd/cheshire-audiod.engine` 58 / 57;
  `cmd/cheshired.daemon` 55 / 41; `telemetry.Metrics` 54 / 10; `auth.Service` 30 (HTTP and logic).
  `store.Conn` (78 methods over 4 fields) is a repository per aggregate file and is fine.
- **OCP.** Good extension points: routes mounted by each subsystem (`cmd/cheshire-hub/main.go:166-172`), LED scenes
  by name (`station/leds/registry.go:13`), external MCP servers through the registry
  (`mcpreg`). Closed-for-extension spots: every metric edits `telemetry.Metrics`; a built-in MCP
  server means editing the switch in `mcpserver.New` (`mcpserver/mcpserver.go:83-108`), the
  settings catalog, and the hub's list `integrationKeys` (`hub/config_integrations.go`); a new
  LLM kind edits `providers.ResolveLLM` (92 lines, cognitive 36).
- **LSP.** No violations found: fakes implement full contracts, null objects (`haNop`,
  `providers.NotConfigured*`) return documented errors or do nothing. Capability probing by type
  assertion (`StateSource`, `turnlog.Recorder`, `speech.Named`, `interface{ Effort() string }`)
  makes some contracts implicit; see interfaces.md §3.
- **ISP.** `auth.Backend` (23), `hub.TurnTools` (10), `hub.haFace` (10), `hubtools.Hub` (9),
  `hamqtt.Hub` (8); `telemetry.Metrics` is consumed concretely with 54 methods.
- **DIP.** Inverted correctly: persistence ports, `music.WebAPI`, `weather.HomeSource`,
  `todo.Backend`, `hub.TurnAgent`. Not inverted: hub and agent depend on `providers` (composition);
  `hub` and `agent` hold concrete `*hass.Client`, `*weather.Service`, `*music.Spotify`,
  `*telemetry.Metrics` (interfaces.md §4).

## KISS

- Build-then-undo wiring: `agent.ConfigFrom` builds the Home Assistant toolset and a weather
  tool that `cmd/cheshire-hub/tools.go:69,81` removes again (`WithoutHomeToolsets`,
  `acfg.Weather = nil`); `hub.Config` is both parsed settings and a bag of runtime dependencies
  filled in later.
- Two framework bindings for every capability, one of them dead (finding 4); type aliases kept
  for old import paths (`agent/compat.go`).
- Long functions (> 100 lines: 10; 61–100 lines: 50), see `raw/structs.md`; the composition root
  `cmd/cheshire-hub.main` alone is 168 lines.
- Things that are simple and should stay so: settings as `key → string` with layered sources;
  migrations as numbered SQL; one HTTP/2 port.

## DRY

| Duplicate | Copies | Where | Step |
|---|--:|---|---|
| lower case + ё→е | 10 | `agent/done.go:34`, `anekdot/anekdot.go:111`, `hub/alarmroute.go:59`, `hub/selftest.go:230`, `hub/transcript.go:84`, `providers/probe.go:170`, `speech/speaches.go:303,386`, `spotify/play.go:257`, `todo/match.go:15` | 2 |
| month / weekday names | 5 | `agent/prompt.go:19-20`, `speech/normalize.go:186`, `weather/weather.go:110`, `currency/names.go:171`, `agent/stationtools/repeat.go:18` | 2 |
| Russian plural | 2 | `speech/num2words.go:74`, `currency/names.go:100` | 2 |
| wake words | 2 | `speech/speaches.go:308`, `hub/transcript.go:74` | 2 |
| JSON request/response helpers | 13 functions in 5 packages | `auth`, `providers/api.go:455`, `mcpclient/api.go:440`, `hub/ui.go:143`, `store/admin/admin.go:86` | 7 |
| WAV encoder + word match of the self-test | 2 | `hub/selftest.go:229-253`, `providers/probe.go:148-170` | 4 |
| MCP tool registration | 7 (6 identical) | `{calc,currency,events,transport,anekdot,todo}/mcp.go`, `weather` | 6 |
| exponential backoff loop | 4 | `mcpclient/conn.go:130-180`, `station/session/session.go:181-202`, `station/supervisor/supervisor.go:154-190`, `cmd/cheshire-audiod/ipcsrv.go:196` | optional (`internal/backoff`) |
| reading `HASS_URL`/`HASS_TOKEN` | 4 packages | `hub/config.go`, `agent/env.go`, `mcpserver/settings.go`, `store/admin/settings.go` | 18 |
| nil-receiver guards | 50 | `internal/telemetry` | 15 |

`dupl` (80 tokens) finds 6 clone groups in production code, of which the `mcp.go` group and the
self-test WAV encoder are real; the `telemetry` instrument lists and the cgo `dlopen` helpers are
structural look-alikes. At 50 tokens: 27 groups (`raw/dupl-t50.txt`).

## The first five steps of the plan

1. Metrics and layer rules in CI (`make archmetrics`, `.golangci.yml` with depguard, gate at the
   baseline).
2. `internal/rutext`: Russian text helpers out of `speech`, ten ё-fold copies and five month/
   weekday tables merged; removes violation V3.
3. A `shared` layer for pure code both sides use (`audio/vad`, new `displayspec`); removes V4, V5.
4. The hub and the agent stop building providers; `cmd/` injects them; removes V1, V2 → 0
   violations, gate at 0.
5. Dead code and misplaced helpers: delete `envcfg`, `internal/netx` for the IPv4 client,
   `hubtools` without `agent`, no re-export aliases.

Details, targets and the rest (people/stations extraction, explicit hub dependencies, UI read
model, cutting `Hub` along its seams, `auth.Backend`, `telemetry`): [plan.md](plan.md).

## Reproduce

```bash
docs/architecture-review/scripts/archmetrics.sh            # into $TMPDIR/cheshire-archmetrics, delta.md against raw/, gate
OUT=$PWD/docs/architecture-review/raw BASELINE= GATE= \
  docs/architecture-review/scripts/archmetrics.sh          # refresh the committed baseline
```

The first run installs the pinned tools with `go install` into `$TMPDIR/cheshire-archtools`
(network); after that it runs offline in about 40 s plus the test suite.
