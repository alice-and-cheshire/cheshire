// clock_test.go: frame logic on a fake writer: the sysfs paths are
// replaced, the order of writes is recorded. No hardware needed
// (AGENTS.md: tests must not require hardware).
package clock

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/displayspec"
)

// fakeBus is for tests that write: it remembers the last write per segment
// and the order of first touch. The GCR attribute is visible too.
type fakeBus struct {
	vals   map[string]string
	order  []string
	failOn string // a path that fails
}

func newFake() *fakeBus {
	return &fakeBus{vals: map[string]string{}}
}

func (f *fakeBus) write(path, value string) error {
	if f.failOn != "" && strings.Contains(path, f.failOn) {
		return errors.New("boom")
	}
	if _, seen := f.vals[path]; !seen {
		f.order = append(f.order, path)
	}
	f.vals[path] = value
	return nil
}

func (f *fakeBus) get(label string) string {
	return f.vals["/leds/"+labelPrefix+label+"/brightness"]
}

func newTestDisplay(f *fakeBus) *Display {
	return newDisplay("/leds", "/enable", f.write)
}

// lit returns which segments are non-zero on the fake.
func (f *fakeBus) lit() []string {
	var out []string
	for _, label := range displayspec.Segments() {
		if v := f.get(label); v != "" && v != "0" {
			out = append(out, label+"="+v)
		}
	}
	return out
}

func TestSetTimeFullFrame(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	if err := d.SetTime(12, 34); err != nil {
		t.Fatal(err)
	}
	// The first frame is written whole (empty cache: take over writes by others)
	if got := len(f.order); got != 45 {
		t.Fatalf("the first frame must write all 45 segments, it writes %d", got)
	}
	want := map[string]bool{
		"b1": true, "c1": true, // 1
		"a2": true, "b2": true, "d2": true, "e2": true, "g2": true, // 2
		"a3": true, "b3": true, "c3": true, "d3": true, "g3": true, // 3
		"b4": true, "c4": true, "f4": true, "g4": true, // 4
		"p3": true, "q3": true, // colon
	}
	for label := range want {
		if f.get(label) == "0" || f.get(label) == "" {
			t.Errorf("segment %s is not lit in 12:34", label)
		}
	}
	for _, dark := range []string{"a1", "d1", "e1", "f1", "g1", "h1", "deg", "p1", "q5"} {
		if f.get(dark) != "0" {
			t.Errorf("segment %s must be off, wrote %q", dark, f.get(dark))
		}
	}
}

// The user's request of 2026-11-06: the time is always four digits, "09:41", not " 9:41".
func TestSetTimeAlwaysFourDigits(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	if err := d.SetTime(9, 41); err != nil {
		t.Fatal(err)
	}
	for _, seg := range []string{"a1", "b1", "c1", "d1", "e1", "f1"} {
		if f.get(seg) == "0" {
			t.Errorf("leading zero: %s must be lit", seg)
		}
	}
	if f.get("g1") != "0" {
		t.Error("leading zero: the middle segment must be empty")
	}
	if f.get("a2") == "0" || f.get("d2") == "0" {
		t.Error("nine not drawn") // 9 = a,c,d,f,g
	}
}

// Midnight is four digits too.
func TestSetTimeMidnight(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	if err := d.SetTime(0, 5); err != nil {
		t.Fatal(err)
	}
	for _, seg := range []string{"a1", "a2", "a3"} {
		if f.get(seg) == "0" {
			t.Errorf("00:05: %s must be lit", seg)
		}
	}
}

func TestMinuteDiff(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	if err := d.SetTime(12, 34); err != nil {
		t.Fatal(err)
	}
	before := map[string]string{}
	for _, seg := range displayspec.DigitSegments(4) {
		before[seg] = f.get(seg)
	}
	if err := d.SetTime(12, 35); err != nil {
		t.Fatal(err)
	}
	// 34→35: the fourth digit 4 (b,c,f,g) → 5 (a,c,d,f,g):
	// b4 goes off, a4/d4 light up, the common c4/f4/g4 are not touched.
	if f.get("b4") != "0" {
		t.Errorf("b4 must go off (4→5), wrote %q", f.get("b4"))
	}
	if f.get("a4") == "0" {
		t.Error("a4 must light up (4→5)")
	}
	if f.get("c4") != before["c4"] || f.get("f4") != before["f4"] || f.get("g4") != before["g4"] {
		t.Error("segments common to 4 and 5 must not be rewritten")
	}
	// segments of other digits are untouched
	if f.get("a2") == "0" {
		t.Error("digit 2 changed: the diff is broken")
	}
}

func TestBrightness(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	_ = d.SetTime(12, 34)
	d.SetBrightness(0.5)
	want := fmt.Sprintf("%d", 60) // 120 * 0.5
	if got := f.get("b1"); got != want {
		t.Errorf("brightness 0.5: b1 = %q, want %q", got, want)
	}
	d.SetBrightness(0)
	if got := f.get("b1"); got != "0" {
		t.Errorf("brightness 0: b1 = %q, want 0", got)
	}
	// zero brightness does not lose the frame: back to 1.0, the digits are lit again
	d.SetBrightness(1)
	if got := f.get("b1"); got != "120" {
		t.Errorf("brightness 1.0: b1 = %q, want 120", got)
	}
}

func TestBadText(t *testing.T) {
	d := newTestDisplay(newFake())
	for _, bad := range []string{"АБВГ", "12:3", ":1234", "12345"} {
		if err := d.SetText(bad); err == nil {
			t.Errorf("text %q must be rejected", bad)
		}
	}
}

func TestEnable(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	if err := d.Enable(); err != nil {
		t.Fatal(err)
	}
	if got := f.vals["/enable"]; got != "177" { // 0xB1
		t.Errorf("enable = %q, want 177", got)
	}
}

func TestWriteError(t *testing.T) {
	f := newFake()
	f.failOn = "clock-b1"
	d := newTestDisplay(f)
	if err := d.SetTime(11, 11); err == nil {
		t.Fatal("a segment write error must surface")
	}
}

func TestOff(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	_ = d.SetTime(12, 34)
	if err := d.Off(); err != nil {
		t.Fatal(err)
	}
	if lit := f.lit(); len(lit) != 0 {
		t.Errorf("Off did not turn off: %v", lit)
	}
}
