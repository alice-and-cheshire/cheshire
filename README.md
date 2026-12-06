<p align="center"><img src="docs/logo.svg" width="128" alt="Cheshire logo: a grin and a glowing ring"></p>

# Cheshire

Replacement software for the **Yandex Station Midi** (and, in progress, the first-generation
**Station Mini**) together with the server side it talks to. On the speaker no Yandex daemon
runs: wake word, echo cancellation and the LED ring are driven by our own processes, speech is
recognised and synthesised on your own servers, a voice agent (Go, Claude or any
OpenAI-compatible model) answers, and Home Assistant sees every speaker as a device.

It is a personal project that runs one home every day. Code, comments and documentation are in
English; what the speaker says, the agent's prompt and the web UI are in Russian.

Cheshire is not affiliated with or endorsed by Yandex. "Yandex", "Yandex Station" and "Alice" are
trademarks of their owners and are used here only to name the hardware it runs on.

> **Requirements in one line:** a Yandex Station Midi (or Mini 1) **you already have root
> access to**, the proprietary libraries and models copied **from your own device**, a
> Linux/Kubernetes box for the hub, an STT and a TTS server (the compose file can run CPU ones),
> and an LLM (an API key or a local OpenAI-compatible server).
> Gaining root on the speaker and flashing it are out of scope for this repository: see
> [docs/device-access.md](docs/device-access.md).

## Quick start

The hub runs with Docker Compose from a fresh clone; nothing needs a GPU.

```bash
git clone https://github.com/alice-and-cheshire/cheshire.git && cd cheshire
cp .env.example .env              # set a language model; optionally the first admin
docker compose up -d --build      # the hub, SQLite in a named volume
```

Open `http://<host>:9090` and sign in: with `CHESHIRE_ADMIN_USER`/`CHESHIRE_ADMIN_PASSWORD` from
`.env`, or create the first admin with the one-time setup token from
`docker compose logs hub | grep setup_token`. The web UI is in Russian: add your speakers under
**Настройки → Реестр станций** (Settings → Station registry) and check the model, recognition and
synthesis on the **Провайдеры** (Providers) page. Optional
parts are compose profiles, switched on with `COMPOSE_PROFILES` in `.env`:

| Profile | What |
|---|---|
| `postgres` | Postgres instead of SQLite |
| `whisper` | speech recognition on CPU (speaches, faster-whisper) |
| `tts` | speech synthesis on CPU (speaches, a Piper voice; Russian by default) |
| `otel`, `jaeger` | an OpenTelemetry Collector for traces, the turn journal and metrics; Jaeger UI |
| `mcp` | an external MCP server container (`cheshire-mcp`) |

Each profile needs a few lines in `.env`, all in `.env.example`. The full guide (storage and
backups, swapping speech models, MCP servers, OpenTelemetry, upgrades) is
[docs/self-hosting.md](docs/self-hosting.md).

## Architecture

```
 speaker (armhf, Yandex rootfs without Yandex daemons)          your server / k8s
┌──────────────────────────────────────────────────┐        ┌─────────────────────────────────────┐
│ cheshire-audiod  ALSA → VQE/AEC → wake word →    │        │ cheshire-hub                        │
│   (cgo, dlopen    VAD → Opus; mixer, playback    │        │   station sessions, turn routing,   │
│   libyandex_evil, own empty network namespace)   │        │   timers, voices, web UI, metrics   │
│        ▲ unix socket, protobuf                   │  gRPC  │   ├─▶ STT: speaches (whisper)       │
│ cheshired  hub session, LEDs, buttons, clock,    │◀──────▶│   ├─▶ TTS: WebSocket speech stream  │
│   timers and alarms, telemetry, self-update      │ (bidi) │   ├─▶ agent: Claude / Chat Compl.   │
└──────────────────────────────────────────────────┘        │   ├─▶ Home Assistant (REST, MCP)    │
                                                            │   └─▶ MQTT discovery for HA         │
                                                            └─────────────────────────────────────┘
```

- **cheshired** (`cmd/cheshired`, pure Go) keeps one long-lived gRPC stream (Connect,
  HTTP/2) to the hub, drives the LED ring, buttons and the clock display, rings alarms on
  its own, and installs signed updates with automatic rollback.
- **cheshire-audiod** (`cmd/cheshire-audiod`, Go + cgo) captures the microphones, runs
  Yandex's VQE and wake-word models through `dlopen` of the library from the device, and
  streams Opus to the hub. It runs without network access.
- **cheshire-hub** (`cmd/cheshire-hub`) owns the turn: end-of-speech detection, STT, the
  agent with its tools (smart home, timers, music, web search, plus any MCP servers you add: weather,
  currency rates…), sentence-by-sentence
  TTS, barge-in, announcements from Home Assistant, a web UI with turn journal and
  telemetry, Prometheus metrics and OpenTelemetry traces.

The protocol is protobuf everywhere (`proto/`, generated code in `gen/`).

## Repository layout

| Path | What |
|---|---|
| `cmd/` | entry points: hub, station daemons, MCP server, diagnostics (`yevil-check`, `alice-models`, `ecapa-check`, …) |
| `internal/` | everything else, by domain: `audio/`, `station/`, `hub/`, `agent/`, `speech/`, `hass/`, … |
| `proto/`, `gen/` | protocol and generated Go code (`make gen`) |
| `web/` | the hub's web UI (React + Vite); built into `internal/hub/ui/dist` |
| `firmware/` | overlay and scripts that build a quiet rootfs from **your own** stock image |
| `toolchain/` | armhf cross toolchain (Debian bookworm, glibc 2.36 as on the device) |
| `tools/` | speech quality and voice end-to-end tests |
| `docs/` | design, hardware notes, operations, UI API |

## What you need from your own device

None of Yandex's binaries or models are in this repository, and they never go into build
artifacts. Copy them from your speaker:

- `libyandex_evil.so` and `libtflite.so` (VQE, spotters, TFLite);
- the spotter, VQE, ASR and `bio_lingware` models, plus `features_config.json` next to the
  ECAPA voiceprint model;
- for the context command models, a `words.txt` map you write from the model's own
  `flags.txt` ([docs/alice-models.md](docs/alice-models.md));
- for `firmware/build-rootfs.sh`, your firmware's `rootfs.ext4`.

The list with paths is in [docs/device-access.md](docs/device-access.md).

## Build

Requirements: Go 1.26, Docker (cross builds, proto generation without a local `buf`),
Node.js only to rebuild the web UI.

```bash
make test                                   # go vet + go test -race
make web                                    # web UI: check, test, build into internal/hub/ui/dist
make gen                                    # buf generate → gen/go
make device VERSION=dev                     # station binaries → out/device (armhf, in Docker)
make image REGISTRY=registry.example.lan SVC=cheshire-hub   # linux/amd64 image, pushed
```

Music is optional. The hub image can bundle Soloist, Spotify's own proprietary headless Connect
client, from `out/soloist`. It is not in the repository and the repository does not say where to
download it: availability and terms are Spotify's, a build expires after 90 days, and it also
needs `SOLOIST_API_KEY` from a Spotify Premium account plus a Spotify Web API app whose redirect
URIs list `<CHESHIRE_PUBLIC_URL>/spotify/callback` ([docs/spotify.md](docs/spotify.md)). Without it the image still builds and music is simply off;
if you cannot get Soloist, treat Spotify as a feature of the author's own setup.

## Run the hub

### With Docker Compose

See [Quick start](#quick-start) and [docs/self-hosting.md](docs/self-hosting.md). Settings,
users, stations, providers and MCP servers are edited in the web UI and stored in the hub's
database (SQLite in the `cheshire-data` volume by default, or Postgres); they take effect after
the restart the UI offers. Anything set in `.env` wins over the UI and is shown there read-only.
State lives in the volume at `/data/cheshire`: the database and the generated `secret.key` that
encrypts secrets in it. Back up both.

### Login

The web UI requires a login. Without `CHESHIRE_ADMIN_USER`/`CHESHIRE_ADMIN_PASSWORD` the first
start logs a one-time setup token, and the UI asks for it to create the first admin. With OIDC
configured, the provider is the only way in: no passwords and no setup token, and the first user
who signs in with the admin role becomes the admin (`CHESHIRE_PASSWORD_LOGIN=true` is the
break-glass switch that turns password login back on). Admins
manage users (role admin or member, each optionally linked to a person the hub knows by voice;
members see only their own person), settings and stations; members control the stations. Login
with any OpenID Connect provider (Keycloak, Authentik, …) is configured with `OIDC_ISSUER`,
`OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `CHESHIRE_PUBLIC_URL` and a roles claim. Scripts and
Home Assistant use personal API tokens (`Authorization: Bearer chs_…`), also for
`HubService/Announce`. `CHESHIRE_AUTH=off` turns login off for a trusted network. Recovery:
`printf '%s\n' "$PASSWORD" | cheshire-hub user passwd admin` (with OIDC, together with
`CHESHIRE_PASSWORD_LOGIN=true`).

### From the environment only (Kubernetes)

Every setting is also an environment variable, and the environment always wins over the
database, so a deployment that configures the hub entirely by env keeps working. The minimum
is `SPEACHES_URL`, `TTS_URL` and a model key, plus a writable, persistent `CHESHIRE_DATA_DIR`
(default `/data/cheshire`) and a login choice. `CHESHIRE_STATIONS='STATION-1:Bedroom:bedroom:<token>;…'`
pins the station registry to the environment (read-only in the UI). Settings are read from the
environment directly and never copied, so removing a variable restores the default. On the
first start the hub copies the station registry and the files it used before the database (voice
profiles, memory, schedule owners, the Spotify token) into the database and never modifies those
files; see
[docs/operations.md](docs/operations.md) for the import, backups and the full table.

In the UI, settings are grouped by page: **Providers** (model, STT, TTS, web search),
**Integrations** (Home Assistant and MQTT, Spotify, MCP servers) and **Settings** (home,
stations, voices, behaviour, login, observability). To move an env-configured deployment to
the UI: `cheshire-hub settings import-env -dry-run`, then `cheshire-hub settings import-env`
(copies the current values into the database, secrets encrypted, printing key names only; the
data directory, secret key, log level, OTLP and login/OIDC stay in env), remove those variables
from the deployment and restart. While a variable is still set it wins, and the UI says so.

Upgrading a hub that ran before the database: `CHESHIRE_DATA_DIR` must be a persistent volume
(not an `emptyDir`, and not the image's own read-only `/data/cheshire` under
`readOnlyRootFilesystem`; the hub refuses to start and names the variable). A lost database
re-imports the old files on the next start and silently drops everything written since. The
files are never written back, so an older image started after the upgrade does not see changes
made in the meantime. `CHESHIRE_AUTH` defaults to `required`: choose a login
(`CHESHIRE_ADMIN_USER` + `CHESHIRE_ADMIN_PASSWORD`, OIDC, or `CHESHIRE_AUTH=off`) in the same
rollout.

Optional: `HASS_URL` + `HASS_TOKEN` (smart home tools, room of each station),
`MQTT_BROKER` (Home Assistant entities through MQTT discovery), `WEATHER_CITY` (the home city),
`TAVILY_API_KEY` (web search), `UPDATE_MANIFEST_URL` (station updates), Spotify and OTLP (traces,
e.g. into Langfuse). Weather, currency rates, Berlin public transport and events, jokes come from
external MCP servers you add on the Integrations page; to-do lists from Home Assistant's own MCP
server ([docs/mcp.md](docs/mcp.md#recommended-external-servers)).

The TTS the author runs is **Qwen3-TTS 12Hz 1.7B Base**
([Qwen/Qwen3-TTS-12Hz-1.7B-Base](https://huggingface.co/Qwen/Qwen3-TTS-12Hz-1.7B-Base)) with a
Russian LoRA that honours stress marks
([sknyazev/qwen3-tts-12hz-1.7b-ru-stress-gguf](https://huggingface.co/sknyazev/qwen3-tts-12hz-1.7b-ru-stress-gguf)),
served by vLLM-Omni behind a small proxy that adds stress marks; any server speaking the same
WebSocket `/v1/audio/speech/stream` protocol works.

The hub listens on `:9090` for station streams, the web UI, `/healthz` and `/metrics`. Put it
behind a reverse proxy that speaks gRPC to the backend (long read timeouts) and terminates TLS;
keep `/metrics` on the LAN. One replica only: SQLite has one writer and station sessions live
in memory.

## Run a station

On a speaker you have root on, put the binaries into `/data/cheshire/bin` (for example
`make device-install STATION=root@192.0.2.10`) and start `cheshired` at boot with the hub
address and the station's id:

```bash
cheshired -hub https://hub.example.lan -device STATION-1
# or CHESHIRE_HUB / CHESHIRE_DEVICE; -token-file / CHESHIRE_TOKEN_FILE, default /data/cheshire/identity/token
```

Without a token the station asks to be paired: its clock shows a six-digit code and the hub says
it; approve it in the web UI (Settings → Stations) with a name and a room, and the hub sends the
station its token, which it keeps in the token file. A token from the hub's station registry
written to that file by hand works as before.

`cheshired` starts and supervises `cheshire-audiod` itself. `firmware/build_launch.py` builds
a `launch.json` for the stock launcher, `firmware/overlay/etc/init.d/S98cheshire` does the
same for a rebuilt rootfs. Mini 1 specifics: [docs/mini-port.md](docs/mini-port.md).

Updates: `make update-keygen` creates your signing key in `out/update-private.key`. The source
holds no public key: `make device` derives it from that file (or takes `UPDATE_PUBKEY=<hex>`)
and builds it into `cheshired`; a `cheshired` built without one runs but never installs an
update. `make update-publish VERSION=… S3_BASE=…` builds, signs and uploads a bundle and
manifest to any S3-compatible bucket, and the hub offers it to the stations
(`UPDATE_MANIFEST_URL`). Keep the same key: stations reject bundles signed by another one.

## Documentation

- [docs/design.md](docs/design.md) — architecture and decisions
- [docs/self-hosting.md](docs/self-hosting.md) — running the hub with Docker Compose (in English)
- [docs/architecture.md](docs/architecture.md) — storage, users, MCP and providers (in English)
- [docs/providers.md](docs/providers.md) — LLM, speech recognition and synthesis providers (in English)
- [docs/mcp.md](docs/mcp.md) — integrations as MCP servers, the registry, `cheshire-mcp` (in English)
- [docs/plan.md](docs/plan.md) — phases
- [docs/hardware.md](docs/hardware.md) — what is known about the Midi hardware
- [docs/mini-port.md](docs/mini-port.md), [docs/mini1-led-registers.md](docs/mini1-led-registers.md) — the Station Mini 1
- [docs/alice-models.md](docs/alice-models.md) — Yandex models used on the speaker
- [docs/operations.md](docs/operations.md) — configuration, UI, metrics, logs
- [docs/ui-api.md](docs/ui-api.md) — the web UI's JSON API
- [docs/spotify.md](docs/spotify.md), [docs/ha-notifications.md](docs/ha-notifications.md), [docs/speech-quality.md](docs/speech-quality.md)

## License

MIT, see [LICENSE](LICENSE). The license covers this repository only. Yandex's libraries,
models and firmware are not part of it and are not distributed here.
