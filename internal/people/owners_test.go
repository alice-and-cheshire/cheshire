package people

import (
	"testing"
	"time"
)

func TestScheduleOwners(t *testing.T) {
	dir := t.TempDir()
	o := newScheduleOwners(dir, discardLog())
	now := time.Now()
	o.Set("D", "r1", ScheduleOwner{Person: "p1", Kind: "reminder", Deadline: now.Add(time.Hour), SetAt: now.Add(-2 * time.Minute)})
	o.Set("D", "r2", ScheduleOwner{Person: "p1", Kind: "reminder", Deadline: now.Add(time.Hour), SetAt: now})
	o.Set("D", "t1", ScheduleOwner{Person: "p2", Kind: "timer", Deadline: now.Add(-time.Minute), SetAt: now.Add(-10 * time.Minute)})
	o.Set("D", "a1", ScheduleOwner{Person: "p2", Kind: "alarm", Deadline: now.Add(time.Hour), SetAt: now.Add(-time.Hour)})
	if got := newScheduleOwners(dir, discardLog()).All("D"); len(got) != 4 || got["r1"] != "p1" {
		t.Fatalf("after restart: %v", got)
	}
	// r1 is removed (not in the list, deadline ahead), r2 is fresh, t1 just fired, a1 is in the list.
	o.Prune("D", []string{"a1"}, now, ringStale)
	got := o.All("D")
	if _, ok := got["r1"]; ok || len(got) != 3 {
		t.Fatalf("prune: %v", got)
	}
	o.DropPerson("p2")
	if got := o.All("D"); len(got) != 1 || got["r2"] != "p1" {
		t.Fatalf("dropPerson: %v", got)
	}
}
