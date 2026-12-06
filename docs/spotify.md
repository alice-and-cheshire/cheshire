# Spotify: support design

## How it works today: Soloist

Music is an optional part of the hub. Below, from section 1 on, is the first draft (librespot);
the code uses **Soloist** instead of librespot: a headless Spotify Connect client from Spotify
itself. Everything else (the Web API for voice, PCM to the speaker over `PlayStream`, the agent's
tools) is as in the draft.

- **A chain per station** (`internal/hub/music/supervisor.go`): a headless PulseAudio with a
  pipe sink into a FIFO + a Soloist process with `PULSE_SERVER` pointing at that pulse; the hub
  reads the FIFO, encodes it and sends it to the speaker. Soloist outputs sound only through
  PulseAudio/PipeWire, hence pulse. Each station shows up in Spotify Connect under its own name
  from the registry.
- **What you need**:
  - the Soloist binary in `out/soloist` when the image is built (`cmd/cheshire-hub/Dockerfile`).
    It is proprietary: it is not in the repository and never will be, and there is no download
    link either. Where to get it and on what terms is up to Spotify; a build lives 90 days and
    then has to be replaced with a new one. It needs glibc ≥ 2.38 (the image is on Debian
    trixie);
  - `SOLOIST_API_KEY`, the Soloist key, created by a Spotify Premium account in the Spotify
    developer dashboard;
  - a Spotify Web API app (`SPOTIFY_CLIENT_ID`, `SPOTIFY_CLIENT_SECRET`) and the hub's public URL
    `CHESHIRE_PUBLIC_URL`. **The Spotify app must list the redirect URI
    `<CHESHIRE_PUBLIC_URL>/spotify/callback`** (Spotify Developer Dashboard → the app →
    Settings → Redirect URIs), e.g. `https://hub.example.lan/spotify/callback`. Linking starts
    from the Spotify page under Integrations or from People (see "Several accounts" below).
    The OAuth traffic (authorize URL, code exchange, token refresh) is `golang.org/x/oauth2`;
    when Spotify answers a refresh with a new refresh token, the hub stores it in the account.
    `SPOTIFY_AUTH_HOST` and `cmd/spotify-auth` are gone (2026-12). A `SPOTIFY_AUTH_HOST` left in
    the database moves into `CHESHIRE_PUBLIC_URL` at start (when that is not set) and is deleted;
    one left in the environment is read only while `CHESHIRE_PUBLIC_URL` is empty, with a WARN
    at every start. Without any public URL linked accounts still play and refresh their
    tokens; only linking a new one answers 409 «не задан CHESHIRE_PUBLIC_URL»;
  - Spotify Premium: Connect does not work without it.
- **Without Soloist** the image builds and the hub works. Without `SOLOIST_API_KEY` the chains
  do not come up; without Web API linking the `spotify_*` tools answer that Spotify is not set up;
  a key without the binary logs the warning `spotify: soloist start` on every attempt.

If Soloist is not available to you, treat music as a feature of the author's home setup: there is
no other Connect client in the code today (librespot from the draft below is a possible
replacement, not implemented).

## Several accounts

People at home may have their own Spotify accounts: their own Liked Songs, playlists and
recommendations, and one account's Premium plays on only one device at a time. The hub keeps a
set of accounts (table `spotify_accounts`, tokens encrypted): an account belongs to a person from
People or to nobody, and exactly one is **the default**.

**Who listens to which account.** `spotify_play`, `spotify_control`, `spotify_now` look at whom
the hub recognised by voice in this turn:

- a recognised person with their own account whose personal device is connected to the speakers:
  their account;
- an unknown voice, a person without their own account or with a device not connected yet: the
  default account (in the last case the model gets the `note` «личный аккаунт ещё не подключён к
  колонкам»).

Music one person started plays on the station until someone stops it. The hub remembers whose
music is on the station (the station's owner):

- "pause", "next", "stop", "what's playing" from anyone act on what is playing (the station
  owner's account), not on the speaker's account;
- "play …" from a second person on the same station **replaces** the music: the station moves to
  their account, and the previous account is paused on its own device (their phone's Spotify shows
  paused, not "playing in the Bedroom");
- "like" by voice puts the playing track into the Liked Songs of **whoever is speaking** (with
  their account); an unknown voice and "like" from the local remote (no voice to recognise there)
  go to the account whose music is playing.

Two accounts on different stations play at the same time and independently. One account on two
stations at once is impossible: that is how Premium works; a new request moves its music to the
new room.

### Why a personal device and not a transfer to the station's device

The first idea is to keep one Soloist per station and transfer playback to it with the Web API
token of whoever asked. That does not work:

- Soloist signs in to Spotify with **one** account. Its data dir holds one session: the binary
  (`soloist 1.3.10.17`, 2026-10-26) has the strings "Restoring with %zu stored sessions (expected
  at most 1), restoring the first" and "stored session(s) other than the one being written
  (expected at most 1 stored)".
- The account can be changed only by signing in through Spotify Connect: `--pair` is
  "Authenticate via Connect and exit"; the binary has a Zeroconf server (`zeroconf: received
  addUser`, `ConnectZeroconfLoginProtocol`), the same one through which a device is picked in the
  Spotify app on a phone on the same network (that is why the hub pod is on the host network, for
  mDNS). Soloist has neither a key nor a Web API token to sign in with: `--api-key` is a developer
  key, not an account.
- The Web API transfers playback (`PUT /v1/me/player`) only to devices in
  `/v1/me/player/devices` of its own token, that is, devices signed in to that account. A station
  device signed in to the default account will not appear in another account's list.

So each account needs its own Soloist. The cheapest option that works:

- **the default account**, as before: a pulse + Soloist chain per online station, the device is
  named after the station («Спальня»), always alive. The migrated token is the `legacy` account
  with the old directories `SPOTIFY_DATA_DIR/<station>/soloist`, so speakers that are already
  paired do not need pairing again;
- **any other account**: one **personal** chain «Cheshire · Имя» per account, not per station:
  Premium plays in one place at a time anyway. The hub brings it up on the first request, waits up
  to 20 s for it to sign in (the session from `SPOTIFY_DATA_DIR/accounts/<id>/soloist`), and routes
  its sound to the station where it was asked; asked in another room, it moves there. After
  20 minutes without sound the chain goes down; at most three personal ones live at once (Soloist
  weighs as much as a desktop client), a fourth stops the oldest quiet one.

The price is one pairing per person: «Подключить колонки» (connect speakers) on an account (the
Spotify page or People) brings up its personal chain for 15 minutes, and the person, on a phone on
the home Wi-Fi signed in to that account, opens Spotify → Devices → «Cheshire · Имя». As soon as
the device appears in the account, the hub puts a `paired` marker next to its data dir, and this
person's voice starts playing from their account. Until the marker exists, their voice uses the
default account.

The personal chain is visible in Spotify Connect while it is up: you can cast to it from a phone,
and the sound goes to the station where this account played last (unless another account replaced
it there since; then nowhere until someone calls it by voice). Someone else's music playing on a
station is not interrupted by such a cast (the station is busy while its owner sends sound, and
for 30 s after a voice request).

Changing the default account switches the station chains to the new account: its station devices
have to be picked in Spotify again for each station, and the previous default account becomes an
ordinary one with a personal device (pairing too). That is why «По умолчанию» (default) in the UI
is a rare operation.

### Linking

- **Admin** (the Spotify page under Integrations): «Привязать аккаунт» (link an account), for
  whom (a person without an account or nobody) and "make default"; each account has a person
  (a choice), «По умолчанию», «Привязать заново» (relink), «Подключить колонки», «Отвязать»
  (unlink). An unlinked default account hands the mark to the oldest of the remaining ones.
- **Member** (the Spotify column in People, only for their own person): «Привязать Spotify»,
  «Привязать заново», «Подключить колонки», «Отвязать». They do not touch other people's
  accounts, the people or the default, and cannot unlink the default account.

`POST /ui/api/spotify/link` returns a Spotify sign-in URL with a `state`: it lives 10 minutes, is
good once and remembers what the linking is for (which account, which person, who started it).
Sign-in uses `show_dialog=true`, so that Spotify asks for the account instead of silently handing
over the one the browser is signed in to. The callback identifies the account by `/v1/me`: an
account can be relinked only with the same Spotify account, an already linked account is not
duplicated, and a member cannot take someone else's account. A failure touches nothing. The old
`GET /spotify/login` (admin) relinks the default account.

### Upgrading a hub with one account

Nothing to do. On the first opening of the database the new hub moves
`credentials['spotify.refresh_token']` into the `legacy` account (default, nobody's), and fetches
the Spotify name and id from `/v1/me` at start; the station chains stay the same processes with the
same directories and names. For music requested by the owner's voice to come from the same
account, assign it to that person on the Spotify page: the default account can belong to a person
too.

---

Draft v1 (2026-10-26). The goal was to talk the open questions through with the owner and fix the
architecture before code. Where it fits: design.md §5.1 (the turn), §6 (protocol), plan phase 6.

## 1. Goal and UX

By voice at any speaker:

- «Алиса, включи музыку»: a random selection of liked songs, shuffled (the owner's decision
  2026-10-26); «продолжи» brings back what was playing.
- «включи плейлист „Драйв“», «поставь Radiohead», «включи „Би-2“»: search by name, play as a
  queue, so «дальше» always has somewhere to go ([`play.go`](../internal/spotify/play.go)).
- «пауза», «дальше», «предыдущий», «громче/тише», «стоп».
- «что играет?»: track, artist, source.
- Pause for the answer: the agent speaks over the music (mixer), then the music continues.

Without voice:

- From a phone through Spotify Connect: every Cheshire speaker is visible in Spotify's device list
  («Cheshire Спальня», «Cheshire Кабинет»); the user casts from the phone directly, without the
  hub.

## 2. Architecture options

| Option | Pros | Cons |
|---|---|---|
| **A. librespot on the hub** (recommended) | The speaker does not change; Connect devices for the phone for free; per-station sessions: each speaker has its own music | One more binary in the pod; per-station process management |
| B. Music Assistant + snapclient on the speaker | Multiroom sync; one platform for all streaming (Yandex Music, YouTube Music) | MA is a heavy external dependency; snapclient on armhf (C) is one more binary for the speakers; sync is a "Later" phase |
| C. HA Spotify integration (control only) | Zero work | Does NOT stream to the speaker: HA only steers other Connect devices. Does not solve the task |

Choice: **A**, the direct way to the goal; it breaks nothing, and future multiroom (snapcast,
option B) stays in "Later". The HA integration (C) comes for free: the hub writes a media_player
to HA anyway.

## 3. Components

### 3.1. librespot (Connect client), hub side

- Under **cheshire-hub** (or next to it): one `librespot` process per registry station, device
  name «Cheshire <station name>».
- Parameters: `--device-type speaker --bitrate 320`, PCM output into a FIFO (`--backend pipe`),
  metadata events via `--onevent <script>`: librespot sends JSON (track_changed, position,
  volume, end_of_track).
- Build: static librespot releases (musl, amd64), COPY into the image, no sources in the monorepo
  (like yevil, only the other way round: the blob is on the server, not on the speaker).
- Tokens: each station has its own (librespot device_id + credentials), but there is one Spotify
  account (a personal Premium).

### 3.2. Spotify Web API, hub side

For voice («включи плейлист X»):

- OAuth flow: authorise once (librespot prints a URL, log in by hand, the code goes into the hub's
  secrets); the refresh token lives for years.
- `/v1/search`: find a track/album/playlist by name.
- `/v1/me/player`: transfer_playback to the station's Connect device + context_uri (playback),
  now_playing (what is playing).
- Control (pause/next) also through the Web API on the station's device.
- Premium is required (Connect is a premium feature).
- Queue: artist, album and playlist play as a context (`context_uri`), a song as a list of `uris`
  together with other songs of the artist from `artist:"…"`, liked songs as two random windows of
  `/v1/me/tracks`. The Web API has no "Liked Songs" context.
- The app is in Development Mode; since March 2026 `/v1/search` returns at most 10 results per
  request, `/artists/{id}/top-tracks` is gone, and `PUT`/`DELETE /me/tracks` were replaced with
  `/me/library`.

### 3.3. The hub's streamer

- Reads PCM (44.1 kHz stereo S16) from librespot's FIFO.
- Encodes Opus 48 kHz stereo (~96 kbit/s) and streams it to the speaker over the existing
  `PlayStream` (CHANNEL_MEDIA) + `AudioFrame`.
- Orders a stop through the existing `StopStream`.
- Ducking (TTS speaks over the music): the mixer can already do it: TTS ducks MEDIA (audiod's
  internal priorities).

### 3.4. The speaker (audiod): the bulk of the work

Today the output is 24 kHz mono. For music it needs:

- A 48 kHz stereo mixer (the mixer itself, the ALSA output).
- Decoding Opus into frames (libopus is already in the bundle, `libopus.so.0` on the speakers);
  today only the encoder is used.
- Resampling the output for the speakers chain (Midi: 96 kHz 4 ch; plug/resample is already in
  the chain, but a stereo mixer is new work).
- The stop word «стоп» during music stops MEDIA (not only TTS).

### 3.5. Agent tools (hub)

- `spotify_play {query?, kind?: artist|track|album|playlist, shuffle?}`: find and play as a queue
  on the turn's speaker; without `query`, liked songs.
- `spotify_control {action: pause|resume|next|prev|stop|volume, level?}`.
- `spotify_now`: what is playing (track/artist/player).
- A prompt line: "play music/a playlist/an artist" means call the tool.

### 3.6. The HA face (mqtt.go)

- The stations' media_players get media_title/artist/source="Spotify", positions. The HA and MA
  UIs see what the speaker is playing.

### 3.7. LED/display

- Media playing: a slow wave around the ring (a more modest ambient than "breathing"; the registry
  already has an aurora/rainbow spin; pun intended, we take aurora). Not in phase A.
- The Midi display: clock → track position/first letters? Ideas for phase B.

## 4. Protocol (already half done)

- `Channel`: CHANNEL_MEDIA (3) is already in the proto.
- `Format`: sample_rate/channels/frame_ms are already in the proto.
- `AudioFrame.data`: today always PCM S16LE mono 24 kHz; for MEDIA we move to
  `Codec=CODEC_OPUS` (48 kHz stereo) in `PlayStream.Format`; the speaker has to look at Format
  (today it ignores it: it knows it is 24 kHz mono PCM).
- Back from the speaker: PlaybackFinished already exists; the speaker does not need to report
  position/progress (the hub has the metadata from librespot).

## 5. Pitfalls

1. **A stereo mixer on the armhf Midi**: the output is 96 kHz 4-channel, today a mono plug. Needs
   an honest stereo test on the hardware.
2. **Buffer latency**: the Connect stream lives permanently; there may be jerks between tracks;
   we keep a persistent stream + a stream of silence.
3. **Stop words during music**: the speaker plays itself → the stop-word spotter works over the
   music (the AEC reference lives only while the output is open; a persistent MEDIA stream is
   exactly what feeds the loop: nice).
4. **Waking during music**: «Алиса» through music: the spotter always works, but the AEC has to see
   the music; with the MEDIA stream open the loop is alive: nice again.
5. **Sound quality on the Mini**: a mono speaker; stereo is not critical, but the pipeline is one:
   we do stereo for both.
6. **Account**: personal Premium; multiple accounts were done 2026-12 (above, "Several accounts").

## 6. Phases

- **A (core):** librespot ×N on the hub + FIFO→Opus→PlayStream; audiod stereo/Opus/MEDIA; the
  spotify_* tools; authorisation.
- **B (polish):** HA enrichment (media_title), the LED wave during music, position/progress, the
  stop word «стоп» during music.
- **C (Later):** snapcast multiroom; Yandex Music through the same MEDIA channel (it has no
  Connect, only local tracks/stream); queue/like ("like the track" through the Web API).

## 7. Open questions (ask the owner)

1. Is there a Spotify Premium subscription? (Connect does not work without it)
2. Do we listen on both speakers independently, or in future synchronous multiroom (then phase C
   gets more expensive)?
3. Device name: «Cheshire Спальня» or just «Спальня» (in the Spotify list on the phone)?
4. The default context of «включи музыку»: the last track or a specific default playlist?
