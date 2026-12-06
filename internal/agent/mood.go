// mood.go is the answer's colour on the ring. Only the model knows the mood, so it starts the answer with a marker.
// A marker, not a tool: a tool would add a second request to every answer and a second of silence.
//
// The code keeps the promises: the marker is never spoken wherever the model puts it; a joke glows as
// a joke even if the marker was forgotten.
package agent

import (
	"regexp"
	"slices"
	"strings"
)

// anekdotToolName is the tool of the external mcp-anekdot server (docs/mcp.md): the station reads its
// joke in full, the ring "jokes", and nothing is expected after it. With a tool prefix
// (the server's tool_prefix) the name differs and these allowances are off.
const anekdotToolName = "anekdot"

// moods maps model markers to ring scenes (leds.SceneByName).
var moods = map[string]string{
	"радость":  "joy",
	"шутка":    "joke",
	"нежность": "tender",
	"грусть":   "sad",
	"тревога":  "alarm",
	"успех":    "success",
	"интерес":  "wonder",
	"холод":    "cold",
}

// moodInstruction extends the system prompt when the consumer has a ring.
const moodInstruction = "\n\nУ колонки цветное кольцо, оно светится, пока ты говоришь. Начни ответ с метки в квадратных скобках, " +
	"и кольцо загорится её цветом; вслух метку не прочтут. Метки: [радость] хорошая новость, поздравление, приветствие; " +
	"[шутка] анекдот и юмор; [нежность] сочувствие, забота, добрые слова; [грусть] плохая новость, сожаление; " +
	"[тревога] предупреждение, опасность, что-то не вышло; [успех] получилось, всё готово; " +
	"[интерес] любопытный факт, ответ на вопрос о мире; [холод] мороз, снег, что-то холодное. " +
	"Выбирай по смыслу: разные ответы должны светиться по-разному. Метка не нужна только сухой справке, тогда кольцо голубое. " +
	"Пример: «[интерес] Шуфлядка — это выдвижной ящик.» В параметре answer инструмента draw метка ставится так же. " +
	"Ответ ровно " + doneMarker + " идёт без метки."

var (
	reMoodTag    = regexp.MustCompile(`\[\s*[а-яёА-ЯЁ]+\s*\]\s*`)
	reLeadingTag = regexp.MustCompile(`^\[[^\]]{1,24}\]\s*`)
)

// settleMood decides what to say aloud and in which colour. The model may put the marker anywhere, and
// an invented marker at the start of the answer is still a marker: «[смех] Вот так» would sound silly aloud.
func settleMood(text string, tools []string) (string, string) {
	mood := ""
	rest := reMoodTag.ReplaceAllStringFunc(text, func(tag string) string {
		id, ok := moods[strings.ToLower(strings.Trim(tag, " []\t\n"))]
		if !ok {
			return tag
		}
		if mood == "" {
			mood = id
		}
		return ""
	})
	rest = strings.TrimSpace(rest)
	if tag := reLeadingTag.FindString(rest); tag != "" && strings.TrimSpace(tag) != doneMarker {
		rest = strings.TrimSpace(rest[len(tag):])
	}
	if mood == "" && slices.Contains(tools, anekdotToolName) {
		mood = moods["шутка"]
	}
	return rest, mood
}
