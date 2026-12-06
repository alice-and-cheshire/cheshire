// owners.go — whose schedules, on the turn side: SetTimer from a recognised voice sets an owner
// label (internal/people, Owners), a firing calls the owner by name, the tools see "mine".
package hub

import (
	"context"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/people"
)

// noteScheduleCommand — a command to the turn's station from a tool: SetTimer from a recognised
// voice sets an owner label, CancelTimer removes it.
func (sc *schedules) noteScheduleCommand(ctx context.Context, device string, cmd *stationv1.Command) {
	switch k := cmd.GetKind().(type) {
	case *stationv1.Command_SetTimer:
		st := k.SetTimer
		p := turnPersonFrom(ctx)
		if p.ID == "" || st.GetTimerId() == "" {
			return
		}
		if _, ok := sc.people.Voices.Get(p.ID); !ok {
			return // the profile was forgotten while the turn was running
		}
		now := time.Now()
		deadline := now.Add(st.GetAfter().AsDuration())
		if at := st.GetAt(); at != nil {
			deadline = at.AsTime()
		}
		sc.people.Owners.Set(device, st.GetTimerId(), people.ScheduleOwner{Person: p.ID, Kind: st.GetKind(), Deadline: deadline, SetAt: now})
	case *stationv1.Command_CancelTimer:
		if id := k.CancelTimer.GetTimerId(); id != "" {
			sc.people.Owners.Drop(device, id)
		}
	}
}

// scheduleOwnerName — the name of the schedule's owner; "" if nobody's or the profile was deleted.
func (sc *schedules) scheduleOwnerName(device, id string) string {
	ow, ok := sc.people.Owners.Get(device, id)
	if !ok {
		return ""
	}
	p, ok := sc.people.Voices.Get(ow.Person)
	if !ok {
		return ""
	}
	return p.Name
}

// scheduleOwners — owners of the turn station's schedules: schedule id → name (agent tools).
func (sc *schedules) scheduleOwners(ctx context.Context) map[string]string {
	s := turnStation(ctx)
	if s == nil {
		return nil
	}
	out := map[string]string{}
	for id, person := range sc.people.Owners.All(s.st.DeviceID) {
		if p, ok := sc.people.Voices.Get(person); ok {
			out[id] = p.Name
		}
	}
	return out
}

// addressed — the firing phrase addressed to the owner: «Глаша, напоминание: …». The generic phrase
// for when there is no synthesis stays without a name: it comes from the cache.
func addressed(u utterance, name string) utterance {
	if name == "" || u.Text == "" {
		return u
	}
	if u.Generic == "" {
		u.Generic = u.Text
	}
	u.Text = name + ", " + lowerFirst(u.Text)
	return u
}
