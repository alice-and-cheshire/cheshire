package stationtools

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// control is the hub's AlarmControl callback: it remembers what it was given.
type control struct {
	ids     []string
	actions []stationv1.AlarmAction
	snoozes []time.Duration
	fail    error
}

func (c *control) fn(_ context.Context, id string, action stationv1.AlarmAction, snooze time.Duration) error {
	if c.fail != nil {
		return c.fail
	}
	c.ids = append(c.ids, id)
	c.actions = append(c.actions, action)
	c.snoozes = append(c.snoozes, snooze)
	return nil
}

func TestAlarmWeekdays(t *testing.T) {
	berlin := mustLoad(t, "Europe/Berlin")
	st := station()
	// Sunday 29.11.2026, 08:00: «по будням в 7:30» rings first on Monday.
	now := time.Date(2026, 11, 29, 8, 0, 0, 0, berlin)
	ac := &AlarmCommander{Send: st.Send, List: st.List, Location: berlin, now: func() time.Time { return now }}
	res := ac.run(context.Background(), alarmArgs{Action: "set", HHMM: "07:30", Weekdays: []int{5, 1, 2, 3, 4, 1}})
	if !res.Ok || res.At != "30.11 07:30" || res.Repeat != "по будням" {
		t.Fatalf("weekdays: %+v", res)
	}
	set := st.sent[0].GetSetTimer()
	if !slices.Equal(set.GetWeekdays(), []uint32{1, 2, 3, 4, 5}) {
		t.Fatalf("weekdays sorted, no duplicates: %v", set.GetWeekdays())
	}
	// «Каждое воскресенье в девять»: today is Sunday and nine is still ahead.
	res = ac.run(context.Background(), alarmArgs{Action: "set", HHMM: "09:00", Weekdays: []int{7}})
	if !res.Ok || res.At != "29.11 09:00" || res.Repeat != "каждые вс" {
		t.Fatalf("today still counts: %+v", res)
	}
	// But seven has passed: in a week.
	res = ac.run(context.Background(), alarmArgs{Action: "set", HHMM: "07:00", Weekdays: []int{7}})
	if !res.Ok || res.At != "06.12 07:00" {
		t.Fatalf("a week later: %+v", res)
	}
	if res := ac.run(context.Background(), alarmArgs{Action: "set", HHMM: "07:00", Weekdays: []int{0}}); res.Ok {
		t.Fatal("weekday 0 is not ISO")
	}
	// A one-off carries no repeat.
	res = ac.run(context.Background(), alarmArgs{Action: "set", HHMM: "10:00", Date: "2026-11-29"})
	if !res.Ok || res.Repeat != "" || st.sent[len(st.sent)-1].GetSetTimer().GetWeekdays() != nil {
		t.Fatalf("one-off: %+v", res)
	}
}

func TestDescribeRepeat(t *testing.T) {
	for days, want := range map[string]string{
		"":              "",
		"1,2,3,4,5":     "по будням",
		"6,7":           "по выходным",
		"1,2,3,4,5,6,7": "каждый день",
		"1,3,5":         "каждые пн, ср, пт",
	} {
		var list []uint32
		for _, r := range days {
			if r != ',' {
				list = append(list, uint32(r-'0'))
			}
		}
		if got := describeRepeat(list); got != want {
			t.Errorf("%q: %q, want %q", days, got, want)
		}
	}
}

func TestAlarmListShowsRepeatAndRinging(t *testing.T) {
	st := station()
	st.items[0].Weekdays = []uint32{6, 7}
	st.items[0].Ringing = true
	ac := &AlarmCommander{Send: st.Send, List: st.List, Location: time.UTC}
	list := ac.run(context.Background(), alarmArgs{Action: "list"})
	if !list.Ok || len(list.Alarms) != 1 || list.Alarms[0]["repeat"] != "по выходным" || list.Alarms[0]["ringing"] != true {
		t.Fatalf("list: %+v", list)
	}
}

func TestAlarmSnoozeAndStop(t *testing.T) {
	st := station()
	ctl := &control{}
	ac := &AlarmCommander{Send: st.Send, List: st.List, Control: ctl.fn, Location: time.UTC}

	// Nothing is ringing: "snooze" does not go nowhere, and stop does not remove a future alarm.
	if res := ac.run(context.Background(), alarmArgs{Action: "snooze"}); res.Ok || len(ctl.ids) != 0 {
		t.Fatalf("nothing rings: %+v", res)
	}
	if res := ac.run(context.Background(), alarmArgs{Action: "stop", Id: "a1"}); res.Ok || len(ctl.ids) != 0 {
		t.Fatalf("a future alarm is cancelled, not stopped: %+v", res)
	}

	st.items[0].Ringing = true
	res := ac.run(context.Background(), alarmArgs{Action: "snooze", SnoozeMinutes: 10})
	if !res.Ok || res.Id != "a1" {
		t.Fatalf("snooze: %+v", res)
	}
	res = ac.run(context.Background(), alarmArgs{Action: "stop"})
	if !res.Ok {
		t.Fatalf("stop: %+v", res)
	}
	wantActions := []stationv1.AlarmAction{stationv1.AlarmAction_ALARM_ACTION_SNOOZE, stationv1.AlarmAction_ALARM_ACTION_STOP}
	if !slices.Equal(ctl.ids, []string{"a1", "a1"}) || !slices.Equal(ctl.actions, wantActions) ||
		!slices.Equal(ctl.snoozes, []time.Duration{10 * time.Minute, 0}) {
		t.Fatalf("control got %v %v %v", ctl.ids, ctl.actions, ctl.snoozes)
	}
	if len(st.cancels()) != 0 || len(st.ids()) != 2 {
		t.Fatal("stop must not cancel the alarm: its repeat stays")
	}
	if res := ac.run(context.Background(), alarmArgs{Action: "snooze", SnoozeMinutes: 120}); res.Ok {
		t.Fatal("two hours is not a snooze")
	}

	// Two are ringing: ask which.
	ringing := item("a2", kindAlarm)
	ringing.Ringing = true
	st.items = append(st.items, ringing)
	if res := ac.run(context.Background(), alarmArgs{Action: "stop"}); res.Ok || len(res.Alarms) != 2 {
		t.Fatalf("two ringing: %+v", res)
	}

	// Without a list, an empty id: the station knows what is ringing.
	ac.List = nil
	if res := ac.run(context.Background(), alarmArgs{Action: "stop"}); !res.Ok || ctl.ids[len(ctl.ids)-1] != "" {
		t.Fatalf("no list: %+v %v", res, ctl.ids)
	}
	ctl.fail = errors.New("station gone")
	if res := ac.run(context.Background(), alarmArgs{Action: "stop"}); res.Ok || res.Error != "station gone" {
		t.Fatalf("control failure: %+v", res)
	}
	ac.Control = nil
	if res := ac.run(context.Background(), alarmArgs{Action: "stop"}); res.Ok || res.Error == "" {
		t.Fatalf("no control: %+v", res)
	}
}

func TestTimerStop(t *testing.T) {
	st := station("t1")
	st.items[len(st.items)-1].Ringing = true
	// An alarm is ringing too, but timer stop silences only the timer.
	st.items[0].Ringing = true
	ctl := &control{}
	tc := &TimerCommander{Send: st.Send, List: st.List, Control: ctl.fn}
	res := tc.run(context.Background(), timerArgs{Action: "stop"})
	if !res.Ok || res.TimerId != "t1" || !slices.Equal(ctl.ids, []string{"t1"}) ||
		ctl.actions[0] != stationv1.AlarmAction_ALARM_ACTION_STOP {
		t.Fatalf("timer stop: %+v, control %v", res, ctl.ids)
	}
	if res := (&TimerCommander{Send: st.Send, List: st.List}).run(context.Background(), timerArgs{Action: "stop"}); res.Ok {
		t.Fatal("no control: unavailable")
	}
}
