// done.go is a turn with nothing to say: the action is done and the person sees the result.
// The light came on, the music started: a sentence adds nothing, a short sound plays instead
// (Config.DoneSound, station hub). The model decides: only it knows whether everything went as asked.
package agent

import (
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// doneMarker is the model's answer for "done, nothing to say".
const doneMarker = "[сделано]"

// doneSoundInstruction extends the system prompt when the consumer has such a sound.
const doneSoundInstruction = "\n\nКолонка умеет подтверждать звуком. Если просьба — простое действие, результат " +
	"которого человек и так заметит (включить, выключить или переключить свет и устройства; включить, остановить " +
	"или переключить музыку; громкость), инструмент подтвердил успех и всё вышло ровно как просили, ответь ровно " +
	doneMarker + " и больше ничего: вместо голоса прозвучит короткий звук. Это важнее правил отвечать на простые " +
	"команды коротко и говорить, что сделала. Словами отвечай, если что-то не вышло, вышло не полностью или включилось " +
	"не то, что просили, на вопросы и про таймеры, будильники и напоминания: там результата не видно, и человек должен " +
	"услышать, что ты поняла. Свет «везде», «во всём доме» или в нескольких комнатах — тоже словами, коротко: " +
	"«Выключила свет везде.»; если что-то не переключилось — назови что."

// SpeakField is the key of a tool result that a sound may not replace: the sentence the person must
// hear (home_control after «выключи везде свет», hometools/confirm.go). If the model still answers
// with the marker, the turn speaks this instead of the sound (issue #8: «(звук)» after a command
// that touched the whole house and missed six lamps).
const SpeakField = "speak"

// noteSpeak keeps a tool's must-say sentence for settle.
func (l *callLog) noteSpeak(result map[string]any) {
	if s, _ := result[SpeakField].(string); s != "" {
		l.mu.Lock()
		l.speak = append(l.speak, s)
		l.mu.Unlock()
	}
}

// mustSay is what the turn's tools insist on saying, "" if nothing.
func (l *callLog) mustSay() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.speak, " ")
}

// bareAcks are one-word answers. The model sometimes answers like that out of habit from the conversation
// history, and such an answer after a tool says nothing: the sound replaces it without loss.
var bareAcks = map[string]bool{
	"готово": true, "сделано": true, "сделала": true, "есть": true, "включила": true,
	"выключила": true, "остановила": true, "переключила": true, "поставила": true,
}

// settleDone decides what to say aloud and whether a sound is enough. The marker is never read aloud, even if
// the model wrote it next to words: then the words matter more.
func settleDone(text string, tools []string) (string, bool) {
	rest := strings.TrimSpace(strings.ReplaceAll(text, doneMarker, ""))
	if rest == "" {
		return "", text != ""
	}
	ack := rutext.Fold(strings.Trim(rest, " .!…"))
	if len(tools) > 0 && bareAcks[ack] {
		return "", true
	}
	return rest, false
}
