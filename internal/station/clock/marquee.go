// marquee.go: the scrolling text and little animations on the display's 45 segments.
//
// Marquee: the text scrolls through a window of 4 digit positions (the classic
// trick of 7-segment displays; there is no pixel matrix here). '°' in
// the text lights the native degree segment, ':' the native colon; they
// take no position and "slip" between the digits.
//
// Animations are frame cycles of the dots by the digits, the middle cell and the degree
// (the digits stay free: the temperature can be shown at the same time).
package clock

import (
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/displayspec"
)

// Frame is a display frame: 4 positions + service segments.
type Frame struct {
	Slots [4]rune // ' ' is an empty position
	Colon bool    // the colon of the middle cell
	Deg   bool    // the degree sign on the right
}

// Lit returns the set of lit segments of the frame (for Display.ShowFrame).
func (f Frame) Lit() map[string]struct{} {
	lit := map[string]struct{}{}
	for i, r := range f.Slots {
		for _, seg := range displayspec.Glyph(r) {
			lit[seg+itoa(i+1)] = struct{}{}
		}
	}
	if f.Colon {
		lit[displayspec.ColonLo] = struct{}{}
		lit[displayspec.ColonHi] = struct{}{}
	}
	if f.Deg {
		lit["deg"] = struct{}{}
	}
	return lit
}

// ShowFrame shows an arbitrary frame (marquee, animations). Turns off everything
// that is not in the frame.
func (d *Display) ShowFrame(f Frame) error {
	return d.show(f.Lit())
}

// ShowLit shows a frame directly as a set of segments; animations use
// the dots and the middle cell, which Frame does not have.
func (d *Display) ShowLit(lit map[string]struct{}) error {
	return d.show(lit)
}

// item is an element of the marquee stream: a position glyph or a service segment.
type item struct {
	r     rune // glyph; 0 means a service segment
	colon bool
	deg   bool
}

// Marquee splits scrolling text into frames: 4 empty positions are added
// on the left and on the right, and the window moves along the stream one
// element at a time. Characters that cannot be shown become a space so the text
// does not run together.
func Marquee(text string) []Frame {
	var stream []item
	for _, r := range strings.ToUpper(text) {
		switch r {
		case ':':
			stream = append(stream, item{colon: true})
		case '°', '*':
			// '°' is awkward to type, so '*' is accepted too
			stream = append(stream, item{deg: true})
		default:
			if g, ok := translit[r]; ok {
				r = g // Cyrillic → the nearest glyph that can be shown
			}
			if !displayspec.HasGlyph(r) {
				r = ' '
			}
			stream = append(stream, item{r: r})
		}
	}
	pad := []item{{r: ' '}, {r: ' '}, {r: ' '}, {r: ' '}}
	stream = append(append(append([]item{}, pad...), stream...), pad...)

	var frames []Frame
	for start := 0; start < len(stream); start++ {
		f := Frame{Slots: [4]rune{' ', ' ', ' ', ' '}} // the tail of the stream is empty positions
		slot := 0
		for i := start; i < len(stream) && slot < 4; i++ {
			it := stream[i]
			switch {
			case it.colon:
				f.Colon = true
			case it.deg:
				f.Deg = true
			default:
				f.Slots[slot] = it.r
				slot++
			}
		}
		frames = append(frames, f)
	}
	return frames
}

// translit maps Cyrillic to the nearest glyph that can be shown. There are few
// full matches (С, Е, О, Н, Р, А look alike; the rest does not render on
// 7 segments): letters that do not look alike become a space, and the text is read
// by the digits and the letters that can be shown.
var translit = map[rune]rune{
	'А': 'A', 'В': 'B', 'Д': 'D', 'Е': 'E', 'Н': 'H', 'О': 'O', 'Р': 'P',
	'С': 'C', 'Т': 't', 'У': 'y', 'Г': 't', 'З': '3', 'Ч': '4',
	'Ь': 'b', 'Ы': 'b', 'Ъ': 'b',
}

// StaticText returns a static frame from text (temperature, timer).
// The degree segment sits at the right edge of the display, so text with '°'
// is pushed to the right: "10°" reads as one piece. A time with three
// digits ("9:41") is shifted to the right too: the hours take two
// positions, as on a clock.
func StaticText(text string) map[string]struct{} {
	s := strings.ToUpper(text)
	deg := strings.HasSuffix(s, "°") || strings.HasSuffix(s, "*")
	s = strings.TrimSuffix(strings.TrimSuffix(s, "°"), "*")

	var rs []rune
	colon := false
	for _, r := range s {
		if r == ':' {
			colon = true
			continue
		}
		if g, ok := translit[r]; ok {
			r = g
		}
		if !displayspec.HasGlyph(r) {
			r = ' '
		}
		rs = append(rs, r)
	}
	if len(rs) > 4 {
		rs = rs[:4]
	}
	f := Frame{Slots: [4]rune{' ', ' ', ' ', ' '}, Deg: deg}
	start := 0
	switch {
	case deg && len(rs) < 4: // towards the degree at the right edge
		start = 4 - len(rs)
	case colon && len(rs) == 3: // "9:41": the minute digits in positions 3–4
		start = 1
	}
	for i, r := range rs {
		if start+i < 4 {
			f.Slots[start+i] = r
		}
	}
	f.Colon = colon
	return f.Lit()
}

// Anims are named animations: frame cycles of the dots by the digits
// (dots…), the middle cell (h/m/l) and the degree. The frame period is the same,
// 400 ms (a constant of cheshired's controller).
var Anims = map[string][]map[string]struct{}{
	// rain: drops fall along the two columns of the middle cell: top→middle→bottom.
	"rain": {
		{"h1": {}, "m1": {}, "l1": {}},
		{"h2": {}, "m2": {}, "l2": {}},
		{"p1": {}, "q1": {}, "p5": {}, "q5": {}, "p2": {}, "q2": {}},
		{"p2": {}, "q2": {}, "p4": {}, "q4": {}},
	},
	// snow: twinkling dots: even and odd pairs in turn.
	"snow": {
		{"p1": {}, "q1": {}, "p5": {}, "q5": {}},
		{"p2": {}, "q2": {}, "p4": {}, "q4": {}},
	},
	// sun: all the warmth at once: dots, the middle cell and the degree.
	"sun": {
		{"p1": {}, "q1": {}, "p2": {}, "q2": {}, "p4": {}, "q4": {},
			"p5": {}, "q5": {}, "h1": {}, "h2": {}, "m1": {}, "m2": {},
			"l1": {}, "l2": {}, "deg": {}},
	},
	// pulse: a "heartbeat" of the middle cell: it spreads out from the centre.
	"pulse": {
		{"p3": {}, "q3": {}},
		{"h1": {}, "h2": {}, "l1": {}, "l2": {}},
		{"m1": {}, "m2": {}},
	},
}

// itoa avoids strconv in the frame's hot path.
func itoa(v int) string {
	if v >= 1 && v <= 4 {
		return "1234"[v-1 : v]
	}
	return ""
}

// Preview is what STATIC text will really show: Cyrillic transliterated,
// characters that cannot be shown → '·', cut to 4 positions + '…', a trailing
// degree. The display remote in the station card of the hub UI shows this BEFORE sending,
// so a person sees in advance what becomes of "ABCDE" or «привет»
// (7 segments are not a pixel matrix, "not every character shows").
func Preview(text string) string {
	s := strings.ToUpper(text)
	deg := strings.HasSuffix(s, "°") || strings.HasSuffix(s, "*")
	var rs []rune
	for _, r := range s {
		switch r {
		case '°', '*':
			continue
		}
		if g, ok := translit[r]; ok {
			r = g
		}
		if !displayspec.HasGlyph(r) {
			rs = append(rs, '·') // this position stays dark
			continue
		}
		rs = append(rs, r)
	}
	if len(rs) > 4 {
		rs = append(rs[:4], '…')
	}
	out := string(rs)
	if deg {
		out += "°"
	}
	return out
}
