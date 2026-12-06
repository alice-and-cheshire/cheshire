package timers

import (
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func berlin(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

const sevenAM = 7 * 3600

func TestNormalizeWeekdays(t *testing.T) {
	if got := NormalizeWeekdays([]uint32{5, 1, 0, 8, 1, 3}); !slices.Equal(got, []int{1, 3, 5}) {
		t.Fatalf("%v", got)
	}
	if NormalizeWeekdays([]uint32{0, 9}) != nil {
		t.Fatal("garbage means a one-off")
	}
}

func TestNextOccurrenceWeekdays(t *testing.T) {
	loc := berlin(t)
	// Friday 2026-11-27, 08:00: weekdays at seven → Monday the 30th.
	fri := time.Date(2026, 11, 27, 8, 0, 0, 0, loc)
	got := NextOccurrence(fri, []int{1, 2, 3, 4, 5}, sevenAM, loc)
	if want := time.Date(2026, 11, 30, 7, 0, 0, 0, loc); !got.Equal(want) {
		t.Fatalf("after Friday %v, want %v", got, want)
	}
	// Still before seven on Friday: today.
	early := time.Date(2026, 11, 27, 6, 59, 0, 0, loc)
	if got := NextOccurrence(early, []int{5}, sevenAM, loc); !got.Equal(time.Date(2026, 11, 27, 7, 0, 0, 0, loc)) {
		t.Fatalf("today: %v", got)
	}
	// Exactly on time means strictly after: a week later.
	at := time.Date(2026, 11, 27, 7, 0, 0, 0, loc)
	if got := NextOccurrence(at, []int{5}, sevenAM, loc); !got.Equal(time.Date(2026, 12, 4, 7, 0, 0, 0, loc)) {
		t.Fatalf("week: %v", got)
	}
	// Sunday is ISO 7.
	if got := NextOccurrence(at, []int{7}, sevenAM, loc); !got.Equal(time.Date(2026, 11, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("Sunday: %v", got)
	}
	if !NextOccurrence(at, nil, sevenAM, loc).IsZero() {
		t.Fatal("no days, nothing")
	}
}

// Switch to summer time (29 March 2026, 02:00 → 03:00 in Berlin): "every day at seven"
// stays at seven local time although the day is shorter; the nonexistent 02:30 rings at 03:30.
func TestNextOccurrenceAcrossDST(t *testing.T) {
	loc := berlin(t)
	every := []int{1, 2, 3, 4, 5, 6, 7}
	sat := time.Date(2026, 3, 28, 7, 0, 0, 0, loc)
	sun := NextOccurrence(sat, every, sevenAM, loc)
	if h, m, _ := sun.In(loc).Clock(); h != 7 || m != 0 || sun.Sub(sat) != 23*time.Hour {
		t.Fatalf("Sunday in spring: %v (after %v)", sun, sun.Sub(sat))
	}
	gap := NextOccurrence(sat, []int{7}, 2*3600+30*60, loc)
	if h, m, _ := gap.In(loc).Clock(); h != 3 || m != 30 || gap.In(loc).Day() != 29 {
		t.Fatalf("time in the switch gap: %v", gap)
	}
	// In autumn (25 October 2026) the day is an hour longer, and the alarm is still at seven.
	oct := time.Date(2026, 10, 24, 7, 0, 0, 0, loc)
	next := NextOccurrence(oct, every, sevenAM, loc)
	if h, _, _ := next.In(loc).Clock(); h != 7 || next.Sub(oct) != 25*time.Hour {
		t.Fatalf("autumn: %v after %v", next, next.Sub(oct))
	}
}

// SetTimer.weekdays: the time of day comes from at in the station's zone; an at in the past of a repeat
// just means the next time.
func TestFromCommandRepeating(t *testing.T) {
	loc := berlin(t)
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, loc) // Sunday
	st := &stationv1.SetTimer{TimerId: "w", Kind: KindTimer, Weekdays: []uint32{1, 3},
		When: &stationv1.SetTimer_At{At: timestamppb.New(time.Date(2026, 11, 29, 7, 30, 0, 0, loc))}}
	rec, ok := FromCommand(st, now, loc)
	if !ok || rec.Kind != KindAlarm || !slices.Equal(rec.Weekdays, []int{1, 3}) || rec.TimeOfDay != 7*3600+30*60 {
		t.Fatalf("%+v %v", rec, ok)
	}
	if want := time.Date(2026, 11, 30, 7, 30, 0, 0, loc); !rec.Due().Equal(want) {
		t.Fatalf("first time %v, want %v", rec.Due(), want)
	}
	// at in the future but not on one of the days: the nearest matching day not earlier than at.
	st.When = &stationv1.SetTimer_At{At: timestamppb.New(time.Date(2026, 12, 1, 7, 30, 0, 0, loc))} // Tuesday
	rec, _ = FromCommand(st, now, loc)
	if want := time.Date(2026, 12, 2, 7, 30, 0, 0, loc); !rec.Due().Equal(want) {
		t.Fatalf("from Tuesday %v, want %v", rec.Due(), want)
	}
	info := rec.Info()
	if !slices.Equal(info.Weekdays, []uint32{1, 3}) || !info.At.AsTime().Equal(rec.Due()) {
		t.Fatalf("TimerInfo %v", info)
	}
}

func newBerlinTest(t *testing.T, now time.Time) (*Scheduler, *bubbleClock, *Store, *firedLog) {
	t.Helper()
	clk := newBubbleClock(now)
	store := NewStore(filepath.Join(t.TempDir(), "timers.json"))
	fired := &firedLog{}
	s := NewScheduler(store, clk.Now, Hooks{Fired: fired.add})
	s.SetLocation(berlin(t))
	return s, clk, store, fired
}

// A repeat that fired moves to the next day in the list right away, and the file remembers it.
func TestRepeatingAlarmRearms(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loc := berlin(t)
		start := time.Date(2026, 11, 27, 6, 0, 0, 0, loc) // Friday
		s, clk, store, fired := newBerlinTest(t, start)
		rec := Record{ID: "wd", Kind: KindAlarm, Weekdays: []int{1, 5}, TimeOfDay: sevenAM,
			At: time.Date(2026, 11, 27, 7, 0, 0, 0, loc).Unix()}
		if !s.Add(rec) {
			t.Fatal("not set")
		}
		clk.Advance(time.Hour)
		if len(fired.all()) != 1 || fired.all()[0].Snooze != 0 {
			t.Fatalf("fired %v", fired.all())
		}
		got, ok := s.Get("wd")
		if want := time.Date(2026, 11, 30, 7, 0, 0, 0, loc); !ok || !got.Due().Equal(want) {
			t.Fatalf("next %v, want %v", got.Due(), want)
		}
		if recs, _ := store.Load(); len(recs) != 1 || recs[0].At != got.At || !slices.Equal(recs[0].Weekdays, []int{1, 5}) {
			t.Fatalf("in the file %v", recs)
		}
		clk.Advance(3 * 24 * time.Hour)
		if len(fired.all()) != 2 {
			t.Fatalf("Monday: %v", fired.all())
		}
		s.Cancel("wd")
		clk.Advance(30 * 24 * time.Hour)
		if len(fired.all()) != 2 || len(s.List()) != 0 {
			t.Fatal("cancel removes the whole series")
		}
	})
}

// A snoozed one-off rings again and disappears; a snoozed repeat returns the series to its time.
func TestSnooze(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loc := berlin(t)
		start := time.Date(2026, 11, 27, 7, 0, 0, 0, loc)
		s, clk, store, fired := newBerlinTest(t, start)
		one := Record{ID: "one", Kind: KindAlarm, At: start.Unix(), Label: "подъём"}
		if !s.Snooze(one, start.Add(9*time.Minute)) {
			t.Fatal("not snoozed")
		}
		if recs, _ := store.Load(); len(recs) != 1 || recs[0].Snooze == 0 {
			t.Fatalf("snoozed alarm not saved: %v", recs)
		}
		if info := s.Listed().Timers[0]; !info.At.AsTime().Equal(start.Add(9 * time.Minute)) {
			t.Fatalf("hub got at %v", info.At.AsTime())
		}
		clk.Advance(9 * time.Minute)
		if len(fired.all()) != 1 || fired.all()[0].Snooze == 0 || fired.all()[0].Label != "подъём" {
			t.Fatalf("snoozed: %v", fired.all())
		}
		if len(s.List()) != 0 {
			t.Fatal("the one-off stayed after the snoozed ring")
		}

		series := Record{ID: "wd", Kind: KindAlarm, Weekdays: []int{5}, TimeOfDay: sevenAM,
			At: time.Date(2026, 12, 4, 7, 0, 0, 0, loc).Unix()}
		s.Add(series)
		s.Snooze(series, clk.Now().Add(9*time.Minute))
		if l := s.List(); len(l) != 1 || l[0].Snooze == 0 || l[0].At != series.At {
			t.Fatalf("series with a snoozed ring: %v", l)
		}
		clk.Advance(9 * time.Minute)
		if len(fired.all()) != 2 || fired.all()[1].Snooze == 0 {
			t.Fatalf("snoozed repeat: %v", fired.all())
		}
		if got, ok := s.Get("wd"); !ok || got.Snooze != 0 || got.At != series.At {
			t.Fatalf("series after the snoozed ring: %+v %v", got, ok)
		}
		if s.Snooze(series, clk.Now().Add(-time.Second)) {
			t.Fatal("snoozed into the past")
		}
	})
}

// Reboot: a missed repeat rings (if recent) and moves to the next time instead of being dropped.
func TestRestoreRepeating(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loc := berlin(t)
		now := time.Date(2026, 11, 30, 7, 20, 0, 0, loc) // Monday
		dir := t.TempDir()
		store := NewStore(filepath.Join(dir, "timers.json"))
		if err := store.Save([]Record{
			{ID: "recent", Kind: KindAlarm, Weekdays: []int{1}, TimeOfDay: sevenAM, At: time.Date(2026, 11, 30, 7, 0, 0, 0, loc).Unix()},
			{ID: "old", Kind: KindAlarm, Weekdays: []int{6}, TimeOfDay: sevenAM, At: time.Date(2026, 11, 21, 7, 0, 0, 0, loc).Unix()},
		}); err != nil {
			t.Fatal(err)
		}
		clk := newBubbleClock(now)
		s := NewScheduler(store, clk.Now, Hooks{})
		s.SetLocation(loc)
		active, missed, err := s.Restore()
		if err != nil || len(missed) != 1 || missed[0].ID != "recent" || len(active) != 2 {
			t.Fatalf("active %v missed %v err %v", active, missed, err)
		}
		if r, _ := s.Get("recent"); !r.Due().Equal(time.Date(2026, 12, 7, 7, 0, 0, 0, loc)) {
			t.Fatalf("recent → %v", r.Due())
		}
		if r, _ := s.Get("old"); !r.Due().Equal(time.Date(2026, 12, 5, 7, 0, 0, 0, loc)) {
			t.Fatalf("old → %v", r.Due())
		}
	})
}
