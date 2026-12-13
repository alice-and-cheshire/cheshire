// transcript.go — cleaning up the recognised text before the agent.
//
// whisper always hears the wake word: wake frames go into the recording (otherwise the start of the
// phrase is lost), and «Алиса, включи свет» matches no template in HA's conversation API. In three
// days of November 2026 logs the local intents did not fire once, and every simple command went
// through the model: 3–9 s instead of tenths.
package hub

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// transcript — the utterance for the agent.
type transcript struct {
	Text string
	// WakeOnly — only the name was said («Алиса.»), then silence.
	WakeOnly bool
	// Stop — the whole utterance boils down to "stop": a command to the speaker, not a question for the model.
	Stop bool
	// HadWake — the utterance started with an address. A turn opened by the spotter without it is a
	// false trigger (wakeConfirmed).
	HadWake bool
}

// wakeRe — an address at the start of the utterance: any of the words the speaker wakes up on
// (WakeDetected.wake_word alisa | yandex | yasmina). It used to know only «Алиса», and «Яндекс,
// сколько времени?» went to the model together with «Яндекс,» and past the fast time route (a live
// test on 2026-11-29). The boundary is explicit: \b in RE2 does not know Cyrillic, and «Алисандр»
// and «Яндексовый» do not count as an address.
// Whisper writes the name in various ways: «Алисса», «Элиса», «Олиса», «Лиса» (the first syllable
// eaten by the preroll), «Алиса» in Latin letters; all of this is an address, otherwise the
// wakeConfirmed check would drop real commands. An interjection may come before the name: «Ой, Алиса».
var wakeRe = regexp.MustCompile(`(?i)^\s*(?:(?:ой|эй|ну|а)[\s,]+)?(?:алисса|алиса|алис|элиса|олиса|алеса|лиса|яндекс|ясмина|ясмин|yandex|yasmina|alisa|alice)(?:[\s,.!?:;…—–-]+|$)`)

// hallucinationRe — what whisper "hears" in noise and silence: credits of Russian videos from its
// training data. This is not a person's utterance: the speaker answered «Субтитры создавал
// DimaTorzok» and «Продолжение следует.» for real (Midi, 2026-11-28).
var hallucinationRe = regexp.MustCompile(`(?i)^\s*(?:субтитры (?:создавал|сделал|подготовил)|редактор субтитров|корректор|продолжение следует|спасибо за (?:просмотр|внимание)|подписывайтесь на (?:канал|наш канал)|ставьте лайки|до новых встреч)[^\n]*$|^\s*[(\[]?(?:динамичная музыка|спокойная музыка|музыка|аплодисменты|смех)[)\]]?[.!…]*\s*$`)

// repeatsToCollapse — from how many identical phrases in a row it is not speech but a decoder loop.
// Whisper loops on the prompt: «Алиса, громкость 80.» six times in a row from 5772 bytes of
// recording (a live case on 2026-11-02).
const repeatsToCollapse = 3

func cleanTranscript(raw string) transcript {
	text := rutext.CollapseRepeats(strings.TrimSpace(raw), repeatsToCollapse)
	hadWake := false
	for {
		rest := wakeRe.ReplaceAllString(text, "")
		if rest == text {
			break
		}
		hadWake = true
		text = rest
	}
	text = strings.TrimSpace(text)
	if !hasLetterOrDigit(text) || hallucinationRe.MatchString(text) {
		text = ""
	}
	return transcript{Text: text, WakeOnly: hadWake && text == "", Stop: isStopPhrase(text), HadWake: hadWake}
}

// stopWords — what people stop the speaker with. «Отмена» is not here: it can be about a timer
// that was just set; HA's local intents and the model handle it.
var stopWords = wordSet("стоп", "стой", "хватит", "довольно", "замолчи", "замолчите", "замолкни",
	"помолчи", "молчи", "заткнись", "перестань", "прекрати", "отбой", "отставить")

// stopFillers do not change the meaning of the command: «ну хватит», «всё, стоп», «стоп, спасибо».
// The wake words are here because wakeRe does not strip an address in the middle of the utterance: «Стоп. Алиса, стоп.»
var stopFillers = wordSet(append(rutext.WakeWords(), "ну", "да", "нет", "все", "уже", "же", "пожалуйста", "спасибо")...)

// isStopPhrase — the utterance consists entirely of stop words. An extra word makes it a request for
// the model: «стоп-кран», «стоп, а какая погода завтра?», «останови музыку».
func isStopPhrase(text string) bool {
	found := false
	for _, w := range rutext.Words(text) {
		switch {
		case stopWords[w]:
			found = true
		case !stopFillers[w]:
			return false
		}
	}
	return found
}

func wordSet(words ...string) map[string]bool {
	set := make(map[string]bool, len(words))
	for _, w := range words {
		set[w] = true
	}
	return set
}

func hasLetterOrDigit(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}

// wakeConfirmed — whether the text confirms a turn opened by the spotter. The speaker wakes the hub
// on the model's first stage, and «Яндекс» and «Ясмина» have no second stage (the NPU verifier) at
// all: «Ясмина» fired on ordinary conversation 10 times an evening, and the speaker answered «Я
// знаю, просто…» (Midi, 2026-11-28). Stock does the same with a server-side spotter check: the
// preroll holds the name itself and whisper hears it, so a turn without an address at the start is
// a false trigger. Turns without the wake word (follow-up, button, hub) are not checked: there
// should be no name there. Nor is a wake while the agent waited for a reply, if the text is a
// plausible one: the station was listening for it anyway, and the spotter fired on the reply
// itself (issue #6: «Что записать?» → «Когда ты говоришь временно, дисплей…» → false_wake).
func wakeConfirmed(in turnInput, heard transcript) bool {
	switch {
	case in.start != startWake || heard.HadWake || heard.Text == "":
		return true
	case in.inFollowup:
		// A plausible reply: the station heard speech (its VAD, not a NO_SPEECH close) and the
		// text, already cleaned of whisper's noise hallucinations, has words enough for one.
		return !in.noSpeech && len(rutext.Words(heard.Text)) >= minReplyWords
	}
	return false
}

// minReplyWords — a reply to the agent's question taken without the name has at least this many
// words: a lone word from the TV in the window is more likely noise than an answer.
const minReplyWords = 2
