package main

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/alarm"
	"github.com/alice-and-cheshire/cheshire/internal/station/input"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
)

func alarmStops(hub *fakeHub) []*stationv1.AlarmStopped {
	var out []*stationv1.AlarmStopped
	for _, e := range hub.events() {
		if s := e.GetAlarmStopped(); s != nil {
			out = append(out, s)
		}
	}
	return out
}

func ringFor(t *testing.T, d *daemon, rec timers.Record) {
	t.Helper()
	d.timerFired(rec)
	if !d.ringer.Ringing() {
		t.Fatal("a fired timer does not ring")
	}
}

// A fired timer rings by itself: its own stream on the ALERT channel, and TimerFired{ringing} to the hub.
func TestFiredTimerRingsLocally(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	ringFor(t, d, timers.Record{ID: "t1", Kind: timers.KindTimer, Label: "паста"})
	if len(aud.plays) != 1 || aud.plays[0].Channel != stationv1.Channel_CHANNEL_ALERT || !isLocalStream(aud.plays[0].StreamId) {
		t.Fatalf("ring: %v", aud.plays)
	}
	if aud.frames == 0 {
		t.Fatal("a ring without sound")
	}
	var fired *stationv1.TimerFired
	for _, e := range hub.events() {
		if f := e.GetTimerFired(); f != nil {
			fired = f
		}
	}
	if fired == nil || !fired.Ringing || fired.Snoozed || fired.Label != "паста" {
		t.Fatalf("TimerFired %v", fired)
	}
	// A ring is not a turn: the LED ring does not "speak", the end of its stream does not go to the hub.
	if d.testState() != state.Idle {
		t.Fatalf("state %v", d.testState())
	}
	before := len(hub.events())
	audioEvents{d}.PlaybackFinished(&stationv1.PlaybackFinished{StreamId: aud.plays[0].StreamId, Interrupted: true})
	if len(alarmStops(hub)) != 1 || alarmStops(hub)[0].By != "hub" {
		t.Fatalf("stream removed by the hub (StopStream on the channel): %v", alarmStops(hub))
	}
	for _, e := range hub.events()[before:] {
		if e.GetPlaybackFinished() != nil {
			t.Fatal("the end of the ring went to the hub as PlaybackFinished")
		}
	}
}

// The stop word during a ring stops it; the hub gets AlarmStopped{voice}, not the word.
func TestStopWordStopsRing(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	ringFor(t, d, timers.Record{ID: "t1", Kind: timers.KindTimer})
	audioEvents{d}.VoiceCommand(&stationv1.VoiceCommand{Command: "stop", Phrase: "стоп"})
	stops := alarmStops(hub)
	if len(stops) != 1 || stops[0].By != "voice" || stops[0].TimerId != "t1" || stops[0].Snoozed || stops[0].Next != nil {
		t.Fatalf("AlarmStopped %v", stops)
	}
	if d.ringer.Ringing() || len(aud.stops) != 1 || aud.stops[0].StreamId != aud.plays[0].StreamId {
		t.Fatalf("ring not removed: %v", aud.stops)
	}
	// The word stopped only the ring: the hub gets stop_ring and leaves music, noise and the sleep
	// timer alone (issue #7).
	var forwarded []string
	for _, e := range hub.events() {
		if vc := e.GetVoiceCommand(); vc != nil {
			forwarded = append(forwarded, vc.GetCommand())
		}
	}
	if len(forwarded) != 1 || forwarded[0] != "stop_ring" {
		t.Fatalf("stop during a ring reached the hub as %v", forwarded)
	}
	// And without a ring the word goes to the hub as the plain stop: it stops the music.
	audioEvents{d}.VoiceCommand(&stationv1.VoiceCommand{Command: "stop", Phrase: "стоп"})
	if n := len(hub.events()); hub.events()[n-1].GetVoiceCommand().GetCommand() != "stop" {
		t.Fatal("the word without a ring is not the plain stop")
	}
}

// The action button during a ring: a press stops it, a long press snoozes for 9 minutes.
func TestActionButtonStopsAndSnoozes(t *testing.T) {
	d, hub, aud := testDaemonAudio(t)
	if got := routeButton(input.Press{Button: input.ButtonAction, Gesture: input.GesturePress}, true); got != actStopRing {
		t.Fatalf("press during a ring: %v", got)
	}
	if got := routeButton(input.Press{Button: input.ButtonVolumeUp, Gesture: input.GesturePress}, true); got != actVolumeUp {
		t.Fatal("volume during a ring is still volume")
	}
	rec := timers.Record{ID: "a1", Kind: timers.KindAlarm, Label: "подъём", At: time.Now().Unix()}
	ringFor(t, d, rec)
	start := time.Now()
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GestureLong})
	stops := alarmStops(hub)
	if len(stops) != 1 || stops[0].By != "button" || !stops[0].Snoozed || stops[0].Next == nil {
		t.Fatalf("snooze: %v", stops)
	}
	if next := stops[0].Next.AsTime(); next.Before(start.Add(alarm.DefaultSnooze-time.Second)) || next.After(time.Now().Add(alarm.DefaultSnooze)) {
		t.Fatalf("again at %v", next)
	}
	if l := lastListed(hub); len(l) != 1 || l[0].Id != "a1" || l[0].Ringing {
		t.Fatalf("snoozed one in the list: %v", l)
	}
	if len(aud.listens) != 0 {
		t.Fatal("the button during a ring opened the microphone")
	}
	// The snoozed one rings again with snoozed, a normal press stops it.
	snoozed, _ := d.timers.Get("a1")
	d.timerFired(snoozed)
	if r, ok := d.ringer.Current(); !ok || !r.Snoozed {
		t.Fatal("the snoozed ring is not marked")
	}
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GesturePress})
	if stops := alarmStops(hub); len(stops) != 2 || stops[1].By != "button" || stops[1].Snoozed {
		t.Fatalf("stop with the button: %v", stops)
	}
	// without a ring a press opens the microphone again
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GesturePress})
	if len(aud.listens) != 1 {
		t.Fatal("the button without a ring does not listen")
	}
}

// The hub's AlarmControl: an empty id means whatever is ringing; without a ring it is an error in Result.
func TestAlarmControlCommand(t *testing.T) {
	d, hub, _ := testDaemonAudio(t)
	cmd := func(ac *stationv1.AlarmControl) *stationv1.CommandResult {
		d.Command(&stationv1.Command{CommandId: 7, Kind: &stationv1.Command_AlarmControl{AlarmControl: ac}})
		r := hub.results()
		return r[len(r)-1]
	}
	if r := cmd(&stationv1.AlarmControl{Action: stationv1.AlarmAction_ALARM_ACTION_STOP}); r.Ok {
		t.Fatal("stopped silence")
	}
	ringFor(t, d, timers.Record{ID: "r1", Kind: timers.KindReminder, At: time.Now().Unix()})
	if r := cmd(&stationv1.AlarmControl{TimerId: "other", Action: stationv1.AlarmAction_ALARM_ACTION_STOP}); r.Ok || !d.ringer.Ringing() {
		t.Fatal("another id stopped the ring")
	}
	r := cmd(&stationv1.AlarmControl{Action: stationv1.AlarmAction_ALARM_ACTION_SNOOZE, Snooze: durationpb.New(5 * time.Minute)})
	if !r.Ok {
		t.Fatalf("snooze: %v", r)
	}
	if s := alarmStops(hub); len(s) != 1 || s[0].By != "hub" || !s[0].Snoozed ||
		time.Until(s[0].Next.AsTime()) > 5*time.Minute || time.Until(s[0].Next.AsTime()) < 4*time.Minute {
		t.Fatalf("AlarmStopped %v", s)
	}
	ringFor(t, d, timers.Record{ID: "t2", Kind: timers.KindTimer})
	if r := cmd(&stationv1.AlarmControl{TimerId: "t2", Action: stationv1.AlarmAction_ALARM_ACTION_STOP}); !r.Ok || d.ringer.Ringing() {
		t.Fatal("stop by id")
	}
	if r := cmd(&stationv1.AlarmControl{}); r.Ok {
		t.Fatal("action not given")
	}
}

// CancelTimer of a ringing series: the ring goes silent, the series is removed, there is no next time.
func TestCancelRingingSeries(t *testing.T) {
	d, hub, _ := testDaemonAudio(t)
	at := time.Now().Add(time.Hour)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_SetTimer{SetTimer: &stationv1.SetTimer{
		TimerId: "wd", Kind: timers.KindAlarm, Weekdays: []uint32{1, 2, 3, 4, 5, 6, 7},
		When: &stationv1.SetTimer_At{At: timestamppb.New(at)},
	}}})
	if l := lastListed(hub); len(l) != 1 || len(l[0].Weekdays) != 7 {
		t.Fatalf("repeat in the list: %v", l)
	}
	series, _ := d.timers.Get("wd")
	// the ring of "today's" time: the series is already on tomorrow
	d.timers.Cancel("wd")
	d.timers.Add(series)
	ringFor(t, d, series)
	d.Command(&stationv1.Command{Kind: &stationv1.Command_CancelTimer{CancelTimer: &stationv1.CancelTimer{TimerId: "wd"}}})
	s := alarmStops(hub)
	if len(s) != 1 || s[0].By != "hub" || s[0].Next != nil || d.ringer.Ringing() {
		t.Fatalf("series cancel: %v", s)
	}
	if _, ok := d.timers.Get("wd"); ok {
		t.Fatal("the series stayed")
	}
}

// A stopped repeat tells the hub when it rings again.
func TestStoppedRepeatReportsNext(t *testing.T) {
	d, hub, _ := testDaemonAudio(t)
	now := time.Now()
	rec := timers.Record{ID: "wd", Kind: timers.KindAlarm, Weekdays: []int{1, 2, 3, 4, 5, 6, 7},
		TimeOfDay: 7 * 3600, At: now.Add(time.Second).Unix()}
	next := rec
	next.At = timers.NextOccurrence(now.Add(time.Second), rec.Weekdays, rec.TimeOfDay, nil).Unix()
	d.timers.Add(next) // the series has already moved to the next time, as after fire
	ringFor(t, d, rec)
	d.ringer.Stop("", alarm.ByVoice)
	s := alarmStops(hub)
	if len(s) != 1 || s[0].Next == nil || s[0].Next.AsTime().Unix() != next.At {
		t.Fatalf("next time: %v", s)
	}
}

// While a turn is going on, the ring is ducked; the LED ring shows the ring over any state.
func TestRingDucksAndOwnsRing(t *testing.T) {
	for s, want := range map[state.State]bool{state.Idle: false, state.Muted: false, state.Error: false,
		state.Listening: true, state.Thinking: true, state.Speaking: true} {
		if duckRing(s) != want {
			t.Errorf("duckRing(%v) = %v", s, !want)
		}
	}
	d, _, _ := testDaemonAudio(t)
	ringFor(t, d, timers.Record{ID: "t1", Kind: timers.KindTimer})
	sameScene(t, d.pickScene(state.Speaking), leds.NewRingingScene(leds.Gold), "ring over an answer")
	sameScene(t, d.pickScene(state.Muted), leds.NewRingingScene(leds.Gold), "ring over mute")
	d.ringer.Stop("", alarm.ByButton)
	sameScene(t, d.pickScene(state.Muted), leds.NewMutedScene(), "mute after the ring")
}

// sameScene reports whether the scenes match frame by frame at several moments.
func sameScene(t *testing.T, got, want leds.Scene, what string) {
	t.Helper()
	for _, at := range []time.Duration{0, 333 * time.Millisecond, 1700 * time.Millisecond} {
		a, _ := got.Frame(at)
		b, _ := want.Frame(at)
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("%s: frame %v, segment %d: %#06x ≠ %#06x", what, at, i, uint32(a[i]), uint32(b[i]))
			}
		}
	}
}
