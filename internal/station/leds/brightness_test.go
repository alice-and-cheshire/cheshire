package leds

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLevelCurve(t *testing.T) {
	a := NewAutoBrightness("")
	if got := a.level(0); got != a.minLevel {
		t.Errorf("darkness: %v, want the minimum %v", got, a.minLevel)
	}
	if got := a.level(-10); got != a.minLevel {
		t.Errorf("negative sample: %v, want the minimum %v", got, a.minLevel)
	}
	if got := a.level(a.rawMax); math.Abs(got-1) > 1e-9 {
		t.Errorf("daytime ceiling: %v, want 1", got)
	}
	if got := a.level(10 * a.rawMax); got > 1+1e-9 {
		t.Errorf("sample above the ceiling: %v, want ≤ 1", got)
	}
	// monotonicity
	prev := math.Inf(-1)
	for raw := 0.0; raw <= 12000; raw += 250 {
		l := a.level(raw)
		if l < prev-1e-12 {
			t.Fatalf("the curve is not monotonic at %v: %v < %v", raw, l, prev)
		}
		prev = l
	}
	// reference points from hardware.md "Sensors and input": night is tens, day is thousands
	if got := a.level(30); got > 0.5 {
		t.Errorf("night (raw 30): %v, want < 0.5", got)
	}
	if got := a.level(4000); got < 0.8 {
		t.Errorf("day (raw 4000): %v, want ≥ 0.8", got)
	}
}

// The live case of 2026-11-06: the light was off, the sensor gave 9, and the digits were lit at PWM 41 of 255.
func TestClockDimsInDarkRoom(t *testing.T) {
	clock := NewClockBrightness("")
	ring := NewAutoBrightness("")
	const maxPWM = 120 // clock.DefaultMaxPWM: this package does not import the clock
	for _, raw := range []float64{-3, 0, 3, 9, 15} {
		if got := clock.level(raw); got != clockNightLevel {
			t.Errorf("dark (raw %v): level %v", raw, got)
		}
	}
	if pwm := int(clock.level(9) * maxPWM); pwm < 3 || pwm > 8 {
		t.Errorf("PWM %d in the dark", pwm)
	}
	// The ring lives by the old curve.
	if got := ring.level(9); math.Abs(got-0.34) > 0.01 {
		t.Errorf("ring at raw 9: %v", got)
	}
	// The room is lit: the digits shine like the ring.
	for _, raw := range []float64{40, 100, 500, 4000, 20000} {
		if got, want := clock.level(raw), ring.level(raw); got != want {
			t.Errorf("light (raw %v): %v, want %v", raw, got, want)
		}
	}
	// From a dark room to a lit one without steps: a step would blink when the light wavers.
	prev := clock.level(0)
	for raw := 0.0; raw <= 12000; raw += 0.5 {
		l := clock.level(raw)
		if l < prev-1e-12 {
			t.Fatalf("the curve is not monotonic at %v: %v < %v", raw, l, prev)
		}
		if l-prev > 0.05 {
			t.Fatalf("a step at raw %v: %v → %v", raw, prev, l)
		}
		prev = l
	}
}

// Turning down has to go all the way. From a level slightly above the night one the difference is below the dead band, and without a special
// rule the digits would stay brighter than they should.
func TestClockReachesNightLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in_intensity_raw")
	if err := os.WriteFile(path, []byte("16\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewClockBrightness(path)
	a.interval = 2 * time.Millisecond
	a.fadeEvery = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	levels := make(chan float64, 1024)
	if err := a.Start(ctx, func(l float64) { levels <- l }); err != nil {
		t.Fatal(err)
	}
	first := recvLevel(t, levels, "first level")
	if first <= clockNightLevel || first-clockNightLevel >= a.deadband {
		t.Fatalf("first level %v: the test expects a difference inside the dead band", first)
	}
	if err := os.WriteFile(path, []byte("9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for {
		if got := recvLevel(t, levels, "night level"); got == clockNightLevel {
			return
		}
	}
}

// The user's request of 2026-11-06: brightness changes smoothly. The light was turned off and on again:
// the level moves in small steps, without overshooting the target, and reaches it exactly.
func TestBrightnessFadesSmoothly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in_intensity_raw")
	if err := os.WriteFile(path, []byte("1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewClockBrightness(path)
	a.interval = 2 * time.Millisecond
	a.alpha = 1 // no sensor smoothing: only the smoothness of the change is tested
	a.fadeEvery = time.Millisecond
	a.fadeStep = 1.05
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	levels := make(chan float64, 4096)
	if err := a.Start(ctx, func(l float64) { levels <- l }); err != nil {
		t.Fatal(err)
	}
	walk := func(from, to float64, what string) {
		t.Helper()
		prev, steps := from, 0
		for prev != to {
			l := recvLevel(t, levels, what)
			ratio := math.Max(l/prev, prev/l)
			if ratio > a.fadeStep*(1+1e-9) {
				t.Fatalf("%s: jump %v → %v", what, prev, l)
			}
			if (to > from && (l < prev || l > to)) || (to < from && (l > prev || l < to)) {
				t.Fatalf("%s: level %v off the path %v → %v", what, l, prev, to)
			}
			prev = l
			steps++
		}
		if steps < 20 {
			t.Fatalf("%s: only %d steps, that is not smooth", what, steps)
		}
	}
	day := a.level(1000)
	if first := recvLevel(t, levels, "first level"); first != day {
		t.Fatalf("first level %v, want %v right away: no point in fading in after start", first, day)
	}
	if err := os.WriteFile(path, []byte("9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	walk(day, clockNightLevel, "light turned off")
	if err := os.WriteFile(path, []byte("1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	walk(clockNightLevel, day, "light turned on")
}

// The digits' full swing takes about three seconds: faster looks jerky, slower feels like
// the speaker does not react.
func TestFadeDuration(t *testing.T) {
	a := NewClockBrightness("")
	level, ticks := clockNightLevel, 0
	for level != 1.0 {
		level = fadeToward(level, 1, a.fadeStep)
		ticks++
	}
	if d := time.Duration(ticks) * a.fadeEvery; d < 2500*time.Millisecond || d > 3500*time.Millisecond {
		t.Fatalf("full swing in %v", d)
	}
}

// The log needs the target and the sensor reading, not every step of the smooth change.
func TestOnTargetReportsGoalsOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in_intensity_raw")
	if err := os.WriteFile(path, []byte("9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewClockBrightness(path)
	a.interval = 2 * time.Millisecond
	a.alpha = 1
	a.fadeEvery = time.Millisecond
	type goal struct{ level, raw float64 }
	goals := make(chan goal, 64)
	a.OnTarget = func(level, raw float64) { goals <- goal{level, raw} }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Start(ctx, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	recv := func() goal {
		t.Helper()
		select {
		case g := <-goals:
			return g
		case <-time.After(2 * time.Second):
			t.Fatal("target not reported")
			return goal{}
		}
	}
	if g := recv(); g.level != clockNightLevel || g.raw != 9 {
		t.Fatalf("first target %+v", g)
	}
	if err := os.WriteFile(path, []byte("1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if g := recv(); g.raw != 1000 || g.level != a.level(1000) {
		t.Fatalf("second target %+v", g)
	}
	time.Sleep(50 * time.Millisecond) // the smooth change goes on, the target stays the same
	select {
	case g := <-goals:
		t.Fatalf("extra target %+v", g)
	default:
	}
}

func recvLevel(t *testing.T, ch <-chan float64, what string) float64 {
	t.Helper()
	select {
	case l := <-ch:
		return l
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s for 2 s", what)
		return 0
	}
}

func waitLevelBelow(t *testing.T, ch <-chan float64, limit float64, what string) float64 {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var l float64
		select {
		case l = <-ch:
		case <-time.After(time.Until(deadline)):
			t.Fatalf("timed out waiting for %s (below %v) for 3 s", what, limit)
			return 0
		}
		if l < limit {
			return l
		}
	}
}

func TestAutoBrightnessDayNight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in_intensity_raw")
	if err := os.WriteFile(path, []byte("4000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewAutoBrightness(path)
	a.interval = 5 * time.Millisecond // the test speeds up polling
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	levels := make(chan float64, 128)
	if err := a.Start(ctx, func(l float64) { levels <- l }); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// the first sample goes out right away and unsmoothed
	first := recvLevel(t, levels, "first level (day)")
	if want := a.level(4000); math.Abs(first-want) > 0.02 {
		t.Errorf("first level %v, want %v (raw 4000)", first, want)
	}
	// night: raw values drop to tens, the EMA pulls the level down
	if err := os.WriteFile(path, []byte("25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	night := waitLevelBelow(t, levels, 0.5, "night level")
	if night < a.minLevel-0.01 {
		t.Errorf("night level %v below the curve's minimum %v", night, a.minLevel)
	}
}

func TestAutoBrightnessHysteresis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in_intensity_raw")
	if err := os.WriteFile(path, []byte("1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewAutoBrightness(path)
	a.interval = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	levels := make(chan float64, 128)
	if err := a.Start(ctx, func(l float64) { levels <- l }); err != nil {
		t.Fatalf("Start: %v", err)
	}
	first := recvLevel(t, levels, "first level")
	if want := a.level(1000); math.Abs(first-want) > 0.02 {
		t.Errorf("first level %v, want %v (raw 1000)", first, want)
	}
	// a shift of 1000→1015 changes the level by ~0.002, deep inside the dead
	// band: the ring must not twitch
	if err := os.WriteFile(path, []byte("1015\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond) // dozens of samples
	select {
	case l := <-levels:
		t.Fatalf("extra emission on a shift of 1000→1015: %v", l)
	default:
	}
}

func TestAutoBrightnessSensorErrors(t *testing.T) {
	// the sensor is unavailable or returns garbage instead of a number: no panic and no emission
	sources := map[string]func() (io.Reader, error){
		"open error":  func() (io.Reader, error) { return nil, errors.New("no /sys") },
		"parse error": func() (io.Reader, error) { return strings.NewReader("not a number"), nil },
		"empty":       func() (io.Reader, error) { return strings.NewReader("  \n"), nil },
	}
	for name, open := range sources {
		a := newAutoBrightness(open)
		a.interval = 5 * time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		emitted := make(chan float64, 1)
		if err := a.Start(ctx, func(l float64) {
			select {
			case emitted <- l:
			default:
			}
		}); err != nil {
			t.Fatalf("%s: Start: %v", name, err)
		}
		time.Sleep(60 * time.Millisecond)
		select {
		case l := <-emitted:
			t.Errorf("%s: no emission expected, got %v", name, l)
		default:
		}
		cancel()
	}
}

func TestAutoBrightnessStartErrors(t *testing.T) {
	a := NewAutoBrightness(DefaultSensorPath)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Start(ctx, nil); err == nil {
		t.Error("Start without onChange must return an error")
	}
	if err := a.Start(ctx, func(float64) {}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := a.Start(ctx, func(float64) {}); err == nil {
		t.Error("a second Start must return an error")
	}
}
