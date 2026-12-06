// haface.go — the hub's HA face (internal/hub/hamqtt) from the hub's side: what the hub reports
// about stations and how HA reaches them. Without a broker it is haNop, and the hub does not check
// for nil on every event.
package hub

import (
	"context"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
)

// haFace — what the hub publishes to HA (hamqtt.Client), as three ports by who publishes: the
// station session, its schedules, and the mode with the connection.
type haFace struct {
	haStation
	haSchedules
	haState
}

// haStation — a station in HA: appeared, gone, its telemetry, volume and buttons.
type haStation interface {
	Announce(deviceID string, info hamqtt.DeviceInfo)
	Offline(deviceID string)
	Telemetry(deviceID string, tm *stationv1.Telemetry)
	Volume(deviceID string, level uint32, muted bool)
	Button(deviceID, button, gesture string)
}

// haSchedules — a station's schedules in HA: the list, a firing, what is ringing.
type haSchedules interface {
	Schedules(deviceID string, list []*stationv1.TimerInfo)
	ScheduleFired(deviceID, kind, label string)
	Ringing(deviceID string, list []hamqtt.Ring)
}

// haState — a station's do-not-disturb switch and the broker connection (UI).
type haState interface {
	DND(deviceID string, on bool)
	Connected() bool
}

// faceOf — the HA face from something that publishes everything (hamqtt.Client, haNop, test fakes).
func faceOf(f interface {
	haStation
	haSchedules
	haState
}) haFace {
	return haFace{f, f, f}
}

type haNop struct{}

func (haNop) Announce(string, hamqtt.DeviceInfo)       {}
func (haNop) Offline(string)                           {}
func (haNop) Telemetry(string, *stationv1.Telemetry)   {}
func (haNop) Volume(string, uint32, bool)              {}
func (haNop) Button(string, string, string)            {}
func (haNop) Schedules(string, []*stationv1.TimerInfo) {}
func (haNop) ScheduleFired(string, string, string)     {}
func (haNop) Ringing(string, []hamqtt.Ring)            {}
func (haNop) DND(string, bool)                         {}
func (haNop) Connected() bool                          { return false }

// StartMQTT — the HA face through the broker; an empty broker means none. Does not wait for the
// broker: the connection comes up in the background and retries until it works. Commands from HA go
// to the stations and their services.
func (h *Hub) StartMQTT(ctx context.Context, mc MQTTConfig) {
	if mc.Broker == "" {
		return
	}
	cmds := haHub{c: h.c, sched: h.sched, dnd: h.quiet.DND, say: h.say}
	cl := hamqtt.Start(ctx, hamqtt.Config{Broker: mc.Broker, Username: mc.Username, Password: mc.Password},
		hamqtt.Hub{Stations: cmds, Controls: cmds}, h.log, h.metrics)
	h.c.setHA(faceOf(cl))
}

// setHA — a new HA face: stations may already be connected.
func (c *core) setHA(f haFace) {
	c.mu.Lock()
	c.ha = f
	c.mu.Unlock()
}

// haFace — the current HA face (under the lock: startMQTT sets it while stations are already connected).
func (c *core) haFace() haFace {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ha
}

// haHub — the hub as hamqtt sees it: stations, their schedules, do-not-disturb and notifications.
type haHub struct {
	c     *core
	sched *schedules
	dnd   DNDSwitch
	say   *announcer
}

func (a haHub) DeviceByNode(node string) (string, bool)      { return a.c.deviceByNode(node) }
func (a haHub) Send(id string, dn *stationv1.Downlink) error { return a.c.sendToStation(id, dn) }
func (a haHub) CancelKind(id, kind string)                   { a.sched.cancelKind(id, kind) }

// SetDND — the do-not-disturb switch in HA.
func (a haHub) SetDND(id string, on bool) error {
	return a.dnd.SetDND(context.Background(), id, on, "switch")
}

// Notify — an HA notification (MQTT notify): the phrase plays in the background, the broker handler does not wait.
func (a haHub) Notify(id string, n hamqtt.Notification) {
	go a.say.notifyHA(context.Background(), id, n)
}

// RestoreDND — the switch's retained state after a hub restart.
func (a haHub) RestoreDND(node string, on bool) {
	for _, st := range a.c.reg.List() {
		if hamqtt.NodeID(st.DeviceID) == node {
			_ = a.dnd.SetDND(context.Background(), st.DeviceID, on, "restore")
			return
		}
	}
}

// AlarmControl — the "stop ring" and "snooze ring" buttons in HA; snooze 0 means as stock.
func (a haHub) AlarmControl(id string, snooze bool, minutes int) error {
	action := stationv1.AlarmAction_ALARM_ACTION_STOP
	if snooze {
		action = stationv1.AlarmAction_ALARM_ACTION_SNOOZE
	}
	return a.sched.alarmControlDevice(context.Background(), id, "", action, time.Duration(minutes)*time.Minute, "mqtt")
}

func (a haHub) Online() []string {
	var out []string
	for _, s := range a.c.snapshotSessions() {
		out = append(out, s.st.DeviceID)
	}
	return out
}
