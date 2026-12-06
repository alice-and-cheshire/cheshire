package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func listedIDs(hub *fakeHub) [][]string {
	var out [][]string
	for _, e := range hub.events() {
		if l := e.GetTimers(); l != nil {
			var ids []string
			for _, ti := range l.GetTimers() {
				ids = append(ids, ti.Id)
			}
			out = append(out, ids)
		}
	}
	return out
}

// lastListed is the last list of schedules sent to the hub.
func lastListed(hub *fakeHub) []*stationv1.TimerInfo {
	var last []*stationv1.TimerInfo
	for _, e := range hub.events() {
		if l := e.GetTimers(); l != nil {
			last = l.GetTimers()
		}
	}
	return last
}

func TestTimerCommands(t *testing.T) {
	d, hub := testDaemon(t)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_SetTimer{SetTimer: &stationv1.SetTimer{
		TimerId: "t1", When: &stationv1.SetTimer_After{After: durationpb.New(time.Hour)},
	}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_SetTimer{SetTimer: &stationv1.SetTimer{
		TimerId: "late", When: &stationv1.SetTimer_At{At: timestamppb.New(time.Now().Add(-time.Minute))},
	}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_CancelTimer{CancelTimer: &stationv1.CancelTimer{TimerId: "t1"}}})
	got := listedIDs(hub)
	if len(got) != 2 || len(got[0]) != 1 || got[0][0] != "t1" || len(got[1]) != 0 {
		t.Fatalf("lists to the hub: %v", got)
	}
}

// After a reboot: a missed alarm rings right away, a future one is set again.
func TestLoadTimersAfterReboot(t *testing.T) {
	file := filepath.Join(t.TempDir(), "timers.json")
	now := time.Now()
	if err := timers.NewStore(file).Save([]timers.Record{
		{ID: "soon", Kind: timers.KindAlarm, At: now.Add(time.Hour).Unix()},
		{ID: "missed", Kind: timers.KindAlarm, At: now.Add(-10 * time.Minute).Unix(), Label: "подъём"},
	}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := newDaemon(daemonConfig{log: log, aud: &fakeAudio{}, timersFile: file})
	hub := &fakeHub{online: true}
	d.SetSession(hub)
	d.loadTimers()
	var fired []string
	for _, e := range hub.events() {
		if f := e.GetTimerFired(); f != nil {
			fired = append(fired, f.TimerId)
		}
	}
	if len(fired) != 1 || fired[0] != "missed" {
		t.Fatalf("fired %v", fired)
	}
	// the missed one rings and the hub sees it ringing, the future one is set
	if got := lastListed(hub); len(got) != 2 || got[0].Id != "missed" || !got[0].Ringing || got[1].Id != "soon" {
		t.Fatalf("list %v", got)
	}
}

func TestStopwatchAndDisplayCommands(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_StartStopwatch{StartStopwatch: &stationv1.StartStopwatch{}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_StopStopwatch{StopStopwatch: &stationv1.StopStopwatch{}}})
	var stopped bool
	for _, e := range hub.events() {
		stopped = stopped || e.GetStopwatch() != nil
	}
	if !stopped {
		t.Fatal("the stopwatch did not report")
	}
	d.Display(&stationv1.DisplayShow{Text: "12"})
	if d.clock.Showing().GetText() != "12" {
		t.Fatal("display command lost")
	}
	d.Audio(&stationv1.AudioFrame{StreamId: 1, Seq: 0})
	d.Audio(&stationv1.AudioFrame{StreamId: 1, Seq: 1})
	if aud.frames != 2 {
		t.Fatalf("%d frames in audiod", aud.frames)
	}
}

// A scene by registry name applies right away; an unknown name brings back the state's scene.
func TestLedDirective(t *testing.T) {
	d, hub := testDaemon(t)
	d.render = leds.NewRenderer(nullRing{}, 0)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Leds{Leds: &stationv1.LedScene{Scene: "fire"}}})
	d.Command(&stationv1.Command{Kind: &stationv1.Command_Leds{Leds: &stationv1.LedScene{Scene: "no such scene"}}})
	for _, r := range hub.results() {
		if !r.Ok {
			t.Fatalf("Result: %v", r)
		}
	}
}
