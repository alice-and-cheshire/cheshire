package rutext

// calendar.go has months and weekdays in words: the agent's prompt («пятница, 5 декабря»), dates
// in text for synthesis, exchange rates on a date, weather forecasts, alarm repeats.

import (
	"strings"
	"time"
)

var (
	monthsGenitive = [...]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля",
		"августа", "сентября", "октября", "ноября", "декабря"}
	weekdays      = [...]string{"воскресенье", "понедельник", "вторник", "среда", "четверг", "пятница", "суббота"}
	weekdaysShort = [...]string{"вс", "пн", "вт", "ср", "чт", "пт", "сб"}
)

// MonthGenitive is the month in the genitive case, as in a date: «5 декабря».
func MonthGenitive(m time.Month) string { return monthsGenitive[m-1] }

// Weekday is the full weekday: «понедельник».
func Weekday(d time.Weekday) string { return weekdays[d] }

// WeekdayShort is the weekday in two letters: «пн».
func WeekdayShort(d time.Weekday) string { return weekdaysShort[d] }

// isMonthGenitive reports whether the word is a month in the genitive («23 ноября»), case-insensitive.
func isMonthGenitive(w string) bool {
	w = strings.ToLower(w)
	for _, mo := range monthsGenitive {
		if w == mo {
			return true
		}
	}
	return false
}
