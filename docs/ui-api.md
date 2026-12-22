# Hub: the web UI's JSON API and the turn journal

The contract between `internal/hub/uiapi` (the server; `internal/hub` builds the answers) and
`web/` (the frontend, built into `internal/hub/ui/dist` and embedded into the hub binary). All
paths are under `/ui/api/`, JSON in UTF-8, times are RFC 3339 UTC, durations are milliseconds
(`*_ms`, float). Fields the hub does not know are omitted (the frontend tolerates their absence).

## Security

Login is a browser session (cookie `cheshire_session`, `HttpOnly`, `SameSite=Lax`, `Secure`
behind TLS) or an API token (`Authorization: Bearer chs_…`), see "Login and administration"
below. Without login `/ui/api/*` answers 401 `{"error": "нужно войти"}`, except `auth/login`,
`auth/logout`, `auth/me` and `auth/setup`; the UI's static files are served to everyone (they show
the login page themselves). With `CHESHIRE_AUTH=off` login is off: every request is an admin
without a name, as before there were users.

Roles: a **member** (`member`) sees the overview and the history of the stations, controls them
(say, volume, stop, display, listen, alarm, do-not-disturb, sleep, noise) and sees and edits only
their own person (`GET /ui/api/voices` returns only their profile, everything else with someone
else's `id` is 403); an **admin** (`admin`) can do everything, including the turn journal, logs,
firmware updates, settings, users and the station registry. Not enough rights: 403.

POST accepts only `Content-Type: application/json` and rejects `Sec-Fetch-Site: cross-site`
(403): a plain form from another site does nothing. Answers never contain station tokens, the
Spotify refresh token, secret values, or password and token hashes.

## GET /ui/api/overview

Polled every 5 s.

```jsonc
{
  "at": "2026-11-29T14:17:57Z",
  "hub": {
    "version": "20261129-1",          // hub image
    "started_at": "…",
    "bundle_version": "20261129-1",   // firmware version in the OTA manifest; "" means the manifest is unavailable
    "stt_model": "deepdml/faster-whisper-large-v3-turbo-ct2",
    "tts_url": "ws://…",
    "llm_model": "claude-haiku-5-5", "llm_effort": "low",
    "mqtt_connected": true,
    "ha_connected": true, "inventory_at": "…", "inventory_entities": 120,
    "turn_store": "database",         // database | memory (the database did not answer)
    "selftest": {                     // the last TTS → STT self-test; omitted until the first one
      "at": "…", "ok": true, "tts_ok": true, "stt_ok": true, "roundtrip_ok": true,
      "tts_ms": 840, "stt_ms": 310, "heard": "Проверка связи. Колонка слышит и говорит.",
      "error": ""                     // omitted if everything passed
    },
    "phrase_cache": {"cached": 21, "total": 22, "warmed_at": "…"},
    "tts_fallbacks": {"cached": 0, "generic": 0, "earcon": 2}  // since the hub started
  },
  "stations": [Station],
  "spotify": {
    "configured": true, "linked": true, "updated_at": "…",   // updated_at: the default account's token
    "accounts": 2,                                            // linked accounts
    "streams": [{"device_id": "…", "account_id": "legacy", "device": "Спальня", "running": true,
                 "playing": "Artist — Track", "frames_sent": 1, "frames_dropped": 0, "restarts": 0},
                // an account's personal chain: device_id is the station it plays to, or ""
                {"device_id": "", "account_id": "…", "device": "Cheshire · Тася", "personal": true, "running": true}]
  }
}
```

`Station` (in the order of `CHESHIRE_STATIONS`, stable):

```jsonc
{
  "device_id": "R00000000TEST1", "name": "Спальня", "room": "bedroom",
  "platform": "cucumber",            // cucumber (Midi) | yandexmini
  "online": true, "connected_since": "…", "boot_id": "…",  // connected_since: start of the current session; omitted for an offline station, which has last_seen
  "last_seen": "…",
  "firmware": "20261123-1", "outdated": true, "update_offered_at": "…",
  "update_state": "idle",
  "state": "idle",                   // idle|listening|thinking|speaking|muted|error
  "volume": 40, "muted": false,      // omitted until the station reports them
  "wake_words": ["alisa", "yandex", "yasmina"],
  "last_turn": {"id": "…", "at": "…", "route": "llm", "total_ms": 2391},
  "telemetry": Telemetry,            // the last snapshot; omitted if there was none
  "models": [{"name": "alisa", "family": "activation", "state": "active", "detail": "…"}],
                                     // state: active|disabled|absent|failed
  "timers": [{"id": "…", "kind": "alarm", "label": "работа", "fires_at": "…",
              "weekdays": [1, 2, 3, 4, 5],  // alarm repeat, 1 = Mon … 7 = Sun; omitted = one-off
              "ringing": true,              // omitted if not ringing
              "owner": "Глаша"}],            // who set it (recognised by voice); omitted = unknown
  "ringing": [{"id": "…", "kind": "alarm", "label": "работа", "since": "…", "snoozed": false,
               "owner": "Глаша"}]
                                     // what is ringing now (newer firmware); [] = nothing
  "dnd": {"on": false, "volume_cap": 25, "schedule": "23:00-07:00"},  // schedule omitted without a window
  "ha_device_id": "4f1c…",           // the station's device in the HA registry; omitted until found
  "noise": "pink",                   // the hub's noise on the station: white | pink | brown; omitted = none
  "sleep_at": "…"                    // when the sleep timer turns the sound off; omitted = no timer
}
```

`Telemetry` is a flat snapshot (the names match the fields of the proto `Telemetry`/`AudioStats`):

```jsonc
{
  "at": "…",
  "wifi_rssi_dbm": -44, "wifi_rx_mbps": 1, "wifi_tx_mbps": 121.5,
  "wifi_tx_retries": 0, "wifi_tx_failed": 0,
  "soc_temp_c": 41, "cpu_load": 2.1, "cpu_percent": 19,
  "mem_available_bytes": 845754368, "data_free_bytes": 1, "data_total_bytes": 1,
  "uptime_seconds": 1, "system_uptime_seconds": 1,
  "illuminance_lux": 111, "illuminance_present": true,
  "hub_reconnects": 0, "audiod_restarts": 0, "uplink_dropped": 0, "logs_dropped": 0,
  "processes": [{"name": "cheshire-audiod", "rss_bytes": 1, "cpu_percent": 18, "uptime_seconds": 1, "threads": 9}],
  "audio": {
    "started_at": "…", "chunks_per_sec": 31.2, "xruns": 0, "lost_chunks": 0, "backlog_max": 1,
    "tick_avg_ms": 28, "tick_max_ms": 56, "vqe_ms": 8.5, "spotter_ms": 0.1, "stopword_ms": 1.9,
    "mic_rms": 28, "speaker_rms": 0, "aec_rms": 5, "noise_floor": 7,
    "mic_health": [1, 1, 1, 1], "carrier_alive": true, "heals": 0,
    "spotter_submitted": 1, "spotter_dropped": 0, "stopword_submitted": 1, "stopword_dropped": 0,
    "emit_dropped": 0,
    "wakes": {"alisa": 3}, "wake_subhits": {"yandex": 2},
    "turn_ends": {"neural_vad": 3}, "voice_commands": {"next": 1}, "faults": {},
    "interruptions": 0, "streams_reaped": 0, "playback_errors": 0, "playback_underruns": 0,
    "active_streams": 0, "rnnt_decodes": 0, "rnnt_failures": 0, "rnnt_last_ms": 0, "doa_last_deg": 0,
    // turn models (AudioStats 37-51); firmware without them sends zeros
    "voiceprints": 41, "voiceprint_failures": 1, "voiceprint_last_ms": 67,
    "speaker_traits": 41, "speaker_traits_failures": 0,
    "nr_turns": 38, "nr_failures": 0, "nr_tick_ms": 23.4,   // neural noise reducer (Midi)
    "ultrasound_band_db": [-31.2, -42.5, -55.1],            // 18-23, 23-30, 30-45 kHz relative to 2-8 kHz; omitted without the meter
    "ultrasound_peak_hz": 0, "ultrasound_tone_windows": 3,
    "ca_scores": 44, "ca_failures": 0, "ca_last_score": 10.5,
    "wake_rejections": {"self_playback": 2}
  }
}
```

## GET /ui/api/stations/{device_id}/history?minutes=60

History of telemetry snapshots from the hub's memory (a 24 h ring, a point per station snapshot,
~30 s). `minutes` 1..1440, default 60.

```jsonc
{"points": [{"at": "…", "wifi_rssi_dbm": -44, "wifi_tx_mbps": 121, "wifi_rx_mbps": 1,
             "wifi_tx_retries": 0, "wifi_tx_failed": 0, "cpu_percent": 19, "cpu_load": 2.1,
             "soc_temp_c": 41, "mem_available_bytes": 1, "mic_rms": 28, "noise_floor": 7,
             "aec_rms": 5, "tick_max_ms": 56, "xruns": 0, "lost_chunks": 0,
             "illuminance_lux": 111}]}
```

## GET /ui/api/turns?limit=50&before=<RFC3339>&device_id=<id>&route=<route>&speaker_id=<id>&q=<text>

List of turns, newest first. `limit` ≤ 200. `before` is the cursor: the `at` of the last item of
the previous page at full (nanosecond) precision; the comparison is strict (`<`). `q` is a
substring of the text or the answer. `speaker_id`: turns of one recognised person (the voice
profile id). Source: the `turns` table of the hub's database (`"store": "database"`); if the
database does not answer, the in-memory ring of the last 200 turns (`"store": "memory"`).

```jsonc
{"turns": [TurnSummary], "store": "database"}
```

`TurnSummary`: `id, at, device_id, station, text, answer, route, outcome, error,
total_ms, tools: ["timer"], has_audio, speaker, child_mode, private` (`speaker` is omitted if the
voice was not recognised; `child_mode` is `profile | voice`, omitted outside child mode;
`private: true` is a turn about a person's memory, its `text` and `answer` are `[личное]`).

## GET /ui/api/turns/{id}

The full `Turn` record (the same JSON is the `body` of the `turns` row and of the OTLP log record):

```jsonc
{
  "id": "01JD…",                 // ULID-like, sorts by time
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "at": "…", "device_id": "…", "station": "Спальня", "room": "bedroom",
  "firmware": "20261123-1",
  "start": "wake",               // wake | followup | button | hub
  "wake_word": "alisa", "doa_deg": 120, "barge_in": false,
  "end_reason": "silence", "end_detector": "neural_vad",
  "text": "Алиса, погода.",       // what went to the agent (after stripping the wake word)
  "stt_text": "Алиса, погода.",   // raw STT result
  "stt_backend": "whisper",       // whisper | rnnt
  "stt_model": "…",
  "answer": "В Берлине сейчас…",
  "route": "llm", "outcome": "ok", "error": "",
  "model": "claude-haiku-5-5", "effort": "low",
  "timings": {"utterance_ms": 1800, "stt_ms": 420, "agent_ms": 1500,
              "first_sentence_ms": 900, "first_audio_ms": 1300, "total_ms": 3046},
  "tokens": {"input": 4100, "cached": 3800, "output": 60},
  "tools": [{"name": "get_weather", "args": {"city": "Берлин"}, "result": "…",
             "error": "", "ms": 310}],
  "followup": false, "followup_depth": 0,
  "light": "…", "mood": "…",
  "audio_bytes": 12345, "has_audio": true,
  "tts_fallback": "cached",       // omitted if synthesis worked: cached | generic | earcon
  "speaker": "Глаша",              // recognised by voice; omitted = not recognised or no voiceprint
  "speaker_score": 0.82,          // similarity to the best profile (also for an unrecognised voice); omitted without voiceprint/profiles
  "speaker_id": "p-3f9c…",        // id of the recognised person (voice profile); omitted if not recognised
  "traits": {"child_score": 0.08, "female_score": 0.91, "child": false, "female": true,
             "adult_confident": true, "model": "next-age-0.2-thr60+next-gender-0.2"},
                                  // the speaker's classifier for this utterance; omitted = not sent
  "child_mode": "voice",          // child mode: profile (the profile flag) | voice (the classifier); omitted = none
  "speech_enhancement": "blend",  // the speaker's noise reducer on the turn audio: blend | wet; omitted = none
  "ca_score": 10.5,               // counteractivation of the wake word; omitted = the speaker did not send it
  "ultrasound": {"band_db": [-31.2, -42.5, -55.1], "peak_hz": 0, "tone_windows": 3},
                                  // the station's last ultrasound meter report (Midi); omitted = none
  "private": true                 // the turn called personal_memory or asked "about me": text, stt_text, answer are
                                  // "[личное]", there is no recording, the tool keeps only action/id and the outcome
}
```

A tool's `result` is cut to 4 KB, `args` are as is (JSON).

`timings`: zero is the end of speech (the station or the hub decided the phrase is over).
`utterance_ms` is the length of speech up to zero; `stt_ms` and `agent_ms` are consecutive
durations (the agent starts after STT); `first_sentence_ms`, `first_audio_ms`, `total_ms` are
offsets from zero.

Values: `route` is `llm | local_intent | time | stop | wake_only | false_wake | empty |
cancelled | failed | alarm_stop | alarm_snooze | dnd | voice_enroll |
voice_whoami | voice_forget` (`weather` only on old turns: the direct weather route was removed);
`outcome` is `ok | error | cancelled`, with `cancelled` the field `cancel_reason` is
`barge_in | arbiter_lost | stop_word | disconnect | superseded`; `start` is
`wake | followup | button | hub`; `timers[].kind` is `timer | alarm | reminder`; a station's
`update_state` is `idle | downloading | trial | confirmed | rolled_back | failed` (as in the proto
`Telemetry.update_state`), plus `offered` when the hub offered a version and the station has not
started yet.

## GET /ui/api/turns/{id}/audio

`audio/ogg` of the turn's recording, only while it is in the hub's memory (the last 50 turns).
404 if it is gone. Recordings are never written to the database or exported: they are
recordings of people at home, kept only to debug a fresh turn.

## GET /ui/api/logs?device_id=&level=WARN&limit=200

WARN/ERROR lines forwarded by the stations (a ring of 2000 lines in the hub's memory), newest
first; `level` is the minimum level (`WARN` returns WARN and ERROR):
`{"lines": [{"at", "device_id", "station", "process", "level", "text"}]}`.

## GET /ui/api/voices

Voice profiles (People), what each person asked to be remembered about themselves, and the
enrolments in progress. The answer has no voiceprints.

```jsonc
{
  "profiles": [{"id": "9f2c…", "name": "Глаша", "samples": 3, "child": false,
                "model": "ecapa-tdnn-seq-1", // voiceprint version; "" = recorded before 2026-11-29, recognises nobody
                "created_at": "…", "updated_at": "…",
                "last_seen": "…",          // the last agent turn where recognised; omitted = never
                "facts": [{"id": "f1", "text": "не ест мясо", "created_at": "…"}]}],
  "enrollments": [{"device_id": "…", "station": "Спальня", "name": "Федя", "samples": 1, "needed": 3,
                   "started_at": "…"}],
  "threshold": 0.8, "margin": 0.05, "samples_needed": 3,
  "child_score": 0.8,       // the confidence at which an unknown voice is a child (CHESHIRE_CHILD_SCORE)
  "child_by_voice": true    // false = child mode only by the profile flag
}
```

## POST

The body is JSON, the answer is `{"ok": true}` or `{"error": "…"}` with a 4xx/5xx code.

| Path | Body |
|---|---|
| `/ui/api/announce` | `{"text": "…", "device_ids": ["…"], "chime": false, "expect_reply": false}` (empty = all online; `chime` is the notification chime before the text, `expect_reply` listens for an answer afterwards) |
| `/ui/api/volume` | `{"device_id": "…", "level": 40}` |
| `/ui/api/stop` | `{"device_id": "…"}` (empty = all) |
| `/ui/api/display` | `{"device_id": "…", "text": "…", "scroll": false, "duration_ms": 5000}` |
| `/ui/api/listen` | `{"device_id": "…"}`: open the microphone without a wake word |
| `/ui/api/update` | `{"device_id": "…"}`: offer OTA now |
| `/ui/api/voices/enroll` | `{"device_id": "…", "name": "Глаша", "rewrite": false}`: voice enrolment: the station asks to say a phrase and listens to three utterances; the same name is added to the profile, `rewrite: true` replaces the voiceprint (id, flag and memory stay); name up to 40 characters (400), station offline: 409 |
| `/ui/api/voices/cancel` | `{"device_id": "…"}`: abandon the enrolment (404 if there is none) |
| `/ui/api/voices/delete` | `{"id": "…"}`: forget a person: the profile, their memory and the owner marks of their schedules are deleted (404: no such person, 500: the voice is forgotten but the memory was not deleted) |
| `/ui/api/voices/child` | `{"id": "…", "child": true}`: the "child" flag: this voice's turns are in child mode (404: no profile) |
| `/ui/api/voices/memory/delete` | `{"id": "…", "fact_id": "f1"}` or `{"id": "…", "all": true}`: forget one fact or everything (404: no profile or fact, 400: neither given) |
| `/ui/api/noise` | `{"device_id": "…", "color": "pink"}`: noise on the station (`""` turns it off); an unknown colour is 400 |
| `/ui/api/sleep` | `{"device_id": "…", "minutes": 30}`: sleep timer, 0..480 (0 clears it) |
| `/ui/api/dnd` | `{"device_id": "…", "on": true}`: the station's do-not-disturb |
| `/ui/api/alarm` | `{"device_id": "…", "action": "stop" \| "snooze", "minutes": 10, "timer_id": ""}`: to the station's ringing; `minutes` 0..120 (0 = 9 minutes, as in stock), an empty `timer_id` means whatever is ringing; nothing ringing: 409 |

Member: `voices/enroll` records only their own person's voice (the hub fills in the name; another
name or a user without a person is 403); `voices/delete`, `voices/child` and
`voices/memory/delete` only with their own `id`; `voices/child` only `"child": true` for a member
(an admin turns child mode off, otherwise 403). `/ui/api/update` is admin only.

## Login and administration

### Login (everyone)

| Method and path | Body → answer |
|---|---|
| `GET /ui/api/auth/me` | → `{"user": "admin", "id": "…", "display_name": "…", "role": "admin", "person_id": "…", "auth": "required", "oidc": false, "setup": false, "password_login": true, "password": true}`; not logged in: `user: ""` and no role (200); `auth: "off"`: login is off, role `admin`; `setup: true`: there are no users, the first admin is needed; `password_login: false`: with OIDC, password login is off (the login page shows only the provider button) |
| `POST /ui/api/auth/login` | `{"username": "…", "password": "…"}` → the same as `me`, plus the session cookie; wrong: 401, more than 5 failures a minute per name or address: 429; 403 while password login is off (OIDC without `CHESHIRE_PASSWORD_LOGIN`) |
| `POST /ui/api/auth/logout` | `{}` → `{"ok": true}`, the session is deleted, the cookie cleared |
| `POST /ui/api/auth/setup` | `{"token": "<setup token from the log>", "username": "…", "display_name": "…", "password": "…"}` → `me` and the cookie; only while there are no users (otherwise 409), a wrong token: 403; 403 with OIDC and without `CHESHIRE_PASSWORD_LOGIN` (there is no setup token) |
| `POST /ui/api/auth/password` | `{"current": "…", "new": "…"}`: your own password (8 characters or more); other sessions are closed; 403 while password login is off |
| `GET /ui/api/auth/tokens` | → `{"tokens": [{"id", "name", "created_at", "last_used_at", "expires_at"}]}`: your own API tokens, without values |
| `POST /ui/api/auth/tokens/create` | `{"name": "home-assistant", "days": 0}` (0 = never expires) → `{"ok": true, "id": "…", "token": "chs_…"}`: the value is shown only here |
| `POST /ui/api/auth/tokens/delete` | `{"id": "…"}`: revoke your own token |
| `GET /auth/oidc/login?next=/#/people` | login through the OIDC provider (a browser, not JSON): a redirect to the provider, back to `/auth/oidc/callback`, then to `next` |

An API token acts with its owner's role on `/ui/api/*` and on `HubService` (`Announce`,
`ListStations`, Connect/gRPC), which answers `unauthenticated` without one.

### Users (admin)

| Method and path | Body → answer |
|---|---|
| `GET /ui/api/users` | → `{"users": [{"id", "username", "display_name", "role", "person_id", "disabled", "password": true, "oidc": [{"issuer", "email"}], "self", "created_at", "updated_at"}], "people": [{"id", "name"}], "oidc": true}` |
| `POST /ui/api/users/save` | `{"id": "" \| "…", "username", "display_name", "role": "admin" \| "member", "person_id": "" \| "…", "disabled": false, "password": "" }`: create (`id` empty) or edit; an empty password means no change (a new user gets no password, OIDC only); a taken name: 409; an edit that leaves no enabled admin: 409; changing the role or the password and disabling close the user's sessions |
| `POST /ui/api/users/delete` | `{"id": "…"}`; yourself and the last admin: 409 |

### Settings (admin)

`GET /ui/api/settings` → `{"keys": [...], "restart_pending": false, "database": "sqlite /data/cheshire/cheshire.db"}`,
a key is `{"name", "group", "type", "default", "options", "doc", "secret", "bootstrap", "env_only", "aliases", "value", "set", "source": "env" | "store" | "default", "readonly", "managed_by", "stored_too", "broken", "updated_at"}`.
Secrets never have a `value`. `readonly`: the key is set by the environment (which wins over the
database), is environment-only (`bootstrap`; `env_only` is the MCP registry and stdio from the UI)
or is edited on its own page (`managed_by: "stations"` for `CHESHIRE_STATIONS`; `"providers"` for
the model, STT, TTS and web search keys: only the providers page clears a key when the address
changes; `"integrations"` for Home Assistant, MQTT and Spotify). The UI's Settings page does not
show these groups, only a link to their page. `stored_too`: the key is set by the environment, and
the database already has its own value (for example after `cheshire-hub settings import-env`): it
takes effect once the variable is removed from the deployment. `broken`: the value in the
database does not decrypt with the hub's key.

`POST /ui/api/settings/save` `{"values": {"WEATHER_CITY": "…"}, "unset": ["MQTT_BROKER"]}` →
`{"ok": true, "restart_pending": true, "cleared": ["HASS_TOKEN"]}`. An empty value is the same as
`unset`. All or nothing: an unknown key, a wrong type or a value the hub would not start with is
400; an environment key, a bootstrap key, an `env_only` key or one with its own page is 409. A
stored secret does not follow a new address: changing `HASS_URL`, `OIDC_ISSUER`, `MQTT_BROKER` or
`CLICKHOUSE_URL` without a new `HASS_TOKEN`, `OIDC_CLIENT_SECRET`, `MQTT_PASSWORD` or
`CLICKHOUSE_PASSWORD` clears the stored one (`cleared`), and if the secret is set by the
environment it is 409: the address and the secret change together in the deployment. The hub
reads settings at start: what is saved takes effect after `POST /ui/api/admin/restart` (`{}` →
`{"ok": true}`; the hub exits with code 0, and the container's restart policy brings it up).

### Spotify accounts

Several accounts, at most one per person, exactly one default ([spotify.md](spotify.md), "Several
accounts"). A member sees and touches only their own person's account; the admin assigns people
and the default. Without Spotify keys (or without Soloist in the image) `GET` answers
`{"configured": false, "accounts": []}` and POST is 409.

`GET /ui/api/spotify/accounts` →

```jsonc
{
  "configured": true,
  "can_manage": true,                 // admin
  "accounts": [{
    "id": "legacy", "label": "Дом", "display_name": "Дом", "spotify_user_id": "…",
    "person_id": "…", "person_name": "Глаша",   // omitted = nobody's
    "default": true,
    "token_ok": true,                 // false = the token did not decrypt: «Привязать заново»
    "updated_at": "…",
    "device": "Cheshire · Глаша",     // personal device; omitted for the default account
    "paired": true,                   // the personal device has signed in to the account at least once (always true for the default)
    "running": false,                 // the personal chain is up
    "pairing_until": "…",             // waiting for the device to be picked in Spotify (omitted outside pairing)
    "station": "Спальня"              // where the personal chain plays
  }]
}
```

- `POST /ui/api/spotify/link` `{"account_id"?: "…", "person_id"?: "…", "default"?: true}` → `{"url": "https://accounts.spotify.com/authorize?…"}`.
  Without `account_id` it is a new account (the same Spotify account is not duplicated but gets a
  new token), with it a relink (only with the same Spotify account). Member: `person_id` only
  their own, `default` is 403; `account_id` only their own account.
- `POST /ui/api/spotify/accounts/save` `{"id": "…", "person_id"?: "…" | "", "default"?: true}` → `{"ok": true}`
  (admin). The person already has another account: 409; the default cannot be taken off, only
  given to another account.
- `POST /ui/api/spotify/accounts/delete` `{"id": "…"}`: unlink; the default mark goes to the
  oldest of the remaining ones. Member: only their own, and not the default account.
- `POST /ui/api/spotify/accounts/pair` `{"id": "…"}` → `{"device": "Cheshire · Глаша", "until": "…"}`:
  bring up the personal chain for 15 minutes for pairing from a phone. The default account: 409
  (it plays through the station devices); three personal chains already up and all playing: 503.

### Integration settings (admin)

The Home Assistant, Spotify and GitHub pages of the Integrations section (`#/integrations/home-assistant`,
`#/integrations/spotify`, `#/integrations/github`): keys `HASS_URL`, `HASS_TOKEN`, `MQTT_BROKER`, `MQTT_USERNAME`,
`MQTT_PASSWORD`, `CHESHIRE_HA_AUTOMATIONS`, `SPOTIFY_CLIENT_ID`, `SPOTIFY_CLIENT_SECRET`, `SOLOIST_API_KEY`, `CHESHIRE_GITHUB_TOKEN`,
`CHESHIRE_ISSUES_REPO`, `CHESHIRE_ISSUES_LABELS`, `CHESHIRE_ISSUES_REVIEW`. The Spotify
callback is `CHESHIRE_PUBLIC_URL` (Settings page, group `auth`) + `/spotify/callback`.

`GET /ui/api/integrations/settings` → `{"keys": [...], "restart_required": false}`, a key as in
`/ui/api/settings` (`group`: `homeassistant`, `music` or `github`). `restart_required`: the value of one of
these keys is now not the one the hub started with; the `github` keys do not count, problem reports read
them at every report, nor does `CHESHIRE_HA_AUTOMATIONS`, which the agent reads on every turn.

`POST /ui/api/integrations/settings/save` `{"values": {"HASS_URL": "…"}, "unset": ["MQTT_PASSWORD"]}` →
`{"ok": true, "restart_required": true, "applied": ["home-assistant"], "cleared": ["HASS_TOKEN"], "apply_error": "…"}`.
The rules are those of `/ui/api/settings/save` (type, all or nothing, 409 for an environment key or
another page's key, changing `HASS_URL`/`MQTT_BROKER` without a new secret clears the stored one,
and with the secret from the environment it is 409). Editing `HASS_URL` or `HASS_TOKEN` reconnects
the built-in Home Assistant MCP server at once (`applied`); the devices in the prompt,
`home_control`, MQTT and Spotify are built by the hub at start and wait for a restart
(`restart_required`). `apply_error`: saved, but reconnecting failed.

### Pages of the admin sections

Integrations, Providers and Settings are an index plus one page per item (hash routes, so a reload
or a shared link opens the same page; every nested page has breadcrumbs back to its index):

| Route | Page | Reads |
|---|---|---|
| `#/integrations` | Home Assistant, Spotify and every MCP server as a row: status (`работает`, `ошибка`, `выключен`, `не настроен`, `подключается`) and a one-line summary | `overview`, `integrations/settings`, `mcp/servers` |
| `#/integrations/home-assistant` | REST, MCP server and MQTT state, sections «Подключение» (`HASS_URL`, `HASS_TOKEN`) and «MQTT», the HA MCP server's tools with switches, «Проверить» (`mcp/servers/test` by id) | same |
| `#/integrations/spotify` | accounts (person, default, relink, pair, unlink, «Привязать аккаунт»), Connect devices and their Soloist stream (`overview.spotify.streams`), app keys and the Soloist key | `spotify/accounts`, `voices`, `overview`, `integrations/settings` |
| `#/integrations/mcp/<id>` | one MCP server: transport, URL or command, header and env names (values never), state and last error, tools with switches, test; UI records also edit, switch off and delete; built-ins show their enable setting (`settings/save`, after a restart) and related settings (`weather`, `transport`) | `mcp/servers`, `settings` |
| `#/integrations/github` | problem reports: what leaves the home, «Токен» (`CHESHIRE_GITHUB_TOKEN`, with the required token permissions in the hint) and «Задачи» (repository, labels, review) | `integrations/settings`, `reports` |
| `#/integrations/new` | add an MCP server | `mcp/servers` |
| `#/reports`, `#/reports/<id>` | «Жалобы»: the list (status, station, how, issue link); one report with its state, the complaint, the source turn, an editor for a draft or a failed one («Отправить в GitHub» / «Отправить снова», «Сохранить», «Отклонить», «Удалить») | `reports` |
| `#/providers`, `#/providers/{llm,stt,tts,search}` | index with the current choice and self-test state; one page per kind with its form and «Проверить» | `providers`, `overview.hub.selftest` |
| `#/settings`, `#/settings/<group>` | groups of `/ui/api/settings` (`home`, `stations` with the station registry, `voice`, `behaviour`, `integrations`, `auth`, `observability`, `bootstrap`); one page per group | `settings` |

MCP servers live under `mcp/` so that a server id never collides with `new`, `spotify` or
`home-assistant`. Each form section has its own save button and sends only its own keys; labels and
help are Russian (`web/src/lib/settingText.ts`, keyed by setting name), the catalog `doc` stays English
for the CLI and docs and shows as a tooltip on the setting name. A stored secret has no input: «Заменить»
opens one, «Стереть» puts the key into `unset`.

### Station registry (admin)

| Method and path | Body → answer |
|---|---|
| `GET /ui/api/admin/stations` | → `{"managed": "store" \| "env", "editable": true, "stations": [{"device_id", "name", "room", "token"}], "pending": [{"device_id", "model", "platform", "firmware", "peer", "since", "expires_at", "known", "has_token", "online"}]}`; `has_token`/`online`: the registry station with this `device_id` has a valid token / a live session |
| `POST /ui/api/admin/stations/save` | `{"device_id", "name", "room", "token": ""}`: create or rename; for a new station without `token` the hub makes one up and returns `{"ok": true, "token": "…"}` once; for an existing one an empty `token` keeps the old one, a non-empty one cuts its live session |
| `POST /ui/api/admin/stations/rotate` | `{"device_id"}` → `{"ok": true, "token": "…"}`: a new token, shown once; the old one no longer works, a session with the old one is cut. The token never goes over the stream |
| `POST /ui/api/admin/stations/pair` | `{"device_id", "code", "name", "room"}`: approve a request: the station enters the registry with a new token, which goes to it over the stream. A wrong code: 400, no request (expired, the station left): 404, too many wrong codes: 429 |
| `POST /ui/api/admin/stations/revoke` | `{"device_id"}`: the token no longer works (`token: false`), the station's live session is cut; no such station: 404 |
| `POST /ui/api/admin/stations/delete` | `{"device_id"}`: the station's live session is cut; no such station: 404 |
| `POST /ui/api/admin/stations/order` | `{"device_ids": ["…", "…"]}`: the new order, exactly the same stations |

A registry from `CHESHIRE_STATIONS` (`managed: "env"`) is read-only: edits are 409. A new station
connects without a restart; an open session sees a rename after reconnecting.

`pending` lists the stations asking to be paired (`docs/architecture.md` §4.8): what they said in
`Hello`, their address, when they came and when their code expires; `known` means the device id is
already in the registry (its token was revoked or lost). The code itself is never in the API: only
the station shows and says it. `token: false` on a station means its token was revoked.

`GET /healthz` (no login): 200 `ok` if the hub is alive and the database answers, otherwise 503.

### Problem reports (admin)

Complaints by voice (`report_problem`) and from a turn page, built into GitHub issues
([operations.md](operations.md), "Problem reports"). Only scrubbed text is stored and returned.
Types: `web/src/api/gen/reports.ts` (tygo from `internal/hub/reporting/views.go`).

`ReportView`: `{"id", "created_at", "updated_at", "station", "source": "voice" | "ui", "turn_id",
"status": "draft" | "sent" | "failed" | "discarded", "complaint", "title", "body", "issue_url", "error",
"editable"}`; `editable` is true for `draft` and `failed`.

| Method and path | Body → answer |
|---|---|
| `GET /ui/api/reports` | → `{"reports": [ReportView], "configured": true, "review": false, "repo": "alice-and-cheshire/cheshire"}`, newest first, at most 200; `configured`: a GitHub token is set |
| `GET /ui/api/reports/{id}` | → `ReportView`; 404 if there is none |
| `POST /ui/api/reports/create` | `{"turn_id", "comment"}` → `ReportView`: builds a report from the turn and the turns of its station before it (the model writes it: allow a minute), then keeps it as a draft (review on, or no token) or sends it; a failed delivery is in `status`/`error`. A private turn: 403; an unknown turn: 404; `comment` over 2000 characters: 400 |
| `POST /ui/api/reports/save` | `{"id", "title", "body"}` → `ReportView`; only a draft or a failed report (400 otherwise); the title is cut to 80 characters |
| `POST /ui/api/reports/send` | `{"id"}` → `ReportView` with `status: "sent"` and `issue_url`. No token: 409. GitHub refused: 502 `{"error", "report"}` with the report now `failed`. Already sent or discarded: 400 |
| `POST /ui/api/reports/discard` | `{"id"}` → `ReportView` with `status: "discarded"`; only a draft or a failed report |
| `POST /ui/api/reports/delete` | `{"id"}` → `{"ok": true}`; 404 if there is none |

## Turn journal storage

Every finished turn is written by the hub itself into the `turns` table of its database (SQLite
or Postgres, migration `0003_turns.sql`): `body` = the JSON `Turn` above, plus the columns the
list filters on (`at` in nanoseconds, `device_id`, `route`, `speaker_id`, a lowercased `search`
text for `q`). The write happens in the background right after the turn; until it lands,
`/ui/api/turns/{id}` finds the turn in the memory ring. Rows older than `CHESHIRE_TURN_RETENTION`
(default `2160h`, `0` = keep forever) are deleted at start and hourly. Personal turns are stored
redacted, as everywhere.

The same record also goes out as an OTLP log record, unchanged (`service.name=cheshire-hub`,
scope `cheshire/hub/turns`, event name `cheshire.turn`, `Body` = JSON `Turn`, attributes
`cheshire.turn.id`, `cheshire.station`, `cheshire.route`, TraceId/SpanId of the turn span), when
a logs endpoint is set (`OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`). The
UI does not read it back.

The hub no longer reads ClickHouse. A journal that a collector used to write into
`otel.cheshire_turns` is copied once with `cheshire-hub import turns-clickhouse [-dry-run]
[-table db.table]` (reads `CLICKHOUSE_URL`, `CLICKHOUSE_USER`, `CLICKHOUSE_PASSWORD`; idempotent
by turn id; prints counts only); after that the `CLICKHOUSE_*` settings can be removed.

## Implementation notes (hub)

- `Turn.at` is the start of the turn (wake or start of listening); the OTLP record's `Timestamp`,
  the `at` column of `turns` and the `before` cursor use it too. An unparseable `before` is 400.
- `has_audio` in the list and in the record: whether the microphone recording is in the memory of
  the pod that answers (after a restart `false` for every turn read from the database).
- The `cheshire.station` attribute is the station's name from the registry (like the `station`
  label in Prometheus).
- `turns.store` is `memory` if the database did not answer: the hub serves the memory ring.
- `hub.llm_model`/`llm_effort`: the model of the last turn that named it; before that
  `CLAUDE_MODEL`/`CLAUDE_EFFORT`.
- A station offline: `volume`, `muted`, `state` are omitted (no longer current), `telemetry` is the
  last snapshot with its own `at`. `system_uptime_seconds` is omitted for firmware that does not
  send it; in `history` the audio fields are omitted while audiod is not connected.
- `POST /ui/api/announce` answers `{"ok": true, "stations": ["Спальня"]}`: where it was spoken;
  the phrase waits until the station finishes its current answer. Stations in do-not-disturb do
  not speak the phrase; if it was spoken nowhere for that reason alone, 409.
  `POST /ui/api/display`: `duration_ms` default 5000, 500..120000; text up to 120 characters.
  `POST /ui/api/update` offers only a bundle newer than the firmware (otherwise 409), and at once,
  without a pause between retries.
- Spotify: `POST /ui/api/spotify/link` starts linking and the UI goes to the returned URL; the hub
  shows the OAuth result on its own page with a link to `/`. The old `/spotify/login` (admin)
  relinks the default account.
