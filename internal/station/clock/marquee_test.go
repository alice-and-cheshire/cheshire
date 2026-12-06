// marquee_test.go: marquee frames and animations: pure logic,
// no hardware.
package clock

import (
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/displayspec"
)

func TestMarqueeWindow(t *testing.T) {
	frames := Marquee("21°C")
	if len(frames) < 8 {
		t.Fatalf("%d frames: too few even for scrolling in and out", len(frames))
	}
	// the first frame is empty (scrolling in from the right)
	if lit := frames[0].Lit(); len(lit) != 0 {
		t.Errorf("the first frame must be empty, lit %v", lit)
	}
	// in the middle of the series, a frame with '2' in the first position
	found2, foundDeg := false, false
	for _, f := range frames {
		lit := f.Lit()
		if _, ok := lit["a1"]; ok { // '2' = a,b,d,e,g
			found2 = true
		}
		if _, ok := lit["deg"]; ok {
			foundDeg = true
		}
	}
	if !found2 {
		t.Error("«2» never shown in the left position")
	}
	if !foundDeg {
		t.Error("the degree did not light")
	}
	// the last frame is empty (scrolling out to the left)
	if last := frames[len(frames)-1]; len(last.Lit()) != 0 {
		t.Errorf("the last frame must be empty, lit %v", last.Lit())
	}
}

func TestMarqueeTranslit(t *testing.T) {
	// ПОГОДА → _ O t O D A: П does not render (a gap), Г→t, Д→D
	frames := Marquee("ПОГОДА")
	joined := ""
	for _, f := range frames {
		for _, r := range f.Slots {
			if r != ' ' {
				joined += string(r)
			}
		}
	}
	for _, want := range []string{"O", "t", "D", "A"} {
		if !contains(joined, want) {
			t.Errorf("character %q did not scroll: %q", want, joined)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestFrameLitDigits(t *testing.T) {
	f := Frame{Slots: [4]rune{'1', '2', '3', '4'}, Colon: true, Deg: true}
	lit := f.Lit()
	// 1 = b,c; 2 = a,b,d,e,g; 3 = a,b,c,d,g; 4 = b,c,f,g
	want := map[string]bool{
		"b1": true, "c1": true,
		"a2": true, "b2": true, "d2": true, "e2": true, "g2": true,
		"a3": true, "b3": true, "c3": true, "d3": true, "g3": true,
		"b4": true, "c4": true, "f4": true, "g4": true,
		"p3": true, "q3": true, "deg": true,
	}
	for label := range want {
		if _, ok := lit[label]; !ok {
			t.Errorf("segment %s is not in the frame", label)
		}
	}
	if len(lit) != len(want) {
		t.Errorf("extra segments in the frame: %d instead of %d", len(lit), len(want))
	}
}

func TestAnims(t *testing.T) {
	for name, frames := range Anims {
		if len(frames) < 1 { // "sun" is a static animation, one frame
			t.Errorf("animation %q is empty", name)
		}
		for i, lit := range frames {
			if len(lit) == 0 {
				t.Errorf("animation %q, frame %d is empty", name, i)
			}
			for label := range lit {
				if !validLabel(label) {
					t.Errorf("animation %q, frame %d: nonexistent segment %q", name, i, label)
				}
			}
		}
	}
}

// validLabel reports whether a segment is in the full inventory (displayspec.Segments).
func validLabel(label string) bool {
	for _, l := range displayspec.Segments() {
		if l == label {
			return true
		}
	}
	return false
}

func TestShowFrame(t *testing.T) {
	f := newFake()
	d := newTestDisplay(f)
	if err := d.ShowFrame(Frame{Slots: [4]rune{'8', '8', '8', '8'}}); err != nil {
		t.Fatal(err)
	}
	if got := f.get("a1"); got == "0" || got == "" {
		t.Error("8 not shown")
	}
	if f.get("deg") != "0" {
		t.Error("deg must be off")
	}
}

func TestStaticTextDegRightAlign(t *testing.T) {
	// "10°": the degree at the right edge, the digits pushed against it: positions
	// 3–4, not 1–2 (found on the speaker: "10" read at the left edge).
	lit := StaticText("10°")
	if _, ok := lit["b3"]; !ok { // '1' = b,c in the third position
		t.Error("«1» must be in the third position")
	}
	if _, ok := lit["a4"]; !ok { // '0' = a..f in the fourth position
		t.Error("«0» must be in the fourth position")
	}
	if _, ok := lit["b1"]; ok {
		t.Error("the first position must be empty")
	}
	if _, ok := lit["deg"]; !ok {
		t.Error("the degree is not lit")
	}
}

func TestStaticTextTime941(t *testing.T) {
	// "9:41": the hours take both positions, the minute digits 3–4.
	lit := StaticText("9:41")
	if _, ok := lit["b2"]; !ok { // '9' in the second position
		t.Error("«9» must be in the second position")
	}
	if _, ok := lit["f3"]; !ok { // '4' in the third (4 = b,c,f,g)
		t.Error("«4» must be in the third position")
	}
	if _, ok := lit["p3"]; !ok {
		t.Error("the colon is not lit")
	}
}

func TestStaticTextPlain(t *testing.T) {
	// Ordinary text is on the left, unshifted.
	lit := StaticText("hi")
	if _, ok := lit["c1"]; !ok { // 'h' = c,e,f,g in the first position
		t.Error("«h» must be in the first position")
	}
}
