package hubtools

// complaint.go — does a complaint say what is wrong? On a bare «Алиса, запиши жалобу» the model
// used to file the request itself («Пользователь просит записать жалобу, суть не уточнил», issues
// #1, #3): an issue with nothing in it. The guard strips the words of the request and the model's
// meta phrases about a missing substance; if too little is left, the tool refuses and tells the
// model to ask, so the person gets «Что записать?» and the follow-up window.

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	// minComplaintWords, minComplaintLetters — what must be left of a complaint after the request
	// words are gone: «не слышишь» (2 words, 9 letters) passes, «плохо» does not.
	minComplaintWords   = 2
	minComplaintLetters = 6
)

// reMetaComplaint — phrases the model writes when it knows nothing: «суть не уточнил», «без
// подробностей», «не сказал, на что». They are removed before counting, so a real complaint that
// happens to contain one («ты не уточнила, какую лампу») still has its other words.
var reMetaComplaint = regexp.MustCompile(
	`суть\s+(жалобы\s+)?(не\s+)?(уточн|указ|назва|сказа|ясн|известн|поясн|объясн)\p{L}*` +
		`|не\s+(уточн|указа|назва|поясни|объясни)\p{L}*` +
		`|без\s+(подробност|детал|уточнени|содержани|конкретик|сути|объяснени)\p{L}*` +
		`|(не\s+сказал\p{L}*|неизвестно|непонятно|неясно)\s*,?\s*(на\s+что|о\s+чем|про\s+что|что\s+именно|в\s+чем)` +
		`|(no|without)\s+(details?|specifics|substance)|did\s+not\s+specify|unspecified`)

// complaintRequestWords — the request to file and its narration, not the complaint itself.
var complaintRequestWords = map[string]bool{
	"алиса": true, "чешир": true, "пожалуйста": true,
	"запиши": true, "запишите": true, "записать": true, "записала": true, "записал": true, "запись": true,
	"жалоба": true, "жалобу": true, "жалобы": true, "жалобой": true, "жалоб": true,
	"пожалуйся": true, "пожаловаться": true, "жалуется": true, "жалуюсь": true, "хочу": true, "хочет": true,
	"просит": true, "прошу": true, "попросил": true, "попросила": true, "просьба": true,
	"пользователь": true, "пользователя": true, "человек": true, "собеседник": true,
	"разработчикам": true, "разработчиков": true, "разработчики": true,
	"сообщи": true, "сообщить": true, "отправь": true, "отправить": true, "передай": true, "передать": true,
	"об": true, "ошибке": true, "ошибку": true, "проблеме": true, "проблему": true,
	"на": true, "еще": true, "одну": true, "новую": true, "есть": true, "суть": true, "жалобе": true,
	"user": true, "asks": true, "wants": true, "to": true, "file": true, "record": true, "a": true,
	"complaint": true, "report": true, "problem": true, "the": true,
}

// complaintHasSubstance reports whether text says what is wrong, not only that something is.
func complaintHasSubstance(text string) bool {
	s := strings.ReplaceAll(strings.ToLower(text), "ё", "е")
	s = reMetaComplaint.ReplaceAllString(s, " ")
	words, letters := 0, 0
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if complaintRequestWords[w] {
			continue
		}
		words++
		letters += len([]rune(w))
	}
	return words >= minComplaintWords && letters >= minComplaintLetters
}
