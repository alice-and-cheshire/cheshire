package stationtools

// ring.go handles a ringing schedule: «стоп» and «отложи на десять минут». This is not removal:
// cancel removes the alarm entirely (a repeating one too), while stop only silences this
// ring and the repeat stays. The command goes through a hub callback (AlarmControl in proto):
// the ring may be on another station, and deciding where to deliver it is the hub's job.

import (
	"context"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// ControlFunc is a command to a ring: timerID "" means the one ringing now; snooze 0 means the
// stock default (nine minutes). The hub sets it.
type ControlFunc func(ctx context.Context, timerID string, action stationv1.AlarmAction, snooze time.Duration) error

// maxSnooze: «отложи на два часа» is no longer snoozing but moving the alarm.
const maxSnooze = time.Hour

// ringOutcome is the result for the model.
type ringOutcome struct {
	// id is who the command went to ("" means the ringing one, the station knows itself).
	id      string
	problem string
	// choices: several are ringing and it was not said which to silence.
	choices []map[string]any
}

// ring silences or snoozes a ring of this kind. The list is needed so that "snooze" does not go
// nowhere when nothing rings, and so that stop is not mistaken for cancel: a future alarm
// is not removed this way. Without a list we trust the model, the station sorts out an empty id.
func (s schedules) ring(ctx context.Context, ctl ControlFunc, id string, action stationv1.AlarmAction, snooze time.Duration) ringOutcome {
	if ctl == nil {
		return ringOutcome{problem: "управление звонком недоступно"}
	}
	if snooze < 0 || snooze > maxSnooze {
		return ringOutcome{problem: "snooze_minutes: 1..60"}
	}
	if list, err := s.active(ctx); err == nil {
		var ringing []*stationv1.TimerInfo
		for _, t := range list {
			if t.GetRinging() && (id == "" || t.GetId() == id) {
				ringing = append(ringing, t)
			}
		}
		switch {
		case len(ringing) == 0 && id != "" && hasID(list, id):
			return ringOutcome{problem: "он сейчас не звонит; снять будущий — action=cancel"}
		case len(ringing) == 0:
			return ringOutcome{problem: "сейчас ничего не звонит"}
		case len(ringing) == 1:
			id = ringing[0].GetId()
		default:
			return ringOutcome{problem: "звонит несколько, спроси какой (id)", choices: s.describe(ctx, ringing)}
		}
	}
	if err := ctl(ctx, id, action, snooze); err != nil {
		return ringOutcome{problem: err.Error()}
	}
	return ringOutcome{id: id}
}
