// dndroute.go — «Алиса, не беспокоить» and «режим не беспокоить выключи»: the hub switches the mode
// on the turn's station without the model. «…в спальне» goes to the model: it has the
// do_not_disturb tool with a room.
package hub

import (
	"context"
	"regexp"
)

// routeDND — the route that switches do-not-disturb by voice (Turn.route).
const routeDND = "dnd"

var (
	dndName = `(?:режим )?(?:не беспокоить|ночной режим|тихий режим)`
	reDNDOn = regexp.MustCompile(`^(?:(?:пожалуйста|ну) )*(?:(?:включи|включить|поставь|активируй|давай) )?` +
		dndName + `(?: (?:включи|включить|пожалуйста))?$`)
	reDNDOff = regexp.MustCompile(`^(?:(?:пожалуйста|ну) )*(?:(?:выключи|выключить|отключи|отключить|сними|убери) ` +
		dndName + `|` + dndName + ` (?:выключи|выключить|отключи|отключить|выключен))(?: пожалуйста)?$`)
)

// asksDND — the phrase switches the mode: on means turn on; ok false means it is not about the mode.
func asksDND(text string) (on, ok bool) {
	p := normPhrase(text)
	switch {
	case reDNDOff.MatchString(p):
		return false, true
	case reDNDOn.MatchString(p):
		return true, true
	}
	return false, false
}

// dndRoute — switches the mode of the turn's station and says so. The answer already sounds in the
// new mode: turned on means quieter.
func (tr *turnRunner) dndRoute(ctx context.Context, sess *stationSession, rep *turnReport, text string) bool {
	on, ok := asksDND(text)
	if !ok {
		return false
	}
	rep.route = routeDND
	if err := tr.quiet.DND.SetDND(ctx, sess.st.DeviceID, on, "voice"); err != nil {
		rep.err = err
	}
	rep.answer = phraseDNDOff
	if on {
		rep.answer = phraseDNDOn
	}
	tr.answers.speak(ctx, sess, rep, rep.answer)
	return true
}
