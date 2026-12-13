// timers.go: the speaker's schedules and their visible effects: the countdown and flashing on
// the display, events and a fresh list to the hub (it answers "which alarms are set?" and
// drives the HA sensors). The schedule itself is internal/station/timers.
package main

import (
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/alarm"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
)

// setTimer is a hub command: schedule, display, persistence.
func (d *daemon) setTimer(st *stationv1.SetTimer) {
	rec, ok := timers.FromCommand(st, d.now(), d.location())
	if !ok || !d.timers.Add(rec) {
		return
	}
	deadline := rec.Due()
	d.clock.StartTimer(rec.ID, deadline)
	d.sendTimers()
	d.log.Info("timer set", "id", rec.ID, "kind", rec.Kind, "label", rec.Label,
		"at", deadline.Format("2006-01-02 15:04:05"), "weekdays", rec.Weekdays)
}

// cancelTimer removes by id (empty = all): the schedule, the display, the file and the ring, if
// it is the one ringing. The schedule is removed before the ring: AlarmStopped must not
// promise a next time of a cancelled series.
func (d *daemon) cancelTimer(id string) {
	d.timers.Cancel(id)
	d.clock.CancelTimer(id)
	if !d.ringer.Stop(id, alarm.ByHub) {
		d.sendTimers() // otherwise the list would have gone out from ringStopped
	}
}

// timerFired is a firing: the ring, the display, an event to the hub and a fresh list (a one-off
// left it, a repeat moved to the next time).
func (d *daemon) timerFired(rec timers.Record) {
	d.clock.TimerFired(rec.Kind)
	d.clock.CancelTimer(rec.ID)
	if next, ok := d.timers.Get(rec.ID); ok {
		d.clock.StartTimer(rec.ID, next.Due())
	}
	d.startRing(rec)
	d.sendTimerFired(rec, true)
	d.sendTimers()
}

// loadTimers runs at start: sets the alarms from timers.json,
// "wakes" ones missed recently (up to an hour) right away, drops the old ones.
func (d *daemon) loadTimers() {
	active, missed, err := d.timers.Restore()
	if err != nil {
		d.log.Warn("alarms: cannot read persistence", "err", err)
		return
	}
	for _, r := range active {
		d.clock.StartTimer(r.ID, r.Due())
	}
	// The latest of the missed ones rings: it is closest to "now", the hub learns about the rest
	// from events.
	for i, r := range missed {
		d.log.Warn("alarm missed during reboot", "id", r.ID, "label", r.Label)
		d.clock.TimerFired(r.Kind)
		ring := i == len(missed)-1
		if ring {
			d.startRing(r)
		}
		d.sendTimerFired(r, ring)
	}
	if len(active)+len(missed) > 0 {
		d.log.Info("alarms loaded from persistence", "active", len(active), "missed", len(missed))
		d.sendTimers()
	}
}

func (d *daemon) sendTimerFired(r timers.Record, ringing bool) {
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_TimerFired{TimerFired: &stationv1.TimerFired{
		TimerId: r.ID, Label: r.Label, Kind: r.Kind, Ringing: ringing, Snoozed: r.Snooze != 0,
	}}})
}

func (d *daemon) sendTimers() {
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_Timers{Timers: d.listedTimers()}})
}
