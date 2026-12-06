package timers

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// bubbleClock is "now" inside the synctest bubble, shifted to base: bubble time only moves
// when all its goroutines are blocked, so Advance is instant, and the scheduler's time.AfterFunc
// fires exactly on time. Created inside synctest.Test.
type bubbleClock struct{ base, start time.Time }

func newBubbleClock(base time.Time) *bubbleClock {
	return &bubbleClock{base: base, start: time.Now()}
}

func (c *bubbleClock) Now() time.Time { return c.base.Add(time.Since(c.start)) }

// Advance lives through d: due timers fire, and their goroutines run to completion.
func (c *bubbleClock) Advance(d time.Duration) { synctest.Sleep(d) }

var t0 = time.Date(2026, 11, 29, 7, 0, 0, 0, time.UTC)

// firedLog records what fired: the hook is called from the timer goroutine.
type firedLog struct {
	mu   sync.Mutex
	recs []Record
}

func (f *firedLog) add(r Record) { f.mu.Lock(); f.recs = append(f.recs, r); f.mu.Unlock() }

func (f *firedLog) all() []Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Record(nil), f.recs...)
}

func newTest(t *testing.T) (*Scheduler, *bubbleClock, *Store, *firedLog) {
	t.Helper()
	clk := newBubbleClock(t0)
	store := NewStore(filepath.Join(t.TempDir(), "timers.json"))
	fired := &firedLog{}
	s := NewScheduler(store, clk.Now, Hooks{Fired: fired.add})
	return s, clk, store, fired
}

func TestFromCommandInfersKind(t *testing.T) {
	cases := []struct {
		name string
		st   *stationv1.SetTimer
		kind string
		ok   bool
	}{
		{"after → timer", &stationv1.SetTimer{When: &stationv1.SetTimer_After{After: durationpb.New(time.Minute)}}, KindTimer, true},
		{"at without kind → alarm", &stationv1.SetTimer{When: &stationv1.SetTimer_At{At: timestamppb.New(t0.Add(time.Hour))}}, KindAlarm, true},
		{"at + reminder", &stationv1.SetTimer{Kind: KindReminder, When: &stationv1.SetTimer_At{At: timestamppb.New(t0.Add(time.Hour))}}, KindReminder, true},
		{"at + timer → alarm", &stationv1.SetTimer{Kind: KindTimer, When: &stationv1.SetTimer_At{At: timestamppb.New(t0.Add(time.Hour))}}, KindAlarm, true},
		{"after + alarm", &stationv1.SetTimer{Kind: KindAlarm, When: &stationv1.SetTimer_After{After: durationpb.New(time.Minute)}}, KindAlarm, true},
		{"in the past", &stationv1.SetTimer{When: &stationv1.SetTimer_At{At: timestamppb.New(t0.Add(-time.Minute))}}, "", false},
		{"no time", &stationv1.SetTimer{}, "", false},
	}
	for _, c := range cases {
		rec, ok := FromCommand(c.st, t0, time.UTC)
		if ok != c.ok || (ok && rec.Kind != c.kind) {
			t.Errorf("%s: %+v ok=%v", c.name, rec, ok)
		}
	}
}

func TestFiresAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, clk, _, fired := newTest(t)
		if !s.Add(Record{ID: "t1", Kind: KindTimer, At: t0.Add(90 * time.Second).Unix(), Label: "паста"}) {
			t.Fatal("not set")
		}
		if s.Add(Record{ID: "old", Kind: KindTimer, At: t0.Unix()}) {
			t.Fatal("set in the past")
		}
		clk.Advance(89 * time.Second)
		if len(fired.all()) != 0 {
			t.Fatal("too early")
		}
		clk.Advance(time.Second)
		if len(fired.all()) != 1 || fired.all()[0].Label != "паста" {
			t.Fatalf("fired %v", fired.all())
		}
		if len(s.List()) != 0 {
			t.Fatal("a fired timer stayed in the list")
		}
	})
}

// Timers live in memory, alarms and reminders on disk too.
func TestOnlyAlarmsArePersisted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, store, _ := newTest(t)
		s.Add(Record{ID: "t", Kind: KindTimer, At: t0.Add(time.Minute).Unix()})
		s.Add(Record{ID: "a", Kind: KindAlarm, At: t0.Add(time.Hour).Unix()})
		s.Add(Record{ID: "r", Kind: KindReminder, At: t0.Add(2 * time.Hour).Unix()})
		recs, err := store.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) != 2 || recs[0].ID != "a" || recs[1].ID != "r" {
			t.Fatalf("in the file %v", recs)
		}
		if n := len(s.Listed().GetTimers()); n != 3 {
			t.Fatalf("hub got %d", n)
		}
	})
}

func TestCancelByIDAndAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, clk, store, fired := newTest(t)
		s.Add(Record{ID: "a", Kind: KindAlarm, At: t0.Add(time.Hour).Unix()})
		s.Add(Record{ID: "b", Kind: KindAlarm, At: t0.Add(2 * time.Hour).Unix()})
		s.Add(Record{ID: "t", Kind: KindTimer, At: t0.Add(time.Minute).Unix()})
		s.Cancel("a")
		if got := s.List(); len(got) != 2 || got[0].ID != "t" || got[1].ID != "b" {
			t.Fatalf("after cancelling a: %v", got)
		}
		s.Cancel("")
		if len(s.List()) != 0 {
			t.Fatal("cancel all")
		}
		clk.Advance(3 * time.Hour)
		if len(fired.all()) != 0 {
			t.Fatalf("cancelled ones fired: %v", fired.all())
		}
		if recs, _ := store.Load(); len(recs) != 0 {
			t.Fatalf("left in the file %v", recs)
		}
	})
}

// Replacement by ID: only the new one rings.
func TestReplaceByID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, clk, _, fired := newTest(t)
		s.Add(Record{ID: "x", Kind: KindTimer, At: t0.Add(time.Minute).Unix(), Label: "old"})
		s.Add(Record{ID: "x", Kind: KindTimer, At: t0.Add(2 * time.Minute).Unix(), Label: "new"})
		clk.Advance(3 * time.Minute)
		if len(fired.all()) != 1 || fired.all()[0].Label != "new" {
			t.Fatalf("fired %v", fired.all())
		}
	})
}

// After a reboot: future ones are set, ones missed by up to an hour ring right away, older ones are forgotten.
func TestRestoreAfterReboot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(filepath.Join(dir, "timers.json"))
		if err := store.Save([]Record{
			{ID: "future", Kind: KindAlarm, At: t0.Add(time.Hour).Unix()},
			{ID: "missed", Kind: KindAlarm, At: t0.Add(-30 * time.Minute).Unix()},
			{ID: "ancient", Kind: KindReminder, At: t0.Add(-2 * time.Hour).Unix()},
		}); err != nil {
			t.Fatal(err)
		}
		clk := newBubbleClock(t0)
		fired := &firedLog{}
		s := NewScheduler(store, clk.Now, Hooks{Fired: fired.add})
		active, missed, err := s.Restore()
		if err != nil {
			t.Fatal(err)
		}
		if len(active) != 1 || active[0].ID != "future" || len(missed) != 1 || missed[0].ID != "missed" {
			t.Fatalf("active %v missed %v", active, missed)
		}
		if recs, _ := store.Load(); len(recs) != 1 || recs[0].ID != "future" {
			t.Fatalf("file after load: %v", recs)
		}
		clk.Advance(time.Hour)
		if got := fired.all(); len(got) != 1 || got[0].ID != "future" {
			t.Fatalf("fired %v", got)
		}
	})
}

func TestRestoreWithoutFileOrBroken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, store, _ := newTest(t)
		if a, m, err := s.Restore(); err != nil || len(a)+len(m) != 0 {
			t.Fatalf("without a file: %v %v %v", a, m, err)
		}
		if err := os.WriteFile(store.path, []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Restore(); err == nil {
			t.Fatal("a broken file was read silently")
		}
		if a, m, err := NewScheduler(nil, nil, Hooks{}).Restore(); err != nil || a != nil || m != nil {
			t.Fatal("without a store")
		}
	})
}

// A file in cheshired's old format is read as is.
func TestStoreReadsLegacyFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timers.json")
	legacy := `[
 {
  "id": "a1",
  "kind": "alarm",
  "at": 1795935600,
  "label": "подъём"
 }
]`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	recs, err := NewStore(path).Load()
	if err != nil || len(recs) != 1 || recs[0].Label != "подъём" || recs[0].At != 1795935600 {
		t.Fatalf("%v %v", recs, err)
	}
	if NewStore("").path != DefaultPath {
		t.Fatal("default path")
	}
}
