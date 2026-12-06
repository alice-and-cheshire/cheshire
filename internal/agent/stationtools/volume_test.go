package stationtools

import (
	"context"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/genai"
)

func TestVolumeCommander(t *testing.T) {
	cases := []struct {
		args      volumeArgs
		ok        bool
		delta     int32
		level     uint32
		absolute  bool
		wantError bool
	}{
		{args: volumeArgs{Action: "up"}, ok: true, delta: 10},
		{args: volumeArgs{Action: "down"}, ok: true, delta: -10},
		{args: volumeArgs{Action: "up", Step: 25}, ok: true, delta: 25},
		// action sets the direction: a negative step of «тише» does not make it louder.
		{args: volumeArgs{Action: "down", Step: -5}, ok: true, delta: -5},
		{args: volumeArgs{Action: "up", Step: -5}, ok: true, delta: 5},
		{args: volumeArgs{Action: "set", Level: 30}, ok: true, level: 30, absolute: true},
		{args: volumeArgs{Action: "set", Level: 0}, ok: true, level: 0, absolute: true},
		{args: volumeArgs{Action: "set", Level: 101}, wantError: true},
		{args: volumeArgs{Action: "louder"}, wantError: true},
	}
	for _, c := range cases {
		st := &fakeStation{}
		res := (&VolumeCommander{Send: st.Send}).run(context.Background(), c.args)
		if res.Ok != c.ok || (res.Error != "") != c.wantError {
			t.Fatalf("%+v: result %+v", c.args, res)
		}
		if !c.ok {
			if len(st.sent) != 0 {
				t.Fatalf("%+v: nothing must be sent", c.args)
			}
			continue
		}
		v := st.sent[0].GetVolume()
		if c.absolute {
			if lv, ok := v.GetChange().(*stationv1.SetVolume_Level); !ok || lv.Level != c.level {
				t.Fatalf("%+v: change %v", c.args, v.GetChange())
			}
			continue
		}
		if v.GetDelta() != c.delta {
			t.Fatalf("%+v: delta %d", c.args, v.GetDelta())
		}
	}
	if res := (&VolumeCommander{}).run(context.Background(), volumeArgs{Action: "up"}); res.Ok {
		t.Fatal("no station")
	}
}

func TestDisplayShow(t *testing.T) {
	var got *stationv1.DisplayShow
	d := &Display{Send: func(_ context.Context, show *stationv1.DisplayShow) error { got = show; return nil }}
	res := d.run(context.Background(), displayArgs{Text: "25:00"})
	if !res.Ok || got.GetDurationMs() != 60_000 || got.GetText() != "25:00" || res.Seconds != 60 {
		t.Fatalf("default minute: %+v %+v", res, got)
	}
	res = d.run(context.Background(), displayArgs{Text: "hello", Scroll: true, DurationSeconds: 5, Animation: "rain"})
	if !res.Ok || got.GetDurationMs() != 5000 || !got.GetScroll() || got.GetAnimation() != "rain" {
		t.Fatalf("explicit: %+v %+v", res, got)
	}
	if res := (&Display{}).run(context.Background(), displayArgs{Text: "x"}); res.Ok {
		t.Fatal("no display")
	}
}

func TestDrawAnswer(t *testing.T) {
	call := func(name string, args map[string]any) *genai.Part {
		return &genai.Part{FunctionCall: &genai.FunctionCall{Name: name, Args: args}}
	}
	cases := []struct {
		parts []*genai.Part
		want  string
	}{
		{[]*genai.Part{call(DrawToolName, map[string]any{"answer": " Вот. "})}, "Вот."},
		{[]*genai.Part{{Text: "текст"}, call(DrawToolName, map[string]any{"answer": "Вот."})}, "Вот."},
		// next to another tool there is no answer yet
		{[]*genai.Part{call("timer", nil), call(DrawToolName, map[string]any{"answer": "Вот."})}, ""},
		{[]*genai.Part{call(DrawToolName, map[string]any{})}, ""},
		{[]*genai.Part{{Text: "просто текст"}}, ""},
	}
	for i, c := range cases {
		if got := DrawAnswer(&genai.Content{Parts: c.parts}); got != c.want {
			t.Errorf("case %d: %q, want %q", i, got, c.want)
		}
	}
}

func TestToolsBuild(t *testing.T) {
	builders := map[string]func() (string, error){
		"timer":     func() (string, error) { tl, err := (&TimerCommander{}).Tool(); return name(tl, err) },
		"stopwatch": func() (string, error) { tl, err := (&StopwatchCommander{}).Tool(); return name(tl, err) },
		"alarm":     func() (string, error) { tl, err := (&AlarmCommander{}).Tool(); return name(tl, err) },
		"reminder":  func() (string, error) { tl, err := (&ReminderCommander{}).Tool(); return name(tl, err) },
		"volume":    func() (string, error) { tl, err := (&VolumeCommander{}).Tool(); return name(tl, err) },
	}
	for want, build := range builders {
		if got, err := build(); err != nil || got != want {
			t.Errorf("%s: %q %v", want, got, err)
		}
	}
	ts, err := DisplayToolset(&Display{}, &Drawing{})
	if err != nil || ts.Name() != "station_display" {
		t.Fatalf("toolset %v %v", ts, err)
	}
}

func name(tl interface{ Name() string }, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return tl.Name(), nil
}
