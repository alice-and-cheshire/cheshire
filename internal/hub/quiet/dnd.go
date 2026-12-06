// dnd.go — do-not-disturb on a station (the owner's decision: off by default, a switch only). It is
// turned on with the switch in HA and the UI, by voice («Алиса, не беспокоить») and, if set, by the
// CHESHIRE_DND_SCHEDULE schedule: the schedule only flips the switch at the window boundaries, so it
// can be turned off by hand in the middle of the night.
//
// While it is on: HA notifications, announcements and intercom do not play (they go to the log and
// the metric); alarms, timers and reminders play; the volume is no higher than
// CHESHIRE_DND_VOLUME: it is set when turning on and restored when turning off, unless it was
// touched in between. The firmware has no "dim the ring" scene (internal/station/leds), so the
// ring stays as it is.
package quiet

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

// DefaultVolumeCap — the volume ceiling at night if CHESHIRE_DND_VOLUME is not set or outside 1..100.
const DefaultVolumeCap = 25

// dndScheduleEvery — how often the schedule looks at the clock.
const dndScheduleEvery = 30 * time.Second

// dndStation — one station's mode; under dndState.mu.
type dndStation struct {
	on bool
	// known — the mode was set since the hub started (switch, voice, schedule): HA's retained state
	// after a restart no longer overwrites it.
	known bool
	// saved — the volume before the ceiling, capped — the ceiling set; 0 means no ceiling was set.
	saved, capped uint32
	// pendingCap — the volume was unknown when turning on: the ceiling comes with the first report.
	pendingCap bool
}

type dndState struct {
	mu  sync.Mutex
	dev map[string]*dndStation
}

func (d *dndState) get(device string) *dndStation {
	if d.dev == nil {
		d.dev = map[string]*dndStation{}
	}
	s := d.dev[device]
	if s == nil {
		s = &dndStation{}
		d.dev[device] = s
	}
	return s
}

// DNDOn — do-not-disturb is on at the station.
func (q *Quiet) DNDOn(deviceID string) bool {
	q.dnd.mu.Lock()
	defer q.dnd.mu.Unlock()
	return q.dnd.get(deviceID).on
}

// dndVolume — the volume ceiling.
func (q *Quiet) dndVolume() uint32 {
	if q.volumeCap <= 0 || q.volumeCap > 100 {
		return DefaultVolumeCap
	}
	return uint32(q.volumeCap)
}

// SetDND — turns the mode on or off; source — switch | voice | ui | tool | schedule | restore (log).
// The same mode again does nothing. The error is Russian: the UI shows it verbatim.
func (q *Quiet) SetDND(ctx context.Context, deviceID string, on bool, source string) error {
	st := q.reg.Get(deviceID)
	if st == nil {
		return fmt.Errorf("нет такой станции: %s", deviceID)
	}
	q.dnd.mu.Lock()
	s := q.dnd.get(deviceID)
	if source == "restore" && s.known {
		q.dnd.mu.Unlock()
		return nil
	}
	changed := s.on != on
	s.on, s.known = on, true
	var setTo *uint32
	if changed {
		setTo = q.dndVolumeLocked(deviceID, s, on)
	}
	q.dnd.mu.Unlock()
	q.host.DND(deviceID, on)
	q.metrics.Features().SetDND(ctx, st.Name, on)
	if !changed {
		return nil
	}
	if setTo != nil {
		q.sendVolume(deviceID, *setTo)
	}
	q.log.InfoContext(ctx, "do not disturb", "device", deviceID, "on", on, "source", source)
	return nil
}

// dndVolumeLocked — what volume to set when the mode changes; nil means none. Under dnd.mu.
func (q *Quiet) dndVolumeLocked(deviceID string, s *dndStation, on bool) *uint32 {
	level, known := q.host.Volume(deviceID)
	limit := q.dndVolume()
	if on {
		s.pendingCap = !known
		if known && level > limit {
			s.saved, s.capped = level, limit
			return &limit
		}
		return nil
	}
	s.pendingCap = false
	saved, capped := s.saved, s.capped
	s.saved, s.capped = 0, 0
	// The volume is restored only if nobody changed it: «громче» at night is the person's decision.
	if capped != 0 && known && level == capped {
		return &saved
	}
	return nil
}

// OnVolume — the station reported its volume: if the mode was turned on blind, now the ceiling.
func (q *Quiet) OnVolume(deviceID string, level uint32) {
	q.dnd.mu.Lock()
	s := q.dnd.get(deviceID)
	if !s.on || !s.pendingCap {
		q.dnd.mu.Unlock()
		return
	}
	s.pendingCap = false
	limit := q.dndVolume()
	if level <= limit {
		q.dnd.mu.Unlock()
		return
	}
	s.saved, s.capped = level, limit
	q.dnd.mu.Unlock()
	q.sendVolume(deviceID, limit)
}

func (q *Quiet) sendVolume(deviceID string, level uint32) {
	err := q.host.Send(deviceID, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{Change: &stationv1.SetVolume_Level{Level: level}}},
	}}})
	if err != nil {
		q.log.Warn("do not disturb: volume not set", "device", deviceID, "level", level, "err", err)
	}
}

// Window — a schedule window in minutes from midnight; across midnight From > To.
type Window struct{ From, To int }

func (w Window) contains(t time.Time) bool {
	m := t.Hour()*60 + t.Minute()
	if w.From <= w.To {
		return m >= w.From && m < w.To
	}
	return m >= w.From || m < w.To
}

func (w Window) String() string {
	return fmt.Sprintf("%02d:%02d-%02d:%02d", w.From/60, w.From%60, w.To/60, w.To%60)
}

// dndWindowFor — the station's window by room, name or device_id.
func (q *Quiet) dndWindowFor(st *stations.Station) (Window, bool) {
	for _, k := range []string{st.DeviceID, st.Room, st.Name} {
		if w, ok := q.schedule[strings.ToLower(k)]; ok && k != "" {
			return w, true
		}
	}
	return Window{}, false
}

// Start — the schedule flips the switch at window boundaries. A hub that comes up in the middle of a
// window turns the mode on at once; outside a window it touches nothing at start.
func (q *Quiet) Start(ctx context.Context) {
	if len(q.schedule) == 0 {
		return
	}
	go func() {
		last := map[string]bool{}
		t := time.NewTicker(dndScheduleEvery)
		defer t.Stop()
		for {
			q.dndTick(ctx, last, q.host.Now())
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// dndTick — one look at the clock; last — whether the window was on last time.
func (q *Quiet) dndTick(ctx context.Context, last map[string]bool, now time.Time) {
	for _, st := range q.reg.List() {
		w, ok := q.dndWindowFor(st)
		if !ok {
			continue
		}
		in := w.contains(now)
		prev, seen := last[st.DeviceID]
		last[st.DeviceID] = in
		if (!seen && in) || (seen && prev != in) {
			_ = q.SetDND(ctx, st.DeviceID, in, "schedule")
		}
	}
}

// DNDView — the station's mode for the UI: the volume ceiling and the schedule window ("" — none).
func (q *Quiet) DNDView(st *stations.Station) (volumeCap uint32, schedule string) {
	if w, ok := q.dndWindowFor(st); ok {
		schedule = w.String()
	}
	return q.dndVolume(), schedule
}
