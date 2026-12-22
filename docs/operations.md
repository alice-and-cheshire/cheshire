# Cheshire: operations, UI and monitoring

## Web UI

The hub's root (e.g. `https://hub.example.lan/` on the home network) serves the frontend from
`web/`, built into `internal/hub/ui/dist` and embedded into the binary (`/` and unknown paths get
`index.html` without caching, `/assets/*` is cached for a year). Data is a JSON API under
`/ui/api/`, the contract is [ui-api.md](ui-api.md): an overview of the hub and the stations,
telemetry history for a day, the turn journal with microphone recordings, WARN/ERROR from the
stations, actions (say, volume, stop, display, listen, update). The hub card shows the TTS → STT
self-test, the phrase cache and the synthesis fallbacks; a station card shows do-not-disturb (a
toggle), what is ringing (buttons «Стоп» and «Отложить»), noise and the sleep timer, the repeat
days of alarms and who set them; the turn journal shows who spoke, their age and gender as
estimated by the speaker, child mode, counteractivation, the noise reducer and ultrasound. The
People page (`#/people`) is the voices: the list, enrolment on a station, the "child" flag, what a
person asked to be remembered (forget one item or everything), deleting a person entirely.

Login to the UI is by password or an OIDC provider, with the roles admin and member (section
"Storage, login and users" below); an admin also sees Users, Providers, Integrations and
Settings, and everyone has a Profile (password and API tokens). The settings from the database
are spread over pages:

- **Providers** (`#/providers`): an index of four rows (model, STT, TTS, web search) with the
  current choice and self-test state; each opens its own page (`#/providers/llm` …) with the form
  (`LLM_*` and the legacy names only when set, `STT_*`, `TTS_*`, `TAVILY_API_KEY`,
  `TAVILY_SEARCH_DEPTH`, `ALICE_MAX_SEARCHES`, `ALICE_CONVERSATION_IDLE` next to the model) and
  «Проверить» for the values typed in;
- **Integrations** (`#/integrations`): an index of Home Assistant, Spotify and every MCP server
  with a status chip and a one-line summary, and «Добавить MCP-сервер» (`#/integrations/new`).
  Home Assistant (`#/integrations/home-assistant`): REST, MCP and MQTT state, «Подключение»
  (`HASS_URL`, `HASS_TOKEN`; a change reconnects its MCP server at once), «MQTT» (`MQTT_*`, after
  a restart) and the tools of its MCP server with a switch per tool. Spotify
  (`#/integrations/spotify`): the accounts (person, default, «Привязать заново», «Подключить
  колонки», «Отвязать»; docs/spotify.md, "Several accounts"), Connect devices with their Soloist
  stream, the app keys and `SOLOIST_API_KEY`. Every MCP server has its page
  (`#/integrations/mcp/<id>`): state, last error, tools with switches, test; servers added in the
  UI are edited, switched off and deleted there, the built-in calculator shows its enable setting
  (`CHESHIRE_MCP_CALC`, after a restart). A switched-off tool leaves the model at once, for any
  server including the built-ins (docs/mcp.md, "Tool switches"). GitHub
  (`#/integrations/github`): the token and the issue settings of problem reports (section
  "Problem reports" below);
- **Жалобы** (`#/reports`): problem reports with their status and issue link; a draft or a
  failed one opens as an editor with «Отправить в GitHub», «Отклонить» and «Удалить». A turn
  page (`#/turns/<id>`) has «Сообщить о проблеме», which builds a report from that turn;
- **Settings** (`#/settings`): an index of groups (home, stations with the station registry,
  voice, behaviour, built-in MCP servers, login, observability, environment-only); each group is
  its own page (`#/settings/<group>`).

Every nested page has breadcrumbs, and every form section its own «Сохранить» with a «не
сохранено» chip while it has edits (the browser asks before leaving such a page). Fields are
labelled in Russian; the setting name and where the value comes from (из окружения — только
чтение, сохранено, по умолчанию) are small text next to the label. A stored secret is never shown:
«Заменить» opens an input, «Стереть» removes it on save. The «нужен перезапуск» bar with
«Перезапустить хаб» stays where saved values wait for a restart.

A key set by the environment is read-only on any of these pages («из окружения — только
чтение»); if the database already holds its own value under it, the note says «в базе есть своё,
заработает без переменной». Secrets are write-only. POST accepts only `application/json` and
answers 403 to `Sec-Fetch-Site: cross-site`: a form from another site does nothing. The JSON
never contains station tokens, the Spotify refresh token, secret values or hashes. The old
`/debug/` and `/display/` are gone.

Spotify is linked through `/spotify/login` (admin only; the callback is `CHESHIRE_PUBLIC_URL` +
`/spotify/callback`, which the Spotify app must list as a redirect URI): the hub issues a one-time
`state` for 10 minutes, the `/spotify/callback` without it is rejected, and a failed code exchange
does not touch the previous token. The link status is in `overview.spotify`.

## Hub environment

Read once at start: the environment over the settings from the database (the Settings, Providers
and Integrations pages); the environment wins. Garbage in a number or a duration fails the start
with the variable's name. Each variable is a key of the `internal/settings` catalog
(`docs/architecture.md` §3); the main ones are here. The storage and login variables are in the
section below.

| Variable | Default | What |
|---|---|---|
| `CHESHIRE_STATIONS` | empty: the registry from the database (UI) | `id:name:room:token;…`, the order is the order of the stations in the UI; when set it wins over the registry in the database, is read-only in the UI, and pairing stations from the UI does not work |
| `LISTEN_ADDR` | `:9090` | station gRPC, UI, `/metrics` |
| `CHESHIRE_LOG_LEVEL` | `info` | `trace\|debug\|info\|warn\|error` |
| `CHESHIRE_HUB_VERSION` | the image version (`-X main.version`, `make image` sets `IMAGE_TAG`) | for the UI and `service.version` |
| `STT_URL` (`SPEACHES_URL`), `STT_MODEL` (`SPEACHES_MODEL`), `STT_API_KEY`, `STT_LANGUAGE`, `STT_PROMPT` | —, `deepdml/faster-whisper-large-v3-turbo-ct2`, —, `ru`, built-in | STT: an OpenAI-compatible `/v1/audio/transcriptions`, e.g. speaches `http://stt.example.lan:8000/v1`; without an address the hub starts and recognition is "not configured" ([providers.md](providers.md)) |
| `TTS_URL`, `TTS_VOICE`, `TTS_PROVIDER`, `TTS_MODEL`, `TTS_API_KEY`, `TTS_SAMPLE_RATE`, `TTS_LANGUAGE` | —, empty, by address, —, —, `24000`, `Russian` | TTS: a WebSocket `…/v1/audio/speech/stream` (`stream`, e.g. `ws://tts.example.lan:8000/v1/audio/speech/stream`) or an OpenAI-compatible `/v1/audio/speech` (`openai`); without an address synthesis is "not configured" |
| `HASS_URL`, `HASS_TOKEN` | empty, empty | HA: the device snapshot, the tools (and to-do lists) of its MCP server; with a token the URL is required |
| `HOME_TIMEZONE` | the process time zone (usually UTC in a container) | the home time zone: the time in the prompt, alarms, e.g. `Europe/Berlin`; stations get it in `Welcome.time_zone` for their clock display and alarm repeats (it overrides their own `CHESHIRE_TZ`), and their clock face follows the hub's `server_time`, sent in every pulse, when their own clock is off by more than 2 s (a WARN `station clock differs from the hub's` above 30 s) |
| `WEATHER_CITY` | empty | the home city: the prompt names it, and weather questions without a city are about it; empty means the model asks for the city. Weather, exchange rates, transport and events come from external MCP servers ([mcp.md](mcp.md#recommended-external-servers)); the former `WEATHER_LAT`, `WEATHER_LON`, `CHESHIRE_MCP_WEATHER`, `CHESHIRE_MCP_CURRENCY`, `CHESHIRE_MCP_TODO`, `CHESHIRE_MCP_ANEKDOT`, `CHESHIRE_BERLIN_TRANSPORT`, `CHESHIRE_BERLIN_EVENTS`, `BVG_STOPS`, `HOME_LAT`, `HOME_LON` are gone: deleted from the database at start (INFO), a WARN from the environment |
| `LLM_PROVIDER`, `LLM_API_KEY`, `LLM_MODEL`, `LLM_EFFORT` (`CLAUDE_EFFORT`), `LLM_BASE_URL` | auto, —, by provider, `low`, by provider | the model: `anthropic` or an OpenAI-compatible `openai` (Token Factory, OpenAI, Ollama, vLLM). The former `ANTHROPIC_API_KEY`, `CLAUDE_MODEL`, `NEBIUS_API_KEY`, `MODEL`, `TOKENFACTORY_BASE_URL` work, the new name wins; selection rules in [providers.md](providers.md) |
| `MQTT_BROKER`, `MQTT_USERNAME`, `MQTT_PASSWORD` | empty | the HA face; a broker that is down at start is picked up later |
| `CHESHIRE_HA_AUTOMATIONS` | `false` | the assistant writes HA automations and scripts by voice ([below](#automations-and-scripts-by-voice)); read on every turn |
| `SPOTIFY_CLIENT_ID`, `SPOTIFY_CLIENT_SECRET`, `SPOTIFY_DATA_DIR`, `SOLOIST_API_KEY` | `SPOTIFY_DATA_DIR=/data/cheshire/spotify` | music; also needs `CHESHIRE_PUBLIC_URL` (the Spotify app's redirect URI is it + `/spotify/callback`). `SPOTIFY_AUTH_HOST` is retired: moved from the database into `CHESHIRE_PUBLIC_URL` at start; from the environment it is read only while `CHESHIRE_PUBLIC_URL` is empty (WARN). Without a public URL music plays, only linking is refused |
| `UPDATE_MANIFEST_URL` | empty (updates off) | OTA: the `manifest.json` written by `make update-publish`; polled every 5 min |
| `CHESHIRE_TURN_RETENTION` | `2160h` (90 days) | how long the turn journal stays in the hub's database; `0` keeps it forever. Cleanup runs at start and hourly |
| `CLICKHOUSE_URL`, `CLICKHOUSE_USER`, `CLICKHOUSE_PASSWORD` | empty | only for the one-time `cheshire-hub import turns-clickhouse`; the hub no longer reads ClickHouse. Remove them after the import |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SERVICE_NAME` | empty, `cheshire-hub` | traces and turn journal records; `OTEL_EXPORTER_OTLP_{TRACES,LOGS}_ENDPOINT` for one signal, `OTEL_EXPORTER_OTLP_PROTOCOL` is `grpc` (default) or `http/protobuf` |
| `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT` | empty (off) | `true`, `SPAN_ONLY` or `SPAN_AND_EVENT`: texts of non-personal turns in traces (model input and output, tool arguments and results, the turn's question and answer); see "Traces, the turn journal and Langfuse" |
| `CHESHIRE_HUB_VAD_RATIO`, `_VAD_MIN`, `_VOICE_SHARE`, `_END_SILENCE_MS`, `_SPEECH_RUN_MS` | `internal/hub/endspeech` | the hub's end-of-phrase detector; positive values only |
| `CHESHIRE_PHRASE_DIR` | `/data/cheshire/spotify/phrases` | the cache of fixed phrases (PCM) on the hub's PVC; empty means memory only |
| `CHESHIRE_DND_VOLUME` | `25` | the volume ceiling in do-not-disturb, 0..100 |
| `CHESHIRE_DND_SCHEDULE` | empty (off) | do-not-disturb windows: `bedroom=23:00-07:00;Кабинет=13:00-14:30`, the key is the room, the name or the device_id |
| `CHESHIRE_VOICE_DIR` | `/data/cheshire/spotify/voices` | where to import voice profiles, memory and schedule marks from, once (the hub's JSON files from before the store) |
| `CHESHIRE_VOICE_THRESHOLD`, `CHESHIRE_VOICE_MARGIN` | `0.8`, `0.05` | recognition: the cosine with the best profile and the margin over the second (above 0.75, the cosine of different men on ECAPA over a whole utterance) |
| `CHESHIRE_CHILD_SCORE` | `0.8` | child mode for an unknown voice: `traits.child_score` at least this, (0,1] |
| `CHESHIRE_CHILD_BY_VOICE` | `true` | `false`: child mode only by the profile flag, the speaker's classifier does not count |
| `CHESHIRE_SELFTEST_INTERVAL` | `5m` | the TTS → STT self-test (the first 20 s after start); `0` turns it off |

Network work at start (the HA snapshot, the OTA manifest, the broker) runs in the background after
the port opens.

## Storage, login and users

The hub's state is in one database (`internal/store`): settings from the UI, users and sessions,
people with voices and memory, schedule owners, the station registry, the Spotify refresh token,
MCP servers. The phrase cache and Soloist's working files stay on disk.

| Variable (environment only) | Default | What |
|---|---|---|
| `CHESHIRE_DATA_DIR` | `/data/cheshire` | the hub's volume: `cheshire.db` (SQLite) and `secret.key`; must be writable and persistent |
| `CHESHIRE_DATABASE_URL` | `sqlite://$CHESHIRE_DATA_DIR/cheshire.db` | `sqlite:///path/file.db` or `postgres://user:pass@host:5432/db?sslmode=…` |
| `CHESHIRE_SECRET_KEY` | the file `$CHESHIRE_DATA_DIR/secret.key` (created automatically, 0600) | base64 of 32 bytes (`openssl rand -base64 32`): encrypts the secrets in the database; required with Postgres |
| `CHESHIRE_AUTH` | `required` | `off`: login is off, the UI is open to anyone who reaches the port (a WARN in the log at every start) |
| `CHESHIRE_ADMIN_USER`, `CHESHIRE_ADMIN_PASSWORD` | empty | the first admin, if there are no users yet (password of 8 characters or more); not read afterwards. One variable without the other or a short password gives a WARN and a setup token, not a failed start. Ignored (WARN) with OIDC and without `CHESHIRE_PASSWORD_LOGIN` |
| `CHESHIRE_PASSWORD_LOGIN` | `false` | break-glass: password login and the setup token stay on next to OIDC (WARN at every start). Without OIDC password login is always on |

OIDC can be set both in the environment and on the Settings page (group «Вход»): `OIDC_ISSUER`,
`OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `CHESHIRE_PUBLIC_URL` (the redirect URI is
`<CHESHIRE_PUBLIC_URL>/auth/oidc/callback`), `OIDC_SCOPES` (`openid profile email`),
`OIDC_ROLES_CLAIM` (a dotted path), `OIDC_ADMIN_ROLE`, `OIDC_MEMBER_ROLE`.

**Database.** SQLite by default (WAL, one writer: the hub is one replica, `Recreate`); Postgres by
DSN. The schema is built-in migrations applied at start; a database newer than the binary stops
the hub (roll the image back together with a database backup). A SQLite backup is the file
`cheshire.db` together with `-wal` (or `sqlite3 cheshire.db ".backup copy.db"` while running)
**and** `secret.key`: without the key the secrets in the database will not decrypt. A secret that
fails to decrypt counts as unset; the hub names such keys once in the log (without values), and the
environment keeps working.

**Moving from SQLite to Postgres.** `cheshire-hub store copy -to <postgres DSN>` copies the whole
database of the hub (every table: settings, users, sessions, API tokens, OIDC links, people with
voiceprints and memory, schedule owners, stations, Spotify token, MCP servers, the turn journal and
the import markers in `meta`) into an empty Postgres database. It reads the source the way the hub
does (`CHESHIRE_DATA_DIR`, `CHESHIRE_DATABASE_URL`, `CHESHIRE_SECRET_KEY`), so run it with the hub's
own environment and volume:

1. Stop the hub (`kubectl scale deploy/cheshire-hub --replicas=0`, `docker compose stop hub`). The
   copy reads one snapshot, but whatever a running hub writes after it stays behind in SQLite.
2. Back up the data directory (`cheshire.db` with `-wal`, and `secret.key` if there is one).
3. Create an empty database and a role that owns it. `-dry-run` checks the target and prints how
   many rows each table would get, writing nothing (no migrations either):
   ```bash
   cheshire-hub store copy -to 'postgres://cheshire:…@db.example.lan:5432/cheshire?sslmode=require' -dry-run
   cheshire-hub store copy -to 'postgres://cheshire:…@db.example.lan:5432/cheshire?sslmode=require'
   ```
   The command migrates the target, copies every table in one transaction (primary keys, times,
   hashes and encrypted values byte for byte: the encryption is the same on both databases, so
   nothing is decrypted or re-encrypted), then compares row counts and a digest of every table and
   checks that each sealed value decrypts with the current key exactly where it did in the source.
   It prints table names and counts only, never values.
4. Set `CHESHIRE_DATABASE_URL` to the target and start the hub. With Postgres `CHESHIRE_SECRET_KEY`
   is required: if the key was the `secret.key` file (the command says so), put that file's content
   into `CHESHIRE_SECRET_KEY`. A different key leaves every stored secret unset.
5. Keep the SQLite file as the backup. Going back means unsetting `CHESHIRE_DATABASE_URL`: the hub
   then reads the SQLite file as it was at the copy, without the changes made on Postgres since.

The copy refuses a target with data in any of its tables and never merges or overwrites. A target
that already has the schema but empty tables (a hub was started against it, or an earlier copy failed
after migrating; a failed copy rolls back all its rows) needs `-force`. In Kubernetes the hub's
volume is usually `ReadWriteOnce` and the hub is scaled to zero, so run the command as a one-off pod
from the hub's image with the same volume mount and environment, for example a Job whose container
has the hub's `env`, `volumeMounts` and `securityContext`, the DSN from a Secret as `CHESHIRE_TARGET_URL`,
and `args: ["store", "copy", "-to", "$(CHESHIRE_TARGET_URL)"]` (the image's entrypoint is
`/cheshire-hub`; `$(VAR)` keeps the password out of the manifest).

**One-time import.** At start the hub moves into the database what existed before it, each source
in one transaction with an `import.<source>` mark in the `meta` table: `stations`
(`CHESHIRE_STATIONS`, tokens as sha256), `voices` (`$CHESHIRE_VOICE_DIR/*.json`, ids kept),
`memory` (`memory/<id>.json`; memory without a profile is dropped), `owners`
(`owners/schedules.json`), `spotify` (`$SPOTIFY_DATA_DIR/tokens.json`). The files are neither
changed nor deleted: after checking the UI you can remove them by hand (the hub no longer reads
them; the log lists what was moved). The hub writes nothing back into the files: an older image
started after the upgrade will not see the changes made since. `CHESHIRE_DATA_DIR` must be a
persistent volume: a lost database re-imports the old files at the next start and silently loses
everything since; the hub refuses a read-only directory and names the variable in the error.

Environment settings are **not copied** into the database: a variable that is set wins over the
database anyway, and one removed from the deployment brings back the default (or whatever was set
in the UI); for example, without `ANTHROPIC_API_KEY` the hub again picks the model by the other
keys. Copies made by earlier builds (`settings` rows with `updated_by = import`) are deleted by the
hub at start and named in the log. The station registry is the exception: removing
`CHESHIRE_STATIONS` entirely leaves the imported copy (the hub says so in the log at every start),
and stations are removed from it on the Settings page. To look in advance or to repeat:

```bash
cheshire-hub import -dry-run        # what would be moved; nothing changes in the database
cheshire-hub import -redo voices    # clear the source's mark and move it again
```

(`kubectl exec deploy/cheshire-hub -- /cheshire-hub import -dry-run` in the pod; the same variables
as the hub.) A repeated import rewrites what was moved from that source.

**From the environment into the database, on command.** A deployment configured by variables moves
them into the UI with one command and then removes them from the manifest:

```bash
cheshire-hub settings list -set              # key, page, source (env/db/default), whether set; no values
cheshire-hub settings import-env -dry-run    # what would be written
cheshire-hub settings import-env             # write (or -keys HASS_URL,HASS_TOKEN for just these)
```

`import-env` writes the **current** values of the variables into the `settings` table (secrets
encrypted, as an edit in the UI; an old name goes under the new one: `SPEACHES_URL` lands in
`STT_URL`), with `cli:import-env` as the author of the edit (not `import`: the hub deletes such rows
at start as copies of earlier builds). It prints only the key names and the result for each:
`written`, `unchanged` (the database has the same, a rerun changes nothing), `skipped` (bootstrap:
`CHESHIRE_DATA_DIR`, `CHESHIRE_SECRET_KEY`, `CHESHIRE_LOG_LEVEL`, `OTEL_*`, `LISTEN_ADDR`…;
environment-only: `CHESHIRE_MCP_SERVERS`, `CHESHIRE_MCP_UI_STDIO`; login: `CHESHIRE_AUTH`,
`CHESHIRE_ADMIN_*`, `CHESHIRE_TRUSTED_PROXIES`, `CHESHIRE_PUBLIC_URL`, `OIDC_*`: these stay in the
deployment on purpose; `CHESHIRE_STATIONS`: the registry has its own import), `invalid` (a value of
the wrong type, not moved). A value that was different in the database is replaced with the
current environment value: the hub was running with it anyway.

Next: remove the moved variables from the deployment (secrets from the Secret too) and restart the
hub. While a variable is set it wins over the database, as before, and the UI shows «окружение · в
базе тоже» (`settings list`: "db value waits under the env var"); once it is removed, the value
from the database applies and is edited on the page. Rollback: put the variable back, and it wins
again.

**First login.** There are no users: with `CHESHIRE_ADMIN_USER` and `CHESHIRE_ADMIN_PASSWORD` the
admin is created at start; without them the hub logs a WARN with a one-time setup token, and the
UI asks for it on the first-run page. Recovery (a forgotten password, nobody can log in) is a
subcommand against the same database, with the password as the first line of stdin:

```bash
printf '%s\n' "$NEW_PASSWORD" | cheshire-hub user passwd admin    # also enables the user
printf '%s\n' "$PASSWORD" | cheshire-hub user add alice -role member -name Алиса
cheshire-hub user list
```

**With OIDC, the provider is the only login.** No setup token is made, `CHESHIRE_ADMIN_USER` and
`CHESHIRE_ADMIN_PASSWORD` are ignored, the login page shows only the provider button,
`auth/login` and `auth/setup` answer 403, and password sessions opened before OIDC was configured
stop working. API tokens (`chs_…`, Home Assistant, scripts) work only while their owner has a
provider login linked: a token of a local password-only user is refused, and the hub logs a WARN
at every start naming such users. Reissue those tokens under a user who signs in through the
provider. Disabling a user in the UI stops their tokens at once; a role removed in Keycloak is
seen at the user's next provider login, so disable the user (or delete their tokens) as well.
The first admin is the first user who signs in with `OIDC_ADMIN_ROLE`. Break-glass
when the provider is down: set `CHESHIRE_PASSWORD_LOGIN=true` in the environment, give the admin a
password with `cheshire-hub user passwd` (above) if it has none, restart and sign in with it;
remove the variable afterwards.

**Sessions and tokens.** A session lasts 30 days from the last request; the database holds only
the sha256 of the cookie. An OIDC session also lasts no longer than 12 hours from login: the hub
sees the provider's roles only at login, and a role removed there closes access within that time.
Logout, a password change, a role change and disabling a user close their sessions. API tokens
(«Профиль» → «API-токены») are for HA and scripts: `Authorization: Bearer chs_…` on `/ui/api/*`
and `HubService`, with the owner's role; the value is shown once. More than 5 failed logins a
minute per name or per address: 429. Behind a reverse proxy everyone comes from its address, and
five strangers' errors would lock everyone out: `CHESHIRE_TRUSTED_PROXIES` (addresses and CIDRs
separated by commas, environment only) lists the proxies whose `X-Forwarded-For` the hub trusts;
the client address is the first one from the right that is not on the list.

**OIDC (Keycloak and others).** The client is confidential, standard flow, redirect URI
`https://hub.example.lan/auth/oidc/callback`. A user is found by (issuer, subject); at first login
the user is created if their roles include `OIDC_ADMIN_ROLE` or `OIDC_MEMBER_ROLE`, otherwise 403;
the role is recomputed at every login. Keycloak puts the realm roles into the access token
(`OIDC_ROLES_CLAIM=realm_access.roles`); the hub reads them from the ID token, and if they are not
there, from the verified access token. Link an OIDC user to a person on the Users page.

**User and person.** A member sees and edits the voice and memory only of the person they are
linked to (the Users page, field «Человек»); without a link they control the stations but do not
see people and do not enrol voices. A person appears when the admin enrols their voice.

**How an existing (k8s) deployment moves over.** The hub's volume is mounted not at
`/data/cheshire` and the root file system is read-only: set `CHESHIRE_DATA_DIR` to the volume's
mount point (otherwise the hub does not start; this does not touch the data). Pick a login:
`CHESHIRE_AUTH=off` (as before), `CHESHIRE_ADMIN_USER` + `CHESHIRE_ADMIN_PASSWORD`, or OIDC (then
it is the only login). All the rest of the environment works as before and still wins over the
UI; `CHESHIRE_STATIONS` can be removed later, the registry stays in the database. Whoever calls
`HubService` (Announce) without `CHESHIRE_AUTH=off` must send an API token.

## Station pairing

A new speaker (or one whose token was revoked) no longer needs a token typed into
`/data/cheshire/identity/token`: start `cheshired` without it. It asks the hub for pairing, its
clock shows a six-digit code (`123-456`) and the hub's voice says it once; the action button
repeats it. In the web UI, Settings → Stations → «Ожидают привязки» lists it with model,
platform, firmware and address; «Привязать», type the code, a name and a room, «Одобрить». The
hub stores only the token's hash, sends the token over the station's stream, and the station
writes it to its identity file (atomically, fsynced) and reconnects with it. The code lives
10 minutes; an expired one is replaced by a new one on the clock.

- **Revoke** («Отозвать») makes the token useless and drops the station's session; a station with
  pairing comes back as a request marked «в реестре, без токена». **Rotate** («Новый токен»)
  shows the new token once and drops the session on the old one; it never goes over the stream.
  A station with pairing then asks for a code on its clock (pair it again); old firmware needs
  the shown token in its identity file. Use either for a leaked token.
- Any change of a station's token (rotate, revoke, a token typed in, approving a pairing request,
  delete) ends the session that used the old one.
- A request for the device id of a station that is online is refused. A request for a device id
  that still has a valid token is shown with a red warning and needs an extra tick: approving it
  replaces the real station's token.
- **Rollback** of the hub image to one without pairing: a revoked station's row is a hash of
  zeros, which the old hub loads (and does not let in). Rows written by the first pairing builds
  (empty hash) are not loadable by an old hub; there are none unless such a build ran.
- Pairing needs the registry in the database: with `CHESHIRE_STATIONS` set it is refused.
- Without TTS the code is only on the clock (and in the station's own log): a Mini has no
  display, so pair it while the hub's TTS works, or read `cheshired`'s log.
- Limits: 8 requests at once, 5 new codes per address per 10 minutes, 5 wrong codes per request
  (it is dropped; the station gets a new code), 10 wrong codes per minute for the hub (429). The
  address is the connection's, or `X-Forwarded-For` from a proxy in `CHESHIRE_TRUSTED_PROXIES`.
  Behind a reverse proxy (Envoy) set `CHESHIRE_TRUSTED_PROXIES` to its pod CIDR: without it every
  station shares one address bucket, and one device on the LAN can hold pairing for all of them.
- Old stations (without pairing) and stations with valid tokens are unaffected.

## Problem reports

A person can complain to the developers by voice: «Алиса, запиши жалобу: ты не включила лампу в
ванной», «пожалуйся разработчикам, что ты меня не слышишь», «это работает плохо, сообщи об
ошибке». The agent calls `report_problem` (`internal/hub/hubtools/report.go`) with the complaint
in the person's words and says «Записала, отправлю разработчикам.»; the turn does not wait for
anything else. An admin can do the same from a turn page: «Сообщить о проблеме», with an optional
comment. Both end up as an issue in a GitHub repository, by default the Cheshire project itself
(`alice-and-cheshire/cheshire`).

What the hub does (`internal/hub/reporting`), in the background for a voice complaint:

1. Waits (up to 90 s) until the complaint's own turn is in the turn journal, then takes it and
   up to four turns of the same station before it: what was heard, the route, tool calls with
   their arguments, results and errors, the answer, timings, synthesis fallbacks. Turns marked
   private (personal memory) are left out whole. It adds the hub version, the model names (LLM
   with effort, STT, TTS provider and model, never an address or a key), the station's platform
   and firmware and its WARN/ERROR log lines from a minute before the first of those turns.
   Times are relative to the report.
2. Scrubs all of it with `internal/redact`: names of people (voice profiles) and UI users in all
   their Russian case forms and their Latin spelling, station names and device ids, rooms (the
   registry's and Home Assistant's areas), every Home Assistant entity id with its friendly
   name and aliases become `person-1`, `station-1`, `room-1`, `light.entity-1`; e-mail
   addresses, phone numbers, IPv4/IPv6 and MAC addresses, URLs and host names (except a short
   list of public services: GitHub, Anthropic, OpenAI, Open-Meteo, …), bearer tokens and API
   keys, long hex and base64 strings, coordinates and street addresses become `<email>`,
   `<phone>`, `<ip>`, `<url>`, `<secret>`, `<address>` and the like.
3. Asks the configured model (the agent's, `LLM_*`) to write the issue in English: a title of at
   most 80 characters, "What happened", "Expected", "Context", "Possible cause" when evident. The
   prompt tells it to keep the placeholders, leave out anything personal and invent nothing.
   Without a model, or if it fails or answers something else than the asked JSON, a template
   writes the issue from the complaint. The scrubbed technical context is attached either way.
4. Scrubs the result again, stores it (table `reports`, only the scrubbed text) and posts it at
   once, or keeps it as a draft when `CHESHIRE_ISSUES_REVIEW=true`. Every delivery (also an
   admin's «Отправить») goes through the scrubber once more.

A delivery that fails (a wrong token, no access, GitHub down) leaves the report as «не
отправилась» with GitHub's reason; «Отправить снова» on its page retries, after editing if
needed. Voice complaints are limited to 6 an hour for the whole hub.

Settings (Integrations → GitHub; the hub reads them at every report, no restart):

| Key | Default | Meaning |
|---|---|---|
| `CHESHIRE_GITHUB_TOKEN` | — | secret; empty turns complaints off: the speaker answers «Отправка жалоб не настроена.» |
| `CHESHIRE_ISSUES_REPO` | `alice-and-cheshire/cheshire` | `owner/name` |
| `CHESHIRE_ISSUES_LABELS` | `from-speaker` | comma-separated; if GitHub refuses them, the issue is opened without labels |
| `CHESHIRE_ISSUES_REVIEW` | `false` | `true`: reports wait on «Жалобы» until an admin sends them |

The token: a **fine-grained personal access token** with *Repository access* limited to the issue
repository and *Repository permissions → Issues: Read and write* (*Metadata: Read* is added by
GitHub) works for a repository of your own account or organisation. Fine-grained tokens cannot
write to someone else's public repository, so for the default (the upstream project) use a
**classic token with the `public_repo` scope**. Labels on a repository where the token's owner has
no push access are dropped by GitHub silently.

Observability: span `report.build` (attributes `cheshire.report.source`, `cheshire.report.writer`
= `llm` | `template`, `cheshire.report.turns`), counter `cheshire_hub_reports_total{source,
outcome}` with `outcome` = `draft`, `sent`, `failed`, `not_configured`, `rate_limited`, `error`.
INFO lines name the report id, station, source and the issue URL, never the complaint or the issue
text.

## When synthesis is down

There is no second TTS engine. The hub's fixed phrases (`phrases.go`: «Слушаю.», «Время вышло.»,
«Будильник отложен на пять минут.», a recognition failure, do-not-disturb…) are synthesised while
TTS is up (during live speech and by the self-test warm-up) and kept as PCM files in
`CHESHIRE_PHRASE_DIR` (the key is a hash of the voice and the text: changing `TTS_VOICE` simply
does not find them). If synthesis gives not a single frame, the same phrase plays from the cache;
a dynamic one («Время вышло: чай.») becomes the error sound and a generic phrase; a model answer
becomes only the error sound. A recognition failure starts with the error sound at once. The turn
journal has `tts_fallback`, the metrics `cheshire_hub_tts_fallback_total`.

## Providers

The model, recognition and synthesis are chosen by settings ([providers.md](providers.md)):
environment variables and, with the store, also the UI's Providers page (admin only; keys are
write-only there). The same page has the «Веб-поиск» card (Tavily and the per-turn search
ceiling): no check, a restart is needed after saving. A provider that is not configured does not
fail the start: a WARN in the log with the variable's name, turns answer with fallback phrases (see
above), and the self-test and the page say what is missing. A failed start (code 2) happens only
on an unparseable value. The «Проверить» button runs one round (the model: a key check and a
one-word answer; speech: synthesis and recognition) with the values typed in, saving nothing. The
spans `stt`, `tts`, `llm.call` carry `cheshire.provider`, the metrics `hub.stt.*` and `hub.tts.*`
the label `provider`.

## Self-test

Every `CHESHIRE_SELFTEST_INTERVAL` the hub synthesises «Проверка связи. Колонка слышит и
говорит.», hands the sound (WAV 24 kHz) to recognition and compares the words (≥ 75 % of the
phrase's words means a match). If synthesis is down, the same phrase from the cache is recognised,
so STT is checked even without TTS. A successful synthesis tops up the phrase cache. The model is
checked without generation (no tokens spent): key and server through `GET /v1/models/{model}` at
Anthropic, `GET /models` at an OpenAI-compatible one (a model missing from the list is a `warning`,
not a failure). The result names the providers (`tts_provider`, `stt_provider`, `llm_provider`)
and what is not configured (`not_configured`: kind → variable). The outcome is
`cheshire_hub_selftest_ok{stage=tts|stt|roundtrip|llm}`, durations
`cheshire_hub_selftest_latency_seconds`, the run time
`cheshire_hub_selftest_last_run_timestamp_seconds`; in the UI the hub card
(`overview.hub.selftest`), in the log the line `selftest`, in traces the span `selftest`.

## Alarms that ring by themselves

Newer firmware rings by itself (`TimerFired.ringing`): the station plays the signal, and the hub
speaks only the label over it: a timer «Таймер «чай» закончился.», a reminder its text, an alarm
its label if it has one, a repeat after "snooze" silently. The hub remembers what is ringing from
`TimerFired.ringing` and `TimerInfo.ringing` until `AlarmStopped` (a station reconnect resets it,
the schedule list restores it). While it rings: «Алиса, стоп» and «выключи будильник» →
`AlarmControl STOP`, «отложи», «ещё 5 минут», «дай поспать» → `AlarmControl SNOOZE` (without a
number, 9 minutes, as in stock), without the model (routes `alarm_stop`, `alarm_snooze`). Without
a ringing alarm these phrases go to the model as before. A stop during a ring (also a bare
«выключи», and the station's own stop word, which reaches the hub as `VoiceCommand stop_ring`)
silences only the ring: music that was ducked under it plays on, noise and the sleep timer stay;
the next «стоп», with nothing ringing, stops everything as usual. Old firmware (`ringing` always false)
works the old way: the hub voices the alarm.

In HA a station has: a `binary_sensor` «Звонит» (the list in its attributes), the buttons
«Остановить звонок» (`cheshire/<node>/alarm/stop`) and «Отложить звонок» (`…/alarm/snooze`, the
number in the payload is minutes), the event «Срабатывания расписаний» with the types
`stopped`/`snoozed`. In the UI: an indicator and buttons on the station card
(`POST /ui/api/alarm`).

## HA notifications and Announce

Each station has a `notify` «Сказать» in HA (`notify.cheshire_<room>`), the «Cheshire» device has
«Сказать на всех станциях» (`notify.cheshire_all`). The text plays after the notification chime;
JSON through `mqtt.publish` supports `chime` and `expect_reply`, see
[ha-notifications.md](ha-notifications.md) (with an HA package of examples). `HubService/Announce`
now honours `chime` (the sound before the text) and `expect_reply` (after the phrase the station
listens without a wake word, and the answer goes to the agent together with the question).
Stations in do-not-disturb stay silent: an Announce that was spoken nowhere for that reason alone
is `FailedPrecondition`.

## A station's room for HA local intents

The hub announces the stations to HA through MQTT discovery (identifiers `["cheshire_<node>"]`)
and reads the HA device registry (`config/device_registry/list`, read-only) once a minute until it
finds them all, then every half hour. The station's device_id it finds goes to the agent in
`agent.Request.DeviceID`, and the agent passes it to the conversation API as `device_id`: «включи
свет» without a room HA executes in the room where the station's device is placed in HA. Without
MQTT or HA nothing is looked up; in the UI it is the station's `ha_device_id`. Put the station's
device into its room in HA (Settings → Devices), otherwise HA does not know the room.

## Lights by voice: a sound or words

A simple command the person sees done («выключи свет» in their room) is confirmed with a short sound
instead of words (`agent.Config.DoneSound`; the turn journal shows `(звук)`). `home_control` adds a
`speak` field to its answer when a sound would hide something (issue #8), and then the station says
it even if the model answered with the sound marker:

- the command reached more than one room: «Выключила свет в комнатах: Кухня, Спальня.», more than
  three rooms: «Выключила свет везде.»;
- some devices were not switched (unavailable, not exposed to Assist, not a light or socket):
  «Не смогла выключить: Лампа у окна.», by the friendly names of the hub's HA snapshot (up to four).

A command always goes out, whatever the state in HA says: `home_control` never skips an entity that
is already in the target state, the prompt says so, and while the utterance is a switching command
the answer of HA's `GetLiveContext` carries a `cheshire_note` saying the same, because a bulb whose
integration does not report its state stays "off" in HA while it burns. When the person then says a
lamp is still on, the model says the system thinks it is off and that the lamp may not report its
state, and sends the command once more.

## Automations and scripts by voice

With `CHESHIRE_HA_AUTOMATIONS=true` (Integrations → Home Assistant → «Автоматизации голосом»; it acts
from the next turn, no restart) the model gets the tool `ha_automation` (`internal/agent/hometools/automation.go`):
«каждый будний день в семь утра включай свет в спальне», «сделай сценарий «кино»: выключи свет и включи
торшер», «какие автоматизации ты сделала?», «удали автоматизацию про спальню».

- **Draft, then «да».** The model builds the item in HA's format from the request and the entity_ids of
  the device list; `draft` checks it and keeps it for the turn's station for five minutes; the model
  reads back one sentence of what it will do and asks «Сохранить?». Only `save` in a later turn of the
  same person writes it. A deletion goes the same way («Удалить?»).
- **Checks before the question.** A name and the blocks of its kind (automation: `triggers`,
  `conditions`, `actions`; script: `sequence`); actions only on entities exposed to Assist (the
  prompt's list) and by `entity_id`, never `device_id`; every named entity exists; then HA's own
  WebSocket `validate_config`. An HA without that command, or a socket that does not pass, leaves the
  check to the save itself, which HA validates again (HTTP 400 with its message).
- **Only its own.** Ids are `cheshire_<time>`, the description starts with «Создано Cheshire»; `list`
  shows only those, and an id without both is neither replaced nor deleted.
- **Who may.** Not in child mode; not an unrecognised voice when the home has voice profiles; locks,
  doors, gates and the alarm in an item only for a recognised adult (the same matcher as the child
  guard, `hometools/security.go`).
- **HA side.** It is HA's config API, the one the automation editor uses:
  `POST|GET|DELETE /api/config/automation/config/<id>` and `/api/config/script/config/<key>`; HA writes
  `automations.yaml` / `scripts.yaml` and reloads the item itself. That API needs an **admin** user's
  token in `HASS_TOKEN`, and the HA configuration must include those files (the default
  `automation: !include automations.yaml`, `script: !include scripts.yaml`). After a save the tool waits
  up to three seconds for the entity to appear and says so if it did not.

## People's voices

Newer firmware sends the utterance's voiceprint in `SpeechEnded.voiceprint` (ECAPA,
L2-normalised). The hub compares it with the profiles (cosine ≥ `CHESHIRE_VOICE_THRESHOLD` and the
margin over the second profile ≥ `CHESHIRE_VOICE_MARGIN`) and writes the name into the turn
journal (`speaker`, `speaker_score`), the turn span (`cheshire.speaker`) and to the agent
(`agent.Request.Speaker` → the note «Говорит Глаша»). A profile is a name, an average voiceprint and
a number of utterances, the file `<id>.json` in `CHESHIRE_VOICE_DIR`; deleting removes the file.
Voiceprints never go into the log, the journal or the UI.

By voice: «Алиса, запомни мой голос, меня зовут Глаша»: this utterance and two more when asked
«скажите ещё какую-нибудь фразу» (windows without the wake word, route `voice_enroll`; the same name
is added to the profile); «Алиса, кто я?» (`voice_whoami`), «забудь мой голос» (`voice_forget`:
the voice, the memory and the schedule marks at once). In the UI, the People page: the list,
deletion, enrolment on a chosen station. Without voiceprints (old firmware) the speaker says so.

You cannot become another person by voice: an existing profile is extended or rewritten by voice
only by someone recognised as that profile (and each further enrolment utterance must be
recognised as it too); a recognised voice does not start a profile under another name; a child
profile cannot be forgotten by voice; a new profile started in child mode is a child one from the
start. Everything else is on the People page.

Voiceprints are versioned (`SpeechEnded.voiceprint_model`, `model` in the profile): a profile
recognises only voiceprints of its own version, and enrolling another version into the same
profile rewrites it rather than averaging. In the UI a profile without a version is marked
«старая запись».

After the rollout of audiod with ECAPA over the whole utterance (`ws/models`, 2026-11-29) the
voiceprints are different: old profiles are not recognised (the speaker is "not recognised", not
someone else). **Re-enrol the voices in the UI**: the checkbox «Записать голос заново» on an
existing name. An old profile cannot be rewritten by voice: a voice the hub did not recognise would
get someone else's memory. Rewriting replaces the voiceprint, while the profile id, the "child"
flag, the memory and the schedule marks stay; deleting and enrolling gives a new id, and the old
profile's memory goes with it.

### Personal: memory, reminders, greeting

For a recognised voice the hub gives the agent (`agent.Request`) three more things:

- **Memory.** «Запомни, что я не ем мясо» is the `personal_memory` tool (`save`, `list`, `forget`
  by id, `forget_all`), only for a recognised voice; an unknown one gets the error «голос не
  узнан». Facts are the file `memory/<id>.json` in `CHESHIRE_VOICE_DIR` (up to 30, 200 characters
  each), in this person's prompt with ids; «что ты обо мне знаешь» answers from them, «забудь это»
  is `forget`. Delete by voice, on the People page (one fact or all) or together with the profile.
- **Whose schedules.** A timer, alarm or reminder set by a recognised voice remembers its owner
  (`owners/schedules.json`: station + id → profile; the mark goes away when the schedule is not in
  `TimersListed`, except for a minute after setting and half an hour after firing). The ring calls
  the person by name («Глаша, напоминание: …», an alarm without a label «Глаша, будильник.»);
  «мои напоминания», «мои будильники» are `list` with `mine=true` for the turn's station; in the UI
  and in the overview it is `owner`.
- **Greeting.** Not heard for more than 6 h (`last_seen` in the same memory file, written to disk at
  most once every 10 minutes): the prompt allows a greeting by name if it is a question, not a
  command.

**Privacy.** Voiceprints, facts and their text are not written to the INFO log, metrics or traces.
A turn that called `personal_memory` or asks «обо мне»/«про меня» (and also «запомни, что…»,
«забудь это») is personal: the `turn` line and the journal (`private: true`) have `[личное]`
instead of the text and the answer, there is no microphone recording, the call keeps only
`action`, `id`, `text_runes` and the outcome; the `STT` line does not write the text of any request
to remember or take into account («запомни: …», «учти», «имей в виду»), except «запомни мой голос».
After a personal turn another voice on the same speaker starts a new agent conversation: the history
with the facts is not passed on. The People page shows the facts to everyone who opened the hub's
UI: the hub's UI is LAN/VPN only and has no login. An answer to an ordinary question where the model
took a fact into account («вы же не едите мясо») is not marked this way; it is in the journal as is.

### Child mode

`agent.Request.Child`: the prompt says to answer more simply and carefully, with no purchases,
locks or alarm system; the agent's before-tool callback refuses (`error` «Детский режим…»)
`web_search` on adult topics, HA calls (`Hass*`, `home_control`) on locks, doors, gates, the garage
and `alarm_control_panel`, and any tool with unlock/disarm/purchase/buy/order in its name. It is
turned on:

| Voice | Mode |
|---|---|
| a profile with the "child" flag (UI) | always (`child_mode: profile`) |
| a recognised adult profile | never: a name by voice is more reliable than the classifier |
| not recognised | `traits.child_score ≥ CHESHIRE_CHILD_SCORE` (0.8) and not `adult_confident` (`child_mode: voice`); `CHESHIRE_CHILD_BY_VOICE=false` turns it off |

The speaker's "child" threshold is 0.6; between 0.6 and 0.8 the hub is unsure and does not turn
the mode on. The classifier has not been checked on a real child: look at `traits` in the turn
journal.

If the voice is not recognised (speech shorter than a second, clipped, the speaker did not make
it, a stranger's voice) and the home has a child profile, the turn inherits the child mode of this
speaker's previous turn if that was no more than 3 minutes ago (`child_mode: previous`); otherwise
the turn is "unverified" (`agent.Request.Unverified`): the agent leaves home security and purchases
only to a recognised adult (or a confident `adult_confident`), the rest as usual. A child turn and
an unverified turn about home security do not go to the HA local intents: the agent's callback
cannot see those. The callback catches `entity_id`s in snake_case and in transliteration
(`switch.garage_door`, `input_boolean.vorota`), and the device name from the HA snapshot
(`switch.relay_2` named «Ворота»).

Facts go into the prompt as a marked data block, before the child mode rules; a "fact" about modes,
rules and permissions is not remembered.

## Intercom and hub tools

The agent tools the hub executes (`internal/hub/hubtools`, registered by `cmd/cheshire-hub`):
`announce`: «скажи в спальне, что ужин готов», «скажи всем…» (places are a station's name or room
in any grammatical case, «всем/везде» means all except the one that listened; the answer says where
a station is offline, where it is in do-not-disturb and where there is no speaker),
`do_not_disturb` (a room or this speaker). An intercom phrase plays with the notification chime,
in the background and in the queue of each station's live stream, without interrupting its answer.

## Sleep timer and noise

The tools `sleep_timer` («выключи музыку через 30 минут») and `noise` («включи розовый шум»,
`minutes` is also a sleep timer) act on the turn's station. The hub generates the noise (white,
pink, brown) and sends it as a MEDIA stream of PCM 48 kHz stereo in real time with a warm-up, like
music; before it the station's MEDIA channel is stopped (Spotify pauses). In its last 30 s the sleep
timer lowers the volume of the station and the noise to zero, stops the MEDIA channel and restores
the volume. «Алиса, стоп» stops both the noise and the timer. The timer lives in the hub's memory: a
pod restart loses it. UI: the station's `noise`, `sleep_at`, `POST /ui/api/noise`,
`POST /ui/api/sleep`.

## Do-not-disturb

Off by default. A switch per station: the switch «Не беспокоить» in HA
(`cheshire/<node>/dnd/set`, the state retained in `cheshire/<node>/dnd`; after a restart the hub
reads it back), a toggle in the UI (`POST /ui/api/dnd`), voice («Алиса, не беспокоить», «режим не
беспокоить выключи», route `dnd`, without the model), the agent tool `do_not_disturb` (with a room)
and the windows of `CHESHIRE_DND_SCHEDULE`. The schedule only flips the switch at the window's
edges (a hub started in the middle of a window turns it on at once), so it can be turned off by
hand at night too.

While it is on: HA notifications, `Announce` and the intercom are silent (log `announcement
dropped`, `cheshire_hub_dnd_dropped_total`); alarms, timers, reminders and answers to questions
play. The volume goes down to `CHESHIRE_DND_VOLUME` when it is turned on and comes back when it is
turned off, unless it was changed during the night. The firmware has no "dim the ring" scene: the
ring is left alone.

## OTel → Prometheus

The hub creates an OTel `MeterProvider` with a separate Prometheus registry and serves `/metrics`
on the same port 9090. Scrape: job `cheshire`, interval 15 s.

`station` is the stable name from `CHESHIRE_STATIONS`. Attributes never contain texts,
stream/turn/conversation IDs, tracks, URIs or raw errors; the keys of a station's maps (words,
detectors, commands) are fixed firmware names, at most 32 per map.

Turn:

| Metric | Attributes | What it shows |
|---|---|---|
| `cheshire_hub_turns_total` | `station`, `route`, `outcome` | finished turns (`outcome` ok/error) |
| `cheshire_hub_turn_duration_seconds` | `station`, `stage` | stt (whisper only), agent, first_sentence, first_audio, total |
| `cheshire_hub_turn_cancels_total` | `station`, `reason` | barge_in, superseded, arbiter_lost, stop_word, disconnect |
| `cheshire_hub_turn_ends_total` | `station`, `detector`, `by` | what closed the listening; `by` station\|hub |
| `cheshire_hub_utterance_duration_seconds` | `station` | utterance length |
| `cheshire_hub_stt_duration_seconds`, `cheshire_hub_stt_errors_total` | `backend` | whisper (hub) \| rnnt (speaker, its decoding time) |
| `cheshire_hub_tts_first_pcm_duration_seconds`, `cheshire_hub_tts_errors_total` | — | from opening the TTS session to the first PCM |
| `cheshire_hub_llm_duration_seconds`, `cheshire_hub_llm_errors_total` | `model` | the agent run |
| `cheshire_hub_llm_tokens_total` | `kind`, `model` | input/cached/output |
| `cheshire_hub_tool_calls_total`, `_errors_total`, `cheshire_hub_tool_duration_seconds` | `tool` | agent tools |
| `cheshire_hub_followup_total` | `station`, `event` | follow-up windows: opened, used |
| `cheshire_hub_false_wakes_total` | `station` | wake without speech (from the station's reports) |
| `cheshire_hub_local_intents_total` | `station` | HA executed the turn without the model |
| `cheshire_hub_announcements_total` | `station`, `kind` | phrases outside a turn: announce, timer, alarm, reminder, stopwatch |
| `cheshire_hub_timers_fired_total` | `station`, `kind` | fired schedules |
| `cheshire_hub_selftest_ok`, `cheshire_hub_selftest_latency_seconds` | `stage` | the last self-test: tts, stt, roundtrip (1/0) and its duration |
| `cheshire_hub_selftest_last_run_timestamp_seconds`, `cheshire_hub_phrase_cache_entries` | — / `state` | when the self-test ran; phrases in the cache: cached, missing |
| `cheshire_hub_speaker_matches_total` | `station`, `result` | voice recognition: known, unknown, no_voiceprint |
| `cheshire_hub_speaker_traits_total` | `station`, `child`, `female` | turns with a gender and age estimate from the speaker (the stock classifiers on the voiceprint) |
| `cheshire_hub_child_mode_total` | `station`, `reason` | turns in child mode: profile, voice |
| `cheshire_hub_personal_memory_total` | `action` | personal memory: saved, forgotten (who and what: nowhere) |
| `cheshire_hub_voice_profiles`, `cheshire_hub_voice_enrollments_total` | — / `outcome` | voice profiles; enrolments: saved, abandoned |
| `cheshire_hub_sleep_timer_total`, `cheshire_hub_noise_streams_total` | `station`, `event` / `station`, `color` | sleep timers: set, fired, cancelled; noise turned on |
| `cheshire_hub_notifications_total` | `station`, `outcome` | HA notifications: spoken, dnd, failed, offline |
| `cheshire_hub_dnd_active`, `cheshire_hub_dnd_dropped_total` | `station` / `station`, `kind` | do-not-disturb (1/0); silenced phrases: announce, notify, intercom |
| `cheshire_hub_alarms_ringing` | `station` | how many schedules are ringing now |
| `cheshire_hub_alarms_stopped_total` | `station`, `kind`, `by`, `snoozed` | end of ringing (`by` from the station: button, voice, hub, timeout) |
| `cheshire_hub_alarm_controls_total` | `station`, `action`, `source` | stop/snooze from the hub: voice, tool, ui, mqtt |
| `cheshire_hub_tts_fallback_total` | `station`, `kind` | synthesis gave no sound: cached (the same phrase from the cache), generic (a generic phrase + the error sound), earcon (the error sound only) |

Hub:

| Metric | Attributes | What it shows |
|---|---|---|
| `cheshire_station_online` | `station` | live gRPC Connect, 0/1 |
| `cheshire_station_disconnects_total`, `cheshire_station_session_duration_seconds` | `station`, `reason` | end of session: eof, replaced, uplink_silence, stuck_send, canceled, error |
| `cheshire_station_log_lines_total` | `station`, `process`, `level` | forwarded WARN/ERROR |
| `cheshire_ota_bundle_info` | `version` | the version in the manifest (1) |
| `cheshire_station_firmware_info` | `station`, `version` | the firmware of a connected station (1) |
| `cheshire_ota_offers_total`, `cheshire_ota_manifest_failures_total` | `station` / — | OTA |
| `cheshire_mqtt_connected`, `cheshire_mqtt_publish_drops_total` | — / `reason` | broker; queue_full, disconnected, stalled |
| `cheshire_ha_inventory_refreshes_total`, `cheshire_ha_inventory_age_seconds` | `outcome` / — | the HA device snapshot |
| `cheshire_spotify_frames_total` | `station`, `kind` | read/sent/dropped PCM frames |
| `cheshire_spotify_send_duration_seconds` | `station` | the time of one send |
| `cheshire_spotify_stream_restarts_total` | `station`, `reason` | idle/kick/stalled/send_error/offline |
| `cheshire_spotify_process_crashes_total` | `station`, `process` | soloist, pulseaudio died by themselves |

Station telemetry. Snapshots are gauges while the station is connected (disconnected: the series
disappear, `online` stays at 0); counters accumulated by the station become the hub's Prometheus
counters, growing by the difference between reports (the first report is the base; a reset by
`AudioStats.started_at` or by a value going down):

| Metric | Attributes |
|---|---|
| `cheshire_station_wifi_rssi`, `_wifi_bitrate` (`direction`), `_wifi_tx_retries`, `_wifi_tx_failed` | `station` |
| `cheshire_station_soc_temperature_celsius`, `_memory_available_bytes`, `_uptime_seconds` (system uptime), `_illuminance` | `station` |
| `cheshire_station_cpu_load`, `_cpu_percent`, `_data_free_bytes`, `_data_total_bytes`, `_muted`, `_volume` | `station` |
| `cheshire_station_process_rss_bytes`, `_process_cpu_percent`, `_process_uptime_seconds`, `_process_threads` | `station`, `process` |
| `cheshire_station_audio_chunk_rate`, `_backlog_max`, `_carrier_alive`, `_active_streams`, `_rnnt_last_milliseconds`, `_doa` | `station` |
| `cheshire_station_audio_tick_milliseconds` (`stat` avg\|max), `_stage_milliseconds` (`stage`), `_level` (`signal`), `_mic_health` (`mic`) | `station` |
| `cheshire_station_model_state` | `station`, `model`, `state` (1 for the current one) |
| counters `cheshire_station_hub_reconnects_total`, `_audiod_restarts_total`, `_uplink_dropped_total`, `_logs_dropped_total` | `station` |
| counters `cheshire_station_audio_{xruns,lost_chunks,heals,interruptions,streams_reaped}_total`, `_spotter_{submitted,dropped}_total`, `_stopword_{submitted,dropped}_total`, `_emit_dropped_total`, `_playback_{errors,underruns}_total`, `_rnnt_{decodes,failures}_total` | `station` |
| counters `cheshire_station_audio_wakes_total`, `_wake_subhits_total` (`word`), `_turn_ends_total` (`detector`), `_voice_commands_total` (`command`), `_faults_total` (`component`) | `station` |
| turn model counters `cheshire_station_audio_{voiceprints,voiceprint_failures,speaker_traits,speaker_traits_failures}_total`, `_nr_{turns,failures}_total`, `_ca_{scores,failures}_total`, `_ultrasound_tone_windows_total`, `_wake_rejections_total` (`reason`: self_playback) | `station` |
| turn model snapshots `cheshire_station_audio_voiceprint_last_milliseconds`, `_nr_tick_milliseconds`, `_ca_last`, `_ultrasound_band_db` (`band`: 18-23k, 23-30k, 30-45k), `_ultrasound_peak_hertz`, only once the model has worked on the station | `station` |

Ambient light is written by `illuminance_present` (a dark room is 0 lx, not "no data"); with newer
firmware the Wi-Fi counters and the volume and microphone are measurements too, even at zero.

## Traces, the turn journal and Langfuse

### Turn journal

Every finished turn is one `Turn` record ([ui-api.md](ui-api.md)) and goes to three places:

- the **hub's database**, table `turns` (SQLite or Postgres, migration `0003_turns.sql`): the full
  record as JSON plus columns for the UI's filters (time, device, route, speaker id) and a
  lowercased search text. The UI (`/ui/api/turns`, `/ui/api/turns/{id}`) reads from here, so the
  journal survives restarts without any external service. Written in the background right after
  the turn; `CHESHIRE_TURN_RETENTION` (default `2160h` = 90 days, `0` = forever) deletes older
  rows at start and then hourly. Personal turns are stored already redacted (`text`, `stt_text`,
  `answer` = `[личное]`, no recording), exactly as the journal always wrote them;
- the **memory ring** (last 200 turns): the UI's fallback when the database does not answer;
- an **OTLP log record** per turn, unchanged (scope `cheshire/hub/turns`, event `cheshire.turn`,
  body = JSON `Turn`, attributes `cheshire.turn.id`, `cheshire.station`, `cheshire.route`,
  trace/span of the turn span), for anyone who keeps the journal in their own backend. It is
  exported only when a logs endpoint is set.

**Microphone recordings** (`/ui/api/turns/{id}/audio`) stay in memory only, for the last 50
turns, and are lost on restart. That is deliberate: they are recordings of people at home, kept
for debugging a fresh turn, and do not belong in a database with a 90-day retention.

**Moving off ClickHouse.** The hub no longer reads ClickHouse. To keep the old journal, copy it
once (idempotent by turn id, rerunning imports nothing twice; prints counts only):

```bash
# CLICKHOUSE_URL/USER/PASSWORD from the environment or from the database (settings)
cheshire-hub import turns-clickhouse -dry-run     # read N, would import M, already present K
cheshire-hub import turns-clickhouse              # default table otel.cheshire_turns, -table to change
```

Run it with the hub's own environment (same `CHESHIRE_DATABASE_URL`/`CHESHIRE_DATA_DIR` and secret
key), e.g. `kubectl exec deploy/cheshire-hub -- /cheshire-hub import turns-clickhouse`. Old records
older than `CHESHIRE_TURN_RETENTION` are imported and then removed by the next cleanup; set the
retention first if you want to keep them. Afterwards remove `CLICKHOUSE_*` from the environment
(and from the Settings page if they were saved there). The collector rule that routed scope
`cheshire/hub/turns` into `otel.cheshire_turns` can go too.

### Traces

With `OTEL_EXPORTER_OTLP_ENDPOINT` (gRPC by default, e.g. `http://otel-collector:4317`; HTTP with
`OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf` and port 4318) the hub sends a trace per turn: root
span `turn` (station, start, wake word, end detector, route, outcome, cancel_reason, journal id)
with children `stt`, `agent` (under it the agent's `agent.run`, `llm.call` per model request,
`tool <name>` per tool, and `mcp.call` under an MCP tool), `tts` and `tts.first_audio`; separate
spans `announce`, `selftest`, `ha.inventory`, `ota.offer`.

Model calls follow the OpenTelemetry GenAI semantic conventions, so any GenAI-aware backend shows
them as generations:

| Span | Attributes |
|---|---|
| `llm.call` | `gen_ai.operation.name=chat`, `gen_ai.provider.name` (and the older `gen_ai.system`) `anthropic`/`openai`, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.usage.input_tokens` (cache included), `gen_ai.usage.output_tokens`, `gen_ai.usage.cache_read.input_tokens`, `gen_ai.usage.cache_creation.input_tokens` (Claude), `gen_ai.response.finish_reasons`, `gen_ai.request.max_tokens`; `langfuse.observation.type=generation`, `langfuse.observation.completion_start_time` (first streamed chunk) |
| `tool <name>` | `gen_ai.operation.name=execute_tool`, `gen_ai.tool.name`, `gen_ai.tool.call.id`, `langfuse.observation.type=tool`, `cheshire.tool.args`/`cheshire.tool.result` (as in the journal: personal tools without content) |
| `agent.run` | `langfuse.observation.type=agent`, `langfuse.session.id` = `<conversation>/<model session>` (turns that share the model's history until `ALICE_CONVERSATION_IDLE`), totals as `cheshire.usage.*` (not `gen_ai.usage.*`, which would count every token twice) |
| `turn` | `langfuse.trace.name` = route, `langfuse.user.id` = id of the recognised person (absent if not recognised), `langfuse.trace.metadata.station`, `cheshire.private` |

ADK, the agent framework, has its own spans (`invoke_agent`, `generate_content`, `execute_tool`)
and `gen_ai.*` log events. The hub silences that instrumentation scope (`gcp.vertex.agent`):
every model call would otherwise appear twice (and be billed twice in Langfuse), and ADK's
`execute_tool` put the arguments of the personal memory tool into traces.

**Texts in traces** are off by default, as the GenAI conventions require. Set
`OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=true` (or `SPAN_ONLY`/`SPAN_AND_EVENT`) to add
them: `langfuse.observation.input`/`output` on each `llm.call` (the messages of *this* turn in
chat form — the person's words, the model's tool calls, tool results up to 4 KB, the answer),
`gen_ai.tool.call.arguments`/`result` on tool spans, and the question and answer on the `turn`
span. Never included: the system prompt (it holds what people asked the hub to remember and the
home snapshot) and earlier turns of the conversation (one of them may be personal). A personal
turn — it called `personal_memory`, or the phrase asked to remember something or what the hub
knows about the person — carries no texts at all, also in the model requests made before the
memory tool was called: `llm.call` spans are held until the turn ends and only then get their
texts. The turn span of a personal turn shows `[личное]`, like the journal.

### Langfuse

Langfuse ingests OTLP traces over HTTP (not gRPC) at `<host>/api/public/otel` with basic auth
`public-key:secret-key`. If Langfuse is the only traces destination, point the hub at it with the
standard per-signal variables; the turn journal (logs) can keep going to a collector or nowhere:

```bash
OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=https://langfuse.example.lan/api/public/otel/v1/traces
OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_TRACES_HEADERS=Authorization=Basic%20<base64 of pk-lf-…:sk-lf-…>,x-langfuse-ingestion-version=4
OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=true        # optional, see above
# turn journal to a collector, if you want it:
# OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=http://otel-collector:4317
```

The signal-specific endpoint is used as is, so it ends in `/v1/traces`. If traces must reach both
Langfuse and another backend (Jaeger, Tempo, ClickHouse), the hub does not grow a second exporter:
send everything to an OpenTelemetry Collector and fan out there —
[deploy/otel/collector-langfuse.yaml](../deploy/otel/collector-langfuse.yaml) adds an `otlphttp`
exporter for Langfuse (`LANGFUSE_OTLP_ENDPOINT`, `LANGFUSE_AUTH`) next to the others. Langfuse
then shows each turn as a trace named after its route, the model calls as generations with model,
tokens and cost, tools as tool observations, and groups the turns of one conversation into a
session and per recognised person into users.

### Common

Without an endpoint the providers are no-op: no connections, no buffers, no log lines.
`OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` or `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` alone turns on only its
signal, `OTEL_SDK_DISABLED=true` turns both off. Resource: `service.name` (`OTEL_SERVICE_NAME`,
default `cheshire-hub`), `service.version` (image tag), SDK attributes and
`OTEL_RESOURCE_ATTRIBUTES`. A collector that is down does not slow turns (batched export in the
background); the log gets one WARN `OTLP export failed` a minute with the number of suppressed
errors. JSON log lines written during a turn carry `trace_id`/`span_id`. Metrics are not pushed
over OTLP: the collector scrapes `/metrics` itself (receiver `prometheus`, as in
[deploy/otel/collector.yaml](../deploy/otel/collector.yaml)).

## Logs

Runtime messages and attribute keys are in English, and so are comments and documentation;
Russian STT/TTS, replies to the user and the UI are not logs and are not translated.

- The hub writes JSON to stdout; the `turn` line is the result of a turn (journal record id,
  route, outcome, cancel_reason, timings, tools, tokens).
- `cheshired` writes a local text log and forwards WARN/ERROR to the hub in batches every 5 s:
  they are in the hub's log (`station: …`), in `/ui/api/logs` (a ring of 2000 lines) and in
  `cheshire_station_log_lines_total`.
- `cheshire-audiod` has its own local log; read it over SSH.

Local paths:

| Device | Logs |
|---|---|
| Midi | `/data/quasar/logs/cheshired.log`, `/data/quasar/logs/cheshire-audiod.log` |
| Mini 1 | `/data/cheshire/logs/cheshired.log`, `/data/cheshire/logs/audiod.log` |

## Diagnosing stutter

Look at the metrics first rather than turning trace on permanently:

1. `cheshire_station_online`: are the sessions alive.
2. `spotify_send_duration_seconds` and `frames{kind="dropped"}`: is delivery slow, and are frames
   lost after the queue fills up.
3. Wi-Fi RX/TX/retries/failures and RSSI: is the radio link degrading. A good RSSI does not rule
   out a fallen bitrate.
4. In the UI, the station's telemetry history for a day (`/ui/api/stations/{id}/history`): RSSI,
   bitrate, xruns, tick_max_ms side by side.

If you need exact PCM timing, turn trace on at the station temporarily and match the frames
`hub frame` / `ipc ToAudio` / `buffered_frames`. Trace writes a lot of lines to flash and must not
stay on permanently.


## Checks before a rollout

```bash
make test          # go vet + go test -race on the dev machine
make test-linux    # plus the FIFO/pulse tests on Linux
```

A protobuf change needs `make gen` and a commit of the generated Go. Metrics are checked by the
`internal/telemetry` test, UI/API by `internal/hub` (`TestUI*`), the journal by `internal/turnlog`.
