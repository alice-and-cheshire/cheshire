package calc

// clock.go handles time of day and dates: «через сколько часов будет семь утра», «сколько дней до
// Нового года», «сколько будет, если к 14:30 прибавить три часа сорок пять минут». Everything is
// in the home zone and by the calendar: on a clock-change night a day has 23 or 25 hours.

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// errBadMoment is for the model: the format we expect the time in.
var errBadMoment = errors.New("время: «HH:MM», дата «YYYY-MM-DD» или «YYYY-MM-DD HH:MM»")

// moment is a parsed "at": a date, a time of day or both.
type moment struct {
	t       time.Time
	hasDate bool
	hasTime bool
}

func parseMoment(s string, loc *time.Location) (moment, error) {
	s = strings.TrimSpace(strings.Replace(s, "T", " ", 1))
	for _, f := range []struct {
		layout        string
		date, clockOn bool
	}{
		{"2006-01-02 15:04", true, true},
		{"2006-01-02", true, false},
		{"15:04", false, true},
		{"15.04", false, true},
	} {
		if t, err := time.ParseInLocation(f.layout, s, loc); err == nil {
			return moment{t: t, hasDate: f.date, hasTime: f.clockOn}, nil
		}
	}
	return moment{}, errBadMoment
}

// resolve places the moment on clock now: a time without a date is the nearest such time ahead (or today
// if ahead=false), a date without a time is its midnight.
func (m moment) resolve(now time.Time, ahead bool) time.Time {
	if m.hasDate {
		return m.t
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), m.t.Hour(), m.t.Minute(), 0, 0, now.Location())
	if ahead && !at.After(now) {
		at = time.Date(now.Year(), now.Month(), now.Day()+1, m.t.Hour(), m.t.Minute(), 0, 0, now.Location())
	}
	return at
}

// Span is the interval between two moments, broken down for the voice.
type Span struct {
	From, To time.Time
	// Days, Hours, Minutes as in «два дня три часа пять минут»; Days are calendar days if
	// the target is a date without a time.
	Days, Hours, Minutes int
	TotalMinutes         int
	// Past means the target has already passed (a negative interval).
	Past bool
}

// Until is how much is left from base ("" means now) to at. A time without a date is the nearest
// such time ahead: at 23:00 «до семи утра» is eight hours, not minus sixteen.
func Until(at, base string, now time.Time) (Span, error) {
	loc := now.Location()
	if base != "" {
		b, err := parseMoment(base, loc)
		if err != nil {
			return Span{}, err
		}
		now = b.resolve(now, false)
	}
	target, err := parseMoment(at, loc)
	if err != nil {
		return Span{}, err
	}
	to := target.resolve(now, true)
	s := Span{From: now, To: to}
	from := now
	if to.Before(from) {
		s.Past = true
		from, to = to, from
	}
	if target.hasDate && !target.hasTime {
		// «Сколько дней до Нового года» is a difference of calendar days, without hours.
		d0 := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
		d1 := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc)
		s.Days = calendarDays(d0, d1)
		s.TotalMinutes = int(to.Sub(from).Minutes())
		return s, nil
	}
	// Days by the calendar, the rest in hours: a clock change does not make a day 23 hours long.
	days := calendarDays(from, to)
	mid := from.AddDate(0, 0, days)
	if mid.After(to) {
		days--
		mid = from.AddDate(0, 0, days)
	}
	rest := to.Sub(mid)
	s.Days, s.Hours, s.Minutes = days, int(rest.Hours()), int(rest.Minutes())%60
	s.TotalMinutes = int(to.Sub(from).Round(time.Minute).Minutes())
	return s, nil
}

// calendarDays is how many times the date changed from a to b (a ≤ b).
func calendarDays(a, b time.Time) int {
	ya, ma, da := a.Date()
	yb, mb, db := b.Date()
	ua := time.Date(ya, ma, da, 12, 0, 0, 0, time.UTC)
	ub := time.Date(yb, mb, db, 12, 0, 0, 0, time.UTC)
	return int(ub.Sub(ua).Hours() / 24)
}

// AddMinutes is base ("" means now) plus minutes (negative goes back).
func AddMinutes(base string, minutes int, now time.Time) (time.Time, error) {
	if base != "" {
		b, err := parseMoment(base, now.Location())
		if err != nil {
			return time.Time{}, err
		}
		now = b.resolve(now, false)
	}
	return now.Add(time.Duration(minutes) * time.Minute), nil
}

// dayWord is when this is relative to today: it is easier for the model to say «завтра» than to compute
// from the date.
func dayWord(t, now time.Time) string {
	switch d := calendarDays(now, t); {
	case d == 0:
		return "сегодня"
	case d == 1:
		return "завтра"
	case d == 2:
		return "послезавтра"
	case d == -1:
		return "вчера"
	case d > 0:
		return fmt.Sprintf("через %d дн.", d)
	default:
		return fmt.Sprintf("%d дн. назад", -d)
	}
}
