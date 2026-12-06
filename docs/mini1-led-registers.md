# Mini 1 LED chip: reference table of writes (0x3C @ bus 0)

Reference for the Go driver (`internal/station/bct3236`). Everything marked "confirmed" is from
the BCT3236 datasheet and from test writes on a live speaker. This document is canonical.

## Transport

- `/dev/i2c-0`, 7-bit address **0x3C** (wire byte 0x78). The chip is write-only (reads NACK).
  Each transaction is a separate `ioctl(I2C_RDWR)`, as with i2cset.
- NO 192-byte bulk frames and no 0xFE/0xFD magic: those are the type-3/type-4 protocols (chips
  0x50/0x6C, other devices of the Linkplay family).

## Canonical protocol (Mini 1)

Initialisation is three transactions:

| # | Bytes (hex) | Registers | Value | Why |
|---|---|---|---|---|
| 1 | `00 01` | 0x00 ← 0x01 | normal | leave shutdown |
| 2 | `26 03×18` | 0x26–0x37 ← 0x03 | 18 of them | LED control/channel current |
| 3 | `4B 01` | 0x4B ← 0x01 | 1 | apply/commit the configuration (GCC?) |

Showing a frame is two transactions per frame:

| # | Bytes | Registers | Why |
|---|---|---|---|
| 1 | `01` + 18 PWM bytes | 0x01–0x12 | brightness of 18 channels (6 RGB × 3) |
| 2 | `25 AA` | 0x25 ← 0xAA | latch (show the frame) |

## Frame: byte order

- the pattern is a vector of **6 colours** (`RRGGBB`);
- the LED order on the wire: pattern elements **e0, e5, e4, e3, e2, e1**;
- for each LED on the wire **R, G, B** in registers 0x01+3k … 0x03+3k.

So from a .led line `RRGGBB₁ … RRGGBB₆`:
```
[01 R₁G₁B₁ R₆G₆B₆ R₅G₅B₅ R₄G₄B₄ R₃G₃B₃ R₂G₂B₂] [25 AA]
```

## Empirics (live speaker)

| Fact | Status |
|---|---|
| reg 0x00: 0=shutdown turns everything off, 1=normal | ✅ ALWAYS works, even in the "locked" state |
| **THE REAL PWM OF THE VISIBLE DIODES = 0x13–0x24 (dec 19–36)** | ✅✅ CONFIRMED: a rainbow in 19–36 gives different colours in the centre (red/green/blue/turquoise); R,G,B order in triples |
| PWM 0x01–0x12 (dec 1–18) as single writes | ❌ no light (the stock path [0x01+18 bytes in one transaction] apparently lands in the clone's display memory at an offset; a hypothesis) |
| "eternal" light after boot | power-on defaults in the EXTENDED zone 0x4C–0xBF (partly in PWM 19–36: one diode went dark from zeros in 19–36); fully turned off by zeros in 0x4C–0xBF + latch |
| LED control 0x26–0x49, GCC 0x4A, 0x4B | the writes apply but do not affect the visible light (with the extended zone and PWM zeroed) |
| Writing garbage to 0x13–0x24 + the extended zone in a dirty state | ⚠️ used to "break" writes; on a fully zeroed chip it is clean. Revival: zeros in 0x4C–0xBF, re-init, RESET 0x4F + a gpio500 cycle |
| 193-byte bulk from reg 0x00 | applies, but is NOT the stock path; use it only for a full zeroing |
| gpio500 (AO, sysfs) | the output rail: 0 = everything goes dark; the chip logic is always alive |
| reg0 cycle 0→1 | "blinks" (goes dark/lights up): usable as an I2C liveness test |

## Open questions → isolated experiments

| Question | Experiment |
|---|---|
| Map "channel 19–36 → physical diode/colour" | scan one at a time (in progress) |
| Does a single-transaction frame from 0x13 (19 bytes) work like the stock frame? | ledframe with a start-register parameter |
| Why a frame at 0x01–0x12 lights only some diodes | probably the clone maps the transaction into video memory at an offset; check a single-transaction write from 0x01 on a clean chip (answer: "Cluster geometry" below) |
| LED control 0x03: nibbles or a byte per channel; does it matter at all | on a clean chip: 0x03 vs 0x33 vs 0xFF with a fixed frame |
| Semantics of 0x4B (GCC? apply? frequency?) | try values on a clean chip |
| Chip model (SN3236/BCT3236/SGM31360 family?) | datasheets partly downloaded; fingerprint: 36 PWM 0x01–0x24, control 0x26–0x49, update 0x25 (magic 0xAA on the clone), GCC 0x4A, freq 0x4B, reset 0x4F |

## Chips on the buses (from DTS hints and scans; names lie, trust reg)

| Bus | Address | What | Status |
|---|---|---|---|
| 0 (cbus) | 0x3C | LED centre (our chip, 18 ch.) | ✅ controlled |
| 1 (aobus) | 0x3C | is31f3236a@0x78 in the DTS, absent on our revision | ❌ NACK |
| 1 | 0x1f PCA9557, 0x29 ToF, 0x10/12/13, 0x1a, 0x4c, 0x30 | another board revision | ❌ NACK |

---

## FINAL (2026-10-26, 04:00): CHIP IDENTIFIED: BCT3236 (Broadchip)

The BCT3236 REV1.3 datasheet matches our chip on every point: write-only I2C (A0 always 0, reads
NACK), address 0111100 = 0x3C (AD=GND), 36 brightness registers 0x01–0x24, LED control
0x26–0x49 (a byte per channel: D0=OUT on/off, D[2:D1]=SL current 1/1, 1/2, 1/3, 1/4), update
0x25, global 0x4A, reset 0x4F. The full protocol:

| Reg | Value | Meaning (per the datasheet) |
|---|---|---|
| 0x00 | 1 | SSD=1 normal (0=software shutdown) |
| 0x01–0x24 | 0–255 | brightness of 36 channels |
| 0x25 | 0x00 (datasheet) / 0xAA (our clone; stock sends 0xAA) | update: apply 0x01–0x24 and 0x26–0x49 |
| 0x26–0x49 | 0x03 = D0=1 (on) + SL=01 (current ½) | LED control, a byte per channel |
| **0x4A** | **0 = NORMAL, 1 = SHUTDOWN OF ALL LEDS (INVERTED!)** | G_EN |
| 0x4B | 1 (stock writes it; the BCT3236 has no 0x4B, a quirk of the clone) | ? |
| 0x4F | 0 | reset all registers to default (blank) |

### Every riddle of the night, answered

- **The dark age**: my own `0x4A=0xFF` turned all the LEDs off (G_EN is inverted!). Revival:
  `0x4A=0` + a frame + latch.
- **The "eternal" light**: the stock register state (the last animation frame), alive as long as
  the chip logic has power (the gpio500 rail is irrelevant: it only feeds the output stage).
  `0x4F=0` resets to blank.
- **Frame rate**: init, then frames [01 …]{25 AA} up to 100 per second; the chip keeps up.
- **The trap of those days**: hex `0x37` (55) ≠ dec `37` (0x25); the latch is dec 37 = 0x25.
- **control=3** = "on at ½ current"; why stock uses ½ (brightness/reliability).

### Checked and working

```
# full init (as transactions; after reset 0x4F=0 or a cold boot):
ledframe2 0 3c 01 00          # reg0=1
ledframe2 0 3c 03×36 26       # all 36 channels on (current ½)
ledframe2 0 3c 01 4b          # the stock ritual
ledframe2 0 3c 00 4a          # G_EN=0: NORMAL (not 255!)
# frame (18 bytes = 6 RGB, order on the wire R,G,B):
ledframe2 0 3c <hex36> 01     # brightness 1-18
ledframe2 0 3c aa 25          # latch
```

### Left for the Go driver (internal/station/ring)

- Exact wiring: the stock frame is 18 bytes in 0x01–0x12, but writes to 0x13–0x24 also lit
  visible diodes; probably 12 RGB (36 ch.) are physically populated and stock drives the first
  6 RGB. The map "channel → physical spot" is one scan on a clean chip (all enabled, channels one
  at a time).
- White calibration (the red dies are dimmer: balance the levels).
- Integration into cheshired: idle=off, listening=steady, thinking=spin, speaking=breathing,
  error=red blink: the scenes of `internal/station/leds`.

## Epilogue: there is NO "ring" on Mini 1 (2026-10-26)

The question "turn on the ring" is closed: there is none on this revision:

- **The top of Mini 1 (2019) is a single central LED cluster** (12 RGB = 36 channels of the
  BCT3236, the diffuser blends them into one spot). Checked: both channels 1–18 and 19–36 shine
  "into the centre"; with all 36 = white it is one spot on top.
- The Mini 1's trick is **gestures above the speaker** (volume by palm): the ToF sensor
  stmvl53l0 @ 0x29 on bus 1, the only live device on the AO bus, always bound by the kernel. A
  feature candidate for cheshired (gesture volume).
- The DTS nodes for the "ring" come from other revisions/models and are physically absent on
  ours: aml_pca9557 "ledring" @0x1f (a button expander, dead), is31f3236a@0x78 status=disable (a
  template). PMIC/MCU @0x34 is not on our board either.
- Circular LEDs are on the newer models (Mini 2/3, Station 3), not on Mini 1.

All in all, the Mini 1 light hardware is one BCT3236 @ /dev/i2c-0 0x3C, 36 channels into the
centre, output power gpio500, G_EN(0x4A)=0, reset 0x4F. That is all.

## CLUSTER GEOMETRY: THE FULL MAP (2026-10-26, final)

The "running RGB light" test (one diode at a time, round the circle) as the user saw it:

- **The 12 RGB diodes sit physically in a circle, clockwise**: channel k (k=0..11) = diode k,
  the order in the frame = the physical order. The "centre" of Mini 1 is a ring of 12 RGB under one
  diffuser.
- **Channel order on the wire: B, G, R** (our RGB test showed up as blue→green→red; after flipping
  it was right): host RGB → wire BGR.
- The frame for diode k: bytes 3k..3k+2 = (B, G, R).
- The stock frame (18 bytes) drives only diodes 0–5; our frames (36 bytes) drive all 12. The
  cheshired driver uses all 12.

The frame formula:
```
for diode k (0..11) with colour (r,g,b):
  frame[3k+0]=b; frame[3k+1]=g; frame[3k+2]=r   # B,G,R on the wire
transaction: [0x01 + 36 bytes] + latch [0x25=0xAA]
```

## Driver in production (2026-10-26, 12:40)

`internal/station/bct3236` + 18 presets/scenes in `internal/station/leds` (10 presets + 8 pride
flags) rolled out by OTA 20261026-1 to both stations:
- Midi: fb ring, the full voice cycle + scenes: works.
- Mini: BCT3236 through leds.Shower, wake → light, spoken answer: works.
- Idle ambient: CHESHIRE_LED_SCENE (the owner decided: off by default).
- The hub's LedScene directive accepts any registry name (leds.SceneByName).

Lessons of the rollout (manual restarts vs OTA):
- **Do not kill processes by hand**: the OTA updater of a running cheshired restores the bundle
  over a hand-replaced binary; only publishing a new version works.
- audiod restart races: two instances → snd_pcm_open dmicarray EBUSY → death → the launcher
  brings it up again (documented behaviour). A hub TTS reply arriving at such a moment is lost.
- `pidof cheshire-audiod` does not find the process (it is started through ld-linux): kill it by
  ps.
- The start wrappers on the speaker now write logs: cheshired.log and audiod.log (a 2>> patch in
  start-cheshired / start-audiod, not in git, device-local).

LED polish (next session): "went dark between activation and the answer": the Thinking state
should be set locally on Wake (not wait for the hub), Speaking when audiod starts playing TTS.

## Mini voice after the LED rollout: audio status (2026-10-26, 13:00)

Going through the complaints "does not hear / waits longer / empty sample" with the logs of both
sides:

1. **The loop works** (marker «Алиса, расскажи анекдот…» → STT correct, the agent answered).
   After a cold start and settling, recognition is confirmed.
2. **"Empty sample"** = long turns (57–67 KB ogg) transcribing the background sound of a Mac
   nearby («Продолжение следует…», «Субтитры сделал DimaTorzok»): the VAD does not close the turn
   while the Mac makes sound; the user has known this glitch for a long time. Direction for a
   fix: a hard limit on turn length + a less eager end-of-speech under background noise.
3. *(Solved 2026-11-06: the flicker and `reset all modules` were caused by capture overruns, see
   docs/mini-port.md, "Lossless capture".)*
   **Capture flickering GOOD/BAD** (×10 in microphone RMS, echo channels 4-5 alive/DC-saturated):
   the Amlogic kernel: the loopback module without a valid source periodically does "invalid
   toddr src → reset all modules" and restarts the PDM. Keeping playback open (a 120 s silence
   player) does NOT help: same states. The mixer (amixer contents) does not change. The BAD state
   does NOT get in the way of recognition (the turn at 11:54:43 went through in BAD). Left as a
   known quirk; the fix, if ever: re-entering the PDM on degradation in audiod.
4. **Answer latency** is mostly an artifact of the restart races (EBUSY audiod lost TTS replies)
   + the 30-second quantisation of the ingress session.
5. Lesson: **do not restart audiod by hand while capture is live**: an EBUSY cascade and lost
   replies; the only cure is a cold start or OTA.

Tool on the speaker: /data/cheshire/silence (a silence player through dlopen-libasound, for
loopback experiments).

## Mini voice: hunting the "empty sample", end of the night (2026-10-26, 03:30)

**Symptom**: the Mini's turns reach STT as "silence" (~60% of turns), while the spotter fires.
**Diagnosis**: the PDM capture flickers GOOD/BAD (the microphones are ×10 quieter in BAD); for STT
the BAD state is silence, for the spotter it is enough.

**The flicker, studied** (the `capture: s32 channels` log in audiod.log):
- GOOD: microphones ac_rms ~8e7, echo channels 4-5 = a constant pattern 4.79e8 (the loop is
  alive); BAD: ~8e6 and 0/DC saturation.
- The Amlogic kernel: the loopback module with source PDMIN ('Loopback datain source' numid=8=4:
  STOCK, the spotter needs it: the mixed feed is the microphone loop) spams "invalid toddr src →
  reset all modules" and restarts the PDM.
- The mixer (amixer contents) does NOT change between GOOD/BAD: the state is purely internal to
  the kernel.

**Tried**:
- 'pdm pwr thr low' numid=5: 90112 → 0 (turn off PDM power saving): with source TDMIN_A the churn
  almost vanished (1 event/3 min), capture 9×GOOD in a row, BUT datain≠PDMIN breaks the spotter
  (wake does not fire: the "mixed" feed without the microphone loop is empty).
- Back to PDMIN (stock): the flicker returns (~40% GOOD), wake works.
- 'Loopback tmdin lb source' (numid=9: TDMIN_B→TDMIN_A): no effect.
- Keeping playback open (a silence player through dlopen): does not help.

**Current state of the speaker** (stock config, only thr low=0 left): for cset during
experiments, amixer = /system/workdir/bin/amixer,
LD_LIBRARY_PATH=/system/vendor/quasar/libs (NOT /data/cheshire/lib: our glibc shim breaks the
system binaries!).

**Next session** (candidates):
1. Find a valid loop route: why PDMIN = invalid toddr; perhaps a kernel patch/another tdm graph
   where the loop is legal and stable.
2. A workaround in audiod: on wake check the capture level (the GOOD/BAD metric is already
   computed in diagnostics); if BAD, a short PCM re-entry (close/open the capture, ~100 ms) until
   GOOD; the turn starts from the preroll.
3. A spotter without mixed: try a feed from the pm channels only (the umhqdes model is
   2-channel; mixed may not be required) → then the loop source can be changed freely, as in the
   successful experiment.

## Mini voice: FULL CYCLE CONFIRMED (2026-10-26, 16:05)

With turn attribution (hub 20261026-37, device in the STT log) it was finally checked on a live
speaker with the TV on:
- wake ✓ (13:05:37) → frames to the hub ✓ (24.8 KB, the turn ran to the 12 s ceiling because of
  the TV noise, the VAD does not close) → STT ✓ (real speech, distorted by the TV noise) →
  agent ✓ → TTS ✓ → **the speaker spoke the answer** ✓.

Result: the pipeline is whole from wake to the speaker. The remaining problems are quality:
1. The transcript gets distorted under loud background (TV): SNR.
2. The turn runs to the 12 s ceiling: the VAD does not close under continuous background.
3. The capture flicker (GOOD/BAD) persists: in BAD, STT gets silence/garbage.
   Refined hypothesis: "GOOD" levels of 8e7 on the microphone channels can be either real sound
   or the square pattern of the loop (a grab with audiod dead showed the pattern: AC 8138 at 0.2%
   zero crossings, not sound). With audiod alive 8e7 = real sound (checked with this turn). A grab
   with audiod dead is NOT representative.

Tools: /data/cheshire/grab (a dmicarray snapshot → WAV 16k mono; apply a DC block when analysing),
your own whisper (speaches) (POST /v1/audio/transcriptions,
model=deepdml/faster-whisper-large-v3-turbo-ct2).
