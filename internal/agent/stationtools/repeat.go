package stationtools

// repeat.go is the alarm's weekday repeat (SetTimer.weekdays, ISO: 1 is Monday …
// 7 is Sunday). After ringing the station sets the next time itself; the agent only has to
// name the first: the nearest matching day whose time is still ahead.

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// errBadWeekdays is for the model: weekdays outside 1..7.
var errBadWeekdays = errors.New("weekdays: числа 1..7, 1 — понедельник, 7 — воскресенье")

// normWeekdays returns the days without duplicates and in order; nil means a one-off alarm.
func normWeekdays(days []int) ([]uint32, error) {
	if len(days) == 0 {
		return nil, nil
	}
	out := make([]uint32, 0, len(days))
	for _, d := range days {
		if d < 1 || d > 7 {
			return nil, errBadWeekdays
		}
		if !slices.Contains(out, uint32(d)) {
			out = append(out, uint32(d))
		}
	}
	slices.Sort(out)
	return out, nil
}

// isoWeekday is the ISO weekday: in Go Sunday is zero.
func isoWeekday(t time.Time) uint32 {
	if t.Weekday() == time.Sunday {
		return 7
	}
	return uint32(t.Weekday())
}

// firstRepeat is the first ring of a repeating alarm: the nearest day from days (starting
// today) whose time has not passed. Days are counted by the calendar, not by
// 24 hours: otherwise on a clock-change night the alarm would shift by an hour.
func firstRepeat(hhmm string, days []uint32, now time.Time, loc *time.Location) (time.Time, error) {
	if hhmm == "" {
		return time.Time{}, errNeedHHMM
	}
	clock, err := time.Parse("15:04", hhmm)
	if err != nil {
		return time.Time{}, errBadFormat
	}
	now = now.In(loc)
	for i := range 8 {
		at := time.Date(now.Year(), now.Month(), now.Day()+i, clock.Hour(), clock.Minute(), 0, 0, loc)
		if at.After(now) && slices.Contains(days, isoWeekday(at)) {
			return at, nil
		}
	}
	return time.Time{}, errBadWeekdays
}

// describeRepeat is the repeat in words for the model: «по будням», «по выходным», «каждый день»
// or «пн, ср, пт»; "" means one-off.
func describeRepeat(days []uint32) string {
	switch {
	case len(days) == 0:
		return ""
	case len(days) == 7:
		return "каждый день"
	case slices.Equal(days, []uint32{1, 2, 3, 4, 5}):
		return "по будням"
	case slices.Equal(days, []uint32{6, 7}):
		return "по выходным"
	}
	names := make([]string, 0, len(days))
	for _, d := range days {
		if d >= 1 && d <= 7 {
			// Two letters: the model will say them itself, as full words.
			names = append(names, rutext.WeekdayShort(time.Weekday(d%7)))
		}
	}
	return "каждые " + strings.Join(names, ", ")
}
