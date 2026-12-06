package agent

// reply.go is the human's utterance as the model sees it, and the answer as the consumer
// sees it: whether it waits for the conversation to continue.

import (
	"regexp"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// unansweredNote is a note on the utterance after a broken-off turn. Without it the model sees the
// previous question unanswered and answers it together with the new one, or even instead of it: the
// turn was cancelled because the person stopped waiting.
const unansweredNote = "На прошлую реплику ответа не было, и он больше не нужен: отвечай только на эту."

// userMessage is the utterance as the model sees it. The turn's facts live in it, not in the instruction:
// the instruction lives for one turn, the history for the whole conversation. While the weather lived in
// the instruction, the next turn saw an answer about the weather in history without any source. The
// model honestly admitted «Погоду в прошлый раз я назвала без проверки» and fetched the weather again,
// although it had been asked to turn on the light (a live case, 2026-11-06).
func userMessage(req Request, prevUnanswered bool) string {
	var notes []string
	if prevUnanswered {
		notes = append(notes, unansweredNote)
	}
	if req.Context != "" {
		notes = append(notes, req.Context)
	}
	if len(notes) == 0 {
		return req.Text
	}
	return req.Text + "\n\n[Справка колонки, человек этого не говорил: " + strings.Join(notes, " ") + "]"
}

// reInvitesReply: the last sentence invites a reply although it ends with a full stop: «Могу назвать
// их иначе, если скажешь, как их зовёшь.» There is no question here, yet the person will answer, and
// by then the station was no longer listening (November 2026 logs).
var reInvitesReply = regexp.MustCompile(`(?i)(если\s+(хотите|хочешь|нужно|надо|скажете|скажешь|назов[её]те|назов[её]шь|подскажете|подскажешь|уточните|уточнишь)|скажите|назовите|уточните|подскажите)`)

// expectsReply reports that the answer waits for a follow-up: the hub opens a window without the wake word.
func expectsReply(text string) bool {
	text = strings.TrimRight(strings.TrimSpace(text), "»\")")
	if strings.HasSuffix(text, "?") {
		return true
	}
	parts := rutext.SplitSentences(text)
	return len(parts) > 0 && reInvitesReply.MatchString(parts[len(parts)-1])
}

func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
