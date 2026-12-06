# Interfaces: what each module declares, who implements and who consumes it

Source: `raw/interfaces.md` / `raw/interfaces.json` (archscan, type-checked: an implementation is
any named type of the module, production or `_test.go` fake, whose value or pointer satisfies the
interface; consumers are packages that name the interface). Baseline `a4bdbfd`.

## 1. The picture in numbers

79 named interfaces outside `gen/` (11 of them in `internal/hub`), for 87 packages and 50.8 k
code lines. Go idiom says: small, declared by the consumer, implemented elsewhere, with fakes in
tests. The module mostly follows it:

| Placement | Count | Meaning |
|---|--:|---|
| consumer-side | 42 (+2 without a module implementation) | declared where used, implemented in another package |
| mixed | 20 | implementations both in the declaring package and elsewhere (null objects, file backends next to store adapters) |
| package-internal | 10 | used and implemented inside one package (hardware seams: `Clock`, `Process`, `Bus`, `Framebuffer`) |
| producer-side | 4 | declared next to its only implementations and exported for others: `hub.TurnTools`, `speech.SynthSession`, `station/clock.Screen`, `station/leds.Scene` |
| other | 1 | `turnlog.Recorder`: implemented by `store.TurnJournal`, discovered by a type assertion in `hub/turnreport.go:239` |

| Flag | Count | |
|---|--:|---|
| one production implementation + test fakes | 45 | the dominant pattern: the interface exists as a test seam; fine |
| one production implementation, no fake | 7 | `hub.TurnTools`, `hubtools.Hub`, `todo.Backend`, `turnlog.Recorder`, `agent/llm.Generations`, `cmd/cheshired.audiodSupervisor`, `cmd/cheshire-audiod.alertFace` |
| 6 or more methods ("fat") | 8 | `auth.Backend` 23, `station/audioclient.Handler` 12, `hub.TurnTools` 10, `hub.haFace` 10, `cmd/cheshired.audioLink` 10, `hubtools.Hub` 9, `hamqtt.Hub` 8, `music.WebAPI` 6 |
| unused | 0 | |

Every interface has at least one consumer and, except `store.querier` (satisfied by `*sql.DB`/
`*sql.Tx`), at least one implementation in the module. No fake panics with "not implemented"; the
null objects (`hub.haNop`, `hub.nopSink`, `providers.NotConfigured*`) stay inside their contracts
(they return `ErrNotConfigured` or do nothing), so LSP holds for everything that was checked.

## 2. Per module (hub side)

| Package | Interfaces it declares | Consumers / implementations | Verdict |
|---|---|---|---|
| `internal/hub` | `TurnAgent` (1), `VoiceBackend` (3), `MemoryBackend` (4), `OwnerBackend` (2), `StationBackend` (2), `StateSource` (2), `TurnTools` (10), `haFace` (10), `haDeviceLookup` (1), `downlinkStream` (1), `turnSink` (1) | backends: `fileVoices/fileMemory/fileOwners` here + `store/hubstate.Adapter`; `TurnAgent`: `agent.Agent`; `haFace`: `hamqtt.Client` + `haNop` | The persistence ports (`*Backend`) are right in shape (small, consumer-side) but live in the 8.4 kLOC package, so their adapters import all of it (boundaries.md §4). `StateSource` is a hidden contract (type assertion on a settings source). `TurnTools` is producer-side and fat: it bundles station commands, display, drawing, timers, HA inventory, ring control, schedule owners and the turn's speaker for one consumer (`cmd/cheshire-hub/tools.go`) that immediately splits it again into the func fields of `stationtools`. `haFace` (10) mirrors all of `hamqtt.Client` |
| `internal/hub/hubtools` | `Hub` (9) | impl `hub.hubToolsPort` | Consumer-side and correct in direction, but one port for four tools (intercom, DND, sleep timer, noise, memory): ISP says one small interface per tool. No fake: coverage of the package is 14.9 % |
| `internal/hub/hamqtt` | `Hub` (8), `broker` (3) | `hub.haHub`; `pahoBroker` + fake | Good seams (fake broker). `Hub` is the mirror image of `haFace` |
| `internal/hub/music` | `Station` (2), `Stations` (3), `TokenStore` (2), `WebAPI` (6) | hub, `store/hubstate`, `spotify.Client` | Good: consumer-side, fakes exist. `music.Auth` still holds `*spotify.Client` (`music/auth.go:52`) next to the `WebAPI` seam (changing in the Spotify work) |
| `internal/agent` | none | — | The agent depends on concrete `*hass.Client` (`agent/agent.go:210` field `home`, used in `localintent.go:25`, `run.go:108`) and `*weather.Service` (`Config.Weather`, mutated in `agent.go:128-129`). Tests need an HTTP fake of HA instead of a 2-method fake |
| `internal/agent/stationtools` | none (structs of func fields: `TimerCommander{Send, List, Control}` …) | built in `cmd/cheshire-hub/tools.go:291-308` from `hub.TurnTools` | Func fields are a fine, minimal seam. The package also keeps a global time zone (`SetLocation`) |
| `internal/agent/llm` | `Generations` (1) | `agent.generations` | Consumer-side callback for tracing; fine |
| `internal/mcpclient`, `internal/mcpserver` | none | — | `mcpserver.Deps` takes concrete `*weather.Service`, `*hass.Client`; `mcpclient` is tested through the real SDK in memory (87.6 %). Acceptable; `mcpserver` would gain from an `addReadOnly[A,R]` helper instead of six `AddTools` copies (step 6) |
| `internal/providers` | `Checker` (1), `SettingsReader` (1), `SettingsWriter` (1), `StoredReader` (1) | `cmd/cheshire-hub.stateSource` | Good small consumer-side ports. The package itself mixes resolution, construction, probing and an HTTP API (`api.go`) |
| `internal/speech` | `Transcriber` (1), `Synthesizer` (1), `SynthSession` (2), `Named` (1) | `Speaches`, `OpenAITTS`, `wsSynthesizer`, `providers.NotConfigured*` | Producer-side but legitimately so (they are the provider contract used by hub and providers); `Named` is probed by type assertion (`provider.go:44`) to print provider names |
| `internal/auth` | `Backend` (23) | `store.Conn`, `store.Store`, `store.Tx` | Fat. `auth.Service` needs users, sessions, API tokens, identities and people; one interface means every fake must implement 23 methods (there is none: `auth` tests run against a real store through `storetest`, SQLite and optionally Postgres) |
| `internal/settings` | `Source` (1) | `Map`, `SourceFunc`, `cmd/cheshire-hub.stateSource`, `store/admin.stateSource`, `providers.overlay` | Exemplary: one method, many implementations |
| `internal/mcpreg` | `Store` (3), `ToolSwitches` (2) | `MemStore`, `MemToolSwitches`, `store.Conn/Store/Tx` | Good |
| `internal/turnlog` | `Store` (3), `Recorder` (1) | `Memory`, `store.TurnJournal` | `Recorder` is found by type assertion; pass it explicitly |
| `internal/weather`, `internal/todo` | `HomeSource` (2), `Backend` (3) | `hass.Client` | Textbook consumer-side ports over HA |
| `internal/store` | `querier` (3) | `*sql.DB`, `*sql.Tx` | Internal seam to share repository code between `Store` and `Tx`; fine |
| `internal/store/*`, `internal/hass`, `internal/spotify`, `internal/telemetry`, integrations | none | — | Producers of concrete types; their consumers declare ports (`todo.Backend`, `weather.HomeSource`, `music.WebAPI`). `telemetry.Metrics` is consumed concretely everywhere (see §4) |

Speaker side (`cmd/cheshired`, `cmd/cheshire-audiod`, `internal/station/*`, `internal/audio/*`):
37 interfaces, almost all one-method "faces" with fakes (`captureFace`, `vqeFace`, `spotterFace`,
`Framebuffer`, `Bus`, `Clock`, `Process`), exactly what `AGENTS.md` asks for. The two fat ones
are the IPC pair `audioclient.Handler` (12 event callbacks) and `cmd/cheshired.audioLink` (10
commands): each mirrors a protobuf `oneof`, so their width is the protocol's, and splitting them
buys little.

## 3. Interfaces that leak implementation details

| Interface | Leak | Better |
|---|---|---|
| `hub.StateSource` (`hub/persist.go:68`) | "a settings source that also knows the hub's storage": persistence rides on configuration | `hub.New(log, cfg, hub.Deps{State: …})`; `ConfigFrom` reads settings only (step 10) |
| `hub.TurnTools` (`hub/turntools.go:16`) | returns protobuf commands of the station protocol to agent tools and exposes HA inventory (`RefreshInventory`, `KnownDevice`) next to them | three small ports declared where they are used: station commands (`stationtools`), inventory (`agent.HomeControl`/`AliasCommander` already take func fields), people (`stationtools.People`) (step 13) |
| `hub.MemoryBackend.SaveFacts/SaveLastSeen(person, rec MemoryRecord)` | "file needs the whole record, the database only its part" (comment at `persist.go:36-38`): the port is shaped by the file backend | after people move out (step 9), store-shaped methods; the file backend becomes the legacy importer's concern |
| `auth.Backend` | the store's table layout (sessions by hash, `TouchSession` with two timestamps) | split by aggregate (step 14) |
| `speech.Named` | provider names for the UI via `ProviderName(any)` | a `Name()` on the provider status struct built by `cmd/` (step 4) |
| `turnlog.Recorder` | discovered by `h.turnStore.(turnlog.Recorder)` | an explicit `SetTurnJournal(sink, store, recorder)` argument, or `turnlog.Store` grows `Put` |

## 4. Missing interfaces: hard dependencies on concrete clients

| Where | Concrete dependency | Effect | Port to declare (consumer side) |
|---|---|---|---|
| `internal/hub/inventory.go:57,172-186` | `*hass.Client` (`Devices`, `Areas`, `EntityAliasesBatch`) via the alias `agent.HomeAssistant` | inventory tests need an HTTP HA fake | `deviceSource` with those three methods |
| `internal/hub/weatherroute.go:89-98` | `*weather.Service`, and reaches into its field `.HA` (Law of Demeter) | weather routing cannot be tested without the whole service | `weatherAsker{Get; IsHomeCity}`; HA access through the service, not its field |
| `internal/agent/agent.go:210`, `localintent.go:25`, `run.go:108` | `*hass.Client` (`Converse`, `Configured`) | the local-intent path of every turn depends on HA's HTTP client | `conversation` port (2 methods) in `agent` |
| `internal/hub/hub.go:84`, `musicstations.go:17`, `uiapi_overview.go:142` | `*music.Spotify` (`Status`, …) | the overview page and the stations' music glue need the real supervisor | `musicStatus` port (after the Spotify merge) |
| `internal/hub/hub.go:82` and 3 other packages | `*telemetry.Metrics` (54 methods), nil-safe by 50 `if m == nil` guards in `internal/telemetry` | every new metric edits `telemetry` (OCP); the nil-pointer null object is implicit | feature-owned instrument groups (step 15) |
| `internal/store/admin/admin.go:26` | `*store.Store` | admin tests need a database (they use `storetest`, which is fine) | optional |

## 5. Rules to keep (proposed for AGENTS.md)

1. Declare an interface in the package that calls it; export it only when another package must
   implement it.
2. Keep it under 6 methods; when a consumer needs more, it is two consumers.
3. No capability probing with type assertions for contracts the module owns (`StateSource`,
   `Recorder`, `Named`): pass the dependency explicitly.
4. A test fake per production implementation of a hub-side port (as on the speaker side).
5. Capability packages (integrations) export plain functions and types; framework bindings (ADK,
   MCP) live in the package that runs that framework.

The CI gate holds the largest interface at ≤ 23 methods today (`scripts/archscan/gate.json`
`max_interface_methods`) and is tightened to 10 after step 14.
