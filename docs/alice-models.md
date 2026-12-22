# Alice models on Midi and Mini 1

This document records exactly the code that is wired in and the live probe of 2026-11-22. A
weights file being present, a successful create/free and a working feature are three different
states.

## Inventory and loaders

`internal/audio/models` recursively finds `.nnet`, `.nb` and `.tflite` in the rootfs and in
`/data/quasar/data`. The format is detected by magic, not by extension:
`vqe_models/noise_reducer/model_call.nnet` is actually TFLite. The dynamic UUID directories are
classified by the stock `spotter.json`; a verifier `.nb` belongs to its parent activation bundle
and is not run on its own.

Two runtime backends, both only through `dlopen`, no blobs in git:

- `internal/audio/yevil`: Kaldi and VPMN/NPU through `libyandex_evil.so`;
- `internal/audio/tflite`: FlatBuffer and weights through `libtflite.so`. `ReadModel` does a
  safe load/close; `NewModel` also creates an interpreter and allocates tensors, only for models
  with a compatible resolver.

`cmd/alice-models -load` creates and frees each spotter bundle in turn and loads each TFLite
model. It changes nothing in the working audio path.

### Live result

| Platform | Weight files | Spotter create/free | TFLite load/close | Result |
|---|---:|---:|---:|---|
| Midi, `cucumber` | 25 | 7 bundles | 17 | failures=0 |
| Mini 1, `yandexmini` | 11 | 7 bundles | 4 | failures=0 |

On the Midi these are wake `alisa` (Kaldi+NPU verifier), `yandex`, `yasmina`, command, VAD,
intonation (NPU), intonation-interruption, counteractivation, noise reducer, ultrasound, ECAPA
body/head, age/gender, the full dynamic RNN-T and five rootfs RNN-T placeholders. On the Mini:
static and dynamic wake/command/VAD, ECAPA and age/gender.

## Wired-in features

- **Dynamic model choice:** `cheshire-audiod` reads `spotter.json` and prefers the downloaded
  `activation/alisa`, `command` and `vad` over the stock ones. The Mini settings no longer need a
  UUID.
- **TFLite command spotter:** the `spotterRecognizer` package from the official Mini OTA `.46`
  (model SHA256 `c26c773c…788`) was created successfully through the NPU/resolver of the current
  `libyandex_evil`. On a PCM of «дальше» it returned the correct `phrase_id=1`. The directory can
  be chosen with `CHESHIRE_STOPWORD_DIR`; by default it does not replace the current model,
  because the `no-likes` version does not recognise like/dislike.
- **Neural VAD:** on when the model is present, `CHESHIRE_VAD_MODEL=0` turns it off. The model
  gets the same AEC channel as STT, only during a turn and not during the speaker's own TTS.
  `speech_finished` closes the turn only once the RMS path has already heard a command after the
  wake tail; a lone «Алиса» stays open. Any model error leaves the old RMS VAD in place.
- **Mic health:** `YandexVqeC_GetMicHealthConfidences`; the values are copied into Go and logged
  only when they change, like the omni-microphone switch in the stock `YandexVQECEngine` from
  `smart_devices`.
- **DoA:** `YandexVqeC_GetDoa`; the direction goes into the existing
  `WakeDetected.direction_deg`.
- **Extra wake words:** `yandex` and `yasmina` open a turn with the right `wake_word`, but are
  **off by default** (`CHESHIRE_EXTRA_WAKE=1` turns them on): they have only the first stage,
  without the NPU verifier of «Алиса», and «Ясмина» fired on ordinary conversation (Midi, 22 false
  turns in 4 days, 2026-11-25…28). Besides, the hub drops a spotter turn whose text has no
  address (`false_wake`), unless the agent has just asked something: a wake while its question
  plays or its follow-up window is open is the reply when the station heard speech and the text
  has at least two words (issue #6, `wakeConfirmed`).
- **Intonation:** the NPU model can end a turn after `commandHeard`, and
  `intonationInterruption` interrupts TTS/MEDIA. `CHESHIRE_INTONATION=0` turns off both paths.
  The VQE channels are not read twice per period.
- **Contextual commands:** `general`, `music`, `video`, `navi`, `stop` from `arc/wake_words`.
  When the files are present the choice is on: TTS → stop, MEDIA → music, idle → general;
  `CHESHIRE_CONTEXT_COMMANDS=0` turns the choice off, and `CHESHIRE_COMMAND_CONTEXT=video|navi`
  picks one explicitly. Phonemic `phrase_id`s are turned into words by the `words.txt` map in the
  model directory (`/data/cheshire/models/<context>/words.txt`); without it the context is not
  wired in (`ABSENT`, "words.txt missing"). The modern command model stays the fallback; nothing
  runs twice.

  Everyone writes the map themselves from the `flags.txt` of their own model: `phrase_id` is the
  number of the phrase sequence in `flags.txt`, in order, starting at one. Each sequence gets a
  line `word number`, as in the `words.txt` of the command model; one word can stand under several
  numbers (a model may have several pronunciation variants):

  ```text
  включи 1
  дальше 2
  дальше 3
  ```

  The words are those the audiod router understands (`voiceRoutes` in `cmd/cheshire-audiod`):
  «стоп», «хватит», «дальше», «громче», «тише» and so on. Which word sits under which number is
  checked on the speaker: `alice-models -root /data/cheshire/models -load -pcm <recording>` prints
  the `phrase_id` that fired.

- **Voiceprint (ECAPA, `voiceprint`/`voice-profile`):** on by default on both speakers
  (`CHESHIRE_VOICEPRINT=0` turns it off), details below.
- **Gender and age (`speaker-traits`/`voice-profile`):** the stock classifiers on the voiceprint,
  `SpeechEnded.traits`; on wherever the voiceprint is (`CHESHIRE_SPEAKER_TRAITS=0`).
- **Counteractivation (`counteractivation`):** the `client_fallback` score of a confirmed
  «Алиса» in `WakeDetected.ca_score`; the hub uses it to pick which speaker answers
  (`CHESHIRE_CA_SCORE=0`).
- **Own-sound guard (`self-wake-guard`/`counteractivation`):** «Алиса» from the speaker's own
  driver over music does not open a turn (`CHESHIRE_SELF_WAKE_GUARD=0`).
- **VQE neural noise reducer (`noise-reducer`):** Midi; the turn audio sent up is a blend with
  GTCRN (`CHESHIRE_NR=off|blend|wet`, default `blend`); the Mini has no model.
- **Ultrasound telemetry (`ultrasound`):** Midi, a passive meter of the bands above 18 kHz
  (`CHESHIRE_ULTRASOUND_TELEMETRY=0`); the neural post-classifier is not wired in.

The signatures of mic health/DoA/active zone were recovered from the ARM code and checked on the
device: in silence the Midi returned health `[1 1 1 1]`, DoA `0`, zone `0`.

### Flags and defaults

| Env | Midi | Mini 1 | `Ready.models` (name/family) | `AudioStats` counters |
|---|---|---|---|---|
| `CHESHIRE_VOICEPRINT`, `_DIR`, `_TIMEOUT_MS`, `_MAX_MS` | 1 | 1 | `voiceprint`/`voice-profile` | `voiceprints`, `voiceprint_failures`, `voiceprint_last_ms` |
| `CHESHIRE_SPEAKER_TRAITS`, `_DIR` | 1 | 1 | `speaker-traits`/`voice-profile` | `speaker_traits`, `speaker_traits_failures` |
| `CHESHIRE_CA_SCORE` | 1 | 1 | `counteractivation`/`counteractivation` | `ca_scores`, `ca_failures`, `ca_last_score` |
| `CHESHIRE_SELF_WAKE_GUARD`, `_LOOPBACK` | 1, loopback 1 | 1, loopback 0 | `self-wake-guard`/`counteractivation` | `wake_rejections{self_playback}` |
| `CHESHIRE_NR` | `blend` | ignored (`off`) | `noise-reducer`/`noise-reducer` | `nr_turns`, `nr_failures`, `nr_tick_ms` |
| `CHESHIRE_ULTRASOUND_TELEMETRY` | 1 | 0 (48 kHz capture) | `ultrasound`/`ultrasound` | `ultrasound_band_db`, `ultrasound_peak_hz`, `ultrasound_tone_windows` |

The same counters are in the `audio: window` line of the audiod log (`vp`, `traits`, `ca`,
`self_wake_rejected`, `near`, `wake_media`, `nr_*`, `us_*`). No model error brings the engine down: the status
`FAILED`/`ABSENT` goes into `Ready`, and the turn goes on without that feature.

### Voiceprint

The ECAPA head is attentive statistics pooling with input `[1,-1,128]`: it is given the whole
sequence of body frames of the utterance (`ResizeInput(0,[1,T,128])`); the streaming window is
300 frames. Until 2026-11-29 it was given one averaged frame: the standard deviation in the
pooling was zero, the cosine between different people was ~0.94, and the gender classifiers called
everyone a woman. With the sequence: 0.48 on average between VoxForge speakers (but pairs of men
up to 0.75), identical TTS phrases of the same voice ~0.97+. **All voiceprints changed: profiles
on the hub recorded before must be recorded again** (old ones will not match new ones; this is
safe, the voice simply becomes "unknown").

The voiceprint version goes into `SpeechEnded.voiceprint_model` (`ecapa-tdnn-seq-1`; empty means
firmware before 2026-11-29): the hub compares and averages a voiceprint only with profiles of the
same version.

It is computed after the end of the turn on its own thread, in parallel with RNNT, timeout
1500 ms, over the first 4 s of speech (`CHESHIRE_VOICEPRINT_MAX_MS`; SpeechEnded waits for the
voiceprint, and the ECAPA time grows with length: with the window a turn waits no more than ~0.3 s
on the Mini and ~0.17 s on the Midi). Speech shorter than a second and speech where more than 1%
of the samples hit full scale (the speech channel is AEC ×5; clipped sound shifts the voiceprint by
0.03-0.07, more than the hub's 0.05 margin) get no voiceprint. libtflite is opened once per process
from the libyandex_evil directory (on the Mini it is only in `/data/cheshire/lib`), then by the
stock search. Measurements (a probe through the same packages):

| | Midi | Mini 1 |
|---|---|---|
| loading ECAPA + classifiers | 11 ms | 22 ms |
| process RSS after loading / after 15 utterances | 8.9 / 14.8 MB | 5.3 / 12.5 MB |
| utterance 1.75 s / 7 s / 9.2 s | 67 / 290 / 397 ms | 110 / 525 / 714 ms |
| age+gender pair | 0.12-0.22 ms | 0.19-0.41 ms |

The head is re-planned (`ResizeInput` + `AllocateTensors`) for each new utterance length, but
memory plateaus: 400 utterances of random length 1-12 s on a Mini 1, RSS 12.3-12.9 MB from the
tenth to the last (`ecapa-check -soak 400`, 2026-11-29). The Mini's MemAvailable during the probe
was 131-145 MB. The Mini's and the Midi's voiceprints of the same PCM are byte-for-byte equal: the
profiles are shared by both models.

### Gender and age

`internal/audio/biotraits`: `tflite-linear-age-classifier` and `-gender-classifier` from
`bio_lingware` (resolver `clf`); the input is the voiceprint scaled to norm sqrt(512), the output a
sigmoid. Thresholds and versions are read from the `config.json` next to each model on the
speaker: gender `score > threshold` is a woman, age `score > threshold` is a child,
`< confidence_threshold` is confidently an adult. There is no "elderly" class. Checked: 13 of 13
Russian VoxForge voices got the right gender, synthetic "child" voices (pitch ×1.25-1.4, Junior,
Kathy) came out as children, but **a real child was not tested**. The scores go only into
`SpeechEnded.traits` (audiod does not log them); the hub counts
`hub.speaker.traits{station,child,female}`. Use them as a soft hint for an unknown voice.

### Counteractivation and the own-sound guard

The «Алиса» MultiConf is created with `use=1`, and the library itself computes `client_fallback`
on each confirmed word: fbank features of the activation window plus a correction for the speaker
type from the preset (cucumber +0.871, yandexmini 0). audiod reads
`spotter_get_local_counteractivation_score` right after the confirmation (0.2-0.4 ms): a TTS
«Алиса» gives 10.50 on the Midi and 9.70 on the Mini; quieter and farther gives less. The hub
picks the answering speaker by it if every speaker in the contest sent a score, otherwise by level.
husky (tflite, Midi only) is not wired in: the Mini does not have it. The command model no longer
asks for counteractivation: its single-channel feed has nothing to compute.

The score does not see the speaker's own sound (the reference is not part of the features). For
that there is a second spotter of the same «Алиса» with `use=0`, which, while music plays (not
TTS: wake is not fed at all during TTS), gets the VQE reference with the same number of channels as
the microphone feed: `loopback 1` on the Midi (ch5; `loopback 0` = ch4 is ultrasound and silent
under music, docs/hardware.md) and `loopback 0` on the Mini (ch6), `CHESHIRE_SELF_WAKE_LOOPBACK`.
If it confirms a word (the Midi's first stage does not count: the NPU filters it out, and on a song
it fires on syllables) within 400 ms before the microphone one or up to 250 ms after, the turn does
not open, `wake_rejections{self_playback}`. So a word under music waits 250 ms (the 1.5 s preroll
survives that); without music there is no delay. The guard costs +5.2 MB RSS on the Midi and
+4.4 MB on the Mini, ~2 ms of feeding per second of sound; on a clean phrase it confirms the word on
both speakers. Without a reference channel the guard switches off with one log line.

### Wake word under music: what changes and what leaves a trace

Checked in the code for issue #10 («under music it does not hear "Алиса"», and the logs held nothing):

- **The threshold does not change during media.** Neither audiod nor the library API has a knob for
  it: the thresholds live in the model directory (`activation/alisa`), `spotter_*` takes none, and
  `AudioConfig.wake_sensitivity` is in the proto but audiod ignores it. The spotter gets the same
  stock feed under music as in silence (ProcessedMic 1/0, 1/3 and Mixed 2/0: processed microphones,
  not the AEC speech channel), so whatever music AEC leaves in it reaches the spotter, as on the
  stock firmware. Counter-activation does not gate the wake at all: the hub only picks the answering
  speaker by it, and the stock "what is playing" features are not passed to it.
- **Nothing is ducked before the wake word.** Music is ducked only once a turn is open
  (`SetListening`, ×0.1) or under our own TTS or a ring (×0.3). «Алиса» itself competes with the
  track at full volume.
- **The own-sound guard is fed during music**: a confirmed word waits 250 ms for it and is dropped if
  the guard heard «Алиса» in the reference within 400 ms before it. Before #10 that drop was an INFO
  line in audiod's own log on the speaker and never reached the hub.

So under music a word either never reaches a stage of the spotter (no trace is possible: the
library exposes no per-frame score, only events), stops at a stage, or is taken for the loudspeaker
by the guard. The last two are now traced (`wake_miss.go`): while MEDIA or a ring plays (not our
TTS), `EVENT_SUBHIT` / `EVENT_1ST_STAGE_HIT` / `EVENT_REJECTION_2ND_STAGE` without a confirmation
within 1 s is a near miss, the furthest stage standing in for the missing score. Both kinds go to
cheshired as `WakeMiss`, at most one per 5 s (`suppressed` counts the rest), with the reference
level `spk_rms`, `mic_rms`, `aec0`, the VQE outputs of the spotter feed, the noise floor and the
volume; cheshired logs it at WARN (`audiod: wake attempt under own playback opened no turn`), so it
is in the hub's station log and in complaint reports. The `audio: window` line counts every
near miss (`near`) and every confirmed word under music (`wake_media`, including those the guard
then drops, `self_wake_rejected`). A complaint with `near` growing and no turns means the spotter
almost heard it; `wake_media` without turns means the guard; neither means the word never got
through the music to the first stage.

### VQE neural noise reducer

The GTCRN "model_echo_xmb" lives inside the Midi's VQE; stock turns it on only during a call.
audiod turns call mode on (`YandexVqeC_SetCommunicationMode(1)`) for the duration of a turn, at
the start of a tick between `Process` calls, and off afterwards. Call mode does not change channels
1/2/4/6, so the spotters, VAD, command model, preroll, voiceprint and RNNT hear the same as before;
only the turn's Opus changes: `blend` is half the AEC channel (delayed by 256 samples) and half
channel 9 (the noise reducer output, scaled to the AEC level on speech), `wet` is the noise reducer
only. `SpeechEnded.speech_enhancement` tells the hub which turns were processed this way. Cost
through our code: turning on 5.4 ms (the model is re-read), off 1.4 ms, +3.9 ms per 32 ms chunk of
a turn with a live tick of ~19.5 ms. If the average tick with the noise reducer over a window is
above 90% of the period, if capture loses data, if switching modes fails or channel 9 is unusable,
the noise reducer stays off until restart. The Mini has no model and its preset has it as DUMMY:
the flag is ignored.

On synthetic data the blend was best or on par in 4 of 5 conditions, but the noise reducer does
not touch TV speech: with competing speech the blend recognised the TV instead of the person. The
default mode still has to be checked by comparing recognition on the hub (`speech_enhancement` in
the turn line).

### Ultrasound

`ultrasound_postclassifier_v1.tflite` is not wired in: it is the last stage of an active Doppler
sonar (a pilot tone from the speaker, the echo in the microphones); stock never calls it, there is
no detector config, and the features come from a hard-coded projection. Instead there is a passive
meter, `internal/audio/ultrasound`, on the Midi's raw 96 kHz capture: every ~100 ms an FFT of 2048
per microphone, the energy of 18-23/23-30/30-45 kHz relative to 2-8 kHz and the most prominent tone
above 18 kHz (15+ dB over its neighbours). The audio thread only copies the chunk into one of two
buffers and never waits; 1.9 ms per window on an A55 (~2% of a core). For each wake word there is
a trace line `ultrasound before wake` with the last 2 s. Nothing is emitted.

### VAD: the checked event layout

A PCM probe with a synthesised Russian phrase and a second of silence:

| `phrase_id` | Event |
|---:|---|
| 2 | `speech_started` |
| 1 | `speech_finished` |

Both arrive as `EVENT_CONFIRMATION_1ST_STAGE`. The ID is one more than the index in `words.txt`.
Feeding PCM: `alice-models -load -kind vad -pcm /data/cheshire/alisa.pcm`.

## What is not a feature yet

- The extra wake words and intonation need further behavioural/A-B testing on the owner's real
  recordings; the code path is already wired in.
- The generic TFLite interpreter is wired through the custom resolver inside `libtflite.so`
  itself; the Yandex daemons are not needed. Supported tags: `FULL`, `next`, `clf`,
  `SPOTTER_ACTIVATION`, `COUNTERACTIVATION`, `VQE_GTCRN`, `VQE_UD` and custom ops.
  `alice-models -resolver auto` picks the tag by model type.
- ECAPA runs completely: fbank → body → the whole frame sequence into the head → a normalised
  voiceprint (see "Voiceprint"). `Voiceprints` does only in-memory cosine matching; no biometrics
  are stored permanently on the speaker.
- RNN-T has a diagnostic and an opt-in local ASR; Whisper stays the default. The engine uses the
  factory fbank parameters, 52 input frames → 10 outputs, 40 new frames and 12 context frames,
  `chunk_pos` from 1, a KV cache and `out_2_joint_proj`. Dictionary tensor IDs start at 4; beam 7
  handles the service IDs separately and adds the EOS score on the last real frame. Go armhf with
  the vendor `libtflite.so` correctly recognised `алиса который сейчас час` and a long VoxForge
  phrase. `CHESHIRE_RNNT=1` puts a local transcript into `SpeechEnded`; the boundary comes from the
  existing VAD, and an error or an empty result falls back to Whisper. RNNT runs once after the end
  of speech, beam 7/top-4 is batched, a short command on the Midi takes about 23 seconds. The flag
  is off by default. `encoder_eou_rnn` and `fbank_eou_rnn` also run, with the alignment of one
  encoder frame → four fbank frames; `rnnt-check -eou` prints their probabilities without changing
  the VAD boundary. The full weights exist only in the Midi's `/data`; the small rootfs files are
  FILL placeholders.
- There is no local stock TTS model on the devices.
- Not checked on live people and rooms (recording the microphones was not allowed): the spread of
  voiceprints between people and the hub's thresholds (0.6/0.05), age on a real child, how often
  loud speech clips on the ×5 channel, the guard firing on a live reference (checked on a clean
  phrase; the live `loopback 1` level of the Midi under music was not measured), the noise
  reducer's gain on real noise and on a TV, the Mini's reference channel, the second Mini (the
  models are the same by hash).

## Running

Midi:

```bash
make alice-models STATION=root@192.0.2.10 ARGS='-load'
```

Mini 1 (a mixed runtime with the newer glibc in `/data/cheshire/lib`):

```bash
make alice-models STATION=root@192.0.2.11 \
  RUNNER='/data/cheshire/lib/ld-linux-armhf.so.3 --library-path /data/cheshire/lib:/system/vendor/quasar/libs' \
  ARGS='-load -yevil-lib /data/cheshire/lib/libyandex_evil.so -tflite-lib /data/cheshire/lib/libtflite.so -multi-preset "Yandex yandexmini"'
```

`-kind activation|command|vad|intonation|asr|...` limits loading to one family. `-pcm` takes raw
signed 16-bit little-endian mono 16 kHz and prints the events of the chosen spotters.
`-interpreter` is a separate experiment with the generic TFLite interpreter; on vendor models
without a resolver it may fail with an error in the library itself, so it is not used in
production.

RNN-T diagnostics on the Midi:

```bash
make rnnt-check STATION=root@192.0.2.10 ARGS='-dir /data/quasar/data/custom_asr_lingware_models/<uuid> -pcm /data/cheshire/known.pcm'
```

`-features file.json` instead of `-pcm` feeds ready `[][]float32` Kaldi frames straight into the
encoder, `-endpoint-frame N` limits processing before EOS for A/B checks of the speech boundary,
`-eou` runs the EOU graphs and prints threshold statistics, `-eou-only` skips decoder/joint for a
quick EOU check, `-debug` prints the top logits of the first joint calls.
These are research tools, not a licence to write the microphone into logs.

## Where the models come from

Models and libraries are taken only from your own speaker (its rootfs and `/data/quasar/data`);
they never go into git or into images. Midi `.46` and `.50` contain byte-for-byte the same
`libyandex_evil.so`/`libtflite.so`.
