// repeat.go: alarms by day of week, "every weekday at seven". The next time is
// computed in the station's time zone from the time of day, not by adding 24 hours:
// the day of the switch to summer time lasts 23 hours, and an alarm "a day later" would
// drift to 8:00.
package timers

import (
	"slices"
	"time"
)

// secondsPerDay: the time of day in Record.TimeOfDay is seconds since midnight.
const secondsPerDay = 24 * 60 * 60

// NormalizeWeekdays returns ISO days (1 is Monday … 7 is Sunday) without garbage and
// duplicates, ascending. Empty means a one-off.
func NormalizeWeekdays(in []uint32) []int {
	var out []int
	for _, d := range in {
		if d >= 1 && d <= 7 && !slices.Contains(out, int(d)) {
			out = append(out, int(d))
		}
	}
	slices.Sort(out)
	return out
}

// isoWeekday is the ISO day of week: in Go Sunday is 0.
func isoWeekday(t time.Time) int {
	if wd := int(t.Weekday()); wd != 0 {
		return wd
	}
	return 7
}

// timeOfDay is seconds since local midnight.
func timeOfDay(t time.Time) int {
	h, m, s := t.Clock()
	return h*3600 + m*60 + s
}

// NextOccurrence is the first moment strictly after after when, in zone loc, the
// time of day tod (seconds since midnight) comes on one of the days weekdays. A time of day that
// does not exist on that day (02:30 on the night the clocks go forward) is moved an hour
// later by time.Date: the alarm rings instead of vanishing. Empty weekdays gives the zero time.
func NextOccurrence(after time.Time, weekdays []int, tod int, loc *time.Location) time.Time {
	if len(weekdays) == 0 {
		return time.Time{}
	}
	if loc == nil {
		loc = time.Local
	}
	tod = ((tod % secondsPerDay) + secondsPerDay) % secondsPerDay
	local := after.In(loc)
	y, m, d := local.Date()
	// Eight days: today's time may have passed already, and the day of week may be the only one.
	for i := 0; i <= 7; i++ {
		c := time.Date(y, m, d+i, tod/3600, tod/60%60, tod%60, 0, loc)
		if c.After(after) && slices.Contains(weekdays, isoWeekday(c)) {
			return c
		}
	}
	return time.Time{}
}

// Repeating reports whether the alarm repeats on days of the week.
func (r Record) Repeating() bool { return len(r.Weekdays) > 0 }

// due is when the schedule rings: a snoozed ring comes before the regular time.
func (r Record) due() int64 {
	if r.Snooze != 0 {
		return r.Snooze
	}
	return r.At
}

// Due is the moment of the next ring (the snoozed one, if any).
func (r Record) Due() time.Time { return time.Unix(r.due(), 0) }

// afterFire is what is left of the schedule after a ring at now: a repeat moves on to
// the next day in the list, a snoozed ring of a repeating alarm returns the
// series to its time. false means the schedule is done.
func (r Record) afterFire(now time.Time, loc *time.Location) (Record, bool) {
	if !r.Repeating() {
		return Record{}, false
	}
	snoozed := r.Snooze != 0
	r.Snooze = 0
	if snoozed && time.Unix(r.At, 0).After(now) {
		return r, true // the series is still ahead: yesterday's was snoozed, today's stays
	}
	after := now
	if at := time.Unix(r.At, 0); at.After(after) {
		after = at
	}
	next := NextOccurrence(after, r.Weekdays, r.TimeOfDay, loc)
	if next.IsZero() {
		return Record{}, false
	}
	r.At = next.Unix()
	return r, true
}
