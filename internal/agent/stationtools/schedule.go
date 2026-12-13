package stationtools

// schedule.go is what timers, alarms and reminders share: the station keeps them in one
// list of schedules (SetTimer with kind), removes them by id and reads an empty id as "remove
// EVERYTHING", of every kind at once. So an empty id never leaves this package: «отмени
// таймер» must not leave a person without their alarm.

import (
	"context"
	"errors"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// Schedule kinds of the station (SetTimer.kind, TimerInfo.kind).
const (
	kindTimer    = "timer"
	kindAlarm    = "alarm"
	kindReminder = "reminder"
)

// Errors for the model: it reads them in the tool's answer, hence in Russian.
var (
	errNoList    = errors.New("список недоступен")
	errNeedHHMM  = errors.New("нужно hhmm")
	errBadFormat = errors.New("формат: date YYYY-MM-DD, hhmm HH:MM")
)

// homeOr is the commander's zone (the home zone, set by whoever builds the tools: the hub's pod
// lives in UTC), or the process zone when none is set.
func homeOr(loc *time.Location) *time.Location {
	if loc != nil {
		return loc
	}
	return time.Local
}

// sendFunc and listFunc deliver a command to the turn's station and return its active schedules
// of one kind; the hub sets them.
type (
	sendFunc func(ctx context.Context, cmd *stationv1.Command) error
	listFunc func(ctx context.Context, kind string) ([]*stationv1.TimerInfo, error)
)

// People tells who is speaking and whose schedules these are (the hub remembers who set what: internal/hub/owners.go).
// Empty means the tools work as before, without "mine" and without owners in the list.
type People struct {
	// Owners are the owners of the turn station's schedules: id → name.
	Owners func(ctx context.Context) map[string]string
	// Speaker is who speaks in this turn; "" means the voice was not recognised.
	Speaker func(ctx context.Context) string
}

func (p People) owners(ctx context.Context) map[string]string {
	if p.Owners == nil {
		return nil
	}
	return p.Owners(ctx)
}

func (p People) speaker(ctx context.Context) string {
	if p.Speaker == nil {
		return ""
	}
	return p.Speaker(ctx)
}

// errWhoseUnknown is "mine" without a recognised voice.
var errWhoseUnknown = errors.New("голос не узнан, чьи они — не знаю; покажи все (mine=false) и скажи, что «мои» работает для узнанного голоса")

// schedules are the schedules of one kind on the turn's station.
type schedules struct {
	kind   string
	send   sendFunc
	list   listFunc
	loc    *time.Location
	people People
	// now is the commander's clock (tests replace it); nil means time.Now.
	now func() time.Time
}

// listed are the schedules for action=list: all or only the speaker's (mine).
func (s schedules) listed(ctx context.Context, mine bool) ([]map[string]any, error) {
	list, err := s.active(ctx)
	if err != nil || !mine {
		return s.describe(ctx, list), err
	}
	who := s.people.speaker(ctx)
	if who == "" {
		return nil, errWhoseUnknown
	}
	owners := s.people.owners(ctx)
	out := list[:0:0]
	for _, t := range list {
		if owners[t.GetId()] == who {
			out = append(out, t)
		}
	}
	return s.describe(ctx, out), nil
}

// describe is the list for the model with the schedules' owners, and for timers what is left.
func (s schedules) describe(ctx context.Context, list []*stationv1.TimerInfo) []map[string]any {
	out := describeTimers(list, s.loc)
	owners := s.people.owners(ctx)
	now := nowOf(s.now)
	for i, t := range list {
		if who := owners[t.GetId()]; who != "" {
			out[i]["owner"] = who
		}
		if s.kind == kindTimer {
			describeLeft(out[i], t, now)
		}
	}
	return out
}

// describeLeft adds what is left on a timer: «сколько осталось?» used to be answered from "at",
// which has minutes only, so 40 seconds came out as «ноль минут» (issue #4). left is already in
// the words to say (rutext.Remaining picks seconds, minutes or hours); left_sec is for arithmetic.
func describeLeft(d map[string]any, t *stationv1.TimerInfo, now time.Time) {
	if t.GetAt() == nil || t.GetRinging() {
		return
	}
	sec := int(t.GetAt().AsTime().Sub(now).Round(time.Second) / time.Second)
	if sec < 0 {
		sec = 0
	}
	d["left_sec"] = sec
	d["left"] = rutext.Remaining(sec)
}

// cancelOutcome is the cancellation result for the model.
type cancelOutcome struct {
	// cancelled is what was removed.
	cancelled []string
	// choices: several match and the person did not say which to remove, so the model
	// asks back using this list.
	choices []map[string]any
	// problem is why nothing was removed ("" means removed).
	problem string
}

// active are the schedules of this kind. The station filters by kind itself, but a list of another
// kind is more dangerous here than an extra check: it would be used to remove someone else's.
func (s schedules) active(ctx context.Context) ([]*stationv1.TimerInfo, error) {
	if s.list == nil {
		return nil, errNoList
	}
	all, err := s.list(ctx, s.kind)
	if err != nil {
		return nil, err
	}
	out := all[:0:0]
	for _, t := range all {
		if t.GetId() != "" && (t.GetKind() == "" || t.GetKind() == s.kind) {
			out = append(out, t)
		}
	}
	return out, nil
}

// cancel removes by id; without an id, the only schedule of this kind, and if there are
// several it returns the list so the model asks which; all removes every one of this kind,
// one command per id.
func (s schedules) cancel(ctx context.Context, id string, all bool) cancelOutcome {
	if s.send == nil {
		return cancelOutcome{problem: "станция недоступна"}
	}
	if id != "" && !all {
		// The list is needed so as not to remove the wrong thing: an alarm id passed to timer would remove
		// the alarm. Without a list we trust the model: it took the id from list.
		if list, err := s.active(ctx); err == nil && !hasID(list, id) {
			return cancelOutcome{problem: "нет такого id", choices: s.describe(ctx, list)}
		}
		return s.cancelIDs(ctx, []string{id})
	}
	list, err := s.active(ctx)
	if errors.Is(err, errNoList) {
		return cancelOutcome{problem: err.Error()}
	}
	if err != nil {
		return cancelOutcome{problem: "список недоступен: " + err.Error()}
	}
	switch {
	case len(list) == 0:
		return cancelOutcome{problem: "ничего не стоит"}
	case all || len(list) == 1:
		ids := make([]string, 0, len(list))
		for _, t := range list {
			ids = append(ids, t.GetId())
		}
		return s.cancelIDs(ctx, ids)
	default:
		return cancelOutcome{problem: "стоит несколько, спроси, какое снять (id), или all=true — все", choices: s.describe(ctx, list)}
	}
}

func (s schedules) cancelIDs(ctx context.Context, ids []string) cancelOutcome {
	var out cancelOutcome
	for _, id := range ids {
		err := s.send(ctx, &stationv1.Command{Kind: &stationv1.Command_CancelTimer{CancelTimer: &stationv1.CancelTimer{TimerId: id}}})
		if err != nil {
			out.problem = err.Error()
			return out
		}
		out.cancelled = append(out.cancelled, id)
	}
	return out
}

func hasID(list []*stationv1.TimerInfo, id string) bool {
	for _, t := range list {
		if t.GetId() == id {
			return true
		}
	}
	return false
}

// describeTimers is the list for the model: no times in words, it will
// phrase them itself; here it is the machine form in the home zone.
func describeTimers(list []*stationv1.TimerInfo, loc *time.Location) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		d := map[string]any{
			"id":    t.GetId(),
			"label": t.GetLabel(),
			"at":    t.GetAt().AsTime().In(loc).Format("2006-01-02 15:04"),
		}
		if r := describeRepeat(t.GetWeekdays()); r != "" {
			d["repeat"] = r
		}
		if t.GetRinging() {
			d["ringing"] = true
		}
		out = append(out, d)
	}
	return out
}

// parseLocal parses "YYYY-MM-DD" + "HH:MM" in the home zone. A time already past means
// the nearest such time ahead (an alarm «на семь» set at eight in the morning is for tomorrow).
// The next day is counted by the calendar, not +24 hours: on a clock-change night +24 h
// would ring an hour early or late.
func parseLocal(date, hhmm string, now time.Time, loc *time.Location) (time.Time, error) {
	if hhmm == "" {
		return time.Time{}, errNeedHHMM
	}
	now = now.In(loc)
	if date == "" {
		date = now.Format("2006-01-02")
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", date+" "+hhmm, loc)
	if err != nil {
		return time.Time{}, errBadFormat
	}
	if !at.After(now) {
		at = time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, loc)
		if !at.After(now) {
			at = time.Date(now.Year(), now.Month(), now.Day()+1, at.Hour(), at.Minute(), 0, 0, loc)
		}
	}
	return at, nil
}
