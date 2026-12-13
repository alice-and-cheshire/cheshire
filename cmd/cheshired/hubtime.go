// hubtime.go: the hub's clock and zone on the station (issue #6). The spoken time is the hub's,
// the clock display was the station's own: a clock nobody keeps right and a zone configured
// separately (CHESHIRE_TZ). Now the hub's Welcome sets both: its time zone for the display and the
// alarms, its server_time (every pulse) for the clock face when the station's clock is off.
package main

import (
	"time"
)

// serverTime is session.Config.ServerTime: the hub's clock of a Welcome.
func (d *daemon) serverTime(t time.Time) {
	if corr, ok := d.hubTime.Observe(t); ok {
		d.clock.SetFaceCorrection(corr)
	}
}

// hubZone is Welcome.time_zone: the home's zone wins over the station's own (-tz), so that the
// display and repeating alarms agree with what the hub says. An empty or unknown zone keeps the
// station's.
func (d *daemon) hubZone(name string) {
	if name == "" {
		return
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		d.log.Warn("hub time zone unknown, keeping the station's", "tz", name, "err", err)
		return
	}
	d.mu.Lock()
	prev := d.loc
	d.loc = loc
	d.mu.Unlock()
	if prev != nil && prev.String() == loc.String() {
		return
	}
	if prev != nil {
		d.log.Warn("station time zone differs from the hub's: using the hub's", "station", prev.String(), "hub", name)
	} else {
		d.log.Info("time zone from the hub", "tz", name)
	}
	d.timers.SetLocation(loc)
	d.clock.SetLocation(loc)
}

// location is the station's zone now (the hub's once it said so); nil means the system zone.
func (d *daemon) location() *time.Location {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.loc
}
