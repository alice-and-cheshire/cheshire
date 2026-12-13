# Integrations as MCP servers

The hub's agent gets its tools from two places:

- **In-process tools** that act on the turn's station or on hub state: timers, stopwatch, alarms,
  reminders, volume, display and drawing, intercom, do-not-disturb, sleep timer, noise, personal
  memory, Spotify, `device_alias` and `home_control` (the Home Assistant device list in the
  prompt), and `web_search` (Tavily). They need the turn's context, so they stay ADK tools inside
  the hub.
- **MCP servers** from a registry: the calculator that ships with Cheshire, Home Assistant's own MCP
  endpoint (devices, scenes and to-do lists) and any server you add: weather, currency rates, Berlin
  transport and events, jokes and the rest come from external servers, see
  [Recommended external servers](#recommended-external-servers).

The contract behind this is [architecture.md §5](architecture.md#5-mcp-mcp). This page is the
user's view.

## Built-in servers

They run inside the hub process and are connected in memory, through the same client as external
servers. The same servers can also run on their own with `cheshire-mcp` (below).

| Server | Tool at the model | Setting | Default | Needs |
|---|---|---|---|---|
| `calc` | `calc` | `CHESHIRE_MCP_CALC` | on | — |

Tool names, descriptions and argument schemas are a contract with the model: the prompt, the
child-mode guard, privacy rules and the turn journal key on these names
(`internal/mcpserver/testdata/tools.golden.json` pins them).

Weather, currency rates, to-do lists, Berlin transport, Berlin events and jokes used to be built-in
servers as well. They moved out (see below); the settings that switched them on
(`CHESHIRE_MCP_WEATHER`, `CHESHIRE_MCP_CURRENCY`, `CHESHIRE_MCP_TODO`, `CHESHIRE_MCP_ANEKDOT`,
`CHESHIRE_BERLIN_TRANSPORT`, `CHESHIRE_BERLIN_EVENTS`) and configured them (`BVG_STOPS`, `HOME_LAT`,
`HOME_LON`, `WEATHER_LAT`, `WEATHER_LON`) are retired: a value left in the database is removed at
start with an info line in the log, one left in the environment is named in a warning. With them
went the hub's direct weather answers (the hub no longer looks up the weather before the model)
and the temperature it put on the station's clock display. `WEATHER_CITY` stays: the prompt names
the home city, and weather tools get it for questions that name no city. The home's coordinates
come from Home Assistant instead: the device snapshot (`internal/hub/inventory`) reads `zone.home`
once and then hourly, and the prompt gives them rounded to three decimals (about 100 m) for
"nearby" and «ближайший» questions, with the rule never to say them aloud. They are masked as
`<home>` in the INFO tool-call log line and replaced in problem reports (`internal/redact`
`Dictionary.Points`); without HA, or before the first reading, the prompt has no such line.

## Home Assistant

When `HASS_TOKEN` is set, the registry gets a built-in record `home-assistant`: Streamable HTTP to
`HASS_URL/api/mcp` with the token as a bearer, no standalone SSE stream (HA's endpoint is
stateless), 30 s per call. Assist tools that need a voice satellite (timers, broadcasts) are hidden
from the model. Enable the **Model Context Protocol Server** integration in Home Assistant and expose
the entities you want the assistant to control.

`HASS_URL` and `HASS_TOKEN` are edited on the **Integrations** page (the Home Assistant card above
the server list) or set in the environment. A save there rebuilds this record and reconnects it at
once; the rest that uses Home Assistant (device list, `home_control`, MQTT) picks the change up
after a restart. Changing the address without typing the token again erases the stored token.

Local intents (HA's conversation API before the model), `home_control` and the device list in the
prompt do not go through MCP and work as before.

To-do and shopping lists are Home Assistant's too: its MCP server offers `HassListAddItem`,
`HassListCompleteItem`, `HassListRemoveItem` and `todo__get_items` (see
[Recommended external servers](#to-do-lists-home-assistant)).

## External servers

Add them in the web UI (**Integrations**, admin only; needs the hub's database) or in the
environment as a JSON array in `CHESHIRE_MCP_SERVERS` (read-only in the UI):

```json
[
  {"id": "github", "title": "GitHub", "transport": "http", "url": "https://mcp.example.com/mcp",
   "headers": {"Authorization": "Bearer <token>"}, "tool_prefix": "gh_", "tools": ["search_issues"],
   "enabled": true},
  {"id": "files", "transport": "stdio", "command": "/usr/local/bin/mcp-files", "args": ["--root", "/srv/docs"],
   "env": {"FILES_TOKEN": "<token>"}, "timeout_ms": 5000, "enabled": true}
]
```

| Field | Meaning |
|---|---|
| `id` | `[a-z0-9][a-z0-9-]{0,39}`; names the server in logs, metrics and the UI |
| `title` | name for people |
| `transport` | `http` (Streamable HTTP), `stdio` (a process the hub starts), `builtin` (a built-in server, e.g. a second copy with another prefix) |
| `url`, `headers` | HTTP endpoint and headers sent with every request; header values are secrets |
| `disable_sse` | do not open the GET notification stream (stateless servers); tool lists then refresh on a timer only |
| `command`, `args`, `env` | stdio process; `env` values are secrets |
| `builtin` | built-in server name for `transport: builtin` |
| `enabled` | connect or not |
| `tools` | allow-list of the server's tool names; empty = all |
| `tool_prefix` | prepended to every tool name at the model: `gh_` + `search` = `gh_search` |
| `private_tools` | server tool names whose arguments and results are logged without content |
| `send_turn_context`, `share_person` | send the turn's station/room (and the recognised person) in `_meta`, see below |
| `timeout_ms` | ceiling of one call; default 15000 for HTTP, 10000 otherwise |
| `arg_defaults` | arguments a tool gets when the model leaves them out: `{"<tool, server name>": {"<argument>": <value>}}`; see below |

The registry is merged by `id`, older place first: built-in, then environment, then the UI. A
record whose id is taken by an older place is shown as "not in effect".

Changes made in the UI apply immediately; the hub reconnects only the servers whose record changed.
A private tool of a server added after start is withheld until the hub restarts (the agent reads
its list of private tools once).

### Tool names

- The name at the model is `tool_prefix` + the server's name, with every character outside
  `[A-Za-z0-9_-]` replaced by `_`. Longer than 64 characters: the tool is dropped.
- The hub's in-process tools keep their names first. Then servers in registry order: a tool whose
  name is already taken is dropped with one warning in the log and marked "name taken" in the UI
  together with the owner. Use `tool_prefix` to keep both.
- The prompt names no tool of an external server: it speaks of "weather tools, if connected",
  "currency rate tools" and so on, and the model picks the tool by its description. Keep the
  descriptions of the servers you add clear about what they do.

### Argument defaults

A server's own defaults are not always what a voice in this home needs: Open-Meteo answers in
km/h unless asked for `wind_speed_unit`. `arg_defaults` adds arguments to a call of a tool (keyed by
its name on the server, without `tool_prefix`) when the model did not set them: a missing key or
`null` gets the default, a value the model set always wins. The model still sees the tool's own
schema and may ask for another unit. Values are any JSON except `null`; argument names look like
JSON Schema property names (`[A-Za-z_$][A-Za-z0-9_.$-]{0,63}`), at most 32 per tool. The hub does not
check them against the tool's schema: a wrong one comes back as the server's validation error,
visible in the turn journal. The UI edits them as JSON on the server's form and shows them on its
page; a change reconnects the server like any other.

### What the model sees

A structured result (`structuredContent` object) is passed to the model as is, like the result of
an in-process tool. Text-only results are passed as `{"output": "<text>"}`. A tool error
(`isError`) is reported to the model as the tool's error text. A server that is down offers no
tools; it never fails the turn. Tool lists are cached and refreshed on `notifications/tools/list_changed`
and every five minutes.

A connection that dies after working (a stdio process exits, an HTTP server restarts) is
reconnected at once, later failures with a growing pause up to a minute. A call that finds its
session forgotten by the server (HTTP 404) waits for the new session and is repeated once; other
broken calls are not repeated, because the server may already have done what was asked.

### Security

- Header and env values never leave the hub: the UI gets `{"set": true}` instead, and saving a
  record with an empty value keeps the stored one, but only while it still goes to the same
  place: headers while the transport and URL are unchanged, env while the transport, command
  and arguments are. A record pointed somewhere else needs its secrets typed again, and **Test**
  of an edited record reuses stored secrets only from records added in the UI.
- stdio processes do not inherit the hub's environment (model keys, HA token). They get `PATH`,
  `HOME`, `LANG`, `LC_ALL`, `TZ`, `TMPDIR`, `SSL_CERT_FILE`, `SSL_CERT_DIR` and their own `env`.
- A stdio record is a command the hub runs on its own machine. The UI refuses to add or test one
  unless `CHESHIRE_MCP_UI_STDIO=true`; records in `CHESHIRE_MCP_SERVERS` are always allowed.
  Both variables are read from the environment only: the Settings page shows them read-only
  and refuses to save them, and a database row with either name is ignored, so a UI admin can
  never turn an admin account into a shell on the hub's machine.
- An HTTP server can see the turn's station, room and time zone only with `send_turn_context`, and
  who is speaking only with `share_person`.

## Turn context in `_meta`

With `send_turn_context`, every `tools/call` carries:

```json
{"_meta": {"io.github.alice-and-cheshire/turn": {
  "device_id": "STATION-1", "station": "Kitchen", "room": "kitchen",
  "person_id": "p1", "person": "Alex", "child": false,
  "time_zone": "Europe/Berlin", "language": "ru"}}}
```

Empty fields are omitted; `person_id`, `person` and `child` only with `share_person`. Servers must
work without it: other MCP clients do not send it. In Go, `turnmeta.From(req.Params.Meta)` parses it.

## Running a built-in on its own: `cheshire-mcp`

```bash
go run ./cmd/cheshire-mcp list
go run ./cmd/cheshire-mcp serve calc                                         # stdio
CHESHIRE_MCP_TOKEN=secret go run ./cmd/cheshire-mcp serve calc -http :8090   # http://host:8090/mcp
make image REGISTRY=registry.example.lan SVC=cheshire-mcp
```

It reads `HOME_TIMEZONE` like the hub (the calculator's "time until"). With `CHESHIRE_MCP_TOKEN`
set, HTTP clients must send `Authorization: Bearer <token>`; `GET /healthz` answers without it.
Logs go to stderr (stdout is the protocol in stdio mode).

Any MCP client can use it, for example Claude Desktop:

```json
{"mcpServers": {"cheshire-calc": {"command": "/usr/local/bin/cheshire-mcp", "args": ["serve", "calc"],
  "env": {"HOME_TIMEZONE": "Europe/Berlin"}}}}
```

With docker compose, `docker compose --profile mcp up -d` (from the repository root,
[docker-compose.yml](../docker-compose.yml)) starts `cheshire-mcp serve calc -http :8090` next to
the hub; register it as
`{"id": "calc-remote", "transport": "http", "url": "http://cheshire-mcp:8090/mcp", "headers": {"Authorization": "Bearer <CHESHIRE_MCP_TOKEN>"}, "tool_prefix": "remote_", "enabled": true}`.

## Recommended external servers

What used to be built in, as servers you run next to the hub. Each is added once on the
**Integrations** page (admin): **Add server**, transport `http`, the URL, the header
`Authorization: Bearer <token>` when the server wants one, optionally an allow-list of tools; or
as a record in `CHESHIRE_MCP_SERVERS`. Leave `send_turn_context` off: none of them reads it. A
server that is down only takes its tools away from the model; the turn goes on without them.

### Our own

Standalone Go servers made from the former built-ins, MIT, each with a Dockerfile (distroless,
linux/amd64), stdio or Streamable HTTP on `/mcp` (`-http :8090`), `GET /healthz`, and an optional
bearer token. The tool names, descriptions and schemas are exactly those the built-ins had, so the
prompt and the turn journal see no difference. Their descriptions and answers are in Russian.

| Server | Tool | Configuration (environment) |
|---|---|---|
| [mcp-berlin-transport](https://github.com/alice-and-cheshire/mcp-berlin-transport) | `transport`: BVG/VBB departures near home and journeys | `BERLIN_TRANSPORT_MCP_TOKEN`; home: `HASS_URL`+`HASS_TOKEN` (`zone.home`) and/or `HOME_LAT`+`HOME_LON`; optional `BVG_STOPS`, `HOME_TIMEZONE` (default `Europe/Berlin`), `BVG_API_URL`, `IPV4_ONLY` |
| [mcp-berlin-events](https://github.com/alice-and-cheshire/mcp-berlin-events) | `berlin_events`: Christmas markets, street festivals, district calendars | `BERLIN_EVENTS_MCP_TOKEN`; optional `HOME_TIMEZONE`, `IPV4_ONLY` |
| [mcp-anekdot](https://github.com/alice-and-cheshire/mcp-anekdot) | `anekdot`: a Russian joke on a topic from anekdot.ru | `ANEKDOT_MCP_TOKEN`; optional `ANEKDOT_URL`, `IPV4_ONLY` |

```json
{"id": "berlin-transport", "title": "Berlin transport", "transport": "http",
 "url": "http://mcp-berlin-transport:8090/mcp", "headers": {"Authorization": "Bearer <token>"}, "enabled": true}
```

The hub still recognises the tool name `anekdot`: the joke is read in full, the ring shows a joke,
and no follow-up is expected after it (with a `tool_prefix` on that server this does not apply).

### Weather: Open-Meteo

[cmer81/open-meteo-mcp](https://github.com/cmer81/open-meteo-mcp) (MIT, Node.js), image
`ghcr.io/cmer81/open-meteo-mcp` (tags follow its releases, e.g. `2.5.1`). Free, no API key for
Open-Meteo itself. Environment: `TRANSPORT=http`, `HOST=0.0.0.0`, `PORT=3000`, `API_KEY=<token>`
(checked as `Authorization: Bearer` or `X-API-Key`); MCP on `/mcp`, health on `GET /health`.
It offers 17 tools; a voice assistant needs two, so allow-list them:

```json
{"id": "open-meteo", "title": "Weather (Open-Meteo)", "transport": "http",
 "url": "http://open-meteo:3000/mcp", "headers": {"Authorization": "Bearer <token>"},
 "tools": ["weather_forecast", "geocoding"], "enabled": true,
 "arg_defaults": {"weather_forecast": {"wind_speed_unit": "ms"}}}
```

`weather_forecast` takes coordinates; the prompt tells the model to find them with the server's own
search (`geocoding`) from `WEATHER_CITY` or the city it was asked about. Its `wind_speed_unit`
(`kmh` by default, `ms`, `mph`, `kn`) is set to metres per second by `arg_defaults`: the prompt
asks for wind in м/с with a word for its strength (штиль … штормовой), and a number the model
does not have to convert is one it does not get wrong.

### Currency rates: Bank of Russia and ECB

- **Bank of Russia:** [atomno-mcp/mcp-cbr-rates](https://github.com/atomno-mcp/mcp-cbr-rates) (MIT,
  Python, PyPI `atomno-mcp-cbr-rates`): `get_rate`, `history_rates`, `key_rate`, `inflation`,
  `statistics`, official CBR feeds, no key. It speaks stdio only, so run it behind
  [supergateway](https://github.com/supercorp-ai/supergateway) (MIT), image
  `supercorp/supergateway:4.4.0-uvx`:
  `--stdio "uvx atomno-mcp-cbr-rates@0.1.12" --outputTransport streamableHttp --stateful --port 8000 --healthEndpoint /healthz`
  (MCP on `/mcp`). Suggested allow-list: `get_rate`, `key_rate`.
- **ECB through Frankfurter:** [anirbanbasu/frankfurtermcp](https://github.com/anirbanbasu/frankfurtermcp)
  (MIT, Python, PyPI `frankfurtermcp`): `get_latest_exchange_rates`, `convert_currency_latest`,
  `get_historical_exchange_rates`, `convert_currency_specific_date`, `get_supported_currencies`
  (and a `greet` test tool: leave it out of the allow-list). It can serve Streamable HTTP itself
  (`MCP_SERVER_TRANSPORT=streamable-http`); behind the same supergateway image it needs no
  settings: `--stdio "uvx --python 3.13 frankfurtermcp@0.5.0" ...`. `FRANKFURTER_API_URL` points it at a
  self-hosted Frankfurter. The Frankfurter project also runs an official hosted MCP server at
  `https://mcp.frankfurter.dev/` (tools `convert`, `get_rates`, `list_currencies`,
  `list_providers`), which can be added directly with transport `http`.

Bitcoin and other crypto rates are not covered any more (the built-in used CoinGecko); web search
still answers them.

### To-do lists: Home Assistant

No separate server: Home Assistant's MCP server (the built-in `home-assistant` record above) offers
the lists of its `todo` domain through Assist (checked against Home Assistant 2026.12):

| Tool | Does | Arguments |
|---|---|---|
| `HassListAddItem` | add an item | `item`, `name` (the list's name or alias) |
| `HassListCompleteItem` | mark an item done | `item`, `name` |
| `HassListRemoveItem` | remove an item | `item`, `name` |
| `todo__get_items` | read a list | `todo_list` (one of the exposed lists), `status` (`needs_action`, `completed`, `all`) |

Together they cover add, list, complete and remove. Not covered: clearing all completed items at
once, and several items in one call (the model calls the tool once per item). The lists must be
**exposed to Assist** (Settings → Voice assistants → Expose), and the names people say should be the
list's name or one of its aliases (for a Russian voice: aliases like «покупки», «дела»). Lists are
created in Home Assistant (Shopping list, Local To-do).

## UI API (admin)

All under `/ui/api/mcp/`, behind the UI login, admin role, JSON POSTs only (same CSRF rule as the
rest of the UI API).

| Endpoint | Body | Answer |
|---|---|---|
| `GET /ui/api/mcp/servers` | — | `{editable, tool_switches, servers: [...], builtins: [names], active: [tool names at the model]}` |
| `POST /ui/api/mcp/servers/save` | `{"server": {...}}` | the list as above; 409 if the id belongs to a built-in or env record, 403 for stdio without `CHESHIRE_MCP_UI_STDIO`, 503 without a store |
| `POST /ui/api/mcp/servers/delete` | `{"id": "…"}` | the list; 404 for anything not added in the UI |
| `POST /ui/api/mcp/servers/test` | `{"server": {...}}` or `{"id": "…"}` | `{ok, error, duration_ms, server, tools: [...]}`; connects, lists tools, disconnects |
| `POST /ui/api/mcp/servers/tool` | `{"id": "…", "tool": "<name on the server>", "enabled": false}` | the list; switches one tool of any server (built-in and env ones too) off or back on; 404 for an unknown server, 400 without a tool name, 503 without a store |

A server in the list has the record's fields (secrets as `{"set": true}`) plus `origin`
(`builtin`, `env`, `store`), `editable`, `enable_key` (built-ins), `shadowed`, `state`
(`disabled`, `connecting`, `ready`, `failing`), `error`, `since`, `listed_at` and `tool_status`:
`[{name, exposed, description, status, owner, private}]` with `status` one of `active`,
`not_listed`, `filtered`, `disabled`, `bad_name`, `collision`, `restart`, and `disabled_tools`.

Tool switches: `disabled_tools` are the tools an admin switched off in the UI. They live apart from
the record (a JSON map `{server id: [tool names]}` under the `mcp_tools_off` key of the store's
`meta` table), so a built-in or env server's tools can be switched off too, and re-saving a UI record
keeps them; deleting a UI record forgets its switches. A switched-off tool gets the status `disabled`
and leaves the model at once; the server is not reconnected. `filtered` (hidden by a hub rule, like
the Assist satellite tools of Home Assistant) and `not_listed` (outside the record's `tools`) are
properties of the record, not switches. `tool_switches` is false without a store.

## Observability

- Span `mcp.call` per call under the agent's `tool <name>` span, attributes
  `cheshire.mcp.server`, `cheshire.mcp.tool`, `cheshire.mcp.outcome`.
- Metrics on `/metrics`: `cheshire_hub_mcp_calls_total{server, tool, outcome}` (`ok`,
  `tool_error`, `error`, `timeout`, `unavailable`) and `cheshire_hub_mcp_servers{state}`.
- Log: one warning when a server becomes unavailable (then debug until it is back), one info when
  it connects, one warning per taken tool name; stdio stderr at debug with `mcp_server`.
- MCP calls appear in the turn journal like in-process tool calls. Arguments and results never go
  into the attributes of `mcp.call` or into metrics.

## Writing a built-in server

Only for what needs nothing but the hub's own clock and data; anything that calls a third-party
service belongs in an external server like the ones above.

1. In the integration package, export `ToolName`, `Description`, `Args`, `Result` and
   `Run(ctx, Args) Result` (see `internal/calc`); the package imports neither ADK nor the MCP SDK.
2. Add it to `builtins` in `internal/mcpserver` (registered with the generic `addTool` in
   `tools.go`), with its setting `CHESHIRE_MCP_<NAME>` in `internal/settings/keys_integrations.go`.
3. Test it in memory with `internal/mcpserver/mcptest` (`Connect`, `Call`, `Same`) and re-take
   `testdata/tools.golden.json` (`go test ./internal/mcpserver -run TestToolsGolden -update`).
