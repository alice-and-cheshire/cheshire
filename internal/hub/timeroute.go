// timeroute.go — what time it is: the hub answers. It has an exact clock, while the model counts in
// its head and gets it wrong: at 18:43 it said «без восемнадцати минут девять вечера» and called no
// tools (a live case on 2026-11-06). The answer also comes without a request to the model.
package hub

import (
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// reAskTime — the whole question about the time. An extra word makes it a request for the model:
// «сколько времени до полуночи», «который час в Токио».
var reAskTime = regexp.MustCompile(`^(?:(?:а|ну|скажи|подскажи|назови|сейчас|пожалуйста) )*` +
	`(?:время|сколько (?:сейчас )?(?:времени|время|часов)|(?:который|какой) (?:сейчас )?час|(?:какое|которое) (?:сейчас )?время)` +
	`(?: (?:сейчас|пожалуйста))*$`)

func asksTime(text string) bool {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	return reAskTime.MatchString(strings.Join(words, " "))
}

// spokenTime — the time as on a clock: «Сейчас восемнадцать сорок три.» Seconds are cut off, not
// rounded, exactly as the station's clock face does; the face shows the hub's clock and zone
// (Welcome.server_time and time_zone), so the two agree (issue #6).
func spokenTime(now time.Time) string {
	return "Сейчас " + rutext.SpellNumbers(now.Format("15:04")) + "."
}
