package stationtools

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// shot is what reached the display.
type shot struct {
	show     *stationv1.DisplayShow
	lifetime time.Duration
}

func TestAsksToHold(t *testing.T) {
	for phrase, want := range map[string]bool{
		"":                           false,
		"нарисуй котика":             false,
		"сейчас нарисуй":             false,
		"ты часто рисуешь":           false,
		"нарисуй на 30 секунд":       true,
		"нарисуй на минуту":          true,
		"на минутку покажи":          true,
		"на полминуты":               true,
		"держи на полчаса":           true,
		"на час":                     true,
		"на 5 мин":                   true,
		"покажи подольше":            true,
		"Покажи ПОДОЛЬШЕ.":           true,
		"пусть горит дольше":         true,
		"надолго оставь":             true,
		"подержи его":                true,
		"оставь рисунок на дисплее":  true,
		"нарисуй котика, Алиса, ну":  false,
		"сколько минут варить яйцо?": true, // a false alarm is harmless: without seconds from the model there is no lifetime
	} {
		if got := asksToHold(phrase); got != want {
			t.Errorf("%q: %v, want %v", phrase, got, want)
		}
	}
}

func TestParseFrames(t *testing.T) {
	cases := []struct {
		name    string
		raw     []string
		want    [][]string
		ignored []string
	}{
		{"one frame", []string{"a1 b1"}, [][]string{{"a1", "b1"}}, nil},
		{"an empty frame is needed for blinking", []string{"a1", ""}, [][]string{{"a1"}, nil}, nil},
		{"commas and case", []string{"A1, b1,c1"}, [][]string{{"a1", "b1", "c1"}}, nil},
		{"repeated name", []string{"a1 a1"}, [][]string{{"a1"}}, nil},
		{"unknown name dropped, the rest is drawn", []string{"a1 z9 a9", "b1 z9"}, [][]string{{"a1"}, {"b1"}}, []string{"z9", "a9"}},
		{"a path does not pass", []string{"../../evil a1"}, [][]string{{"a1"}}, []string{"../../evil"}},
		{"nothing lit is no drawing", []string{"", " "}, nil, nil},
		{"only unknown names", []string{"z9"}, nil, []string{"z9"}},
		{"no frames", nil, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			frames, ignored := ParseFrames(c.raw)
			if !slices.Equal(ignored, c.ignored) {
				t.Fatalf("dropped %q, want %q", ignored, c.ignored)
			}
			if len(frames) != len(c.want) {
				t.Fatalf("%d frames, want %d", len(frames), len(c.want))
			}
			for i, f := range frames {
				if !slices.Equal(f.Segments, c.want[i]) {
					t.Fatalf("frame %d: %q, want %q", i, f.Segments, c.want[i])
				}
			}
		})
	}
}

func TestParseFramesLimit(t *testing.T) {
	raw := slices.Repeat([]string{"a1"}, drawMaxFrames+5)
	if frames, _ := ParseFrames(raw); len(frames) != drawMaxFrames {
		t.Fatalf("%d frames", len(frames))
	}
}

func TestDrawLimits(t *testing.T) {
	cases := []struct {
		frameMs, seconds int
		wantFrame        int32
		wantLife         time.Duration
	}{
		{0, 0, drawFrameDefault, 0},
		{1, 0, drawFrameMin, 0},
		{99999, 0, drawFrameMax, 0},
		{500, 20, 500, 20 * time.Second},
		{-5, -5, drawFrameDefault, 0},
		{0, 99999, drawFrameDefault, drawMaxSeconds * time.Second},
	}
	for _, c := range cases {
		var got shot
		d := &Drawing{Send: func(_ context.Context, show *stationv1.DisplayShow, lifetime time.Duration) error {
			got = shot{show, lifetime}
			return nil
		}}
		res := d.draw(context.Background(), drawArgs{Frames: []string{"a1"}, FrameMs: c.frameMs, Seconds: c.seconds})
		if !res.Ok || got.show.FrameMs != c.wantFrame || got.lifetime != c.wantLife {
			t.Fatalf("%+v: result %+v, frame %d, lifetime %v", c, res, got.show.FrameMs, got.lifetime)
		}
	}
}

func TestDrawWithoutDisplayConnected(t *testing.T) {
	if res := (&Drawing{}).draw(context.Background(), drawArgs{Frames: []string{"a1"}}); res.Ok || res.Error == "" {
		t.Fatalf("result %+v", res)
	}
}

// The model learns about a typo from the tool's answer.
func TestDrawReportsIgnored(t *testing.T) {
	d := &Drawing{Send: func(context.Context, *stationv1.DisplayShow, time.Duration) error { return nil }}
	res := d.draw(context.Background(), drawArgs{Frames: []string{"a1 z9"}})
	if !res.Ok || !slices.Equal(res.Ignored, []string{"z9"}) {
		t.Fatalf("result %+v", res)
	}
}

// The map in the description must not diverge from the real names: the model draws with what it read.
func TestDrawDescriptionNamesRealSegments(t *testing.T) {
	for _, line := range strings.Split(drawDescription, "\n") {
		if !strings.Contains(line, "frames [") {
			continue
		}
		_, after, _ := strings.Cut(line, "frames [")
		list, _, _ := strings.Cut(after, "]")
		var frames []string
		for _, f := range strings.Split(list, `","`) {
			frames = append(frames, strings.Trim(f, `"`))
		}
		parsed, ignored := ParseFrames(frames)
		if len(parsed) == 0 || len(ignored) > 0 {
			t.Fatalf("example %q: %d frames, unknown names %q", line, len(parsed), ignored)
		}
	}
}
