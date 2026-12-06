# Cheshire: work plan

The order is chosen so that each phase leaves a working, checkable state, and the most dangerous
unknowns (the proprietary C API) are solved before anything is built on them.
Design: [design.md](design.md). Getting access to the speaker, backing up and writing its
partitions is outside this repository ([device-access.md](device-access.md)); everything below
assumes a speaker on which the owner already has root.

Phases 3 and 5 are mostly independent of phase 4 (LED and the ESPHome API do not need audio, the
server loop can be driven from a Mac microphone). So after phase 2 they can run in parallel.

## Phase 0. Reconnaissance on the device

Nothing is written to the device except `/tmp`.

- [ ] `hw:0,2` layout, memory, IIO, watchdog ([hardware.md](hardware.md)); key codes.
- [ ] Record 30 s of raw `hw:0,2` with music and speech: a test corpus for AEC and the spotter.
      There are 7 s of real capture (speech into the speakers) and a synthetic `mix96.raw`
      (21 s, 4 mics + 4 references, «Алиса» + music); a live test with a person is for phase 4.

## Phase 1. Monorepo

- [x] `cmd/alice-agent` in the shared `go.mod`, Dockerfile from the root, `make image SVC=alice-agent`.
- [ ] `buf.yaml` and generation: `make gen` (protoc-gen-go, protoc-gen-connect-go) → `gen/go`.
- [ ] `toolchain/Dockerfile.armhf`: bookworm, crossbuild-essential-armhf, libasound2-dev:armhf,
      libopus (static). `make device` builds both speaker binaries.
- [ ] CI (GitHub Actions): `go vet`, `go test -race ./...`, `buf lint`, `buf breaking`,
      cross build for armhf.

**Exit:** `make test` and `make device` are green, alice-agent is built and rolled out from here.

## Phase 2. A quiet rootfs

- [ ] `firmware/build-rootfs.sh`: your own stock `.50` → remove S97quasar, unbound, adbd,
      debugctl, the TEE daemons, the OTA utilities → a clean CA bundle, resolv.conf →
      `NAMESERVER` → overlay (S98cheshire, iptables, inittab) and your own `EXTRA_OVERLAY` →
      `mke2fs -d` → `system.img`. Writing the image to the speaker is outside the repository.
- [ ] Check the S scripts one at a time: Wi-Fi, DHCP, chrony, BT A2DP (the speaker plays from a
      phone), ALSA `speaker-test`, LED triggers, the light sensor.
- [ ] Make sure the speaker is silent on the network: the router's conntrack over a day shows
      only LAN.

**Exit:** the speaker boots without a single Yandex process, works as a BT speaker and does not
talk to the outside.

## Phase 3. cheshired: LED, buttons, ESPHome API

- [ ] `internal/station/leds`: rendering into fb0 and fb1, an animation library, auto brightness.
- [ ] `internal/station/input`: evdev, gestures (press, long, double).
- [ ] `internal/esphomeapi`: handshake (plaintext, then Noise), `DeviceInfo`, `ListEntities`,
      `SubscribeStates`, `light`, `event`, `sensor`, `switch`, `button`. A test against
      `aioesphomeapi` in CI.
- [ ] mDNS announcement `_esphomelib._tcp`.
- [ ] `cheshire-boot` and two slots on `/data` (unsigned for now), rescue in the rootfs.
- [ ] HA: add the device via zeroconf, keep the key in a password manager.

**Exit:** HA sees «Cheshire Спальня», controls the ring, gets the buttons and the ambient light.

## Phase 4. Audio on the speaker

- [x] **A spike, no longer than a week:** the C API `YandexVqeC_*` and `spotter_*`. Goal: a
      clean `vqe_0` and a «Алиса» detection on the phase 0 corpus.
      Done 2026-10-24: **the spike is fully closed**. VQE works on the speaker; the exact
      spotter creation sequence was captured by LD_PRELOAD tracing of the stock platformd and
      reproduced from our own process:
      `multi_conf_create("Yandex cucumber",1)` → `attach(alisa)` →
      `create_from_multi_conf(mc,16000,3,{0,3,4},1,0)`; feeding is `submit_raw_data` int16,
      3 channels × 512 samples (VQE outputs 1/0, 1/3, 2/0). Both «Алиса» in the 21 s corpus
      (with music in the microphones) give EVENT_1ST_STAGE_HIT + EVENT_CONFIRMATION_2ND_STAGE
      from the NPU verifier, no false triggers.
      Not done: the exact mapping of the VQE outputs to the `vqe_*` names from quasar.cfg (for the
      ASR channel `mainChannel`), a live test at 4 m (those are the measurements below).
- [ ] On failure, the fallback: `webrtc-audio-processing` (AEC3, NS, AGC) over 4 microphones
      and the reference, microWakeWord (`okay_nabu` to start with, our own phrase later).
- [ ] `cheshire-audiod`: capture `hw:0,2`, VQE, wake word, 1.5 s pre-roll, VAD, Opus, mixer,
      output to `speakers`, a netns without network, IPC over `device/v1/audio.proto`.
- [ ] **An interruption spotter instead of a deaf TTS blocker** (a stock pattern): during the
      speaker's own TTS the activation spotter is replaced by the stop-word model from
      `spotter_models/command` («стоп», «хватит»). The speaker does not catch its own «Алиса»
      from TTS but stays controllable: a stop word silences the answer (barge-in) instead of
      the speaker being deaf while it talks.
- [ ] **Stock audiod recovery patterns** (both platforms): reopen the PCM (close → open →
      reconfigure the hw parameters) in the same process on read errors, instead of restarting
      the process: we do not lose wake, the spotter and the TTS streams. The microphone health
      probe is VQE mic health (`getMicHealthConfidences` + omni index; add to
      `internal/audio/yevil` if it is not exposed), not RMS per channel. Read the spotter
      channels from the model's dirname (`spotter_required_channel_count_from_dirname`), not
      hard-coded. The VQE queue is bounded, with drops on overflow. Opening the output is
      idempotent: do not reopen with the same parameters (bring HOLD_OPEN to these semantics).
- [ ] Measurements: voice next to the speaker and with music at ~60%: done (a live probe,
      detection latency 24–39 ms, see design §4.4). Left: detection from 4 m, false triggers
      over a day with a TV, barge-in while a person (not TTS) is talking.

**Exit:** the speaker reliably hears the wake word, including while it talks itself, and returns
clean 16 kHz speech.

## Phase 5. Hub and agent: the whole voice path

- [ ] Extract `internal/agent` from alice-agent, add streaming to `chatModel`.
- [ ] `cmd/cheshire-agent`: `AgentService.Converse`, client tools, HA local intents first.
- [x] ~~`cmd/alice-agent` → a thin skill on top of `Converse`~~: the webhook is retired, `cmd/alice-agent` deleted (2026-12).
- [ ] `cmd/cheshire-hub`: `StationService.Connect`, a registry from a ConfigMap, an Ogg
      multiplexer, speaches and qwen3-tts-ru (WebSocket) clients, splitting into phrases,
      barge-in, follow-up.
- [ ] **The hub decides the end of the phrase** (a stock pattern: the speaker streams audio in
      buffers and the server decides when the utterance ends): the hub watches the turn's OGG
      stream and closes it on silence; the local VAD on the speaker stays the fast path (whichever
      fires first) and drives the LEDs/state machine. Timers as in stock: an initial-silence limit
      (the counterpart of `starting_silence_timeout_ms` from ListenDirective), a turn ceiling, a
      follow-up window. This removes the main UX pain: the local VAD does not close the turn
      under continuous background (a Mini next to a running Mac/TV always ran to the 12 s
      ceiling); the hub sees the whole stream and does not depend on the speaker's noisy
      surroundings.
- [ ] Debugging the loop without a speaker: `chctl talk`: Mac microphone → hub → Mac speaker.
- [ ] Deploy: hub, agent and the temporary skill in one namespace, a reverse proxy with gRPC
      (1 h timeouts).
- [ ] Per-stage metrics and a Grafana dashboard.

**Exit:** «<wake word>, включи свет» → ≤ 0.8 s; a question to the LLM → ≤ 1.5 s to the first
sound (p50). Barge-in and continued conversation work.

## Phase 6. Home Assistant in full

- [ ] `media_player`: FLAC through HA's ffmpeg proxy, `announce` with ducking, volume.
- [ ] `HubService.Announce`, a `cheshire.yaml` package with `rest_command` and a script.
- [ ] Timers and alarms on the speaker, agent tools for them. "I can't do timers" leaves the
      prompt.
- [ ] `assist_satellite` as a second voice mode, `select` to switch.
- [ ] Music Assistant: check that the speaker shows up as a player.

## Phase 7. Updates and reliability

- [ ] Signed application bundles (ed25519, private key outside the repository),
      `UpdateAvailable` from the hub, an `update` entity in HA, automatic rollback.
- [ ] Watchdog, log forwarding.

## Phase 8. Mini

- [ ] Take the Mini apart the same way as the Midi: ALSA, LED, buttons.
- [ ] The `libyandex_evil` C API from the Mini firmware: is it the same version, which VQE
      preset, how many microphones (the same way as for the Midi).
- [ ] `internal/station/platform/<codename>` for the Mini, a rootfs build for it.
- [ ] **Mini PDM self-healing, by the real symptom**: the carrier on channels 4-5 is unknown
      slots, stock skips them entirely, and the VQE takes the reference from the last two
      channels (6-7); a dead carrier on 4-5 ≠ deafness (live test 2026-10-26: a turn in the
      "BAD" phase gave real STT). Turn the carrier probe into an advisory metric
      (`cheshire_audiod_loop_carrier`), heal (reopen in process, see phase 4) only on VQE mic
      health or a lost wake. The stock broken-microphone detector catches only "one channel
      against the rest" and only as telemetry every 30 minutes: it does not see an even
      degradation of all microphones; VQE mic health is the right probe.
- [ ] Move both Minis to Cheshire, remove the Alice skill and the YandexStation integration in
      HA.

## Remaining reverse engineering

Already closed: the spotter and VQE C API (fully, works on the speaker), supervision/watchdog, the
`hw:0,2` layout.

Left, in order of importance:

1. **The AEC reference without platformd at boot** (small): remove the platformd task from
   launch.json (keep S97!), reboot, play through dmix, check ch5. If the loop is alive,
   platformd leaves the boot entirely; if not, find what exactly its audio session arms
   (LD_PRELOAD on platformd's ALSA calls, with the same interposer as for the spotter).
2. **VQE output names** (small): the mapping type1/type2/type6 ↔ `vqe_0`/`vqe_bnr` from
   quasar.cfg, by tracing `YandexVqeC_GetOutputChannelData` in the stock platformd (which channel
   goes to ASR).
3. **Events of the VAD and intonation models** (small): their configs attach through the same
   multiconf attach; capture `get_next_event` for each component in stock: which event ids mean
   end of phrase/intonation.
4. **Clock (4 digits)** (medium, a spike): the `.binscled` format or i2c straight into the
   aw2101x; the font by reading the sysfs mirror.
5. **Counteractivation "Yandex cucumber"** (medium): how stock feeds the features of local
   counteractivation (attach arguments, the local score), with the interposer.
6. **`vad_keypad` buttons** (trivial): read the key codes with evtest with live access, for
   cheshired.
7. **RNN-T offline ASR** (`asr_lingware`, "Later"): the API for feeding sound into
   rnnt_recognizer, for an offline mode.
8. **Mini (phase 8, large)**: the whole audit and the `libyandex_evil` C API again for their
   firmware (library version, VQE preset, channels).

What speeds everything up: **an LD_PRELOAD interposer** that logs the stock C API calls.

## Later

- Text on the clock (a spike on `.binscled` or i2c straight into the aw2101x).
- Sound events (glass, crying, alarm, water) as a `binary_sensor` in HA.
- Offline mode: Yandex's RNN-T ASR on the speaker and local commands when the hub is unreachable.
- Voice profile (who is talking → the agent's personal context).
- The speaker's Zigbee radio as a coordinator for ZHA or zigbee2mqtt over TCP.
- Multiroom (Snapcast client), stereo pair.
