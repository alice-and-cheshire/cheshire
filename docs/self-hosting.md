# Self-hosting the hub with Docker Compose

This guide runs `cheshire-hub` and, optionally, everything around it (database, speech
recognition, speech synthesis, OpenTelemetry, an external MCP server) with the
[docker-compose.yml](../docker-compose.yml) at the repository root. Nothing in it needs a GPU.

The speakers themselves are not covered here: they need root access and files from your own
device ([device-access.md](device-access.md)), and connect to the hub as described in the
[README](../README.md#run-a-station).

## Requirements

- Docker with Compose v2.24 or newer (`docker compose version`).
- The hub itself is one small Go process; the `whisper` and `tts` profiles need 1–2 GB of RAM
  more, depending on the models.
- A language model: an Anthropic API key, an OpenAI-compatible API, or a local server such as
  Ollama or vLLM ([providers.md](providers.md)).

## Quick start

```bash
git clone https://github.com/alice-and-cheshire/cheshire.git
cd cheshire
cp .env.example .env
$EDITOR .env                      # a language model; optionally the first admin
docker compose up -d --build      # builds the hub image from this checkout
docker compose logs -f hub
```

Open `http://<host>:9090`. If you uncommented `CHESHIRE_ADMIN_USER` and
`CHESHIRE_ADMIN_PASSWORD` (8+ characters) in `.env`, sign in with them. Otherwise, or if only one
of them is set or the password is too short (the log says so), the log prints a one-time setup
token (`docker compose logs hub | grep setup_token`) and the web UI asks for it to create the
first admin. With OIDC configured there are neither: the first user who signs in through the
provider with the admin role becomes the admin.

What happens on the first start:

- the database (`cheshire.db`, SQLite) and `secret.key` are created in the `cheshire-data` volume,
  and the schema migrations run;
- settings from `.env` are read from the environment and are not copied; to move them into the
  database and edit them in the UI, see [Moving settings out of `.env`](#moving-settings-out-of-env);
- the built-in calculator MCP server starts inside the hub (weather, currency rates and the like
  are external servers you add later, see [MCP servers](#mcp-servers));
- a missing model, STT or TTS does not stop the hub: it logs a warning for each and answers with
  fallback phrases until you configure them.

Then, in the web UI. It is in Russian; this guide gives the English meaning with the Russian
label in parentheses:

1. **Settings → Station registry** (**Настройки → Реестр станций**): add each speaker. The hub
   shows its token once; put it on the speaker ([README](../README.md#run-a-station)).
2. **Providers** (**Провайдеры**): check the model, recognition and synthesis with **Test**
   (**Проверить**); save changes there and restart from the page. The **Web search**
   (**Веб-поиск**) card holds the Tavily key.
3. **Integrations** (**Интеграции**): the Home Assistant card (URL, token, MQTT broker), the
   Spotify card (app keys, Soloist key, account link) and the MCP servers with their tools. A new
   Home Assistant URL or token reconnects its MCP server at once.
4. **Users** (**Пользователи**): more people, as admins or members.

The **Settings** (**Настройки**) page keeps the rest: home city, coordinates and time zone,
stations, voices, behaviour, built-in MCP servers, login and the turn journal. Settings take
effect after a restart (the UI offers it). A value set in `.env` always wins and is shown
read-only in the UI.

### Moving settings out of `.env`

A hub configured through `.env` can move those values into the database once and edit them in the
UI from then on:

```bash
docker compose exec hub /cheshire-hub settings import-env -dry-run   # key names only, never values
docker compose exec hub /cheshire-hub settings import-env
docker compose exec hub /cheshire-hub settings list -set
```

It copies the current value of every setting that may live in the database (secrets encrypted,
old names stored under the new ones) and skips what has to stay in the environment: the data
directory, secret key, log level, listen address, OTLP export, login and OIDC, and
`CHESHIRE_MCP_SERVERS`. Running it again changes nothing. Then remove the moved variables from
`.env` and `docker compose up -d`: until a variable is removed it still wins, and the UI marks
such keys "окружение · в базе тоже" (environment, also stored).

## Profiles

Optional parts are compose profiles. Turn them on in `.env`, comma-separated:

```bash
COMPOSE_PROFILES=whisper,tts,otel
```

or for one command with `--profile <name>`. Each profile also needs a few lines in `.env` that
tell the hub where to find it; they are in `.env.example`, commented out.

| Profile | Starts | Set in `.env` |
|---|---|---|
| `postgres` | Postgres 17 | `POSTGRES_PASSWORD`, `CHESHIRE_DATABASE_URL`, `CHESHIRE_SECRET_KEY` |
| `whisper` | speaches (faster-whisper) for speech recognition | `STT_URL`, `STT_MODEL` |
| `tts` | speaches with a Piper voice for speech synthesis | `TTS_PROVIDER`, `TTS_URL`, `TTS_MODEL`, `TTS_VOICE`, `TTS_SAMPLE_RATE` |
| `otel` | OpenTelemetry Collector that prints what it receives | `OTEL_EXPORTER_OTLP_ENDPOINT` |
| `jaeger` | Jaeger UI for the traces (with `otel`) | `OTELCOL_CONFIG=collector-jaeger.yaml` |
| `mcp` | `cheshire-mcp`, an MCP server in its own container | `CHESHIRE_MCP_TOKEN` |

After changing `.env`, run `docker compose up -d` again: compose recreates what changed.

## Storage

**SQLite** (default): the database and `secret.key` live in the `cheshire-data` volume. Back up
both together: `secret.key` encrypts the API keys and tokens stored in the database, and without
it they are lost (the hub then treats them as unset and logs which ones).

```bash
docker compose stop hub
docker run --rm -v cheshire_cheshire-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/cheshire-data.tgz -C /data .
docker compose start hub
```

**Postgres** (`postgres` profile): uncomment the storage block of `.env.example`. With Postgres
`CHESHIRE_SECRET_KEY` is required (`openssl rand -base64 32`), because the hub cannot rely on
its data volume there; keep it next to your database backups.

The move to Postgres in more detail, the import from older file-based hubs and recovery commands
(`cheshire-hub user passwd`, `cheshire-hub import`) are in [operations.md](operations.md)
(in Russian).

### Moving from SQLite to Postgres

`cheshire-hub store copy` copies everything the hub keeps (settings, users, people and voices,
memory, stations, tokens, MCP servers, the turn journal) from its SQLite file into an empty Postgres
database, then checks the copy. Run it before `CHESHIRE_DATABASE_URL` is in `.env`: the command reads
the source from the hub's environment, the same way the hub does.

```bash
docker compose stop hub
# back up the volume (see above); unless CHESHIRE_SECRET_KEY is already in .env, copy the
# generated key out of the volume: the hub needs it in .env with Postgres
docker compose run --rm --no-deps --entrypoint cat hub /data/cheshire/secret.key
#   -> CHESHIRE_SECRET_KEY=<that value> in .env, and POSTGRES_PASSWORD=<yours>
docker compose --profile postgres up -d postgres
docker compose run --rm hub store copy -dry-run \
  -to 'postgres://cheshire:<POSTGRES_PASSWORD>@postgres:5432/cheshire?sslmode=disable'
docker compose run --rm hub store copy \
  -to 'postgres://cheshire:<POSTGRES_PASSWORD>@postgres:5432/cheshire?sslmode=disable'
# now set CHESHIRE_DATABASE_URL in .env and add postgres to COMPOSE_PROFILES
docker compose up -d
```

`-dry-run` writes nothing and prints how many rows each table would get. The copy prints table
names and row counts only, never values. It moves encrypted values as they are (the same key decrypts
them in Postgres), runs in one transaction, compares row counts and table digests, and checks that
the stored secrets decrypt with your key. It refuses a target that has any data. A target that
already has the schema but no data (the hub was started against it, or an earlier copy failed)
needs `-force`. The SQLite file stays in the `cheshire-data` volume as your backup: removing
`CHESHIRE_DATABASE_URL` from `.env` brings the hub back to it as it was at the copy.

## Speech

### Recognition (`whisper`)

```bash
COMPOSE_PROFILES=whisper
STT_URL=http://speaches:8000/v1
STT_MODEL=Systran/faster-whisper-small
```

On start, the one-shot `whisper-model` container asks speaches to download `STT_MODEL` into the
`speaches-models` volume (once; the first time takes a few minutes, see
`docker compose logs whisper-model`). `faster-whisper-small` is a compromise for CPUs; on a
faster machine `Systran/faster-whisper-medium` or `deepdml/faster-whisper-large-v3-turbo-ct2`
recognise noticeably better. Change `STT_MODEL` and run `docker compose up -d` again.

The hub's recognition defaults are Russian: `STT_LANGUAGE=ru` and a built-in Russian prompt with
the command vocabulary. For another language set `STT_LANGUAGE` (or `auto`) and `STT_PROMPT=off`.

### Synthesis (`tts`)

```bash
COMPOSE_PROFILES=whisper,tts
TTS_PROVIDER=openai
TTS_URL=http://speaches:8000/v1
TTS_MODEL=speaches-ai/piper-ru_RU-irina-medium
TTS_VOICE=irina
TTS_SAMPLE_RATE=22050
```

The default is a [Piper](https://github.com/rhasspy/piper) voice: small (about 60 MB), fast on any
CPU, and available in Russian. It is the same speaches container as for recognition;
`tts-model` downloads `TTS_MODEL` on start. To swap it:

| Want | Set |
|---|---|
| another Piper voice (`speaches-ai/piper-<lang>_<REGION>-<name>-<quality>` on Hugging Face) | `TTS_MODEL`, `TTS_VOICE=<name>`; `TTS_SAMPLE_RATE=22050` for `low`/`medium`/`high`, `16000` for `x_low` |
| Kokoro, better English and other languages, no Russian | `TTS_MODEL=speaches-ai/Kokoro-82M-v1.0-ONNX`, `TTS_VOICE=af_heart`, `TTS_SAMPLE_RATE=24000` |
| OpenAI's API | `TTS_URL=https://api.openai.com/v1`, `TTS_API_KEY`, `TTS_MODEL=gpt-4o-mini-tts`, a voice, `TTS_SAMPLE_RATE=24000`; drop the `tts` profile |
| any other OpenAI-compatible server (Kokoro-FastAPI, LocalAI, …) that returns `response_format: pcm` | `TTS_URL`, `TTS_MODEL`, `TTS_VOICE` and the rate it speaks at |
| the best Russian quality (GPU) | a Qwen3-TTS server with the streaming protocol: `TTS_URL=ws://…/v1/audio/speech/stream`, `TTS_VOICE`; see [providers.md](providers.md) |

The hub resamples whatever rate `TTS_SAMPLE_RATE` names to the speakers' 24 kHz. **Providers →
Test** in the UI checks a change before you save it: it synthesises a test phrase and recognises
it again.

## Language model

One of the blocks in `.env.example`, or the **Providers** page. Claude needs `LLM_API_KEY` (an
`sk-ant-…` key alone is enough); any OpenAI-compatible server needs `LLM_PROVIDER=openai`,
`LLM_BASE_URL` and `LLM_MODEL`. An Ollama on the Docker host is
`LLM_BASE_URL=http://host.docker.internal:11434/v1` (on Linux add
`extra_hosts: ["host.docker.internal:host-gateway"]` to the hub service). Details and the
older variable names: [providers.md](providers.md).

## MCP servers

The hub's own tools (timers, alarms, volume, intercom, music, smart-home control, web search)
always run inside the hub. The other integrations are MCP servers. The calculator is built in and
runs **inside the hub**, in process (`CHESHIRE_MCP_CALC=false` turns it off); Home Assistant's own
`/api/mcp` is added when `HASS_URL` and `HASS_TOKEN` are set, and brings the to-do lists with it.

Weather, currency rates, Berlin transport and events, jokes: run the servers listed in
[mcp.md, Recommended external servers](mcp.md#recommended-external-servers) next to the hub and add
them on the **Integrations** page (or in `CHESHIRE_MCP_SERVERS`). Any other MCP server (stdio or
Streamable HTTP) is added the same way. The `mcp` profile shows the HTTP case with `cheshire-mcp`,
the calculator as a separate server:

```bash
COMPOSE_PROFILES=mcp
CHESHIRE_MCP_TOKEN=<a long random string>
CHESHIRE_MCP_SERVE=calc
```

then on the Integrations page add a server with transport `http`, URL
`http://cheshire-mcp:8090/mcp`, header `Authorization: Bearer <the token>` and a tool prefix such
as `remote_`, press **Test**, and save. Registry format and options: [mcp.md](mcp.md).

## Observability

Without any OpenTelemetry settings the hub exports nothing: no connections, no buffers, no log
lines about it. Its Prometheus metrics are always on `http://<host>:9090/metrics`.

The `otel` profile starts an OpenTelemetry Collector
([deploy/otel/collector.yaml](../deploy/otel/collector.yaml)) that receives:

- **traces** over OTLP (gRPC on 4317, HTTP on 4318): a `turn` span per spoken request with `stt`,
  `agent.run`, `llm.call`, `tool <name>`, `mcp.call` and `tts` under it, plus `selftest`,
  `announce` and others;
- **logs**: the turn journal, one OTLP log record per turn with instrumentation scope
  `cheshire/hub/turns` and event name `cheshire.turn`; its body is the JSON of the turn
  (transcript, answer, route, timings, tools), linked to the turn's trace. The hub's own runtime
  log stays on stdout (`docker compose logs hub`);
- **metrics**: the collector scrapes the hub's `/metrics` every 30 s. Station metrics (Wi-Fi,
  temperature, audio pipeline) reach the hub over the station connection and are part of it.

```bash
COMPOSE_PROFILES=otel
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4317
```

`docker compose logs -f otel-collector` shows one line per batch; `OTELCOL_DEBUG_VERBOSITY=detailed`
prints every span, log record and data point. For a trace UI add the `jaeger` profile and
`OTELCOL_CONFIG=collector-jaeger.yaml`, then open `http://localhost:16686` and pick the service
`cheshire-hub`.

To send the data somewhere real, edit the exporters in `deploy/otel/collector.yaml` (any OTLP
backend, Tempo, Loki, ClickHouse, Prometheus remote write), or skip the collector and point the hub
at your own endpoint:

| Variable | Meaning |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | traces and turn journal; empty = no export |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` | one signal only |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `grpc` (default, port 4317) or `http/protobuf` (port 4318) |
| `OTEL_EXPORTER_OTLP_HEADERS` | e.g. an API key of a hosted backend |
| `OTEL_SERVICE_NAME` | `service.name`, default `cheshire-hub` |
| `OTEL_RESOURCE_ATTRIBUTES` | extra resource attributes, e.g. `deployment.environment.name=home` |
| `OTEL_SDK_DISABLED` | `true` turns export off |

Note that the hub's default protocol is gRPC, not the OpenTelemetry default `http/protobuf`. If
the collector is unreachable, spoken requests are not slowed down (export runs in the background)
and the hub logs one `OTLP export failed` warning a minute.

The turn journal itself needs none of this: the hub keeps every turn in its own database (table
`turns`, SQLite or Postgres) and the web UI reads it from there; `CHESHIRE_TURN_RETENTION`
(default `2160h` = 90 days, `0` = forever) bounds it. Microphone recordings of the last 50 turns
stay in memory only. The OTLP log record per turn is an extra copy for your own backend. A hub
that used to read the journal from ClickHouse copies it once with
`cheshire-hub import turns-clickhouse` ([operations.md](operations.md)).

### LLM traces in Langfuse

The agent's model calls are spans that follow the OpenTelemetry GenAI conventions plus Langfuse's
own attributes, so [Langfuse](https://langfuse.com) shows each turn as a trace named after its
route, the model calls as generations (model, tokens incl. cache, cost), tools as tool
observations, conversations as sessions and recognised people as users. There is no compose
profile for Langfuse: it needs its own Postgres, ClickHouse, Redis and S3 storage, which is more
than this stack wants to carry. Run it elsewhere (or use Langfuse Cloud) and point traces at it.

Langfuse takes OTLP over HTTP only, at `<host>/api/public/otel`, with basic auth made of the
project's public and secret key. Langfuse as the only traces destination, no collector:

```bash
OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=https://langfuse.example.lan/api/public/otel/v1/traces
OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_TRACES_HEADERS=Authorization=Basic%20<base64 of pk-lf-…:sk-lf-…>,x-langfuse-ingestion-version=4
```

(`echo -n 'pk-lf-…:sk-lf-…' | base64` gives the value.) The turn journal records are logs and
are not sent there; add `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` for a collector if you want them.

Langfuse *and* another backend: keep the hub pointed at the collector (`otel` profile) and use
`OTELCOL_CONFIG=collector-langfuse.yaml` with `LANGFUSE_OTLP_ENDPOINT` (without `/v1/traces`) and
`LANGFUSE_AUTH` (the base64 string) in `.env`; the collector fans the traces out. The hub never
holds more than one traces exporter.

Texts are off by default. `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=true` adds the
messages of each turn (what was said, tool calls and results, the answer) to the generations and
the turn. The system prompt and earlier turns are never sent, and a personal turn (one that used
the hub's memory of a person) carries no texts at all ([operations.md](operations.md)).

## Exposing the hub

One port, `9090`, serves the speakers (gRPC over HTTP/2), the web UI, `HubService` and
`/metrics`. On a home LAN the speakers can talk to `http://<host>:9090` directly. Behind a reverse
proxy with TLS, make sure it speaks HTTP/2 (gRPC) to the hub and allows long-lived streams, and
keep `/metrics` on the LAN: it has no login. Set `CHESHIRE_TRUSTED_PROXIES` to the proxy's address
(or CIDR): the login attempt limit then counts each client by `X-Forwarded-For` instead of putting
everyone behind the proxy into one bucket.

`CHESHIRE_AUTH=off` removes the web UI login entirely: everybody who reaches the port is an admin.
Use it only on a network you trust. Scripts and Home Assistant use personal API tokens from the
**Profile** (**Профиль**) page (`Authorization: Bearer chs_…`).

## Upgrading

```bash
git pull
docker compose up -d --build
```

Migrations run at start. A database written by a newer hub is refused by an older one, so take a
backup before upgrading if you might go back.

## Troubleshooting

| Symptom | Look at |
|---|---|
| The hub restarts in a loop | `docker compose logs hub`: a bad setting stops it with exit code 2 and names the variable |
| Forgot the admin password | `printf '%s\n' 'new password' \| docker compose exec -T hub /cheshire-hub user passwd admin` |
| Speakers answer with a beep or a stock phrase | **Providers** page: which provider is not configured or failing; `docker compose logs speaches` |
| `whisper-model` or `tts-model` exited with an error | the model id in `.env` (`STT_MODEL`, `TTS_MODEL`) and the network access of `speaches` to huggingface.co |
| Nothing in the collector | `OTEL_EXPORTER_OTLP_ENDPOINT` in `.env`, and `docker compose up -d` after changing it |
