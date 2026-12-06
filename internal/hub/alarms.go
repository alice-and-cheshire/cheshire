// alarms.go — rings on stations. New firmware rings by itself (TimerFired.ringing): the speaker
// plays the signal, without the hub and TTS, until it is stopped, snoozed or hits its ceiling, and
// the hub speaks only the label over it. The hub remembers what is ringing (TimerFired.ringing and
// TimerInfo.ringing until AlarmStopped): «Алиса, стоп» and "snooze" then go to the station as
// AlarmControl, not to the model. Old firmware (ringing always false) knows no ring: the hub
// announces the firing, as before (announceTimer).
package hub

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// ringStale — a ring whose end the station never reported (AlarmStopped was lost along with the
// connection) counts as over after this long: the station's ring ceiling is shorter.
const ringStale = 30 * time.Minute

// defaultSnooze — "snooze" without a number: as stock (AlarmControl.snooze 0 means the same).
const defaultSnooze = 9 * time.Minute

// errNothingRinging — stop or "snooze" without a ring. Russian: the tool and the UI pass it on verbatim.
var errNothingRinging = errors.New("сейчас ничего не звонит")

// ringingTimer — what rings on the station: the same entry the UI shows (who set it: owners.go).
type ringingTimer = uiapi.Ringing

// rings — rings per station.
type rings struct {
	mu    sync.Mutex
	byDev map[string]map[string]ringingTimer
}

// start — a ring started (or is already on); false means it was already known.
func (r *rings) start(device string, t ringingTimer) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byDev == nil {
		r.byDev = map[string]map[string]ringingTimer{}
	}
	m := r.byDev[device]
	if m == nil {
		m = map[string]ringingTimer{}
		r.byDev[device] = m
	}
	_, known := m[t.ID]
	if known {
		return false
	}
	m[t.ID] = t
	return true
}

// stop — a ring ended; an empty id means all rings of the station.
func (r *rings) stop(device, id string) (ringingTimer, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.byDev[device]
	if id == "" {
		var first ringingTimer
		ok := len(m) > 0
		for _, t := range m {
			first = t
			break
		}
		delete(r.byDev, device)
		return first, ok
	}
	t, ok := m[id]
	delete(m, id)
	return t, ok
}

// list — the station's rings, oldest first; stale ones are dropped.
func (r *rings) list(device string) []ringingTimer {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.byDev[device]
	out := make([]ringingTimer, 0, len(m))
	for id, t := range m {
		if time.Since(t.Since) > ringStale {
			delete(m, id)
			continue
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b ringingTimer) int { return a.Since.Compare(b.Since) })
	return out
}

func (r *rings) any(device string) bool { return len(r.list(device)) > 0 }

// onTimerFired — a station schedule fired.
func (sc *schedules) onTimerFired(ctx context.Context, sess *stationSession, tf *stationv1.TimerFired) {
	device, kind := sess.st.DeviceID, tf.GetKind()
	if kind == "" {
		kind = "timer"
	}
	sc.metrics.Ops().AddTimerFired(ctx, sess.st.Name, kind)
	sc.ha().ScheduleFired(device, kind, tf.GetLabel())
	owner := sc.scheduleOwnerName(device, tf.GetTimerId())
	if !tf.GetRinging() {
		// Old firmware: no ring, the hub announces the firing.
		go sc.announceTimer(ctx, sess, kind, tf.GetLabel(), owner)
		return
	}
	sc.rings.start(device, ringingTimer{ID: tf.GetTimerId(), Kind: kind, Label: tf.GetLabel(), Since: time.Now(),
		Snoozed: tf.GetSnoozed(), Owner: owner})
	sc.ringingChanged(ctx, sess.st)
	if u, ok := ringUtterance(kind, tf.GetLabel(), tf.GetSnoozed(), owner); ok {
		go func() { _ = sc.announce(ctx, sess, kind, u) }()
	}
}

// ringUtterance — what the hub says over the ring: for a timer, whose it is; for a reminder, its
// text; for an alarm, only the label (the ring has said it all). A repeat after a snooze is silent.
// owner — who set it (owners.go): the phrase calls them by name, even for an alarm without a label.
func ringUtterance(kind, label string, snoozed bool, owner string) (utterance, bool) {
	u, ok := ringPhrase(kind, label, snoozed)
	switch {
	case ok:
		return addressed(u, owner), true
	case !snoozed && owner != "" && kind == "alarm":
		return utterance{Text: owner + ", будильник.", Generic: phraseAlarm}, true
	}
	return u, false
}

func ringPhrase(kind, label string, snoozed bool) (utterance, bool) {
	switch {
	case snoozed:
		return utterance{}, false
	case kind == "timer" && label != "":
		return utterance{Text: "Таймер «" + label + "» закончился.", Generic: phraseTimerDone}, true
	case kind == "timer":
		return utterance{Text: phraseTimerDone}, true
	case kind == "reminder" && label != "":
		return utterance{Text: "Напоминание: " + label + ".", Generic: phraseReminder}, true
	case kind == "reminder":
		return utterance{Text: phraseReminder}, true
	case label != "":
		return utterance{Text: label + "."}, true
	}
	return utterance{}, false
}

// onAlarmStopped — a ring ended: stopped, snoozed or hit its ceiling.
func (sc *schedules) onAlarmStopped(ctx context.Context, st *stations.Station, as *stationv1.AlarmStopped) {
	device := st.DeviceID
	t, _ := sc.rings.stop(device, as.GetTimerId())
	kind := as.GetKind()
	if kind == "" {
		kind = t.Kind
	}
	sc.metrics.Features().AddAlarmStopped(ctx, st.Name, kind, as.GetBy(), as.GetSnoozed())
	sc.ringingChanged(ctx, st)
	// Schedule mirror: a snoozed or repeating one gets its next time, a one-off one is removed. The
	// station will send the list itself too, but HA and the UI learn at once.
	changed := sc.timersMirror.update(device, as.GetTimerId(), func(ti *stationv1.TimerInfo) *stationv1.TimerInfo {
		if as.GetNext() == nil {
			return nil
		}
		next := proto.CloneOf(ti)
		next.At, next.Ringing = as.GetNext(), false
		return next
	})
	if changed {
		sc.ha().Schedules(device, sc.timersMirror.all(device))
	}
	event := "stopped"
	if as.GetSnoozed() {
		event = "snoozed"
	}
	sc.ha().ScheduleFired(device, event, t.Label)
	sc.log.InfoContext(ctx, "alarm stopped", "device", device, "kind", kind, "by", as.GetBy(),
		"snoozed", as.GetSnoozed(), "next", as.GetNext().AsTime())
}

// ringingFromList — the station sent its list: the ringing ones in it are ringing, the others no
// longer are. The list does not clear those that are missing from it: a one-off timer leaves the
// list while still ringing.
func (sc *schedules) ringingFromList(ctx context.Context, st *stations.Station, list *stationv1.TimersListed) {
	changed := false
	for _, ti := range list.GetTimers() {
		if ti.GetRinging() {
			changed = sc.rings.start(st.DeviceID, ringingTimer{ID: ti.GetId(), Kind: ti.GetKind(), Label: ti.GetLabel(), Since: time.Now()}) || changed
			continue
		}
		if _, ok := sc.rings.stop(st.DeviceID, ti.GetId()); ok {
			changed = true
		}
	}
	if changed {
		sc.ringingChanged(ctx, st)
	}
}

// ringingChanged — HA, the metric and the UI learn what is ringing.
func (sc *schedules) ringingChanged(ctx context.Context, st *stations.Station) {
	list := sc.rings.list(st.DeviceID)
	sc.metrics.Features().SetAlarmsRinging(ctx, st.Name, len(list))
	out := make([]hamqtt.Ring, 0, len(list))
	for _, t := range list {
		out = append(out, hamqtt.Ring{ID: t.ID, Kind: t.Kind, Label: t.Label, Since: t.Since})
	}
	sc.ha().Ringing(st.DeviceID, out)
}

// alarmControl — stop or snooze a station's ring. An empty timerID means whatever is ringing; if
// nothing rings, the command is not sent (old firmware does not understand it, new firmware does
// not need it). source — voice | tool | ui | mqtt (metric).
func (sc *schedules) alarmControl(ctx context.Context, sess *stationSession, timerID string, action stationv1.AlarmAction, snooze time.Duration, source string) error {
	if sess == nil {
		return errors.New("станция не на связи") // Russian: shown in the UI and read by the model
	}
	if timerID == "" && !sc.rings.any(sess.st.DeviceID) {
		return errNothingRinging
	}
	ctl := &stationv1.AlarmControl{TimerId: timerID, Action: action}
	if action == stationv1.AlarmAction_ALARM_ACTION_SNOOZE && snooze > 0 {
		ctl.Snooze = durationpb.New(snooze)
	}
	err := sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		CommandId: cmdAlarm,
		Kind:      &stationv1.Command_AlarmControl{AlarmControl: ctl},
	}}})
	if err != nil {
		return err
	}
	name := "stop"
	if action == stationv1.AlarmAction_ALARM_ACTION_SNOOZE {
		name = "snooze"
	}
	sc.metrics.Features().AddAlarmControl(ctx, sess.st.Name, name, source)
	sc.log.InfoContext(ctx, "alarm control", "device", sess.st.DeviceID, "action", name, "timer", timerID,
		"snooze", snooze.String(), "source", source)
	return nil
}

// alarmControlTurn — stop or snooze the ring of the turn's station (TurnTools.AlarmControl).
func (sc *schedules) alarmControlTurn(ctx context.Context, timerID string, action stationv1.AlarmAction, snooze time.Duration) error {
	s := turnStation(ctx)
	if s == nil {
		return errors.New("станция хода неизвестна") // Russian: the model reads it
	}
	return sc.alarmControl(ctx, s, timerID, action, snooze, "tool")
}

// alarmControlDevice — the same by device_id (UI, MQTT).
func (sc *schedules) alarmControlDevice(ctx context.Context, deviceID, timerID string, action stationv1.AlarmAction, snooze time.Duration, source string) error {
	return sc.alarmControl(ctx, sc.session(deviceID), timerID, action, snooze, source)
}
