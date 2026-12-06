package hub

import (
	"errors"
	"slices"
	"strings"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// HA commands (hamqtt) reach the station and its services: lookup by node, a command,
// do-not-disturb, clearing schedules of one kind, a ring that does not exist, and the list of
// connected stations.
func TestHACommands(t *testing.T) {
	h, down, _ := newUIHub(t)
	a := haHub{c: h.c, sched: h.sched, dnd: h.quiet.DND, say: h.say}
	if id, ok := a.DeviceByNode(strings.ToLower(testDevice)); !ok || id != testDevice {
		t.Fatalf("by node: %q %v", id, ok)
	}
	if _, ok := a.DeviceByNode("offline"); ok {
		t.Fatal("an offline station was found")
	}
	if err := a.Send(testDevice, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: listenCommand()}}); err != nil || down.count(isListen) != 1 {
		t.Fatalf("command: %v", err)
	}
	if err := a.SetDND(testDevice, true); err != nil || !h.quiet.DND.DNDOn(testDevice) {
		t.Fatalf("do not disturb: %v", err)
	}
	h.sched.timersMirror.store(testDevice, &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{
		{Id: "t1", Kind: "timer", At: timestamppb.Now()}, {Id: "a1", Kind: "alarm", At: timestamppb.Now()}}})
	a.CancelKind(testDevice, "timer")
	if n := down.count(func(c *stationv1.Command) bool { return c.GetCancelTimer().GetTimerId() != "" }); n != 1 {
		t.Fatalf("schedules cleared: %d", n)
	}
	if err := a.AlarmControl(testDevice, true, 5); !errors.Is(err, errNothingRinging) {
		t.Fatalf("no ring: %v", err)
	}
	if got := a.Online(); !slices.Equal(got, []string{testDevice}) {
		t.Fatalf("connected: %v", got)
	}
}
