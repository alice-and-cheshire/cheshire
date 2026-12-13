package stationtools

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// fakeStation is the turn's station: it remembers commands and keeps schedules of all kinds in one
// list, like the real one; an empty CancelTimer removes everything, as in proto.
type fakeStation struct {
	mu    sync.Mutex
	sent  []*stationv1.Command
	items []*stationv1.TimerInfo
	fail  error
}

func (f *fakeStation) Send(_ context.Context, cmd *stationv1.Command) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.sent = append(f.sent, cmd)
	if c := cmd.GetCancelTimer(); c != nil {
		f.items = slices.DeleteFunc(f.items, func(t *stationv1.TimerInfo) bool {
			return c.GetTimerId() == "" || t.GetId() == c.GetTimerId()
		})
	}
	return nil
}

func (f *fakeStation) List(_ context.Context, kind string) ([]*stationv1.TimerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*stationv1.TimerInfo
	for _, t := range f.items {
		if t.GetKind() == kind {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *fakeStation) ids() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, t := range f.items {
		out = append(out, t.GetId())
	}
	return out
}

// cancels are the ids of all CancelTimer commands sent; "" means "remove everything".
func (f *fakeStation) cancels() []string {
	var out []string
	for _, c := range f.sent {
		if ct := c.GetCancelTimer(); ct != nil {
			out = append(out, ct.GetTimerId())
		}
	}
	return out
}

func item(id, kind string) *stationv1.TimerInfo {
	return &stationv1.TimerInfo{Id: id, Kind: kind, Label: id, At: timestamppb.New(time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC))}
}

// station is a station with a timer, an alarm and a reminder.
func station(timers ...string) *fakeStation {
	f := &fakeStation{items: []*stationv1.TimerInfo{item("a1", kindAlarm), item("r1", kindReminder)}}
	for _, id := range timers {
		f.items = append(f.items, item(id, kindTimer))
	}
	return f
}

// Regression: «отмени таймер» sent CancelTimer{""}, which in proto means "remove everything",
// and alarms and reminders disappeared.
func TestTimerCancelKeepsOtherKinds(t *testing.T) {
	st := station("t1")
	tc := &TimerCommander{Send: st.Send, List: st.List}
	res := tc.run(context.Background(), timerArgs{Action: "cancel"})
	if !res.Ok || !slices.Equal(res.Cancelled, []string{"t1"}) {
		t.Fatalf("result %+v", res)
	}
	if got := st.ids(); !slices.Equal(got, []string{"a1", "r1"}) {
		t.Fatalf("left %v: alarm and reminder must survive a timer cancel", got)
	}
	if slices.Contains(st.cancels(), "") {
		t.Fatal("an empty CancelTimer (= all kinds) must never be sent")
	}
}

func TestTimerCancelSeveralAsks(t *testing.T) {
	st := station("t1", "t2")
	tc := &TimerCommander{Send: st.Send, List: st.List}
	res := tc.run(context.Background(), timerArgs{Action: "cancel"})
	if res.Ok || len(res.Timers) != 2 || res.Error == "" || len(st.cancels()) != 0 {
		t.Fatalf("several timers and no id: ask which, cancel nothing; got %+v, sent %v", res, st.cancels())
	}
	res = tc.run(context.Background(), timerArgs{Action: "cancel", Id: "t2"})
	if !res.Ok || !slices.Equal(st.ids(), []string{"a1", "r1", "t1"}) {
		t.Fatalf("by id: %+v, left %v", res, st.ids())
	}
}

func TestTimerCancelAllIsOneKind(t *testing.T) {
	st := station("t1", "t2")
	tc := &TimerCommander{Send: st.Send, List: st.List}
	res := tc.run(context.Background(), timerArgs{Action: "cancel", All: true})
	if !res.Ok || !slices.Equal(st.cancels(), []string{"t1", "t2"}) || !slices.Equal(st.ids(), []string{"a1", "r1"}) {
		t.Fatalf("all=true: %+v, sent %v, left %v", res, st.cancels(), st.ids())
	}
}

// An id of another kind (an alarm through timer) is not removed: the model mixed up the tool.
func TestTimerCancelForeignID(t *testing.T) {
	st := station("t1")
	tc := &TimerCommander{Send: st.Send, List: st.List}
	res := tc.run(context.Background(), timerArgs{Action: "cancel", Id: "a1"})
	if res.Ok || len(st.cancels()) != 0 || len(res.Timers) != 1 {
		t.Fatalf("result %+v, sent %v", res, st.cancels())
	}
}

func TestTimerCancelNothing(t *testing.T) {
	st := station()
	tc := &TimerCommander{Send: st.Send, List: st.List}
	if res := tc.run(context.Background(), timerArgs{Action: "cancel"}); res.Ok || res.Error == "" {
		t.Fatalf("result %+v", res)
	}
	// Without a list and without an id there is nothing to remove: "everything" would be a guess.
	tc.List = nil
	if res := tc.run(context.Background(), timerArgs{Action: "cancel"}); res.Ok || len(st.cancels()) != 0 {
		t.Fatalf("no list: %+v", res)
	}
	// With an id and without a list, trust the model.
	if res := tc.run(context.Background(), timerArgs{Action: "cancel", Id: "t9"}); !res.Ok || !slices.Equal(st.cancels(), []string{"t9"}) {
		t.Fatalf("id without a list: %+v %v", res, st.cancels())
	}
}

func TestTimerSetAndList(t *testing.T) {
	st := station("t1")
	tc := &TimerCommander{Send: st.Send, List: st.List, Location: time.UTC}
	res := tc.run(context.Background(), timerArgs{Action: "set", Seconds: 300, Label: "паста"})
	if !res.Ok || res.Seconds != 300 || res.TimerId == "" {
		t.Fatalf("set %+v", res)
	}
	set := st.sent[0].GetSetTimer()
	if set.GetKind() != kindTimer || set.GetLabel() != "паста" || set.GetAfter().AsDuration() != 5*time.Minute || set.GetTimerId() != res.TimerId {
		t.Fatalf("command %+v", set)
	}
	if res := tc.run(context.Background(), timerArgs{Action: "set"}); res.Ok {
		t.Fatal("set without seconds")
	}
	list := tc.run(context.Background(), timerArgs{Action: "list"})
	if !list.Ok || len(list.Timers) != 1 || list.Timers[0]["id"] != "t1" || list.Timers[0]["at"] != "2026-11-29 18:00" {
		t.Fatalf("list %+v", list)
	}
	if res := tc.run(context.Background(), timerArgs{Action: "explode"}); res.Ok {
		t.Fatal("unknown action")
	}
	if res := (&TimerCommander{}).run(context.Background(), timerArgs{Action: "set", Seconds: 1}); res.Ok {
		t.Fatal("no station")
	}
	st.fail = errors.New("station gone")
	if res := tc.run(context.Background(), timerArgs{Action: "set", Seconds: 1}); res.Ok || res.Error != "station gone" {
		t.Fatalf("send failure %+v", res)
	}
}

func TestAlarmSetCancelList(t *testing.T) {
	berlin := mustLoad(t, "Europe/Berlin")
	st := station("t1")
	now := time.Date(2026, 11, 29, 8, 0, 0, 0, berlin)
	ac := &AlarmCommander{Send: st.Send, List: st.List, Location: berlin, now: func() time.Time { return now }}
	res := ac.run(context.Background(), alarmArgs{Action: "set", HHMM: "07:30", Date: "2026-11-29", Label: "работа"})
	if !res.Ok || res.At != "30.11 07:30" {
		t.Fatalf("a past time of day is tomorrow: %+v", res)
	}
	at := st.sent[0].GetSetTimer().GetAt().AsTime()
	if !at.Equal(time.Date(2026, 11, 30, 7, 30, 0, 0, berlin)) || st.sent[0].GetSetTimer().GetKind() != kindAlarm {
		t.Fatalf("alarm at %v", at)
	}
	if res := ac.run(context.Background(), alarmArgs{Action: "set", HHMM: "7:3x"}); res.Ok {
		t.Fatal("bad time")
	}
	list := ac.run(context.Background(), alarmArgs{Action: "list"})
	if !list.Ok || len(list.Alarms) != 1 || list.Alarms[0]["at"] != "2026-11-29 19:00" {
		t.Fatalf("list in the home zone: %+v", list)
	}
	res = ac.run(context.Background(), alarmArgs{Action: "cancel"})
	if !res.Ok || !slices.Equal(st.ids(), []string{"r1", "t1"}) {
		t.Fatalf("cancel the only alarm: %+v, left %v", res, st.ids())
	}
	if res := (&AlarmCommander{}).run(context.Background(), alarmArgs{Action: "set", HHMM: "07:00"}); res.Ok {
		t.Fatal("no station")
	}
}

func TestReminderSetCancelList(t *testing.T) {
	st := station("t1")
	st.items = append(st.items, item("r2", kindReminder))
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	rc := &ReminderCommander{Send: st.Send, List: st.List, Location: time.UTC, now: func() time.Time { return now }}
	res := rc.run(context.Background(), reminderArgs{Action: "set", InSeconds: 1800, Text: "позвонить маме"})
	if !res.Ok || res.At != "29.11 12:30" || st.sent[0].GetSetTimer().GetLabel() != "позвонить маме" {
		t.Fatalf("in_seconds: %+v", res)
	}
	if res := rc.run(context.Background(), reminderArgs{Action: "set", HHMM: "18:30", Text: "x"}); !res.Ok || res.At != "29.11 18:30" {
		t.Fatalf("hhmm today: %+v", res)
	}
	if res := rc.run(context.Background(), reminderArgs{Action: "set", InSeconds: 5}); res.Ok {
		t.Fatal("text is required")
	}
	if res := rc.run(context.Background(), reminderArgs{Action: "set", Text: "x"}); res.Ok {
		t.Fatal("time is required")
	}
	if res := rc.run(context.Background(), reminderArgs{Action: "cancel"}); res.Ok || len(res.Reminders) != 2 {
		t.Fatalf("two reminders: ask, %+v", res)
	}
	if res := rc.run(context.Background(), reminderArgs{Action: "cancel", All: true}); !res.Ok || !slices.Equal(st.ids(), []string{"a1", "t1"}) {
		t.Fatalf("all reminders: %+v, left %v", res, st.ids())
	}
	if list := rc.run(context.Background(), reminderArgs{Action: "list"}); !list.Ok || len(list.Reminders) != 0 {
		t.Fatalf("list %+v", list)
	}
}

func TestParseLocal(t *testing.T) {
	berlin := mustLoad(t, "Europe/Berlin")
	cases := []struct {
		name, date, hhmm string
		now              time.Time
		want             time.Time
	}{
		{"later today", "", "18:00", time.Date(2026, 11, 29, 8, 0, 0, 0, berlin), time.Date(2026, 11, 29, 18, 0, 0, 0, berlin)},
		{"past today → tomorrow", "2026-11-29", "07:00", time.Date(2026, 11, 29, 8, 0, 0, 0, berlin), time.Date(2026, 11, 30, 7, 0, 0, 0, berlin)},
		{"exactly now → tomorrow", "", "08:00", time.Date(2026, 11, 29, 8, 0, 0, 0, berlin), time.Date(2026, 11, 30, 8, 0, 0, 0, berlin)},
		{"future date kept", "2026-12-24", "09:00", time.Date(2026, 11, 29, 8, 0, 0, 0, berlin), time.Date(2026, 12, 24, 9, 0, 0, 0, berlin)},
		{"stale date → next occurrence", "2026-11-20", "23:00", time.Date(2026, 11, 29, 8, 0, 0, 0, berlin), time.Date(2026, 11, 29, 23, 0, 0, 0, berlin)},
		// The night to 2027-03-28 switches to summer time: +24 hours would give 08:30.
		{"across spring DST", "2027-03-27", "07:30", time.Date(2027, 3, 27, 9, 0, 0, 0, berlin), time.Date(2027, 3, 28, 7, 30, 0, 0, berlin)},
		// The night to 2026-10-25 switches back to winter time: +24 hours would give 06:30.
		{"across autumn DST", "", "07:30", time.Date(2026, 10, 24, 9, 0, 0, 0, berlin), time.Date(2026, 10, 25, 7, 30, 0, 0, berlin)},
		// The hub lives in UTC: after midnight at home "today" is already a new day, though in UTC it is still yesterday.
		{"home date, not UTC", "", "07:00", time.Date(2026, 11, 29, 23, 30, 0, 0, time.UTC), time.Date(2026, 11, 30, 7, 0, 0, 0, berlin)},
	}
	for _, c := range cases {
		got, err := parseLocal(c.date, c.hhmm, c.now, berlin)
		if err != nil || !got.Equal(c.want) || got.Location() != berlin {
			t.Errorf("%s: got %v (%v), want %v", c.name, got, err, c.want)
		}
	}
	if _, err := parseLocal("", "", time.Now(), berlin); err == nil {
		t.Error("hhmm is required")
	}
	if _, err := parseLocal("29.11.2026", "07:00", time.Now(), berlin); err == nil {
		t.Error("bad date format")
	}
}

func TestHomeLocation(t *testing.T) {
	tokyo := mustLoad(t, "Asia/Tokyo")
	if homeOr(tokyo) != tokyo || homeOr(nil) != time.Local {
		t.Fatalf("home location %v, %v", homeOr(tokyo), homeOr(nil))
	}
}

func TestStopwatch(t *testing.T) {
	st := &fakeStation{}
	sw := &StopwatchCommander{Send: st.Send}
	if !sw.run(context.Background(), stopwatchArgs{Action: "start"}).Ok || !sw.run(context.Background(), stopwatchArgs{Action: "stop"}).Ok {
		t.Fatal("start/stop")
	}
	if st.sent[0].GetStartStopwatch() == nil || st.sent[1].GetStopStopwatch() == nil {
		t.Fatalf("commands %v", st.sent)
	}
	if sw.run(context.Background(), stopwatchArgs{Action: "lap"}).Ok || (&StopwatchCommander{}).run(context.Background(), stopwatchArgs{Action: "start"}).Ok {
		t.Fatal("bad action / no station")
	}
}

func mustLoad(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// «Мои будильники»: only those set by the speaker; each list entry has its owner.
// An unrecognised voice is an error for the model, not someone else's list.
func TestListMine(t *testing.T) {
	st := &fakeStation{items: []*stationv1.TimerInfo{
		{Id: "a1", Kind: kindAlarm, At: timestamppb.Now()},
		{Id: "a2", Kind: kindAlarm, At: timestamppb.Now()},
		{Id: "a3", Kind: kindAlarm, At: timestamppb.Now()},
	}}
	speaker := "Глаша"
	people := People{
		Owners: func(context.Context) map[string]string {
			return map[string]string{"a1": "Глаша", "a2": "Федя"}
		},
		Speaker: func(context.Context) string { return speaker },
	}
	a := &AlarmCommander{Send: st.Send, List: st.List, Location: time.UTC, People: people}
	all := a.run(context.Background(), alarmArgs{Action: "list"})
	if len(all.Alarms) != 3 || all.Alarms[0]["owner"] != "Глаша" || all.Alarms[1]["owner"] != "Федя" || all.Alarms[2]["owner"] != nil {
		t.Fatalf("all: %+v", all.Alarms)
	}
	mine := a.run(context.Background(), alarmArgs{Action: "list", Mine: true})
	if !mine.Ok || len(mine.Alarms) != 1 || mine.Alarms[0]["id"] != "a1" {
		t.Fatalf("mine: %+v", mine)
	}
	speaker = ""
	if r := a.run(context.Background(), alarmArgs{Action: "list", Mine: true}); r.Ok || r.Error != errWhoseUnknown.Error() {
		t.Fatalf("without a voice: %+v", r)
	}
	// Without People, as before.
	plain := (&ReminderCommander{Send: st.Send, List: st.List}).run(context.Background(), reminderArgs{Action: "list", Mine: true})
	if plain.Ok {
		t.Fatalf("mine without People: %+v", plain)
	}
}

// «Сколько осталось?» — the list says it in the unit that fits (issue #4): seconds under a minute,
// minutes and seconds under ten, whole minutes under an hour, hours and minutes beyond.
func TestTimerListSaysWhatIsLeft(t *testing.T) {
	now := time.Date(2026, 11, 29, 17, 0, 0, 0, time.UTC)
	st := &fakeStation{}
	for id, left := range map[string]time.Duration{"t40s": 40 * time.Second, "t130s": 130 * time.Second,
		"t12m": 12*time.Minute + 20*time.Second, "t80m": 80 * time.Minute} {
		it := item(id, kindTimer)
		it.At = timestamppb.New(now.Add(left))
		st.items = append(st.items, it)
	}
	ringing := item("tring", kindTimer)
	ringing.Ringing = true
	st.items = append(st.items, ringing, item("a1", kindAlarm))
	tc := &TimerCommander{Send: st.Send, List: st.List, Location: time.UTC, Now: func() time.Time { return now }}
	res := tc.run(context.Background(), timerArgs{Action: "list"})
	want := map[string]string{"t40s": "сорок секунд", "t130s": "две минуты десять секунд", "t12m": "двенадцать минут",
		"t80m": "один час двадцать минут"}
	if !res.Ok || len(res.Timers) != 5 {
		t.Fatalf("%+v", res)
	}
	for _, d := range res.Timers {
		id := d["id"].(string)
		if id == "tring" {
			if _, ok := d["left"]; ok {
				t.Errorf("a ringing timer has nothing left: %v", d)
			}
			continue
		}
		if d["left"] != want[id] {
			t.Errorf("%s: left %v, want %q", id, d["left"], want[id])
		}
	}
	// Alarms keep their own list: no left there.
	alarms := (&AlarmCommander{Send: st.Send, List: st.List, Location: time.UTC}).run(context.Background(), alarmArgs{Action: "list"})
	for _, d := range alarms.Alarms {
		if _, ok := d["left"]; ok {
			t.Errorf("alarm with left: %v", d)
		}
	}
}
