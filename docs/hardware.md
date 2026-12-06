# Yandex Station Midi (`cucumber`): what is known about the hardware

Collected from the firmware image and from observations on a device with root access (how to get
it is outside the repository, [device-access.md](device-access.md)). Since 2026-10-25 the speaker
runs `.50`. **"Check"** means the point is inferred from files, not observed on the device.

## Device

| | |
|---|---|
| Model | Yandex Station Midi, `platform=cucumber` |
| SoC | Amlogic (`soc=a5` in the u-boot env), aarch64 vendor kernel **5.4.180** |
| Userspace | **armhf**, glibc 2.36, Buildroot, busybox init (S scripts), `/lib32` next to `/lib` |
| Network | Wi-Fi `vlsicomm` (Amlogic) over SDIO, BT `sdio_bt`, Zigbee `zigbee-control` (+ `gateway.ybl`) |
| Current firmware | **`.50`**, version `0.369.1.50`, October 2026 (checked 2026-10-25) |

## Boot

- The rootfs (`PARTLABEL=system`) is mounted read-only; `/data` is a separate rw partition.
  Everything of ours lives in `/data/cheshire` and survives reboots.

## Supervision, watchdog and stopping the daemons (checked 2026-10-24…25)

The chain: busybox `init` (PID 1) → `/etc/init.d/S97quasar` → `onboot.sh start` →
`run.sh` → `nohup quasar_launcher2 launch.json`. The inittab has no respawn for quasar:
**nobody restarts a launcher that crashed or was killed**. The official way to stop it is
`onboot.sh stop` → `pkill quasar_launcher2`.

- `launch.json`: tasks with `name/path/arg/envs/delay/order/allowedRestartIntervalSeconds/
  loggerPath`; `delay` is the pause before the next `order` starts. Crashed tasks are restarted
  with a growing backoff (the delay is picked by the restart counter); the counter resets once a
  task has lived longer than `allowedRestartIntervalSeconds`. The launcher restarts tasks forever:
  it never "gives up" and never reboots (so our cheshired, started as a launch.json task, comes
  back up after it exits; self-update relies on this).
- The launcher (as observed): crashed tasks restart after a delay, **the launcher has no reboot**.
  The launcher's death ends all its tasks (the children get SIGTERM).
- The hardware watchdog is fed by the kernel (see below); userspace has nothing to do with it.
- **The stock Yandex daemon can reboot the speaker by itself**, without the watchdog (when asked
  for a process "suicide", after a long time without internet, to apply an updated config). So
  the Yandex daemons are stopped only with SIGKILL, which cannot be caught.
- Tested procedure: `kill -9 <launcher>` (the children get SIGTERM via PDEATHSIG), a couple of
  seconds later `kill -9` the surviving maind/bulbik/loggerd/unbound. Result: the speaker lives
  on, the network (wpa_supplicant/dhcpcd), BT and chrony work; used memory 266 → 71 MB
  (available 688 → 887 MB); `hw:0,2` is released (arecord 8×96k works).
- `tee-supplicant` and `keymaster_svc` are left running (harmless offline).
- The call sequence of the `libyandex_evil` C API (creating the spotter and the VQE, design
  §4.4) was captured with an LD_PRELOAD interposer that logs the arguments of the stock calls.

## Reset and recovery

- Access to the speaker and recovering it if access is lost are outside the repository
  ([device-access.md](device-access.md)). All of ours lives in `/data/cheshire`; keep a copy of
  it.
- **The hardware factory reset** (the regular one, from Yandex's manual) works without the Yandex
  stack, at the recovery level. It wipes `/data` (Wi-Fi, Yandex state and everything of ours)
  and **installs the factory firmware from recovery**, not the current one: the speaker goes back
  to an old version.

## Audio after the daemons are stopped (phase 4, checked 2026-10-24)

- The spotter event enum was checked live against `event_id_to_str` (2026-10-25, firmware
  `.50`): 0=NEED_MORE_1ST, 1=SUBHIT, 2=CONF_1ST, 3=1ST_STAGE_HIT, 4=NEED_MORE_2ND,
  5=CONF_2ND (NPU verifier), 6=REJECTION_2ND, 7=FINISH, 8=ACTIVATION_SEAMLESS,
  9=NEED_MORE_SEAM_VAD; `is_hit_or_subhit_event`={1,2,5}. The Go wrapper of the whole C API
  (`libyandex_evil` via dlopen) is `internal/audio/yevil`, the live check is
  `make yevil-check`. Quirks: `multi_conf_free` frees the attached configs itself (a double
  free corrupted the heap), and `libtflite.so` has no RUNPATH and is loaded by hand from the
  library's directory.

- The speaker reference in `hw:0,2` is on **ch5** (ch4 is the ultrasonic channel, silent during
  normal playback; ch6/7 are attenuated copies). Measuring ch4 as the "reference" is a mistake.
- The reference flows while TDM-A plays: **only playback through the `speakers` chain**
  (plug → softvol → dmix → hw:0,0) feeds the loop. A direct `aplay -D hw:0,0` does NOT feed the
  loop (apparently because of dmix's mmap mode). cheshire-audiod must keep the output open in a
  dmix-compatible way.
- **SIGKILL of a playing client jams dmix until reboot** (later aplays hang, no sound; a direct
  hw:0,0 still plays). Stop the output only the regular way. `snd_pcm_drain` on this driver's
  capture can block forever: do not use it.
- The microphones are always at a moderate gain (ambient ~30–90 RMS): the "hot" readings of
  ~2400 in short arecords are the transient of the first ~0.5 s after opening (RMS≈4000), not
  the gain. That level is enough for the spotter (see design §4.4).
- platformd does NOT touch the mixer when it initialises audio: full amixer dumps before and
  after are identical. Open question: is the loop armed if platformd has not run even once since
  boot (check: remove the platformd task from launch.json, reboot, play through dmix, watch ch5).

## Audio

What was measured on the speaker and what cheshire-audiod works with:

- **Output**: `hw:0,0` (TDM-A), 4 channels, 96 kHz. Play through the `speakers` chain (softvol →
  plug → dmix): only that feeds the reference loop (see above).
- **Microphones**: `hw:0,1` (PDM), 4 channels.
- **Capture for AEC**: `hw:0,2`, **4 microphones and 4 speaker reference channels in sync**,
  96 kHz, period 512 frames, S16; the engine gets 16 kHz, VQE preset `cucumber`. **Check:** the
  channel order (`arecord -D hw:0,2 -c 8 -r 96000 -f S16_LE`).

The `fs2105` audio DSP is loaded from `/lib/firmware/cucumber-fs2105-*.cfg` by the script
`S42fs2105-settings` (woofer type from the eFuse). We keep the script.

## LED

| What | How | Status |
|---|---|---|
| Ring, 24 RGB | `/dev/fb0` (`ring`), 24×1, 24 bits/pixel, **B,G,R**, 72 bytes | writable. The red primary nodes `cucumber:red:ring*` must be on the `ledfb-ring` trigger |
| Logo, 6 RGB | `/dev/fb1` (`logo`), 18 bytes, B,G,R | writable, trigger `ledfb-logo` |
| Clock, 4 digits | `cucumber:white:clock-{a..g}{1..4}`, `clock-{h,l,m}{1,2}`, `clock-{p,q}{1..5}`, `clock-deg`, `cucumber:sync:clock-{0,1}` | writable while the aw21036 is in the working GCR 0xB1 (`internal/station/clock`). `a`–`g` are the usual seven segments. Where `p`, `q`, `h`, `m`, `l` sit is not described in stock; the stock frame lights only `p3` and `q3` (the colon) |

Drivers: `leds-yandex-aw21036`, `leds-aw2101x`, `quasar_led_ring`. Calibration:
`S61leds-current-coefficients`, `S61clock-brightness-scale`.

## Sensors and input

- Ambient light: `ltr308als01` (LTR-308), script `S80light-sersor`.
- Proximity and touch sensor: `awinic_sar` (aw9610x), firmware in `/lib/firmware`.
- Buttons: **check** `/dev/input/event*` and the codes (`hexdump` or an evtest-like parser).
- USB-C PD controller: `ya_pd_controllers`, `S30pd_controller`.

## What the command model hears under the speaker's own reply

Measured 2026-11-06 on a Midi: recordings of two voices (say Milena and qwen3-tts-ru) at 5 volume
levels fed straight into `spotter_submit_raw_data`, model `spotter_models/command`, no microphone.
The speaker's own reply was mixed in at the levels from the logs: pm 173, mixed 277, silence 17.

| Feed | «Алиса, стоп» | «хватит» |
|---|---|---|
| pm0, pm3, mixed, channels {0,3,4}, under the reply | 1 of 10 | 0 of 10 |
| same channels, no reply | 8 of 10 (misses level 50) | not measured per level |
| AEC channel ×5, channel {0} | 10 of 10 | 7 of 10 |

On 275 s of ordinary speech (with the words «хватает», «стопка», «погромче») not one false
trigger in either feed. A bare «стоп» in the synthesised voices is never taken in any feed: its
threshold is 0.761, the highest among the single words. The «Алиса» model on the same feed takes
7 of 10 under the reply and 10 of 10 on the clean channel.

## What is useful in the image

- `libyandex_evil.so` (5.9 MB, ELF32 ARM, C API): `YandexVqeC_*` (VQE, AEC, beamforming,
  DoA, RoomCorrection, SmartEqualizer), `spotter_*` (wake word, custom phrases, VAD,
  enrollment).
- `libtflite.so` (3.3 MB, TensorFlow Lite).
- Models: `spotter_models/{activation/{alisa,yandex,yasmina},command,vad,intonation,…}`,
  `vqe_models/`, `asr_lingware/rnnt_recognizer` (offline RNN-T ASR, TFLite),
  `bio_lingware` (ECAPA, gender and age: not used), sound events.
- OSS stack: BlueZ 5 and bluealsa, wpa_supplicant, dhcpcd, chrony, iptables, dbus,
  libasound, openssl, busybox (no `unshare`; the netns is made from Go).
- There are **no** opus, flac or mpg123 codecs in `/usr/lib`: we bring our own libopus
  (statically in audiod) and decode FLAC and MP3 in pure Go.

## Checked on the device

- `/dev/root` ext4 ro.
- `free -m`, `nproc` → 974 MB RAM (~700 MB available with the stock `.50` daemons), 4 cores.
- The `libyandex_evil` VQE gives the same results on the device as under qemu-arm;
  the «Алиса» spotter config with the NPU verifier loads.
- `arecord -D hw:0,2 -c 8 -r 96000 -f S16_LE` (after the daemons are stopped, with speech
  playing through the speakers): **channels 0–3 are the microphones, 4–7 the speaker reference**;
  ch4 is silent during normal playback (ultrasonic channel), ch5 is the main one, ch6/7 are
  attenuated copies. The first ~0.5 s after opening is a transient of RMS≈4000 on the
  microphones: audiod must skip the start.
- `/proc/bus/input/devices` → `input_btrcu` (event0), `vad_keypad` (event1), `mute`
  (event2), `awinic_sar` (event3).
- `/proc/asound/pcm`: `00-00` TDM-A fs2105 (speakers), `00-01` PDM (microphones),
  `00-02` loopback; on stock firmware `hw:0,2` is held by the stock platformd.
- `ls /sys/bus/iio/devices` → `iio:device0` = `meson-c2-saradc` (SoC ADC),
  `iio:device1` = `ltr308als01` (ambient light, `in_intensity_raw`).
- `/dev/watchdog` (10,130) and `/dev/watchdog0` (248,0), driver `meson-gxbb-wdt`.
  dmesg: `timeout=60`, `feeding watchdog mode: [kernel]`: **the kernel itself feeds the
  watchdog**, no userspace process opens it. Stopping the daemons cannot cause a watchdog
  reboot.

## The Midi's physical microphone slider (2026-10-25, late)

The Midi has a HARDWARE microphone-off slider. GPIOZ_10 ("mute-switch", ACTIVE LOW, lo = muted):
the kernel reads it and silences the PDM; the capture stays RUNNING but returns zeros
(mic_rms=0). It survives audiod restarts AND a reboot of the speaker; only moving the slider
clears it.

Diagnostic trap: mic_rms=0 on a Midi is not necessarily a software bug. Look first:
`grep mute-switch /sys/kernel/debug/gpio` → "lo" = the slider is off. The HA switch «Микрофон»
(audiod level, SetMute) does NOT control the slider.

Because of the wrong initial diagnosis, redesign -13 was made: audiod no longer closes the capture
explicitly (snd_pcm_close on a live stream could in theory silence the Amlogic PDM; not confirmed,
the slider turned out to be the cause). Instead, EBUSY on the next engine build means the process
exits and the launcher restarts it (the kernel frees the PCM). The scheme is simpler and needs no
Close at all.
