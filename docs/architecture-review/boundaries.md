# Boundaries: target module map and dependency rules

Baseline: commit `a4bdbfd` (2026-12-05). Numbers come from `raw/` (`scripts/archmetrics.sh`);
`raw/graph.md` has every package's imports and importers, `raw/dsm.csv` the full matrix.

## 1. How the layers were derived

The intended architecture is not written down as layers, so it was reconstructed from three
sources and checked against the import graph:

- `docs/architecture.md` §1–§2: one hub process: station sessions → turn (STT → agent → TTS); the
  web UI and its JSON API; settings `env → store → defaults`; store behind ports; tools either
  hub-internal or MCP servers; providers chosen by settings in `cmd/cheshire-hub`.
- `docs/design.md` and `AGENTS.md`: "one package, one responsibility", no cycles between domains,
  speaker code (`internal/station`, `internal/audio`) separate from the hub.
- What each package actually does (its doc comment and exported API).

Go forbids import cycles, so the graph is a DAG; its depth (archscan "level") is 7 for
`cmd/cheshire-hub` and 6 for `internal/store/{admin,hubstate,legacy}`: the store adapters sit *above*
the hub, because they import it.

## 2. Target module map

```
                    ┌──────────────────────── entry: cmd/* (composition roots) ────────────────────────┐
                    │ cheshire-hub  cheshire-mcp                         cheshired  cheshire-audiod … │
                    └──────────────┬──────────────────────────────────────────────┬─────────────────┘
 wiring / adapters  │ store/admin  store/hubstate  store/legacy  providers         │
                    ├──────────────┴────────────┐                                  │
 hub-core           │ hub (sessions, turn)       │ hub/hamqtt  hub/hubtools         │
                    │ hub/music                  │ [target: people, stations,       │
                    │                            │  hub/uiapi, schedules, quiet]    │
                    ├────────────────────────────┘                                  │
 agent              │ agent agent/stationtools agent/hometools mcpclient mcpserver  │
                    ├───────────────────────────────────────────────────────────────┤
 integrations       │ calc currency events transport anekdot todo weather           │ station/*   audio/*
 homeassistant      │ hass                                                          │ (speaker side:
 clients, store     │ speech  spotify  agent/llm  │  store                          │  only kernel
                    ├───────────────────────────────────────────────────────────────┤  and gen/)
 text  [target]     │ rutext (Russian text: numbers, months, ё-folding, plurals)    │
 kernel             │ settings auth turnlog turnmeta mcpreg telemetry tracing logging│
 proto              │ gen/go/…                                                       │
 shared [target]    │ audio/vad (pure)  displayspec (clock segments)  pcmle (LE PCM) │
                    └───────────────────────────────────────────────────────────────┘
```

| Layer | Packages today | Responsibility | May import |
|---|---|---|---|
| entry | `cmd/*`, `tools/*` | parse flags/bootstrap, build everything, start | anything |
| wiring | `store/admin`, `store/hubstate`, `store/legacy`, `store/storetest`, `store/reportstore` (problem reports, 2026-12-12), `providers` | adapters that bind the store to the ports of `people`, `stations` and `hub/music`; admin HTTP pages; provider factories. Since step 10 the store adapters import no hub package but `hub/music` (depguard rule `store-adapters`) | hub-core, domain, agent, integrations, homeassistant, clients, store, kernel, text, proto |
| hub-core | `hub`, `hub/hamqtt`, `hub/hubtools`, `hub/music`, `hub/uiapi` and `hub/ui` (step 11); `hub/speechout`, `hub/updates`, `hub/quiet`, `hub/inventory`, `hub/weatherroute` (phase C, part 2); `hub/pairing` (station pairing, 2026-12-06); `hub/reporting` (problem reports as GitHub issues, 2026-12-12) | station sessions, the turn, hub-run tools, HA face, music, the web UI and its JSON API (uiapi imports no other hub package: depguard rule `uiapi`); speech to stations, OTA, DND/noise/sleep timer, the HA device snapshot, the direct weather route, the stream of a station that asks to be paired. Of these the hub imports only `speechout`; the others main builds and the hub sees through ports it declares (`Updates`, `Quiet`, `Devices`, `WeatherFacts`, `Pairing`) | domain, agent, integrations, homeassistant, clients, kernel, text, proto |
| domain (steps 8, 9) | `stations`, `people` | the hub's data and its rules: the station registry; people with voices, memory and schedule owners, and their storage ports | kernel, text, proto |
| agent | `agent`, `agent/stationtools`, `agent/hometools`, `mcpclient`, `mcpserver` | the LLM agent, its tools (the station's and the HA ones the hub registers), the MCP client and built-in servers | integrations, homeassistant, clients, kernel, text, proto |
| integrations | `calc`, `currency`, `events`, `transport`, `anekdot`, `todo`, `weather` | capabilities, framework-free (target) | homeassistant, kernel, text |
| homeassistant | `hass` | Home Assistant REST/WS client | kernel |
| clients | `speech`, `spotify`, `github` (2026-12-12), `agent/llm` | clients of external services | kernel, text, proto |
| store | `store` | database, migrations, repositories | kernel |
| text (target) | `rutext`, `redact` (the scrubber of problem reports, 2026-12-12) | Russian text helpers, personal-data scrubbing | — |
| shared | `audio/vad`, `displayspec` (step 3), `pcmle` (little-endian samples: S16LE for the hub's speech and the speaker's playback, float32 tensors of the speaker's models; 2026-12-06), `golden` (the snapshot helper of the golden tests, imported only by tests; 2026-12-06) | pure code both sides use | — |
| kernel | `settings`, `envcfg` (deleted in step 5), `netx` (step 5), `fsx` (step 9), `httpjson` (step 7), `provider` (step 4), `auth`, `accounts` (the account records `auth` and `store` share, 2026-12-06), `turnlog`, `reports` (the problem report record the hub and `store/reportstore` share, 2026-12-12), `turnmeta`, `mcpreg`, `telemetry`, `tracing`, `logging` | shared types and cross-cutting services | proto |
| station, audio | `station/*`, `audio/*` | the speaker | kernel, proto (and their own side) |
| proto | `gen/*` | generated code | — |

The same table is machine-readable in `scripts/archscan/rules.json` (archscan reports every
import outside it) and enforced by `.golangci.yml` at the repository root (golangci-lint v2,
depguard; `make lint`). Without its `exclusions` it reports exactly the baseline violations
below and nothing else; with them a new violation fails CI.

`go-cleanarch` was not used: it recognises layers by directory names (`domain`, `usecase`,
`interfaces`, `infrastructure`), which this repository does not have; depguard expresses the
same rules on the real paths.

## 3. Imports that cross a boundary the wrong way (baseline: 5)

| # | Import | Where | What crosses | Why it is wrong | Fix (plan.md) |
|---|---|---|---|---|---|
| V1 | `internal/hub → internal/providers` | `internal/hub/config.go:20`, `config_speech.go:20,32`, `selftest.go:19,168-175` | `providers.Resolve`, `NewLLM`, `CheckLLM`, `Info`, `ErrNotConfigured` | `hub.ConfigFrom` *builds an LLM client* while parsing settings (`config_speech.go:32`); application code depends on the composition package | step 4 |
| V2 | `internal/agent → internal/providers` | `internal/agent/env_model.go:24,28,33` | `ResolveLLM`, `NewLLM`, `NotConfiguredLLM` | `agent.ConfigFrom` builds its own model; the model is a dependency to inject (`agent.Config.Model` already exists) | step 4 |
| V3 | `internal/anekdot → internal/speech` | `internal/anekdot/anekdot.go:26` | `speech.SpellNumbers` | an integration depends on the speech client for a Russian-text helper | step 2 |
| V4 | `internal/hub → internal/audio/vad` | `internal/hub/endspeech.go:21,108` | `vad.NextFloor` (18 LOC, pure) | hub depends on speaker code; it is shared math, not audio-side code | step 3 |
| V5 | `internal/agent/stationtools → internal/station/clock` | `internal/agent/stationtools/draw.go:21` | `clock.IsSegment`, `clock.Hour`, `clock.Minute` | the hub validates display frames with the speaker's driver package; the segment vocabulary is a protocol contract | step 3 |

## 4. Allowed by the layers, still wrong

These do not break a layer rule but couple more than they need to:

| Edge | Evidence | Cost | Fix |
|---|---|---|---|
| `store/admin`, `store/hubstate`, `store/legacy` → `internal/hub` | they use 18 identifiers of the hub, all data types, ports or helpers: `hub.State`, `VoiceProfile`, `MemoryRecord`, `ScheduleOwner`, `Fact`, `StationRecord`, `Registry`, `NewRegistry`, `ParseStations`, `HashStationToken`, `FileState`, the four backend interfaces, `ConfigFrom`, `GuardAPI`, `ErrRegistryReadOnly`, `ErrNoStation` | they are the deepest packages of the module (level 6, 28 transitive internal deps each); every change to the 8.4 kLOC hub package recompiles and retests them | steps 7, 9, 10 |
| `cmd/cheshire-mcp → internal/agent` | `cmd/cheshire-mcp/main.go:131` uses only `agent.IPv4HTTPClient` | the standalone MCP binary links 619 packages, 64 of them ADK/genai/Anthropic SDK | steps 5, 6 |
| `hub/hubtools → internal/agent` | only the constant `agent.MemoryTool` (`hubtools/memory.go:22,54`) | hubtools sits at level 4 instead of 1 | step 5 |
| `internal/hub → internal/agent` for weather and HA | `hub.Config.Weather *agent.Weather`, `Home *agent.HomeAssistant` (`hub/config.go:126,128`) are aliases from `agent/compat.go` for `weather.Service` and `hass.Client` | the agent package re-exports 23 identifiers of other packages; 3 extra edges hide behind one | step 5 |
| integrations → ADK and MCP SDK | every integration has `tool.go`/`Tool()` (ADK) *and* `mcp.go`/`AddTools` (MCP): `calc/tool.go:65`, `currency/currency.go:237`, `events/tool.go:98`, `transport/tool.go:99`, `anekdot/anekdot.go:83`, `todo/todo.go:82`, `weather/tool.go:19` | six of the seven ADK bindings have no production caller (since the move to MCP servers only their tests call them); capabilities depend on two agent frameworks | step 6 |
| `internal/agent → internal/speech` | `speech.SplitSentences` (`agent/run.go:283`, `reply.go:48`, `sentences.go:23,35`) | the agent depends on the speech client for a text splitter | step 2 |
| kernel impurities | `turnlog/clickhouse.go` (an HTTP importer for a one-off migration) in the turn-journal types package; `auth/service.go` (login, OIDC, user admin HTTP) in the package the store implements `auth.Backend` for (resolved 2026-12-06: the store imports only the records, `internal/accounts`, and the depguard rule `hass-store` denies `auth`); `telemetry` knows station protobufs | the most depended-on packages change for reasons of one consumer | steps 14, 15 (and §5 of plan.md) |

## 5. Cycles avoided through workarounds

Go stops a real cycle at compile time; these are the places where one was dodged rather than
designed away. The list is the baseline's; the status line under each item says what the
refactoring (`ws/refactor`, plan steps 5–17) left of it.

1. **hub ↔ agent: two-phase construction.** The agent's tools need the hub (`hub.TurnTools()`,
   `HubTools()`), the hub needs the agent. `hub.New` runs first, `h.SetAgent(ag)` last
   (`cmd/cheshire-hub/main.go:121-157`, `hub/hub.go:179`). Between them the hub exists without an
   agent. Five setters in total (`SetAgent`, `SetMetrics`, `SetTurnJournal`, `SetMusic`, and
   `Config` fields mutated after `ConfigFrom`: `cfg.STT`, `cfg.TTS`, `cfg.Home`, `cfg.Weather`,
   `cfg.Location`, `main.go:96-121`).
   *Now:* still broken by late binding, only in the other direction. `hub.New(log, cfg, Deps)`
   receives the agent, and `SetMetrics`, `SetTurnJournal`, `SetMusic` and the mutated `Config`
   fields are gone (steps 10, 13). But the agent's tools are methods of `hub.TurnRouter`, which
   main builds before the agent as an empty `atomic.Pointer[Hub]`; `hub.New` fills it
   (`TurnRouter.bind`, `hub/turnrouter.go`) and a call before that panics. All of its 22 methods
   forward to hub internals (`sched`, `inv`, `loc`, `sessions`), and it implements the five
   `hubtools` ports. So the setter count "4 → 0" in progress.md counts setters on `Hub` only;
   `bind` is the one late-binding setter left. Removing it means building the schedule mirror,
   the device inventory and the session lookup before the agent and handing them to the router,
   so that it no longer needs `*Hub`.
   *Now (phase C, part 2):* gone. What exists before the agent — the registry, live sessions,
   the HA face, schedules, quiet, speech out, people, the HA snapshot — is the hub's `core`;
   `hub.NewTurnRouter(log, cfg, deps)` builds it before the agent, the router holds it, and
   `hub.New` takes it from `Deps.Router`. No part of the hub is bound to another after
   construction. Quiet is still built by the core through a factory main supplies
   (`Deps.Quiet func(QuietHost) Quiet`), because it needs the core's sessions.
   *Now (2026-12-06):* the core is the session layer only (registry, live sessions with what the
   UI knows of them, the HA face and the stations' HA device ids). The station services built
   with it — phrases outside a turn (`announcer`), schedules, quiet, speech out, people, the HA
   snapshot — are fields of the router next to it; `hub.New` takes both and builds the turn
   (`turnRunner` with `voices`). `Hub` itself is the station server: handshake, the session loop
   (each loop gets its `connParts`), its end, and what main starts.
2. **hub ↔ music: exported function fields.** `Hub.MediaStopped` and `Hub.VoiceCmd`
   (`hub/hub.go:59,63`) are assigned from `cmd/cheshire-hub/spotify.go` so that the hub can call
   music without importing its implementation, while `music.Station(s)` interfaces let music call
   back into the hub.
   *Now:* gone (step 10): music is the port `hub.Music` in `hub.Deps`.
3. **hub ↔ store: the settings source smuggles the state.** `hub.ConfigFrom` type-asserts its
   `settings.Source` to `StateSource` to obtain the store-backed backends
   (`hub/config.go:223`, `hub/persist.go:68`); `cmd/cheshire-hub/state.go` and
   `store/admin/settings.go:307-327` each implement that trick (admin does it to validate settings
   by running the whole `hub.ConfigFrom`).
   *Now:* gone (step 10): `StateSource` is deleted, the backends are `hub.Deps`, and
   `store/admin` gets the settings check injected (`cmd/cheshire-hub` `checkHubConfig`).
4. **hub ↔ hamqtt / hubtools: mutual ports.** `hamqtt.Hub` (8 methods) ⇄ `hub.haFace` (10), and
   `hubtools.Hub` (9) implemented by `hub.hubToolsPort`. This is correct dependency inversion, but
   both ports are wide because the hub has no smaller pieces to hand out.
   *Now:* `hubtools.Hub` is one port per tool (step 13). Since phase C, part 2, `hamqtt.Hub` is
   a struct of two ports (`Stations` 3, `Controls` 5) and `hub.haFace` a struct of three
   (`haStation` 5, `haSchedules` 3, `haState` 2).
5. **Global time zone.** `stationtools.SetLocation` (`agent/stationtools/stationtools.go:30`,
   called from `agent.New`, `agent/agent.go:103`) and the exported variable `hubtools.Location`
   (`hub/hubtools/hubtools.go:48`, set in `cmd/cheshire-hub/tools.go:58`) pass configuration
   through package state instead of constructors.
   *Now:* gone (step 17): the home zone is a constructor parameter of both.
6. **Re-export façade.** `agent/compat.go` aliases `hass`, `weather` and `stationtools` types so
   that old import sites keep compiling; `hub` and `cmd/cheshire-hub` still use them.
   *Now:* gone (step 5): `compat.go` is deleted and the import sites name the packages.

## 6. Dependency structure matrix (hub side)

Rows import columns; packages ordered by level, so every mark is right of the diagonal: the hub
side is strictly layered. Row 4 (`hub`, 18 internal imports) and row 10 (`mcpserver`, 10) are
the hubs of the graph; rows 1–3 are the store adapters that depend on the hub. Full matrix with
the speaker side: `raw/dsm.csv`.

| # | row imports column | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11 | 12 | 13 | 14 | 15 | 16 | 17 | 18 | 19 | 20 | 21 | 22 | 23 | 24 | 25 | 26 | 27 | 28 | 29 | 30 | 31 | 32 | 33 |
|--:|---|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|:-:|
| 1 | store/admin | ■ |  |  | x |  |  |  |  |  |  |  |  |  |  | x |  |  |  |  |  | x |  |  |  |  |  | x |  |  |  |  |  |  |
| 2 | store/hubstate |  | ■ |  | x |  |  |  |  | x |  |  |  |  |  | x |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 3 | store/legacy |  |  | ■ | x |  |  |  |  | x |  |  |  |  |  | x |  |  |  |  |  |  |  |  |  |  |  | x |  |  |  |  |  |  |
| 4 | hub |  |  |  | ■ | x | x |  | x | x |  |  |  | x |  |  | x |  |  | x | x | x |  |  |  |  | x | x | x |  | x |  | x | x |
| 5 | hub/hubtools |  |  |  |  | ■ | x |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 6 | agent |  |  |  |  |  | ■ | x |  |  |  | x |  | x |  |  |  |  | x | x |  |  |  |  | x | x |  | x | x |  |  | x |  |  |
| 7 | agent/stationtools |  |  |  |  |  |  | ■ |  |  |  |  |  |  | x |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 8 | hub/hamqtt |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  | x |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 9 | hub/music |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  | x |  |  |  |  |  |  |  |  |  |  |  |  | x | x |  |  |  |
| 10 | mcpserver |  |  |  |  |  |  |  |  |  | ■ | x |  |  |  |  |  | x | x |  |  |  | x | x | x | x | x | x |  |  |  | x |  |  |
| 11 | anekdot |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | x |  |  |  |  |  |
| 12 | mcpclient |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |  |  | x |  |  |  |  |  |  | x |
| 13 | providers |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  | x |  | x |  |  |  |  |  | x | x |  |  |  |  |  |
| 14 | station/clock |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 15 | store |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  | x |  |  |  |  | x | x |  |  |  |  | x |  |
| 16 | telemetry |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 17 | todo |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  | x |  |  |  |  |  |  |  |  |
| 18 | weather |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  | x |  |  |  |  |  |  |  |  |
| 19 | agent/llm |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 20 | audio/vad |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |  |  |
| 21 | auth |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |  |
| 22 | calc |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |  |
| 23 | currency |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |  |
| 24 | events |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |  |
| 25 | hass |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |  |
| 26 | mcpreg |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |  |
| 27 | settings |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |  |
| 28 | speech |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |  |
| 29 | spotify |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |  |
| 30 | tracing |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |  |
| 31 | transport |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |  |
| 32 | turnlog |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |  |
| 33 | turnmeta |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  |  | ■ |

## 7. Fan-in / fan-out of the hub side

| Package | Level | Fan-in (Ca) | Fan-out (Ce) | Transitive internal deps |
|---|--:|--:|--:|--:|
| internal/store/admin, hubstate, legacy | 6 | 1 | 3–4 | 28 |
| internal/hub | 5 | 4 | 18 | 26 |
| internal/hub/hubtools | 4 | 2 | 1 | 14 |
| internal/agent | 3 | 5 | 11 | 13 |
| internal/mcpserver | 2 | 2 | 10 | 11 |
| internal/settings | 0 | 10 | 0 | 0 |
| internal/speech | 0 | 7 | 0 | 0 |
| internal/auth, internal/mcpreg, internal/store | 0–1 | 5 | 0–4 | 0–4 |

Fan-in concentrates where it should (kernel: `settings` 10, `speech` 7, `auth` 5, `mcpreg` 5) with
one exception: `internal/hub` has fan-in 4, three of which are store adapters that want its data
types, not its behaviour.
