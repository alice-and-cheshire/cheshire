// phrases.go — fixed phrases: what the hub says without the model («Слушаю.», «Время вышло.»,
// «Будильник отложен на пять минут.»). Their synthesis sits in the hub's speech cache
// (internal/hub/speechout): when synthesis is down, the phrase plays from there in the same voice.
package hub

import (
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// Fixed phrases. Code says them only through these constants: the text is the cache key.
const (
	phraseListening    = "Слушаю."
	phraseNotHeard     = "Не расслышала."
	phraseSTTDown      = "Не могу разобрать речь: распознавание недоступно."
	phraseAgentDown    = "Что-то сбоит в моей голове, повторите."
	phraseNothingToSay = "Я не нашлась что сказать."
	phraseTimeUp       = "Время вышло."
	phraseTimerDone    = "Таймер закончился."
	phraseAlarm        = "Будильник! Время вставать."
	phraseReminder     = "Напоминание."
	phraseNotify       = "Уведомление."
	phraseSnoozed      = "Будильник отложен."
	phraseDNDOn        = "Режим «не беспокоить» включён."
	phraseDNDOff       = "Режим «не беспокоить» выключен."
	phraseVoiceUnknown = "Не узнаю ваш голос."
	phraseVoiceNoPrint = "Эта колонка пока не различает голоса."
	// phraseVoiceShort — the station computes a fingerprint, but this phrase has too little voice.
	phraseVoiceShort = "Не расслышала голос. Скажите фразу подлиннее."
	phraseVoiceMore  = "Скажите ещё какую-нибудь фразу."
	// phraseVoiceRewriteUI — someone else's (or an unrecognised) voice does not rewrite a profile by voice.
	phraseVoiceRewriteUI = "Записать его заново можно на странице «Люди» хаба."
	// phraseVoiceChildForget — a child profile cannot be forgotten by voice.
	phraseVoiceChildForget = "Детский голос может удалить только взрослый — на странице «Люди» хаба."
)

// snoozeMinutes — the usual snooze lengths: these variants of the phrase are in the cache too.
var snoozeMinutes = []int{5, 9, 10, 15}

// fixedPhrases — everything the cache holds.
func fixedPhrases() []string {
	out := []string{
		phraseListening, phraseNotHeard, phraseSTTDown, phraseAgentDown, phraseNothingToSay,
		phraseTimeUp, phraseTimerDone, phraseAlarm, phraseReminder, phraseNotify, phraseSnoozed,
		phraseDNDOn, phraseDNDOff, phraseVoiceUnknown, phraseVoiceNoPrint, phraseVoiceShort, phraseVoiceMore,
		speechout.SelfTestPhrase, // the recognition self-test sound, for when synthesis is down
	}
	for _, m := range snoozeMinutes {
		out = append(out, snoozedText(m))
	}
	return out
}

// snoozedText — «Будильник отложен на пять минут.»
func snoozedText(minutes int) string {
	return "Будильник отложен на " + rutext.Minutes(minutes) + "."
}
