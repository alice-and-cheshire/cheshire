package agent

// command.go: a command is sent, never answered from the state (issue #8). After two
// «выключи везде свет» the model read GetLiveContext, saw every lamp "off" and answered «Весь свет
// уже выключен» while two bulbs burned: their state in Home Assistant lied. The prompt says to
// send the command anyway (prompt.go); this callback says it again right where the model reads
// the state, inside the answer of the state tool, when the utterance is a switching command.

import (
	"maps"
	"regexp"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
)

// reSwitchCommand is an utterance that asks to switch something: the imperative or the
// infinitive («можешь выключить»), not «выключен ли свет?».
var reSwitchCommand = regexp.MustCompile(`(?i)(включ|выключ|погас|отключ)(и|ите|ить)([^а-яё]|$)|зажги|зажгите|зажечь`)

// stateNoteField and stateNote are added to the state tool's answer during a command.
const (
	stateNoteField = "cheshire_note"
	stateNote      = "Это команда, а не вопрос: состояние в этом ответе может отставать или врать (лампа не всегда " +
		"сообщает своё состояние). Отправь команду через home_control для всех нужных устройств, даже если здесь они уже " +
		"в нужном состоянии, и не отвечай «уже выключено» вместо команды."
)

// commandNudge is the after-tool callback: GetLiveContext during a switching command gets stateNote.
func commandNudge(ctx adkagent.Context, t tool.Tool, _, result map[string]any, err error) (map[string]any, error) {
	if err != nil || result == nil || !strings.HasSuffix(t.Name(), "GetLiveContext") {
		return nil, nil
	}
	heard, _ := stateString(ctx.ReadonlyState(), stationtools.StateHeard)
	if !reSwitchCommand.MatchString(heard) {
		return nil, nil
	}
	out := maps.Clone(result)
	out[stateNoteField] = stateNote
	return out, nil
}
