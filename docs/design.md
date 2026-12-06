# Cheshire: design

Our own firmware for Yandex Station Midi (`cucumber`) and the server side for it. Voice is
handled by our own agent, all servers run in the owner's home cluster, and Home Assistant sees the
speaker as a native device. Not a single Yandex daemon, not a single channel to the outside.

Status: design v1, 2026-10-24. Work plan: [plan.md](plan.md), hardware facts:
[hardware.md](hardware.md), protocol: [`proto/`](../proto).

Sources: analysis of the firmware image of the owner's speaker and observations on it
([hardware.md](hardware.md)); the ADK Go agent from the former `cmd/alice-agent` (now
`internal/agent`; the webhook itself was deleted in 2026-12); speech recognition, synthesis and the
LLM are services the owner runs nearby (§5.4).

## 1. Principles

1. **Not a single Yandex daemon.** Everything Yandex starts through one script, `S97quasar`.
   Without it there is no telemetry, no quasmodrom, no OTA, no remote ADB and no DNS through
   77.88.8.x. The proprietary `libyandex_evil.so` (VQE and spotter) and the models are used
   **only as libraries**, in a separate process without network (§4.4).
2. **The brains are in the cluster; the speaker has only what must work without a network:** wake
   word, echo cancellation, LEDs, buttons, volume, timers and alarms.
3. **Protobuf everywhere.** Speaker and hub, hub and agent, processes inside the speaker, speaker
   and HA (the ESPHome native API is protobuf too).
4. **The hub transcodes nothing.** The speaker sends Opus in Ogg, speaches eats it as is. TTS
   returns PCM, the speaker plays it as is. So the hub is pure Go without cgo.
5. **Every step is reversible.** The bootloader, kernel and dtb are not touched (they are signed
   and encrypted). We write only `system`, later `ota` as a second slot, and `/data`. There are
   three levels of rollback (§4.7).
6. **Every speaker at home moves to Cheshire.** The Midi first, then the Minis (§4.8). While the
   Minis are on stock, they talk to the same agent through an Alice skill. After reflashing, the
   skill goes away.

**Not in v1:** the speaker's Zigbee and Matter radios, synchronised multiroom, calls and a BT
headset, text on the segment clock (a spike first, §4.5), Yandex Music.

## 2. Overview

```
                     ┌──────────── Station Midi (armhf, Linux 5.4 vendor) ───────────┐
  4×mic + loopback ─▶│ cheshire-audiod (cgo)            cheshired (pure Go)           │
  hw:0,2 96 kHz      │  ALSA → VQE/AEC → wake → VAD ──▶  state machine, LED fb0/1,    │
  speakers hw:0,0  ◀─│  Opus enc · mixer · ALSA out ◀──  evdev buttons, timers,       │
                     │      ▲ unix socket, protobuf      ESPHome API :6053 ◀───────────┼── Home Assistant
                     │      └ no network (own netns)     updater, metrics             │   (ESPHome integration,
                     └──────────────────────────────────────────┬─────────────────────┘    zeroconf)
                                                                │ gRPC bidi stream (Connect), HTTP/2 + TLS
                                                                │ hub.example.lan → reverse proxy (gRPC)
┌──────────────────────────────────────── k8s ──────────────────▼──────────────────────────────────────┐
│ cheshire-hub ── POST Ogg/Opus ──────────▶ whisper (speaches, large-v3-turbo, GPU)                     │
│   station registry, the turn,   ── Converse (bidi) ─▶ cheshire-agent (ADK Go)                         │
│   barge-in, announcements       ◀── text by phrase ──┘    ├─▶ HA conversation API (local intents)      │
│                                 ── WebSocket ───────▶     ├─▶ HA MCP (Assist API)                      │
│                                 ◀── PCM 24 kHz ── qwen3-tts-ru (streaming)   ├─▶ Tavily                │
│                                                                              └─▶ LLM: Claude (Haiku)   │
│                                                                        or Token Factory                │
└──────────────────────────────────────────────────────────────────────────────────────────────────────┘
```

## 3. The hardware in brief

In full in [hardware.md](hardware.md). What matters for the design:

- **Userspace is 32-bit armhf, glibc 2.36**, though the kernel is aarch64 5.4.180. That is exactly
  the glibc of Debian bookworm, so the cross build runs in `debian:bookworm` with
  `crossbuild-essential-armhf`.
- **Partitions:** the `system` rootfs is mounted read-only, `/data` (2.6 GiB) is rw. Ours lives
  in `/data/cheshire`. Access to the speaker and writing the rootfs are outside the repository
  ([device-access.md](device-access.md)).
- **Audio:** `hw:0,2` gives 4 microphones and 4 speaker reference channels, 96 kHz, S16. That is
  what the VQE eats for AEC. Playback goes to `hw:0,0` (4 channels 96 kHz through dmix). Ready
  pcms in `asound.conf`: `speakers` (softvol `Master Playback Volume`), `bluetooth`, `mics`,
  `loopback`.
- **LED:** the ring of 24 RGB pixels is `/dev/fb0` (72 bytes, order **B,G,R**), the 6-pixel logo
  is `/dev/fb1`. The kernel trigger `ledfb-*` pushes the frame into the LEDs by itself. The clock
  (4 digits) is **not written** from userspace yet.
- **Wi-Fi:** the stock `S40wifi` brings up `wpa_supplicant` with `/data/wpa_supplicant.conf`; the
  Yandex daemons are not needed for that. The BT stack (BlueZ and bluealsa) is open source; we
  keep it.

## 4. The speaker

### 4.1. Rootfs

The base is the rootfs of the `.50` firmware of your own speaker (its `rootfs.ext4`, dumped by the
owner). The build script (`firmware/build-rootfs.sh`, §8) does the following with it. How to
write the result to the speaker is outside the repository ([device-access.md](device-access.md)).

| Action | What exactly |
|---|---|
| Remove | `S97quasar` and all the daemons of `/system/vendor/quasar` (maind, quasar_launcher2, bulbik, glagold, updatesd…), `S70unbound` and unbound, `S95yandex-debugctl` and adbd, `S49teeinit`, keymaster_svc, tee-supplicant, `yandex-apply-ota`, `apply_packed_ota` |
| Keep as libraries | `/system/vendor/quasar/libs/libyandex_evil.so`, `libtflite.so`, `spotter_models/`, `vqe_models/`, `asr_lingware/`, sounds if needed. No daemons there any more |
| Replace | the CA bundle with a clean Mozilla one (without YandexInternalRootCA and Russian Trusted Root CA), `resolv.conf` points at the DNS from `NAMESERVER`, `S35iptables` loads our rules (§4.6) |
| Add | `S98cheshire`, a `respawn` line in inittab for `cheshire-boot`, `/usr/lib/cheshire/rescue/` with a "rescue" build of cheshired; the owner puts their own access method into `EXTRA_OVERLAY` |
| Leave alone | S00–S94: hostname, rw overlays, mdev, dbus, the PD controller, Wi-Fi, BT, chrony, fs2105 (audio DSP), LED calibration, the light sensor, the i2c topology, ALSA. Kernel modules and `/lib/firmware` too |

The applications (`cheshired`, `cheshire-audiod`) live **not in the rootfs but on `/data`**, in
two slots (§4.7). The rootfs changes rarely; the applications update in seconds without
reflashing. `cheshire-boot` is a small shell script in the rootfs. It picks the slot, checks the
signature and starts `cheshired`. If both slots are broken, the rescue build from the rootfs
starts.

### 4.2. Processes

| Process | Language | Rights | What it does |
|---|---|---|---|
| `cheshired` | Go, `CGO_ENABLED=0`, GOARM=7 | root (needs fb, evdev, iptables, reboot) | everything except audio: the link to the hub, state, LEDs, buttons, timers, ESPHome API, updates, metrics. Starts and restarts audiod |
| `cheshire-audiod` | Go and cgo (ALSA, libopus; `libyandex_evil` through `dlopen`) | root, **its own empty network namespace**, `/data` read-only | capture, VQE/AEC, wake word, VAD, encoding, mixer, output |
| stock | C | — | wpa_supplicant, dhcpcd, chrony, bluetoothd, bluealsa(-aplay), syslogd; plus the owner's access method |

Why audio is a separate process:

- a crash in cgo or in the proprietary library does not take down the link, the LEDs and the
  ESPHome API;
- the proprietary code physically cannot open a socket to the outside: the process has no network
  interfaces (`unshare(CLONE_NEWNET)` before `dlopen`);
- real time: audiod has `SCHED_FIFO` on the capture thread, and `cheshired` does not delay it.

Between the processes is the unix socket `/run/cheshire/audio.sock`, carrying length-prefixed
protobuf frames ([`proto/cheshire/device/v1/audio.proto`](../proto/cheshire/device/v1/audio.proto)).

### 4.3. cheshired

- **link**: a Connect client to the hub (`-hub`/`CHESHIRE_HUB`, e.g. `https://hub.example.lan`,
  gRPC over HTTP/2 and TLS). One long-lived bidi stream, reconnection with exponential backoff,
  keepalive every 10 s. Without the hub the speaker keeps working as an alarm clock, a timer, a BT
  speaker and an HA device.
- **state**: the state machine (§4.5). It owns the microphone (who gets the sound) and the LED
  scene.
- **leds**: a renderer at 30–60 fps into `/dev/fb0` and `/dev/fb1`. Animations in Go: listening,
  thinking, speaking, volume, timer, error, booting, no connection. Brightness follows the
  LTR-308 (IIO sysfs). The ADB-level code from `station-leds` moves into `internal/station/leds`
  as direct writes into the fb.
- **input**: evdev (`/dev/input/event*`): the volume, action and mute buttons and the aw9610x
  sensor. The codes are read in phase 0.
- **timers**: timers and alarms are kept in `/data/cheshire/state` and ring without a network.
- **esphome**: the ESPHome native API server (§7.1).
- **updater**: two application slots and automatic rollback (§4.7).
- **metrics**: Prometheus `/metrics` on a LAN port. Logs go to the hub over the same stream; there
  are no other receivers.

### 4.4. cheshire-audiod

```
hw:0,2 (S16, 96 kHz, 4 mic + 4 ref)
  └─▶ VQE: YandexVqeC (preset cucumber)  ──▶ 16 kHz, outputs 1/0–1/3, 2/0, 4/0–3, 6/0
        │   fallback: decimation + WebRTC AEC3 + beamforming over 4 mics
        ├─▶ wake word: the Yandex spotter: 3 channels [1/0, 1/3, 2/0] int16 interleaved
        │   (submit_raw_data 512×3 samples per call) │ microWakeWord (TFLite)
        ├─▶ 1.5 s ring buffer (pre-roll: the start of the phrase is not lost)
        └─▶ VAD / end of phrase: the Yandex VAD │ WebRTC VAD; the hub backs it up with a timeout
              └─▶ Opus 16 kHz mono, 20 ms frames (~24 kbit/s) ──▶ cheshired ──▶ hub

cheshired ──▶ PCM or Opus streams (TTS, earcon, media, alarm)
  └─▶ mixer: priorities, ducking (TTS ducks the music), per-channel volume
        └─▶ ALSA "speakers" (softvol → plug/speexrate → dmix → hw:0,0)
```

- **The wake word is «Алиса» on the Yandex models** (decided 2026-10-24). `libyandex_evil`
  exports 143 functions of a pure C API (`YandexVqeC_*`, `spotter_*`); the firmware has no
  headers. The state as of 2026-10-24, **all checked on the speaker**:
  - **VQE**: preset `cucumber`, 4 microphones and 4 reference channels, interleaved float,
    96 kHz in (3072 samples per channel per call), 512 samples of 16 kHz per channel out. Outputs
    (type, index): 1/0–3 are the processed microphones (speech+reference, no AEC), 2/0 the mixed
    channel, 4/0–3 the pass-through reference (what is playing), 6/0 the AEC-cleaned channel
    (speech without music, ~96 ms delay), 9/0 an energy-heavy channel for something else.
  - **Spotter: the full chain is recovered and checked** (captured by LD_PRELOAD tracing of the
    stock `maind --platformd`):
    `multi_conf_create("Yandex cucumber", 1)` (the string is the counteractivation preset from
    quasar.cfg) → `conf_read(…/activation/alisa)` → `attach(mc, conf)` →
    `create_from_multi_conf(mc, 16000, 3, {0,3,4}, 1, 0)`.
    Feeding: **`submit_raw_data(sp, int16*, 3072)`: 3 interleaved channels × 512 samples at
    16 kHz**: channels [0,3,4] = VQE outputs 1/0, 1/3 and 2/0. Events come from
    `get_next_event`: EVENT_1ST_STAGE_HIT, then EVENT_CONFIRMATION_2ND_STAGE from the verifier on
    the NPU. On a 21 s corpus (two «Алиса» phrases + music in the microphones) both detections
    were confirmed, no false ones.
  - the «Алиса» verifier and the intonation model (`.nb`) run on the Amlogic NPU (`libnnsdk`,
    `galcore.ko`) from any process with root rights.
  - **Live check of phase 4 (2026-10-24, the speaker without a single Yandex daemon):** the probe
    `cheshire_live.c` (capture `hw:0,2` → VQE → spotter → events + the LED ring `/dev/fb0`,
    "breathing" at rest / a flash on detection) works standalone: a person's voice next to the
    speaker gives 3 confirmed detections, detection latency 24–39 ms; with music at ~60% volume,
    5 detections; **the spotter fires on the speaker's own TTS voice → a TTS blocker is needed**:
    the «алиса» config has `use-tts-blocker true`, stock blocks activation while it plays itself,
    and cheshire-audiod must do the same.
  - Audio output only through a dmix-compatible path (the AEC reference; details in
    [hardware.md](hardware.md#audio-after-the-daemons-are-stopped-phase-4-checked-2026-10-24)).
  - **The wrapper is ready and checked on the speaker (2026-10-25): `internal/audio/yevil`**
    (CGO + dlopen, the binary does not link the library). Live check of the chain and teardown:
    `make yevil-check` (build in `toolchain/Dockerfile.armhf`, delivery and run over SSH).
    Checked against `event_id_to_str`: 0=NEED_MORE_1ST, 1=SUBHIT, 2=CONF_1ST,
    3=1ST_STAGE_HIT, 4=NEED_MORE_2ND, 5=CONF_2ND (NPU verifier), 6=REJECTION_2ND,
    7=FINISH, 8=ACTIVATION_SEAMLESS, 9=NEED_MORE_SEAM_VAD; `is_hit_or_subhit`={1,2,5}.
    Quirks found live: after `attach` the spotter config is freed by `multi_conf_free` (a double
    free corrupted the heap, so Close became a no-op in the API); `libtflite.so` (NEEDED without
    RUNPATH) is loaded by hand from the library's directory.

  The fallback in case of failure: WebRTC AEC3 (`webrtc-audio-processing`) and microWakeWord.
- **The proprietary library is loaded with `dlopen`, not linked.** The build and the repository do
  without it; at run time it comes from `/system/vendor/quasar/libs`. Yandex blobs never go into
  git.
- **Wake word while the speaker talks** (barge-in) works thanks to the AEC: the speaker reference
  arrives in the same `hw:0,2`.
- **Volume** is the ALSA control `Master Playback Volume`. BT has its own softvol, so ducking BT
  music during an answer works without stopping the stream.
- Bluetooth A2DP stays stock (`bluealsa-aplay` → pcm `bluetooth`); dmix mixes it with our output.

### 4.5. States and UX

```
IDLE ──wake / button──▶ LISTENING ──end of phrase──▶ THINKING ──first sound──▶ SPEAKING
  ▲                        │ timeout/empty              │ error                  │ end
  │                        ▼                            ▼                        ▼
  └──────────────────── IDLE ◀─────── ERROR (earcon, red pulse) ◀── FOLLOWUP (8 s listening without wake)
wake during SPEAKING → playback stops, a new turn (barge-in)
mute → MUTED (red ring, audiod gives no sound, the spotter is stopped)
```

- **Follow-up:** after an answer the speaker listens for 8 s without a wake word if the agent
  expects a continuation (`expect_followup`). That gives the same dialogue mode as the skill.
- **Clock:** the segments are written through sysfs once the aw21036 is in the working GCR 0xB1
  ([`clock.go`](../internal/station/clock/clock.go)).

### 4.6. Network and security

- **Outgoing traffic is closed by default** (iptables OUTPUT DROP). Only the LAN (the hub, HA for
  media, the router for DNS and NTP) and loopback are allowed. On the router the speaker is also
  cut off from the internet. A double lock: even if something in the rootfs tries to phone home,
  the packet goes nowhere.
- **Incoming traffic:** the owner's access port, 6053 (ESPHome API, Noise encryption), 9100
  (metrics), 5353/udp (mDNS). Nothing else.
- **Identity:** `/data/cheshire/identity/` (0600) holds `device_id` (the speaker's serial number),
  the token for the hub (the hub stores only its sha256), the PSK for the ESPHome API, and
  `cheshired.env` with the hub address and the speaker name for `S98cheshire`. `chctl provision`
  generates them; keep a copy in your password manager.
- **Update signing:** application bundles are signed with ed25519. The private key is kept
  outside the repository; the public one is built into cheshired (`make device`, `UPDATE_PUBKEY`;
  `internal/station/update/pubkey.go`): the sources contain nobody's key.
- The Yandex debug channels go away with the daemons.

### 4.7. Updates and rollback

Three levels, from frequent to rare.

1. **Applications, `/data/cheshire/slots/{a,b}`.** The hub announces `UpdateAvailable`, the
   speaker downloads the bundle (tar.zst with the binaries and a manifest) from the hub, checks
   the sha256 and the signature, unpacks into the inactive slot, sets the `pending` mark and
   restarts. If within 90 s the new `cheshired` has not confirmed its health (link to the hub,
   audiod alive), `cheshire-boot` goes back to the previous slot. If both are broken, the rescue
   from the rootfs starts. In HA it looks like an ordinary `update` entity (§7.2).

   While there are no slots (stock rootfs, binaries in `/data/cheshire/bin`), cheshired does the
   rollback itself ([`rollback.go`](../internal/station/update/rollback.go)): the previous
   binaries are kept in `.prev`, a new version is confirmed by a minute of continuous work with
   the hub and audiod. Four starts in a row without confirmation, or five minutes, mean rollback;
   the station does not install such a version again for 6 hours.
2. **Rootfs.** How to write a rootfs to the speaker and how to roll back is outside the repository
   ([device-access.md](device-access.md)). Before that, take a full backup of your speaker's
   partitions.

### 4.8. Mini

The Minis move to Cheshire too, once the Midi has proved itself. Their hardware is different:
SoC, number of microphones, LEDs, buttons, possibly the userspace bitness. So from day one the
speaker code is split into a shared part and a platform:

- `internal/station/platform/<codename>`: LEDs, buttons, ALSA devices and channel layout, VQE
  preset, model paths. `cucumber` is the first platform;
- everything else (the link to the hub, states, ESPHome API, timers, updates, protocol) is shared
  and knows nothing about platforms.

For the Mini we repeat the Midi's path: the `libyandex_evil` C API from their firmware, ALSA,
LEDs. The VQE presets are built into the library by codename (`cucumber` for the Midi). A separate
phase 8 in [plan.md](plan.md).

## 5. The server side (k8s)

All services are Go, the protocol is described in `proto/`, the servers use connect-go: one
handler answers both gRPC and Connect with JSON over HTTP/1.1. So HA and `curl` call the same
methods without a separate gateway. Images are built as distroless/static, pods are
single-replica `Recreate` (state in memory, like alice-agent), the securityContext is the same as
alice-agent's: non-root, read-only rootfs, all capabilities dropped.

### 5.1. cheshire-hub

- `StationService.Connect` is a station session (§6.2). Authorisation by the device token in the
  metadata; the station registry comes from a ConfigMap: `device_id → name, room, voice, wake
  word, token hash`.
- **The turn:** `WakeDetected` and audio arrive → we write Ogg/Opus → after `SpeechEnded` we send
  it to speaches `/v1/audio/transcriptions` → `AgentService.Converse` → phrases → the qwen3-tts-ru
  WebSocket `/v1/audio/speech/stream` → PCM 24 kHz in `PlayStream` frames to the station.
  Cancellation travels through the `context`: barge-in, «хватит», a lost connection. The answer
  runs in its own goroutine ([`turn.go`](../internal/hub/turn.go)); the session's receive loop
  ([`connect.go`](../internal/hub/connect.go)) never waits for it: otherwise the hub would hear
  neither a wake nor a stop word. Every turn is closed explicitly: an answer with the last marker
  or `StopStream`.
- **One phrase, one speaker:** a second wake within 1.2 s counts as the same phrase, and the
  speaker that heard the wake word itself louder answers
  ([`arbiter.go`](../internal/hub/arbiter.go)). The loser closes its turn without recognition,
  0.3 s after the second wake.
- **A sound instead of a voice:** a simple action with a visible result (light, devices, music,
  volume) is confirmed with a short sound: the model answers with a marker, an HA local intent
  returns `action_done` without failures ([`done.go`](../internal/agent/done.go),
  [`chime.go`](../internal/hub/speechout/chime.go)). Failures, partial results, questions, timers
  and alarms stay spoken.
- **What time is it:** the hub answers from its own clock, without the model
  ([`timeroute.go`](../internal/hub/timeroute.go)): the model computed the time in its head and
  got it wrong.
- **Jokes, weather, exchange rates, transport, events:** external MCP servers connected in the UI
  ([mcp.md](mcp.md#recommended-external-servers)): our own `mcp-anekdot`, `mcp-berlin-transport`,
  `mcp-berlin-events` and ready-made ones (Open-Meteo, the Bank of Russia and ECB rates). The
  prompt describes them in words, not by tool names; a joke (tool `anekdot`) the speaker reads in
  full and without a follow-up window.
- **A drawing on the display:** the `draw` tool
  ([`draw.go`](../internal/agent/stationtools/draw.go)): the model gets the segment map and sends
  frames by segment names; one frame stays, several cycle. Only the Midi has a display: other
  speakers are not offered the display tools (`Capabilities.clock_display`). The drawing lives
  with the answer ([`drawing.go`](../internal/hub/drawing.go)): the speaker gets a 90 s ceiling,
  and the hub sends the end (`DisplayShow.expire`), 3 s after the answer and no sooner than 10 s
  from the start. A new turn and «стоп» clear it at once. A duration longer than the answer only
  at the person's request: `seconds` applies if their phrase has words about duration. The answer
  to the person is in the required parameter `answer`, and such a call closes the turn without a
  second request to the model: the model did not follow a request to write text and a call in one
  message. To try frames by hand: the `/display/` remote.
- **The answer's colour:** the model starts the answer with a mood tag, `[радость]`, `[шутка]`,
  `[грусть]` and others ([`mood.go`](../internal/agent/mood.go)). The tag is not read aloud; the
  hub sends the speaker a scene with `LedScene.for_answer`, and the ring glows with it for one
  answer. Without a tag the ring is light blue. Code backs up the model's choice: a joke glows as
  a joke, a failure as an alarm, a sound instead of a voice green.
- **Light equaliser:** audiod computes 12 spectrum bands of the music going to ALSA
  ([`spectrum`](../internal/audio/spectrum/spectrum.go)) and sends them 25 times a second
  (`Levels.bands`). At rest the ring shows them mirrored on both sides, lows in red, highs in
  violet; when the levels stop coming, the ordinary rest scene returns. Music no longer puts the
  speaker into "speaking".
- **Stop by voice:** an utterance made only of stop words («Алиса, стоп», «Алиса, хватит») does
  not reach the model; the hub silently stops everything that sounds
  ([`transcript.go`](../internal/hub/transcript.go)). The question of the cancelled turn stays in
  the agent's history, so the next utterance goes with a note that it need not be answered
  ([`run.go`](../internal/agent/run.go)).
- **Session** ([`session.go`](../internal/hub/session.go)): only `send` writes to the stream;
  after the handler returns, a write is an error, not an http2 panic. A station silent for 100 s
  or a write stuck for 20 s drops the session by itself. A superseded session does not touch the
  station's state in HA.
- **Client tools of the agent** that the hub runs on the stations: timer, volume, "say in the
  living room…", LED effect, stop.
- `HubService` is for HA and people: `Announce` (say a text on a station, in a room or
  everywhere), `ListStations`, `StationStatus`.
- **Access.** Stations and HA go through a reverse proxy in the LAN (gRPC to the backend, 1 h read
  and send timeouts for the long stream, TLS). The hub is not published to the internet.

### 5.2. cheshire-agent

Extracted from `alice-agent`: ADK Go, `chatModel` on top of Chat Completions, the HA MCP (Assist)
and Tavily tools, the prompt and the search limit.

- `AgentService.Converse` is a bidi stream. The client sends an utterance and a list of its own
  tools (client tools), the agent streams text and calls of those tools, the client returns the
  results. The hub declares the station tools, the Alice skill none. The agent knows nothing about
  stations and does not depend on the hub.
- **Local intents first.** Before the LLM, the utterance goes to HA
  `POST /api/conversation/process` (`agent_id: conversation.home_assistant`). «Включи свет в
  спальне» HA executes itself in tens of milliseconds. The LLM is called only on
  `no_intent_match`. HA calls the same idea "prefer handling commands locally".
- **Streaming:** the model (`claudeModel`, fallback `chatModel`) gets `stream: true`, the agent
  returns text by finished sentences, and TTS starts with the first of them.
- The conversation is tied to a `conversation_id` (a station or a Yandex device) and resets after
  10 min of silence (as now).
- LLM: **Claude** (`claude-haiku-5-5`, effort `low`; since 2026-10-30, before that Token Factory
  `DeepSeek-V4.1-Flash`). Without `ANTHROPIC_API_KEY`: Token Factory or any OpenAI-compatible Chat
  Completions (`TOKENFACTORY_BASE_URL`). Speech recognition and synthesis are entirely in the
  owner's cluster.

### 5.3. alice-agent → a temporary skill for the Minis

**Retired (2026-12).** The Yandex Dialogs webhook is no longer used: `cmd/alice-agent`, its image
and everything only it needed (the in-process HA toolset and `get_weather`, `hass` station
detection by `alice_state`) are deleted. The text below is the original plan.

Today it is one binary: the skill's webhook and a built-in agent. It was moved here unchanged:
the code in `cmd/alice-agent`, the image `alice-agent`. In phase 5 `cheshire-agent` is extracted
from it, and the webhook becomes a thin adapter: Yandex Dialogs → `Converse` without client tools,
the same 3.8 s budget and the same trick with a late answer through YandexStation. When the Midi
moves to Cheshire, `media_player.yandex_station_r00000000test1` leaves `station_rooms` and
`default_station`. After the Minis are reflashed, the skill, its stack and the YandexStation
integration in HA are removed.

### 5.4. External services

The hub keeps no models itself; it calls services the owner runs nearby:

| Service | Hub setting | Role in Cheshire |
|---|---|---|
| speaches (whisper, e.g. `deepdml/faster-whisper-large-v3-turbo-ct2` on a GPU) | `SPEACHES_URL`, `SPEACHES_MODEL` | STT. The hub sends Ogg/Opus, ffmpeg inside speaches decodes it |
| TTS with a WebSocket `/v1/audio/speech/stream` (the author runs vLLM-Omni with Qwen3-TTS and a stress layer) | `TTS_URL`, `TTS_VOICE` | PCM 24 kHz, first sound ~0.17 s |
| LLM: Claude or an OpenAI-compatible Chat Completions | `ANTHROPIC_API_KEY` or `NEBIUS_API_KEY` + `TOKENFACTORY_BASE_URL` | the agent's turn |
| Home Assistant | `HASS_URL`, `HASS_TOKEN` | intents, MCP, station entities |
| Prometheus, Grafana, an OTLP collector | `/metrics`, `OTEL_EXPORTER_OTLP_ENDPOINT` | metrics and traces |

### 5.5. Deployment

Here are the code and the Dockerfiles. `make image REGISTRY=<registry> SVC=<name>` builds
linux/amd64 and pushes to `<registry>/<name>:<date>`. The manifests (Deployment, Service, PVC)
and the secrets are the owner's: the hub reads everything from environment variables
([operations.md](operations.md)). One pod, `Recreate` (state in memory). A new key in the Secret
does not restart the pod by itself.

## 6. Protocol and streaming

### 6.1. Why gRPC bidi and Opus

| Option | Why not, or why yes |
|---|---|
| **gRPC bidi (connect-go) over HTTP/2** | **Chosen.** One TLS connection multiplexes control, events and audio in both directions. 20 ms protobuf frames, built-in flow control and back pressure, keepalive. Cancellation through the context reaches TTS and the LLM. The same `.proto` gives a JSON API for HA |
| WebRTC | ICE, DTLS, SRTP and jitter buffers are made for packet loss on the internet. In a LAN that is extra complexity, and the control channel would have to be built next to it anyway |
| WebSocket and our own framing | The same, only by hand: no schema, no code generation, no cancellation |
| RTP/UDP | No reliable delivery for control, a second channel is needed |

**The codec is chosen in the handshake** (`Format` in the protocol): `OPUS` or `PCM_S16LE`.

- Up (speaker → hub) goes Opus 16 kHz mono, about 24 kbit/s instead of 256. The 2.4 GHz air at
  home is shared with dozens of IoT devices, and ASR loses no quality at that bitrate. The hub
  wraps the packets in Ogg (pure Go) and hands them to speaches without transcoding.
- Down goes PCM 24 kHz as TTS returns it (~384 kbit/s, only while the speaker talks).
  Transcoding in the hub would need cgo. If it is ever needed (a remote speaker over VPN), we turn
  on Opus in the hub later; the protocol already supports it.
- The speaker fetches music and HA announcements over HTTP itself (§7.2); they do not go through
  the hub.

### 6.2. The station session

```
station                                                hub
  │── Hello{device_id, fw, capabilities, codecs} ──────▶│ token check
  │◀──────────── Welcome{name, room, config, time} ─────│
  │── Event{StateChanged IDLE} ────────────────────────▶│
  │       … keepalive, Telemetry every 30 s, LogBatch …  │
  │── Event{WakeDetected turn=7 stream=101 fmt=OPUS} ──▶│
  │── AudioFrame{101, seq 0..N} (pre-roll + speech) ───▶│ ──▶ Ogg
  │── Event{SpeechEnded turn=7} ───────────────────────▶│ ──▶ STT ──▶ agent
  │◀───────────── Command{LedScene THINKING} ───────────│
  │◀── Command{PlayStream id=202 fmt=PCM24k ch=TTS} ────│ ◀── phrase 1 from TTS
  │◀────────── AudioFrame{202, …} ──────────────────────│
  │── Event{PlaybackFinished 202} ─────────────────────▶│
  │◀──── Command{StartListening followup=8s} ───────────│ (if the agent expects an answer)
```

Details in [`proto/cheshire/station/v1/station.proto`](../proto/cheshire/station/v1/station.proto).

### 6.3. Latency budget

These are targets, to be measured in phase 5. Counted from the end of the phrase to the first
sound of the answer.

| Stage | Target |
|---|---|
| Detecting the end of the phrase (VAD on the speaker) | 1.5 s of silence after speech, 2.5 s after the wake word (shorter cut phrases off) |
| The audio tail and Ogg → speaches (turbo on a GPU) | ≤ 300 ms |
| HA local intent (if it matched) | ≤ 100 ms, then a short answer or an earcon |
| LLM: the first phrase | ≤ 800 ms (DeepSeek-V4.1-Flash without search ~0.9 s in total) |
| TTS: the first sound | ~170 ms (measured) |
| **Total** | **≈ 0.7 s for smart-home commands, ≈ 1.5 s for a question to the LLM** |

For comparison: a skill through the Alice cloud answers in 1–4 s and fits the 3.8 s budget only
with the "one second, let me check" trick.

## 7. Home Assistant

### 7.1. The speaker is an ESPHome device

`cheshired` implements **an ESPHome native API server**: protobuf over TCP 6053, encryption
`Noise_NNpsk0_25519_ChaChaPoly_SHA256`, the `_esphomelib._tcp` announcement over mDNS. The
message schema is vendored from `aioesphomeapi` (MIT) into `third_party/esphome/api.proto`.

Why this and not our own custom integration in Python:

- HA finds the speaker by zeroconf and connects it with the stock ESPHome integration: one click
  and an encryption key. No custom_components, no HACS, no public repository;
- it works directly over the LAN. The cluster is down, and HA still controls volume and light and
  gets the buttons;
- it is the same scheme as Voice PE and Linux Voice Assistant (OHF), so `assist_satellite`,
  `media_player` with the ffmpeg proxy, `update` and `event` are already debugged in HA;
- the protocol is protobuf; in Go it is one more server next to ours.

### 7.2. Entities

| Entity | What it gives |
|---|---|
| `media_player` | volume, pause and stop, `play_media` by URL. `supported_formats` declares FLAC 48 kHz, HA transcodes the rest with its ffmpeg proxy. A pure-Go FLAC decoder in cheshired. `announce` with ducking of the current sound is supported. Music Assistant sees it as an ordinary HA player |
| `light` | the whole ring: colour, brightness, effects from the animation library. While HA holds the light, the system scenes (listening, speaking) go on top and then give it back |
| `event` | buttons (press, long, double), `wake_word_detected`, `turn_finished` |
| `switch` | mic mute (in sync with the button), do-not-disturb |
| `select` | wake word, voice mode: the hub (default) or the HA Assist pipeline |
| `sensor` | ambient light (LTR-308), RSSI, uptime, SoC temperature, latency of the last turn |
| `binary_sensor` | link to the hub, whether a conversation is going on |
| `button` | reboot, restart audio |
| `update` | the application version. Installing from HA runs the same mechanism as §4.7 |
| `assist_satellite` | the second voice path: wake on the speaker, the pipeline (STT, agent, TTS) in HA. Switched in `select`. Needed as a fallback and for comparison |

Later (not v1): sound events from the ready models (`crying`, `glass`, `alarm`, `water`, `dog`)
as `binary_sensor`: the speaker becomes a security sensor.

### 7.3. HA speaks through the speaker

An HA package (e.g. `packages/cheshire.yaml`) has `rest_command.cheshire_announce` → `POST
https://hub.example.lan/cheshire.hub.v1.HubService/Announce` with the JSON
`{"target": {"room": "Спальня"}, "text": "…"}` and a wrapper script. Announcements sound in the
same voice as the agent, and barge-in works on them. Sounds and music use the ordinary
`media_player.play_media`.

### 7.4. Agent → HA

As now: the HA MCP server (Assist API, only the entities exposed to Assist) plus local intents
through the conversation API (§5.2). The agent knows the station's room from the hub's registry,
so `alice_state` and guessing the active speaker are not needed for Cheshire.

## 8. Monorepo

```
cheshire/
├── go.mod                       # one module github.com/alice-and-cheshire/cheshire
├── Makefile                     # image, gen, device, rootfs, test
├── buf.yaml, buf.gen.yaml
├── proto/cheshire/
│   ├── station/v1/station.proto # speaker ↔ hub
│   ├── hub/v1/hub.proto         # HA and people → hub
│   ├── agent/v1/agent.proto     # hub, skill → agent
│   └── device/v1/audio.proto    # cheshired ↔ cheshire-audiod (unix socket)
├── gen/go/…                     # generated code, committed
├── third_party/esphome/api.proto
├── cmd/
│   ├── cheshire-hub/            # k8s, compose
│   ├── cheshire-mcp/            # the built-in MCP server on its own: serve calc (docs/architecture.md §5)
│   ├── cheshire-agent/          # k8s
│   ├── cheshired/               # speaker, armv7, no cgo
│   ├── cheshire-audiod/         # speaker, armv7, cgo
│   ├── yevil-check/             # live check of the yevil wrapper: make yevil-check (phase 4, done)
│   └── chctl/                   # provisioning and logs from a Mac
├── internal/
│   ├── agent/                   # ADK: the turn, the prompt, HA and search tools (from alice-agent)
│   │   ├── llm/                 # models: Claude Messages API, Chat Completions (Token Factory)
│   │   └── stationtools/        # speaker tools: timer, alarm, volume, display
│   ├── speech/                  # speaches and qwen3-tts-ru clients, the Ogg multiplexer
│   ├── rutext/                  # Russian text: numbers in words, phrases, «ё», months, forms after a number
│   ├── hub/                     # station sessions, the turn, the registry
│   ├── settings/                # settings: key = env name, environment over the store, the catalog
│   ├── store/                   # SQLite/Postgres: settings, people, users, stations, migrations
│   ├── auth/                    # the UI request's user, roles, login
│   ├── providers/               # LLM, STT, TTS from the settings
│   ├── calc/                    # calculator: the built-in MCP server calc
│   ├── mcpreg/, mcpclient/, mcpserver/  # MCP server registry, the hub's client, the built-in server
│   ├── turnmeta/                # turn context in the _meta of MCP calls
│   ├── station/                 # leds, input, timers, state, updater
│   ├── displayspec/             # the clock display vocabulary (segments, glyphs): shared by hub and speaker
│   ├── esphomeapi/              # ESPHome native API server
│   ├── audio/
│   │   └── yevil/               # DONE: libyandex_evil through dlopen (VQE, spotter, events)
│   └── hass/                    # REST, WebSocket registries and aliases, conversation API, MCP
├── firmware/
│   ├── overlay/                 # files on top of the rootfs: init.d, inittab, hosts
│   ├── build-rootfs.sh          # your own stock .50 → system.img (mke2fs -d, no loop, no root)
│   └── blobs/                   # .gitignore: libyandex_evil.so and the models, from your own speaker
├── docker-compose.yml           # the hub; profiles postgres, whisper, tts, otel, jaeger, mcp
├── deploy/otel/                 # OTel Collector configs for the otel profile
├── toolchain/Dockerfile.armhf   # debian:bookworm + crossbuild-essential-armhf + libasound2-dev:armhf + libopus
└── docs/
```

- **One Go module:** shared `internal/` packages without `replace`. The cgo code
  (`internal/audio`) sits behind the build tag `cgo && linux && arm`, so `go test ./...` on a Mac
  builds everything else.
- **Code from `.proto` is generated by** `buf generate` (protoc-gen-go and protoc-gen-connect-go).
  The generated code is committed so the build does not need buf.
- **Building for the speaker:** `cheshired` builds with a plain `GOOS=linux GOARCH=arm GOARM=7`,
  `cheshire-audiod` in `toolchain/Dockerfile.armhf` (glibc 2.36 as on the device, libopus
  statically, libasound dynamically from the device).
- **The rootfs** is built in a container: debugfs extracts the stock rootfs, `firmware/overlay` is
  laid on top, the removal list is thrown out, then `mke2fs -t ext4 -d`. The output is
  `system.img` and its sha256. The build is reproducible and needs neither root nor loop.

## 9. Observability

- The hub and the agent export Prometheus metrics: the latency of each stage (`wake → speech_end →
  stt_done → first_token → first_audio`), the share of local intents, STT/TTS/LLM errors, online
  stations. The hub gets the speaker metrics (RSSI, CPU, temperature, false triggers) through
  `Telemetry`.
- A Grafana dashboard: p50/p95 to the first sound, broken down by stage.
- Each turn is logged as one line `msg=ход`: the station, what whisper heard, the answer, the route
  (`local_intent`, `llm`, `empty`, `wake_only`, `cancelled`, `failed`), the stage timings, tools
  and tokens. Tool answers are separate, `msg="tool result"` at debug level. The same is on the
  hub's `/debug/` page next to the turn's recording.
- WARN and above from the speaker reach the hub in `LogBatch` and go into its log with `device`.
- The Prometheus metrics (above) are not done yet.

## 10. Risks

| Risk | How we close it |
|---|---|
| The `libyandex_evil` C API cannot be recovered | the spike is time-boxed; the fallback is WebRTC AEC3 and microWakeWord (worse quality, especially AEC on 4 channels) |
| A brick after writing the rootfs | outside the repository: a backup of your speaker's partitions and a way to restore them before any change ([device-access.md](device-access.md)); our applications live on `/data` and roll back by themselves |
| Go GC pauses in the audio stream | a 4-period buffer, capture on a locked OS thread, profiling. If that is not enough, capture and the mixer move to a C thread inside audiod |
| Changes in the ESPHome API | we vendor `api.proto` from a fixed version of `aioesphomeapi` and keep an integration test against `aioesphomeapi` in CI |
| nginx cuts long gRPC streams | 1 h timeouts and keepalive; the fallback is a separate Service with an IP from the LAN pool, without ingress |
| Licences | Yandex blobs and models never go into git or images. Everyone takes them from their own speaker, `dlopen` at run time |
| The GPU is busy | we add no new models to the GPU; when competing with whisper and TTS we watch p95 and, if needed, prioritise the speaker's requests |

## 11. Decisions

Taken 2026-10-24.

1. **Wake word**: «Алиса» on the Yandex models. microWakeWord only as a fallback (§4.4).
2. **Default LLM**: Token Factory (§5.2). Since 2026-10-30 Claude Haiku, with Token Factory as the
   fallback.
3. **Deployment**: the owner's; here are the code and the images (§5.5).
4. **The Minis** are reflashed too. The Alice skill is temporary (§4.8, §5.3).
