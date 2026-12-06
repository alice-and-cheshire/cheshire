package hub

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"google.golang.org/protobuf/types/known/timestamppb"
)

func isAlarmControl(action stationv1.AlarmAction) func(*stationv1.Command) bool {
	return func(c *stationv1.Command) bool {
		ac, ok := c.Kind.(*stationv1.Command_AlarmControl)
		return ok && ac.AlarmControl.GetAction() == action
	}
}

func (e *replyEnv) event(t *testing.T, ev *stationv1.Event) {
	t.Helper()
	if err := e.cl.Event(ev); err != nil {
		t.Fatal(err)
	}
}

func (e *replyEnv) fire(t *testing.T, tf *stationv1.TimerFired) {
	t.Helper()
	e.event(t, &stationv1.Event{Kind: &stationv1.Event_TimerFired{TimerFired: tf}})
}

// The station rings by itself: the hub speaks the label over it, "stop" is AlarmControl, the end
// of the ring clears it and updates the mirror.
func TestRingingTimerStopByVoice(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, стоп.", 0 }), tts.url, m)
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_Timers{Timers: &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{
		{Id: "t1", Kind: "timer", Label: "чай", At: timestamppb.Now()},
	}}}})
	env.fire(t, &stationv1.TimerFired{TimerId: "t1", Kind: "timer", Label: "чай", Ringing: true})
	waitFor(t, "label over the ring", func() bool { return tts.spoken.Load() == 1 && env.station.hasLast() })
	if !env.h.sched.rings.any(testDevice) {
		t.Fatal("ring not noticed")
	}
	if ov := env.h.overview(); len(ov.Stations[0].Ringing) != 1 || ov.Stations[0].Ringing[0].Label != "чай" {
		t.Fatalf("overview: %+v", ov.Stations[0].Ringing)
	}

	env.speakTurn(t, 2)
	waitFor(t, "AlarmControl STOP", func() bool {
		return env.station.count(isAlarmControl(stationv1.AlarmAction_ALARM_ACTION_STOP)) == 1
	})
	if m.said() != nil {
		t.Fatalf("model called for nothing: %v", m.said())
	}
	if rec := lastTurn(t, env.h); rec.Route != routeAlarmStop {
		t.Fatalf("route %q", rec.Route)
	}

	env.event(t, &stationv1.Event{Kind: &stationv1.Event_AlarmStopped{AlarmStopped: &stationv1.AlarmStopped{
		TimerId: "t1", Kind: "timer", By: "voice",
	}}})
	waitFor(t, "ring cleared", func() bool { return !env.h.sched.rings.any(testDevice) })
	waitFor(t, "one-off timer removed from the mirror", func() bool { return len(env.h.sched.timersMirror.all(testDevice)) == 0 })
}

// «Отложи на десять минут» while the alarm rings: SNOOZE with a duration, without the model.
func TestRingingAlarmSnoozeByVoice(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, отложи на 10 минут.", 0 }), tts.url, m)
	env.fire(t, &stationv1.TimerFired{TimerId: "a1", Kind: "alarm", Ringing: true})
	waitFor(t, "ring noticed", func() bool { return env.h.sched.rings.any(testDevice) })
	time.Sleep(50 * time.Millisecond)
	if tts.spoken.Load() != 0 {
		t.Fatal("alarm without a label: the hub is silent over the ring")
	}

	env.speakTurn(t, 1)
	waitFor(t, "AlarmControl SNOOZE", func() bool {
		return env.station.count(isAlarmControl(stationv1.AlarmAction_ALARM_ACTION_SNOOZE)) == 1
	})
	env.station.mu.Lock()
	var snooze time.Duration
	for _, c := range env.station.commands {
		if ac := c.GetAlarmControl(); ac != nil {
			snooze = ac.GetSnooze().AsDuration()
		}
	}
	env.station.mu.Unlock()
	if snooze != 10*time.Minute {
		t.Fatalf("snoozed for %v", snooze)
	}
	rec := lastTurn(t, env.h)
	if rec.Route != routeAlarmSnooze || rec.Answer != "Будильник отложен на десять минут." || m.said() != nil {
		t.Fatalf("turn: %q %q, model %v", rec.Route, rec.Answer, m.said())
	}

	next := timestamppb.New(time.Now().Add(10 * time.Minute))
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_AlarmStopped{AlarmStopped: &stationv1.AlarmStopped{
		TimerId: "a1", Kind: "alarm", Snoozed: true, By: "voice", Next: next,
	}}})
	waitFor(t, "ring cleared", func() bool { return !env.h.sched.rings.any(testDevice) })
}

// Old firmware does not ring: the hub announces the firing, "stop" sends the station no AlarmControl.
func TestOldStationTimerAnnounced(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, стоп.", 0 }), tts.url, m)
	env.fire(t, &stationv1.TimerFired{TimerId: "t1", Kind: "timer", Label: "чай"})
	waitFor(t, "announced", func() bool { return tts.spoken.Load() == 1 })
	if env.h.sched.rings.any(testDevice) {
		t.Fatal("an old station is \"ringing\"")
	}
	env.speakTurn(t, 1)
	waitFor(t, "stop done", func() bool { return env.station.count(isStopAll) == 1 })
	if n := env.station.count(func(c *stationv1.Command) bool { return c.GetAlarmControl() != nil }); n != 0 {
		t.Fatalf("AlarmControl to an old station: %d", n)
	}
}

// The schedule list says what is ringing; one in it that is not ringing is cleared.
func TestRingingFromTimersList(t *testing.T) {
	h, _, ui := newUIHub(t)
	st := h.c.reg.Get(testDevice)
	h.sched.onTimersListed(context.Background(), st, &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{
		{Id: "a1", Kind: "alarm", Ringing: true, Weekdays: []uint32{1, 2, 3, 4, 5}},
	}})
	if !h.sched.rings.any(testDevice) {
		t.Fatal("ring from the list not noticed")
	}
	rec := uiGet(t, ui, "/ui/api/overview")
	if !strings.Contains(rec.Body.String(), `"weekdays":[1,2,3,4,5]`) || !strings.Contains(rec.Body.String(), `"ringing":[{"id":"a1"`) {
		t.Fatalf("overview: %s", rec.Body.String())
	}
	if r := uiPost(t, ui, "/ui/api/alarm", `{"device_id":"`+testDevice+`","action":"snooze","minutes":5}`); r.Code != http.StatusOK {
		t.Fatalf("snooze: %d %s", r.Code, r.Body.String())
	}
	h.sched.onTimersListed(context.Background(), st, &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{{Id: "a1", Kind: "alarm"}}})
	if h.sched.rings.any(testDevice) {
		t.Fatal("the list did not clear the ring")
	}
	if r := uiPost(t, ui, "/ui/api/alarm", `{"device_id":"`+testDevice+`","action":"stop"}`); r.Code != http.StatusConflict {
		t.Fatalf("stop without a ring: %d", r.Code)
	}
	if r := uiPost(t, ui, "/ui/api/alarm", `{"device_id":"`+testDevice+`","action":"ring"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown action: %d", r.Code)
	}
}

func TestAsksSnooze(t *testing.T) {
	for text, want := range map[string]int{
		"Отложи.": 0, "отложи на 10 минут": 10, "Ещё 5 минут!": 5, "ещё пять минут": 5,
		"отложи будильник на пятнадцать минут": 15, "дай поспать": 0, "разбуди меня позже": 0,
	} {
		if got, ok := asksSnooze(text); !ok || got != want {
			t.Errorf("%q: %d %v, want %d", text, got, ok, want)
		}
	}
	for _, text := range []string{"ещё громче", "отложи деньги на машину", "какая погода", "отложи на 500 минут"} {
		if _, ok := asksSnooze(text); ok {
			t.Errorf("%q is not a snooze", text)
		}
	}
	if !asksAlarmOff("Выключи будильник!") || asksAlarmOff("выключи свет") {
		t.Fatal("asksAlarmOff")
	}
}

func TestRingUtterance(t *testing.T) {
	for _, c := range []struct {
		kind, label string
		snoozed     bool
		want        string
		ok          bool
	}{
		{"timer", "чай", false, "Таймер «чай» закончился.", true},
		{"timer", "", false, phraseTimerDone, true},
		{"reminder", "выпить таблетку", false, "Напоминание: выпить таблетку.", true},
		{"alarm", "", false, "", false},
		{"alarm", "работа", false, "работа.", true},
		{"alarm", "работа", true, "", false},
	} {
		u, ok := ringUtterance(c.kind, c.label, c.snoozed, "")
		if ok != c.ok || u.Text != c.want {
			t.Errorf("%s %q: %q %v", c.kind, c.label, u.Text, ok)
		}
	}
}

// "Stop" from the speaker (the stop word, including «Алиса, стоп» closed on the speaker) stops
// everything: the station gets StopStream for everything, Spotify a pause.
func TestVoiceStopStopsEverything(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	var paused atomic.Int32
	env := newReplyEnvMusic(t, fakeSTT(t, func() (string, int) { return "", 0 }), newFakeTTS(t).url, m,
		&fakeMusic{voiceCmd: func(_ string, cmd string) {
			if cmd == "pause" {
				paused.Add(1)
			}
		}})
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{Command: "stop", Phrase: "стоп"}}})
	waitFor(t, "StopStream for everything", func() bool { return env.station.count(isStopAll) == 1 })
	waitFor(t, "Spotify pause", func() bool { return paused.Load() == 1 })
}
