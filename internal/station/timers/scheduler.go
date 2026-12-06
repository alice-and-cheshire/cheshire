// scheduler.go: firing by the clock: time.AfterFunc, with a replaceable "now" (now),
// because tests need their own dates (summer time, days of week). "Overslept by an hour",
// "rings in a week" and cancelling are tested without waiting, in a testing/synctest bubble.
package timers

import (
	"sort"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// MissedGrace: an alarm missed because of a reboot by less than this rings
// right away: it matters more than silence after a reboot. Older ones are dropped.
const MissedGrace = time.Hour

// Hooks is the reaction to a firing. Called from the timer goroutine, without the scheduler's locks:
// it may call the scheduler's methods.
type Hooks struct {
	Fired func(Record)
}

// Scheduler holds the active schedules.
type Scheduler struct {
	store *Store
	now   func() time.Time
	hooks Hooks
	// loc is the station's zone for weekday repeats; nil means the system zone.
	loc *time.Location

	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	rec   Record
	timer *time.Timer
}

// NewScheduler: store may be nil (no persistence), now may be nil (time.Now).
func NewScheduler(store *Store, now func() time.Time, hooks Hooks) *Scheduler {
	if now == nil {
		now = time.Now
	}
	return &Scheduler{store: store, now: now, hooks: hooks, entries: map[string]*entry{}}
}

// SetLocation sets the station's zone in which alarms repeat (nil means the system zone).
// Called before the first Add.
func (s *Scheduler) SetLocation(loc *time.Location) {
	s.mu.Lock()
	s.loc = loc
	s.mu.Unlock()
}

func (s *Scheduler) location() *time.Location {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loc == nil {
		return time.Local
	}
	return s.loc
}

// FromCommand makes a schedule from a hub command. false if no time is set or it has passed.
// "at" without kind is an alarm: that is how the hub sets "wake me at seven". With weekdays the time
// sets the time of day in zone loc, and the first ring is the nearest matching day not earlier than that time
// (a past "today at seven" of a repeat means "next time at seven").
func FromCommand(st *stationv1.SetTimer, now time.Time, loc *time.Location) (Record, bool) {
	var deadline time.Time
	switch {
	case st.GetAfter() != nil:
		deadline = now.Add(st.GetAfter().AsDuration())
	case st.GetAt() != nil:
		deadline = st.GetAt().AsTime()
	}
	if deadline.IsZero() {
		return Record{}, false
	}
	kind := st.GetKind()
	if kind == "" {
		kind = KindTimer
	}
	if kind == KindTimer && st.GetAt() != nil {
		kind = KindAlarm
	}
	rec := Record{ID: st.TimerId, Kind: kind, At: deadline.Unix(), Label: st.Label}
	if days := NormalizeWeekdays(st.GetWeekdays()); len(days) > 0 {
		if loc == nil {
			loc = time.Local
		}
		if rec.Kind == KindTimer {
			rec.Kind = KindAlarm // a repeat survives a reboot, a timer does not
		}
		rec.Weekdays, rec.TimeOfDay = days, timeOfDay(deadline.In(loc))
		after := deadline.Add(-time.Second)
		if !after.After(now) {
			after = now
		}
		rec.At = NextOccurrence(after, days, rec.TimeOfDay, loc).Unix()
		return rec, true
	}
	if !deadline.After(now) {
		return Record{}, false
	}
	return rec, true
}

// Add sets a schedule (one with the same ID is replaced). false if its time has passed.
func (s *Scheduler) Add(rec Record) bool {
	delay := rec.Due().Sub(s.now())
	if delay <= 0 {
		return false
	}
	s.mu.Lock()
	if old, ok := s.entries[rec.ID]; ok {
		old.timer.Stop()
	}
	e := &entry{rec: rec}
	e.timer = time.AfterFunc(delay, func() { s.fire(e) })
	s.entries[rec.ID] = e
	s.mu.Unlock()
	if rec.persistent() {
		s.persist()
	}
	return true
}

// fire is a firing. A timer removed or replaced after its call started
// stays silent: entry is compared by pointer. A repeat moves to the next time right away: the ring
// is still going while the hub's list already shows tomorrow's alarm. Fired gets the record that fired
// as is: Snooze ≠ 0 means a snoozed ring.
func (s *Scheduler) fire(e *entry) {
	loc := s.location()
	s.mu.Lock()
	if s.entries[e.rec.ID] != e {
		s.mu.Unlock()
		return
	}
	delete(s.entries, e.rec.ID)
	next, keep := e.rec.afterFire(s.now(), loc)
	s.mu.Unlock()
	if !keep || !s.Add(next) {
		s.persist()
	}
	if s.hooks.Fired != nil {
		s.hooks.Fired(e.rec)
	}
}

// Snooze postpones the ring of rec until until: for a repeat the series stays and the snoozed ring
// goes before it; a one-off is set again. false if until has passed.
func (s *Scheduler) Snooze(rec Record, until time.Time) bool {
	s.mu.Lock()
	if e, ok := s.entries[rec.ID]; ok {
		rec = e.rec // the series may have moved to the next time already
	}
	s.mu.Unlock()
	rec.Snooze = until.Unix()
	return s.Add(rec)
}

// Get returns a schedule by id.
func (s *Scheduler) Get(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok {
		return Record{}, false
	}
	return e.rec, true
}

// Cancel removes a schedule by id; an empty id removes all.
func (s *Scheduler) Cancel(id string) {
	s.mu.Lock()
	for key, e := range s.entries {
		if id == "" || key == id {
			e.timer.Stop()
			delete(s.entries, key)
		}
	}
	s.mu.Unlock()
	s.persist()
}

// List returns the active schedules by time.
func (s *Scheduler) List() []Record {
	s.mu.Lock()
	out := make([]Record, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e.rec)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].due() != out[j].due() {
			return out[i].due() < out[j].due()
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Listed is the list for the hub (TimersListed): it answers "which alarms are set?".
func (s *Scheduler) Listed() *stationv1.TimersListed {
	out := &stationv1.TimersListed{}
	for _, r := range s.List() {
		out.Timers = append(out.Timers, r.Info())
	}
	return out
}

// Info is a schedule for the hub (TimerInfo): at is when it rings.
func (r Record) Info() *stationv1.TimerInfo {
	ti := &stationv1.TimerInfo{Id: r.ID, Kind: r.Kind, At: timestamppb.New(r.Due()), Label: r.Label}
	for _, d := range r.Weekdays {
		ti.Weekdays = append(ti.Weekdays, uint32(d))
	}
	return ti
}

// Restore runs at start and sets the saved schedules. Future ones are set, ones missed by no
// more than MissedGrace are returned in missed (ringing them right away is the caller's job),
// older ones are dropped. A repeat is never dropped: a missed one moves to the
// next time. The file is rewritten without what is done.
func (s *Scheduler) Restore() (active, missed []Record, err error) {
	if s.store == nil {
		return nil, nil, nil
	}
	recs, err := s.store.Load()
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	loc := s.location()
	for _, r := range recs {
		left := r.Due().Sub(now)
		if left > 0 {
			if s.Add(r) {
				active = append(active, r)
			}
			continue
		}
		if left > -MissedGrace {
			missed = append(missed, r)
		}
		if next, keep := r.afterFire(now, loc); keep && s.Add(next) {
			active = append(active, next)
		}
	}
	s.persist()
	return active, missed, nil
}

func (s *Scheduler) persist() {
	if s.store == nil {
		return
	}
	_ = s.store.Save(s.List())
}
