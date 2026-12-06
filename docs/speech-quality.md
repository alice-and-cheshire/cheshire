# Speech quality: what gets synthesised and what gets recognised

Measured 2026-11-29: a round trip through `tools/speech-eval` and 18 live recordings from the
speakers. The numbers below are reproduced with one command (you need your own TTS and whisper,
plus ffmpeg):

```bash
export TTS=wss://tts.example.lan/v1/audio/speech/stream STT=https://whisper.example.lan/v1
go run ./tools/speech-eval -tts $TTS -stt $STT -kinds say -variants hub,noprompt          # synthesis (TTS → whisper)
go run ./tools/speech-eval -tts $TTS -stt $STT -kinds cmd -noise 0.04 -variants hub,client  # commands in noise
go run ./tools/speech-eval -tts $TTS -stt $STT -real <directory: <id>.ogg from /debug/?id=N and refs.txt> -variants hub,client
```

Synthesis is cached by text in `/tmp/speech-eval/cache`: a rerun with other STT parameters does
not touch the GPU. The whole measurement is 116 synthesis requests.

## Corpus

[tools/speech-eval/corpus.txt](../tools/speech-eval/corpus.txt), 82 lines:

- **say, 48**: the speaker's replies: numbers, time, dates, units in digits (that is how HA,
  announcements and sometimes the model write them), live model replies, Latin script and
  abbreviations, homographs, markdown, emoji. The input goes through `rutext.Speech` (as in the
  hub); the reference is what a person should hear.
- **cmd, 28**: people's commands: a synthesised voice, degraded like the speaker's microphone
  (pink noise, echo, 16 kHz, Opus 24 kbit/s, half a second of silence at the edges) at three noise
  levels: amplitude 0.02 (≈ SNR 20 dB), 0.04 (≈ 15 dB), 0.07 (≈ 10 dB).
- **noise, 6**: silence and noise without speech: any word is a hallucination.
- **real, 18**: live recordings `/debug/?id=74…92` (16 with speech, 2 not addressed to the
  speaker). References by ear across several decodes («трое шторы» was «открой шторы»). The
  recordings and their references are personal and not in the repository: `-real` takes a
  directory with `<id>.ogg` and `refs.txt` (lines `id | reference`) that you collect yourself.

WER is counted over words after normalisation: case, ё → е, punctuation removed, whisper's digits
turned into words in the nominative («23 ноября» → «двадцать три ноября»). So the round trip does
not see the case of a number, let alone stress: whisper writes letters. Reference variants are
separated by « / » (whisper writes either «Massive Attack» or «массив атак»).

## Result

| What | Before | After |
|---|---|---|
| Synthesis, say corpus (STT as in the hub) | 13.8 % (41/297) | **5.0 %** (15/299) |
| Synthesis, say corpus (STT without prompt) | 15.2 % (45/296) | **5.8 %** (17/295) |
| Commands, SNR 20 dB | 7.3 % (9/123) | **4.9 %** (6/123) |
| Commands, SNR 15 dB | 10.6 % (13/123) | 10.6 % (13/123) |
| Commands, SNR 10 dB | 46.3 % (57/123) | **41.5 %** (51/123) |
| Live recordings | 6.8 % (3/44) | **2.3 %** (1/44) |
| Noise without speech (VAD as in the hub) | 0 words | 0 words |

## Synthesis (TTS)

Qwen3-TTS reads simple numbers by itself («минус 2 градуса», «7:30», «61%», «№3») but breaks on
the rest. The worst cases before and after the fix:

| id | before (what whisper heard) | after |
|---|---|---|
| num-kmh «19 км/ч» | Ветер, один нецать кэм. | Ветер 19 км в час. |
| num-celsius «21 °C» | Спальни 21 Дегро, Цельсия. | В спальне 21 градус. |
| num-plus «+14°» | Днём до плюс четырнадцати дыхания. | Днём до плюс 14 градусов. |
| num-million «3,7» | Население 3 сгем миллиона человек. | Население 3,7 миллиона человек. |
| num-time0 «18:05» | Поезд 18-5. | Поезд 1805. (= «восемнадцать ноль пять») |
| num-euro «3 €» | Билет стоит 3 ора. | Билет стоит 3 евро. |
| lat-bvg «S41 … BVG» | Ближайший пояс из Шторик-1 … БВГ. | Ближайший поезд С-40 один … Би-Ви-Джи. |
| lat-acdc «AC/DC» | Сейчас играет оси DC | Сейчас играет ACDC |
| md-bold «💡» | Готово, свет включен, то... | Готово, свет включен. |
| md-abbr «т.е.» | Т, е, час пешком. | то есть час пешком. |
| md-etc «т.д.» | сыр и те. | сыр и так далее. |
| llm-berlin, 196 characters | …музейным островом. (the ending «и Берлинской стеной» was not spoken) | …музейным островом и берлинской стеной. |

The fixes, all in `internal/speech` (after step 2 of the architecture plan they are in
`internal/rutext`):

- **`Normalize`** ([normalize.go](../internal/rutext/normalize.go)), called from `Speech` for
  each line of a reply and from `SpellNumbers` (HA local intents, jokes): time «18:05» →
  «восемнадцать ноль пять»; signs «-5», «+14»; units after a number with agreement (°C, °, %,
  км/ч, м/с, км, кг, ГГц, €, $, ₽ …: «один процент / три процента / пять процентов»); gender by
  the next word («одна минута», «две лампы», «одно окно»); genitive after до/от/с/около/без…
  («до пяти градусов», «от минус одного»); fractions «2,5» → «две целых пять десятых»; ordinals
  «3-м» → «третьем», dates «23 ноября» (after «сегодня», «на», «в» it is «двадцать третье»,
  otherwise «двадцать третьего», after «к» «двадцать третьему»), «23.11.2026», years «в 2026
  году», «2026 г.»; ranges «20–22»; leading zeros and long numbers digit by digit; versions
  «3.11.4» with «точка»; «S41» → «эс сорок один», upper-case abbreviations of 2–4 letters by the
  English letter names separated by spaces («би ви джи»; with hyphens the synthesis paused on
  each), «HA» → «Home Assistant», «OK» → «окей»; emoji removed (a full stop between phrases);
  «т.е.», «т.д.», «т.п.», «т.к.», «и др.», «напр.»; «&», «№», «≈». Latin words (Massive Attack,
  YouTube, deadline) are not transliterated: the synthesis reads them passably, and
  transliteration gets them wrong more often. Tests: normalize_test.go.
- **A long reply phrase by phrase** (`TTSSession.Speak`, `Utterances`): text longer than 120
  characters goes in several flushes of whole phrases in the same session. At 196 characters the
  model ended before the text did; phrase by phrase the same sentences are spoken in full, and the
  first sound arrives sooner.
- **Silence before speech** (`TTSSession.speakOne`): Qwen3-TTS starts a phrase with 0.05–0.35 s of
  silence, sometimes a second («Лифт на третьем этаже»: 1.0 s, reproducibly). 100 ms is kept
  (50 ms right away, 50 ms before the first sound so a consonant starts softly).
- `Num2Words` was removed: nothing called it and it produced «В две тысячи двадцать шесть году».

Sound heuristics without listening (`audio flags` in the tool's output): 82–110 ms per letter for
ordinary phrases, no clipping in any of them, peaks wander from −9 to −23 dBFS: phrase loudness
varies and there is no loudness normalisation anywhere (left alone).

Not measured by the round trip and not changed: stress and homographs. tts-ru-prep sets them
(RUAccent, homographs resolved per clause, lower case instead of capitals; see its README);
whisper writes «замок» the same with either stress. Normalize writes numbers as words, so RUAccent
now marks them too (it skipped digits).

## Recognition (STT)

What the hub sends to speaches 0.8.3: `language=ru`, `prompt`, and now explicitly
`vad_filter=true` and `response_format=verbose_json`. `beam_size`, `temperature` (one, no
fallback), `condition_on_previous_text` are not accepted by speaches or passed with faster-whisper's
defaults (beam 5): nothing to change in the deployment.

Parameter measurements:

- **VAD.** speaches has it on by default; the hub relied on that implicitly. Without it, on
  silence and noise whisper with the hub's prompt produces a loop «Алиса, громкость 80.» ×20 or
  «Алиса, включи свет на кухне.» (239 words on 6 clips against 0). The field is now sent
  explicitly.
- **The prompt is needed.** Without it the command WER is 11.4 % / 24.4 % / 58.5 % against
  7.3 / 10.6 / 46.3 %, live recordings 15.9 % against 6.8 %: «Олеся», «Лиса», «Рисогромкость 40».
  `hotwords` instead of a prompt is worse (a style without commas, «Алиса шторы» instead of
  «stop»).
- **The shape of the prompt.** One complex command («Алиса, открой шторы в спальне и включи
  подсветку на кухне. Громкость 70, погода в Праге.») is better on live recordings (0 %), but in
  noise it loses short commands (26 % at 15 dB: «стоп» → «Громкость 70, погода в Праге.»). A list
  of words («Шторы, подсветка, свет, …») loops «ты, ты, ты» in noise. Best is the former list of
  short commands «Алиса, X.» with «стоп», «следующий трек», «открой шторы в спальне», «включи
  подсветку в прихожей» added (`DefaultPrompt`): «трое шторы» → «открой шторы», «Алиса, stop» →
  «Алиса, стоп», «следующий три» → «следующий трек», «в спальню» → «в спальне».
- **Prompt echo** is the main risk of a prompt: on noise and fragments whisper returns a phrase of
  the prompt, and it is an executable command («выключи везде свет» → «Алиса, включи свет на
  кухне.», «какая погода завтра» → «…в Лиссабоне на неделю»). `Transcribe` now re-asks the same
  recording without the prompt when the answer looks like an echo (`echoesPrompt`: a prompt
  phrase of three or more words or with a number, its bait being 70, Прага, Лиссабон;
  `loopsPrompt`: a prompt phrase looped ≥ 3 times, like the live «Алиса, громче.» ×15 from 0.7 s).
  If the two transcripts share a meaningful word the first stays, otherwise the second. On 76 live
  turns over three days the re-ask would not have been needed once: it costs no extra time.
- **Loops** (`FilterSegments`, by a segment's `compression_ratio > 2.4`): a repeated phrase becomes
  one phrase, a word going round and round drops the segment. `no_speech_prob` was 0.00 in every
  measurement: useless as a signal.

### Live recordings

| id | before (hub) | after | reference |
|---|---|---|---|
| 81 | Алиса, трое шторы. | Алиса, трое шторы. | Алиса, открой шторы. |
| 82 | Алиса, трое шторы. | Алиса, открой шторы. | Алиса, открой шторы. |
| 86 | Алиса, stop. | Алиса, стоп. | Алиса, стоп. |
| 79 | Продолжение следует. | Продолжение следует. | (no speech; the hub drops it) |

The other 14 match the reference in both variants. There are few recordings: the new
`/ui/api/turns` keeps turns in memory and is empty after a deploy.

## For the hub (`internal/hub`)

The hub needs no changes: `speakTTS` already calls `speech.Speech` and the local intents call
`speech.SpellNumbers`, both of which are now `Normalize`. The hub's hallucination filter
(`hallucinationRe`) and repeat collapsing (`collapseRepeats`) stay useful: they catch what comes
from the second, unprompted transcript («Продолжение следует»).
