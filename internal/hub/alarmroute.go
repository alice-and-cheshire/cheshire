// alarmroute.go — "snooze" and "turn off the alarm" while the station is ringing: the hub handles
// them without the model. The ring is loud, the person is half asleep, and waiting for the model
// means seconds under the signal; besides, the model does not know something is ringing. Without
// a ring these phrases go to the model as usual.
package hub

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// Ring routes (Turn.route).
const (
	routeAlarmStop   = "alarm_stop"
	routeAlarmSnooze = "alarm_snooze"
)

// reSnooze — «отложи», «отложи на десять минут», «ещё 5 минут», «дай поспать».
var reSnooze = regexp.MustCompile(`^(?:(?:ну|пожалуйста|давай) )*` +
	`(?:отложи(?:ть)?|ещ[её]|дай (?:ещ[её] )?поспать|разбуди (?:меня )?(?:позже|попозже))` +
	`(?: (?:будильник|звонок|таймер|его))?(?: (?:на|через))?(?: ещ[её])?(?: (\d+|[а-я]+))?(?: (?:минут[уы]?|мин))?(?: пожалуйста)?$`)

// reAlarmOff — «выключи будильник», «останови звонок», and a bare «выключи» while something
// rings (issue #7: the ring is what is loud, not the music under it).
var reAlarmOff = regexp.MustCompile(`^(?:(?:ну|пожалуйста|давай) )*(?:выключи|выключите|выключить|отключи|отключите|останови|остановите|убери)` +
	`(?: (?:будильник|звонок|таймер|напоминание|его|это))?(?: пожалуйста)?$`)

// numberWords — the number of minutes in words (whisper writes them that way too).
var numberWords = map[string]int{
	"одну": 1, "минуту": 1, "две": 2, "три": 3, "пять": 5, "семь": 7, "девять": 9, "десять": 10,
	"пятнадцать": 15, "двадцать": 20, "тридцать": 30, "полчаса": 30,
}

// asksSnooze — the phrase asks to snooze the ring; minutes 0 means no number (as stock, 9 minutes).
func asksSnooze(text string) (minutes int, ok bool) {
	m := reSnooze.FindStringSubmatch(normPhrase(text))
	if m == nil {
		return 0, false
	}
	if m[1] == "" {
		// «ещё» alone is also a snooze, but «ещё громче» does not get here: the word is not a number.
		return 0, true
	}
	if n, err := strconv.Atoi(m[1]); err == nil {
		return n, n > 0 && n <= 120
	}
	n, known := numberWords[m[1]]
	return n, known
}

func asksAlarmOff(text string) bool { return reAlarmOff.MatchString(normPhrase(text)) }

// normPhrase — the utterance as words separated by spaces, without case or punctuation. Not
// rutext.Words: «ё» is replaced here before lowercasing, so a capital «Ё» stays «ё». Moving to
// rutext.Words would fold it too, and that is a behaviour change (docs/architecture-review/progress.md, step 2).
func normPhrase(text string) string {
	words := strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(text, "ё", "е")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	return strings.Join(words, " ")
}

// ringRoute — a phrase about the ring while the station rings; false means it is not about the ring.
func (tr *turnRunner) ringRoute(ctx context.Context, sess *stationSession, rep *turnReport, text string) bool {
	if !tr.sched.rings.any(sess.st.DeviceID) {
		return false
	}
	if asksAlarmOff(text) {
		rep.route = routeAlarmStop
		if err := tr.sched.alarmControl(ctx, sess, "", stationv1.AlarmAction_ALARM_ACTION_STOP, 0, "voice"); err != nil {
			rep.err = err
		}
		stopTTS(sess)
		return true
	}
	minutes, ok := asksSnooze(text)
	if !ok {
		return false
	}
	rep.route = routeAlarmSnooze
	if err := tr.sched.alarmControl(ctx, sess, "", stationv1.AlarmAction_ALARM_ACTION_SNOOZE, time.Duration(minutes)*time.Minute, "voice"); err != nil {
		rep.err = err
		stopTTS(sess)
		return true
	}
	if minutes == 0 {
		minutes = int(defaultSnooze / time.Minute)
	}
	rep.answer = snoozedText(minutes)
	tr.answers.say(ctx, sess, rep, utterance{Text: rep.answer, Generic: phraseSnoozed})
	return true
}
