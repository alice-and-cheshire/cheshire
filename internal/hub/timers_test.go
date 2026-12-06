package hub

import (
	"context"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestTimersMirror(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	down := &uiRecordingDownlink{}
	h.c.attach(&stationSession{st: h.c.reg.List()[0], stream: down}, nil)
	list := &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{
		{Id: "b", Kind: "alarm", At: timestamppb.Now()}, {Id: "a", Kind: "timer", At: timestamppb.Now()},
	}}
	if !h.sched.timersMirror.store(testDevice, list) || h.sched.timersMirror.store(testDevice, list) {
		t.Fatal("repeating the same list counts as a change")
	}
	got, _ := h.sched.turnTimers(withTurnStation(context.Background(), h.c.snapshotSession(testDevice)), "alarm")
	if len(got) != 1 || got[0].GetId() != "b" {
		t.Fatalf("alarms: %v", got)
	}
	h.sched.cancelKind(testDevice, "timer")
	if n := down.count(func(c *stationv1.Command) bool { return c.GetCancelTimer().GetTimerId() == "a" }); n != 1 {
		t.Fatalf("timers cleared: %d", n)
	}
}
