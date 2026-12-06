# Porting to Station Mini (phase 8)

Analysis of the `yandexmini` (1.372.4.13) and `yandexmini_2` (0.372.1.13) firmware: the root file
systems were extracted with ubi_reader (UBIFS, both on NAND; the paths and constants are below,
checked live during bring-up).

## Platform matrix

| | Midi (cucumber) | Mini 1 (yandexmini) | Mini 2 (yandexmini_2) |
|---|---|---|---|
| Kernel | 5.4.180 | 4.9.68 | 4.9.68 |
| Architecture | armhf 32-bit | armhf 32-bit ✓ | armhf 32-bit ✓ |
| RootFS | ext4 (eMMC) | UBIFS (NAND) | UBIFS (NAND) |
| VQE preset | `cucumber` | `yandexmini` | `yandexmini_2` |
| Capture | hw:0,2, 96 kHz, 8 channels, period 3072 | `dmicarray` hw:0,2, 48 kHz, 4+2 channels, period 256 | mics hw:0,1 (8ch) + loopback hw:0,0, 48 kHz, period 512 |
| Microphones/speakers | 4 / 4 | 4 / 2 | 4 / 2 |
| Playback | dmix on speakers | route 2to8 → hw:0,2 (8 ch.) | dmix_spk_plug (softvol) |
| Clock display | `cucumber:white:clock-*`, segments a-g + p/q/h/m/l + deg | none | `mini2:white:clock-*`, segments A-G (UPPER case) + DEGREE, no p/q |
| LED ring | /dev/fb0 (fbcon, 24 px) | "oknix" (config leds.oknix; driver not found in extra/) | leds-is31fl32xx.ko (ISSI) |
| libyandex_evil.so | yes | yes (and AWELib.so) | yes |
| VQE spotter channels | {0, 3, 4} (traced) | TBD (trace during bring-up) | TBD |

## Mini 2 glyphs (display)

The same 7-segment table as the Midi, with these differences:

- LED class prefix `mini2:white:clock-` (the Midi has `cucumber:white:`);
- segments in UPPER case: A-G, `DEGREE` (the Midi has a-g, `deg`);
- `digitPartsShifts` is empty: there are no p/q dots (simpler than the Midi);
- degreeIndex 5, digitIndices [0,1,3,4]: the same layout of 4 digits.

## Plan

1. **Platform abstraction**: `internal/platform` (or config in cmd): name, VQE preset, ALSA
   devices (capture/playback, rates/channels/periods), spotter channels, LED ring, display. The
   code stops hard-coding cucumber.
2. **The clock package**: parameterised by class prefix and segment case (cucumber/mini2); p/q
   dots only on the Midi.
3. **yevil**: the preset is already a parameter, nothing to change.
4. **Device bring-up** (one at a time):
   - root access to the speaker is outside the repository ([device-access.md](device-access.md));
   - binaries with `-platform`, tracing the spotter channels (an LD_PRELOAD interposer as in
     phase 0 on the Midi), debugging ALSA/sound live.
5. **Mini LED rings**: a separate spike: on Mini 1 find the oknix channel (possibly right in the
   kernel), on Mini 2 is31fl32xx via sysfs (like the Midi's aw21036: the channel map from the
   device tree).

## Live inspection of Mini 1 on 1.304.4.15 (2026-10-25)

### Hardware (live, from the speaker)

| | Mini 1 (yandexmini) | Midi (cucumber) | What to change |
|---|---|---|---|
| Kernel | 4.9.68 aarch64 | 5.4.180 aarch64 | — |
| Userland | **32-bit ARM** (armhf) | 32-bit ARM | our GOARM=7 fits ✓ |
| VQE preset | `yandexmini` | `cucumber` | parameter of yevil.Open |
| Capture | **hw:0,2 PDM**, 48 kHz, S32_LE, 4+2 channels, period 256 | hw:0,2 dmicarray, 96 kHz, 8 channels, period 3072 | audiod's ALSA parameters |
| Playback | hw:0,0/0,1 TDM-B/C + PCM5122 (I2C 1-004c) | hw:0,0 dmix speakers | ALSA device |
| Microphones | 4 (PDM) | 4 | ✓ |
| Speakers | 2 (TDM) | 4 | parameter |
| libyandex_evil.so | yes ✓ (ARM 32-bit) | yes | same API |
| LED ring | **I2C 1-0029 stmvl53l0**, NOT fb! | /dev/fb0 (fbcon 24px) | a whole new driver |
| Display | **NONE** | i2c 3-0037 (aw21036) | turn off the clock package |
| Buttons | adc_keypad (event2) | awinic_sar (event3) | read the codes live |
| Framebuffer | **none** | /dev/fb0 + /dev/fb1 | LED through an I2C driver |
| I2C devices | sn3236 (0-003c, LED power), stmvl53l0 (1-0029, LED ring), pcm5122 (1-004c, DAC), MicArray (1-0010) | aw21036, aw2101x | — |

### Key differences to adapt to

1. **LED ring**: stmvl53l0 on I2C bus 1 addr 0x29, a NEW protocol (Midi: fbcon via /dev/fb0).
   No sysfs LED classes, only I2C.
2. **Sound**: PDM 48 kHz S32_LE (not dmicarray 96 kHz), TDM for the speaker
3. **Buttons**: adc_keypad event2, different button codes
4. **No display**: the clock package is not needed, nor the volume display
5. **VQE**: a different preset (yandexmini), different spotter channels
6. **32-bit userland**: our GOARM=7 cross toolchain is compatible ✓
7. **Libraries**: opus, ALSA, yevil are all API-compatible

## Installing on Mini 1

How to put our binaries on a Mini 1 whose owner already has root access. How to get it is outside
this repository ([docs/device-access.md](device-access.md)).

### Installation pitfalls

| Problem | Cause | Fix |
|---|---|---|
| glibc 2.23 on the Mini | the bookworm toolchain produces 2.36 | ship glibc in /data/cheshire/lib |
| No Let's Encrypt root | the stock CA bundle is old | SSL_CERT_FILE with a full bundle |
| No libtflite.so | the 1.369+ library needs it | take it from the rootfs of your own 1.369+ speaker |
| spotter_error_* missing | an old library without the error API | libyandex_evil.so from 1.369+ firmware |
| CHESHIRE_STATIONS separated by commas | the registry splits on ; | join(";", ...) |

### Binaries and libraries

Copy them by whatever access you have to the speaker; below, `put` means "put the file on the
speaker" (for example `ssh $STATION 'cat > path' < file`, as in the Makefile).

```bash
# binaries (armhf, CGO_ENABLED=0 for cheshired)
put out/device/cheshired /data/cheshire/bin/cheshired
# audiod (cgo, through the ld-linux shim)
docker run --rm -v "$PWD:/src" -v "$PWD/out:/out" -w /src \
  cheshire-armhf ./toolchain/build-armhf.sh ./cmd/cheshire-audiod /out/device/audiod

# libraries from the rootfs of your own 1.369+ speaker (full API)
put <rootfs>/system/vendor/quasar/libs/libyandex_evil.so /data/cheshire/lib/libyandex_evil.so
put <rootfs>/system/vendor/quasar/libs/libtflite.so /data/cheshire/lib/libtflite.so

# glibc 2.36 runtime
docker run --rm -v /tmp/glibc:/out cheshire-armhf \
  cp /usr/arm-linux-gnueabihf/lib/{ld-linux-armhf.so.3,libc.so.6,libm.so.6,libpthread.so.0,libdl.so.2,librt.so.1,libgcc_s.so.1} /out/

# CA bundle with the LE root
put /etc/ssl/cert.pem /data/cheshire/ca-certificates.crt
```

Starting at boot is the cheshired task in the speaker's launcher (`firmware/build_launch.py`
builds launch.json: your own access tasks + cheshired, the Yandex daemons removed). How to put it
on the speaker depends on your access method and is not part of the repository.

### Environment variables for Mini 1

```bash
SSL_CERT_FILE=/data/cheshire/ca-certificates.crt
CHESHIRE_YEVIL_LIB=/data/cheshire/lib/libyandex_evil.so
CHESHIRE_VQE_PRESET=yandexmini
CHESHIRE_CAPTURE_CHANNELS=8
CHESHIRE_PLAYBACK=default
CHESHIRE_CAPTURE=hw:0,2   # PDM 48 kHz
```

## Mini 1 LEDs

Mini 1 has no ring: on top there is one cluster of 12 RGB diodes in a circle under a common
diffuser, driven by the BCT3236 I2C chip (`/dev/i2c-0`, 0x3C, write-only). Protocol, channel
layout and traps: [mini1-led-registers.md](mini1-led-registers.md); driver:
`internal/station/bct3236`.

## Logging: logrotate on the speakers (2026-10-25)

The firmware does not rotate /data/quasar/logs/*.log; an engine failure wrote ~700 KB/s and filled
the 87 MB partition: the speaker died and self-update could not download the bundle. We install
cheshire-logrotated (copytruncate: a copy of the tail goes to *.log.1 and the original is
truncated, so the descriptor the launcher holds open keeps writing):

- task `logrotated` in launch.json (path /data/cheshire/bin/cheshire-logrotated, no arguments)
- static aarch64: the same kernel on the Midi and the Mini
- in the update bundle since 20261025-10

## Mini 1 voice bring-up: the full trace of the problems (2026-10-25, evening)

### Chain of findings (each checked on a live speaker)

1. **ALSA period ≠ VQE chunk.** The yandexmini preset has chunk=768 @48 kHz, but the PDM driver
   gives periods only in powers of two (1024). Read was switched to len(pcm)/Channels frames.

2. **Capture channel layout** (8 channels): 4 microphones, 2 channels without a useful signal
   (4–5) and the speaker reference in the LAST two (6–7). Feeding 4–5 as the reference muted the
   spotter through the AEC.

3. **S32, not S16.** In S16 the driver returns dead data.

4. **The microphones need a ×8 gain** (the references do not): raw hw:0,2 is 18 dB quieter than
   the models expect. The `dmicarray` ALSA device on the speaker gives exactly that, so
   `CHESHIRE_CAPTURE=dmicarray` is mandatory.

5. **MultiConf preset**: "Yandex yandexmini" (cucumber is the Midi's).

6. **The spotter model** lives in /data/quasar/data/spotter_model/<uuid> (which uuid:
   /data/quasar/data/spotter.json), not in the system activation/alisa. The model has no
   verifier model (single-stage? confirmation at stage 1).

7. **Spotter channels go by TYPE.** A source is a VQE output, and each source has a type; the
   model config requires an exact number of channels of each type (checked by trying combinations
   on the speaker). Mini model: 1×type-0 + 1×type-4 → channels {0,4} = [PM0, Mixed]. Midi model:
   {0,3,4} = [PM0, PM3, Mixed] (3 types). No other combination passes creation.

8. **spotter_error_free segfaults** after a failed spotter creation (a half-initialised object);
   wrapped in spErrKeep.

### Current Mini 1 wrapper (start-audiod)

```sh
export CHESHIRE_CAPTURE=dmicarray      # ×8 mic gain
export CHESHIRE_CAPTURE_FORMAT=s32
export CHESHIRE_CAPTURE_SHIFT=16      # the v/2³¹ scale the models expect
export CHESHIRE_MULTICONF_PRESET="Yandex yandexmini"
export CHESHIRE_SPOTTER_DIR=/data/quasar/data/spotter_model/<uuid>   # see spotter.json
# audiod.env (override without editing the script):
#   CHESHIRE_SPOTTER_CHANNELS=0,4
#   CHESHIRE_SPOTTER_FEED=pm0,mixed
```

### Probe

The `audio: window` line every 10 s: mic/spk/out10/out13/outX/floor, chunks per second (normal is
62.5), losses, tick duration. `capture: s32 channels`: AC RMS and mean per channel. Reference
values for a Mini without capture losses (2026-11-06, section "Lossless capture"): silence AC
0.7–3.5×10⁶, DC ±5×10⁶, `mic_rms` 22–43. The earlier reference values (silence ~5×10⁶,
DC ~3×10⁸) were taken while the stream kept restarting.

### PITFALLS (critical!)

- The `dmicarray` capture is exclusive: a second process that opens it next to our audiod
  (including a second audiod during a manual restart) gets EBUSY.
- sed -i on the speaker is DANGEROUS on launch-critical files: rewriting through a temp file left
  start-audiod at 0 bytes. Edit only with cat > file, the whole file.
- After a series of failed starts the launcher stops bringing a task up (a reboot cures it).

## Lossless capture (2026-11-06)

Symptoms piling up since 2026-10-25: "GOOD/BAD flicker", a DC offset of ~3×10⁸, saturated
channels 4–5, `invalid toddr src` and `reset all modules` in dmesg, ~60% empty STT results, poor
activation on «Алиса», a turn the VAD does not close. All of it has one cause: overrun.

- The PDM driver gives a buffer of at most 32 KB and a period of at most 16 KB: at 8 channels S32
  that is 1024 and 512 frames, whatever you ask for. Hence `period=512 buffer=1024` in the log
  when 768 and 3072 were requested.
- Reading ran on one thread with the VQE, the models and Opus. A tick takes 12 ms on average for
  a 16 ms chunk, but sometimes 35 ms. That was enough for an overrun: the buffer is only 21 ms.
- `snd_pcm_recover` silently restarted the stream, and the kernel resets the sound modules on
  every start. One such restart costs about 330 ms of sound and leaves a click at the seam.
- The failures were taken as normal (a comment said "overrun during scheduler pauses") and were
  not counted anywhere.

Now the microphones are read by their own real-time-priority thread into a half-second ring
(`cmd/cheshire-audiod/capturering.go`), period 256, like the stock firmware's
`audioDevice.periodSize` (how it reads was not checked). On the same Mini in the same room,
silence:

| | Before | After |
|---|---|---|
| chunks per second (normal is 62.5) | 36 | 62.5 |
| `reset all modules` per minute | 76 | 0 after opening |
| `mic_rms` | 130–275, peaks 1200 | 22–43 |
| `aec0` | 33–136, peaks 800 | 7–18 |
| noise floor of the speech channel | 155–237 | 28–61 |
| microphone mean | ~3×10⁸ | ±5×10⁶ |
| channels 4–5, mean | 2.1×10⁹ (saturated) | 8 |

The hypotheses about an "invalid loop route" and re-entering the PCM on BAD from the section above
are no longer needed. If the speaker goes deaf again, look first at the `audio: window` line:
`xruns` and `chunks_per_sec` show driver losses, `lost` and `backlog` the engine falling behind.

dmesg gets 10 register dumps of `syscall 403` every 5 s: that is `clock_gettime64` from our glibc
2.36; kernel 4.9 does not know it and glibc falls back to the old call. It does not affect sound,
but it pushes everything else out of the dmesg buffer.
