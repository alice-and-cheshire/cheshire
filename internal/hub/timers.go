// timers.go — the mirror of station schedules (timers/alarms/reminders): stations send
// TimersListed on Connect and after every change, the hub answers «какие будильники?» from the
// fresh list and announces firings by type.
package hub

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"google.golang.org/protobuf/proto"
)

// timers — the mirror: device_id → the station's active schedules.
type timers struct {
	mu   sync.Mutex
	byID map[string][]*stationv1.TimerInfo
}

// store remembers the list; false means it is the same as before. A station does not have to send
// only changes (old firmware sends it on every keepalive, once every 30 s: 10 thousand log lines in
// three days and five retained publications at a time).
func (t *timers) store(deviceID string, list *stationv1.TimersListed) bool {
	next := slices.Clone(list.GetTimers())
	slices.SortFunc(next, func(a, b *stationv1.TimerInfo) int { return cmp.Compare(a.GetId(), b.GetId()) })
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, known := t.byID[deviceID]
	t.byID[deviceID] = next
	return !known || !slices.EqualFunc(prev, next, sameTimer)
}

func sameTimer(a, b *stationv1.TimerInfo) bool {
	return a.GetId() == b.GetId() && a.GetKind() == b.GetKind() && a.GetLabel() == b.GetLabel() &&
		a.GetAt().AsTime().Equal(b.GetAt().AsTime()) && a.GetRinging() == b.GetRinging() &&
		slices.Equal(a.GetWeekdays(), b.GetWeekdays())
}

// update — replaces schedule id with what fn returns (nil removes it); false means it was not there.
func (t *timers) update(deviceID, id string, fn func(*stationv1.TimerInfo) *stationv1.TimerInfo) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	list := t.byID[deviceID]
	i := slices.IndexFunc(list, func(ti *stationv1.TimerInfo) bool { return ti.GetId() == id })
	if i < 0 {
		return false
	}
	next := slices.Clone(list)
	if ti := fn(next[i]); ti != nil {
		next[i] = ti
	} else {
		next = slices.Delete(next, i, i+1)
	}
	t.byID[deviceID] = next
	return true
}

// all — all of the station's schedules.
func (t *timers) all(deviceID string) []*stationv1.TimerInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.byID[deviceID])
}

func (t *timers) list(deviceID, kind string) []*stationv1.TimerInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*stationv1.TimerInfo
	for _, ti := range t.byID[deviceID] {
		if ti.GetKind() == kind {
			out = append(out, ti)
		}
	}
	return out
}

// onTimersListed — the station sent its list: remember it, publish it to HA's MQTT sensors, learn
// from it what is ringing (alarms.go).
func (sc *schedules) onTimersListed(ctx context.Context, st *stations.Station, list *stationv1.TimersListed) {
	deviceID := st.DeviceID
	sc.ringingFromList(ctx, st, list)
	ids := make([]string, 0, len(list.GetTimers()))
	for _, t := range list.GetTimers() {
		ids = append(ids, t.GetId())
	}
	sc.people.Owners.Prune(deviceID, ids, time.Now(), ringStale)
	if !sc.timersMirror.store(deviceID, list) {
		return
	}
	sc.ha().Schedules(deviceID, list.GetTimers())
	sc.log.Debug("station schedules", "device", deviceID, "total", len(list.GetTimers()))
}

// cancelKind — removes all schedules of one kind (an HA button): by id from the mirror, so that
// timers do not turn off alarms.
func (sc *schedules) cancelKind(deviceID, kind string) {
	for _, ti := range sc.timersMirror.list(deviceID, kind) {
		_ = sc.send(deviceID, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
			Kind: &stationv1.Command_CancelTimer{CancelTimer: &stationv1.CancelTimer{TimerId: ti.GetId()}},
		}}})
	}
}

// turnTimers — the active schedules of the current turn's station, by kind.
func (sc *schedules) turnTimers(ctx context.Context, kind string) ([]*stationv1.TimerInfo, error) {
	s := turnStation(ctx)
	if s == nil {
		return nil, nil
	}
	// ringing — also from TimerFired: an old TimersListed may have arrived before the ring.
	ringing := map[string]bool{}
	for _, r := range sc.rings.list(s.st.DeviceID) {
		ringing[r.ID] = true
	}
	list := sc.timersMirror.list(s.st.DeviceID, kind)
	for i, ti := range list {
		if ringing[ti.GetId()] && !ti.GetRinging() {
			c := proto.CloneOf(ti)
			c.Ringing = true
			list[i] = c
		}
	}
	return list, nil
}
