// Package displayspec is the vocabulary of the Station Midi segment clock display: the names of
// its 45 segments and the character glyphs built from them. It is the contract of DisplayShow
// frames: the hub agent draws with these names and drops unknown ones (agent/stationtools), the
// station lights the same names (station/clock). No dependencies: both sides import it
// (docs/architecture-review/boundaries.md, shared layer).
//
// The layout was read off the hardware on 2026-10-25: the channel map comes from the device tree
// of the aw21036 (i2c 3-0037) and aw2101x (i2c 3-0021) chips, 45 segments in total. Digits are
// the standard 7-segment set over these segments.
package displayspec

import "strconv"

// Digit segments are named clock-<segment><position> in sysfs (class cucumber:white:):
// clock-a1…clock-g4. The middle cell (between digits 2 and 3), the dots next to the digits and
// the degree sign have names of their own.
const (
	ColonLo = "p3" // upper and lower dots of the middle cell's colon
	ColonHi = "q3" // (p3/q3 checked on the display)
)

// glyphs are the segments a character in a digit position is made of. The standard 7-segment
// set; ' ' is an empty position, which hides the leading zero of the hour. Latin letters are the
// classic 7-segment glyphs (marquee); Cyrillic is not rendered, except for look-alike letters
// that marquee.go transliterates.
var glyphs = map[rune][]string{
	'0': {"a", "b", "c", "d", "e", "f"},
	'1': {"b", "c"},
	'2': {"a", "b", "d", "e", "g"},
	'3': {"a", "b", "c", "d", "g"},
	'4': {"b", "c", "f", "g"},
	'5': {"a", "c", "d", "f", "g"},
	'6': {"a", "c", "d", "e", "f", "g"},
	'7': {"a", "b", "c"},
	'8': {"a", "b", "c", "d", "e", "f", "g"},
	'9': {"a", "b", "c", "d", "f", "g"},
	'-': {"g"},
	' ': {},

	// Latin: where upper and lower case can be told apart, they get different glyphs
	// (B/b, D/d, G/g…).
	'A': {"a", "b", "c", "e", "f", "g"},
	'B': {"c", "d", "e", "f", "g"},
	'b': {"c", "d", "e", "f", "g"},
	'C': {"a", "d", "e", "f"},
	'c': {"d", "e", "g"},
	'D': {"b", "c", "d", "e", "g"},
	'd': {"b", "c", "d", "e", "g"},
	'E': {"a", "d", "e", "f", "g"},
	'F': {"a", "e", "f", "g"},
	'G': {"a", "c", "d", "e", "f"},
	'g': {"a", "b", "c", "d", "g"},
	'H': {"b", "c", "e", "f", "g"},
	'h': {"c", "e", "f", "g"},
	'I': {"b", "c"},
	'J': {"b", "c", "d"},
	'L': {"d", "e", "f"},
	'n': {"c", "e", "g"},
	'o': {"c", "d", "e", "g"},
	'O': {"a", "b", "c", "d", "e", "f"},
	'P': {"a", "b", "e", "f", "g"},
	'q': {"a", "b", "c", "f", "g"},
	'r': {"e", "g"},
	'S': {"a", "c", "d", "f", "g"},
	't': {"d", "e", "f", "g"},
	'U': {"b", "c", "d", "e", "f"},
	'u': {"c", "d", "e"},
	'y': {"b", "c", "d", "f", "g"},
	'Z': {"a", "b", "d", "e", "g"},
}

// Glyph returns the segment letters of the character r without a position ("a", "b" …): the
// position number 1–4 is appended to them. An unknown character is nil; a space is an empty
// glyph. The slice is shared, do not modify it.
func Glyph(r rune) []string { return glyphs[r] }

// HasGlyph reports whether the character r can be shown in a digit position.
func HasGlyph(r rune) bool {
	_, ok := glyphs[r]
	return ok
}

// DigitSegments returns the segment names of the digit at position pos (1–4).
func DigitSegments(pos int) []string {
	return []string{
		"a" + strconv.Itoa(pos), "b" + strconv.Itoa(pos), "c" + strconv.Itoa(pos),
		"d" + strconv.Itoa(pos), "e" + strconv.Itoa(pos), "f" + strconv.Itoa(pos),
		"g" + strconv.Itoa(pos),
	}
}

// restSegments are the segments outside the four digit positions: the middle cell (two E-shaped
// glyphs h/m/l and the colon), the dot pairs next to the digits and the degree sign. Today they
// are only ever rendered as zero; they are listed so they get cleared after a mode change and
// after foreign writes (our own experiments on the station).
var restSegments = []string{
	"h1", "h2", "m1", "m2", "l1", "l2", // middle cell, glyphs
	ColonLo, ColonHi, // colon
	"p1", "q1", "p2", "q2", // dots of digits 1–2
	"p4", "q4", "p5", "q5", // dots of digits 3–4
	"deg", // degree sign (right edge)
}

// Segments returns all 45 addressable display segments, a new slice on every call: the agent
// draws with them (DisplayFrame), the driver iterates over them.
func Segments() []string {
	out := make([]string, 0, 45)
	for pos := 1; pos <= 4; pos++ {
		out = append(out, DigitSegments(pos)...)
	}
	return append(out, restSegments...)
}

// segmentNames holds the same names to check where a drawing came from: a model can send anything.
var segmentNames = func() map[string]bool {
	names := make(map[string]bool, 45)
	for _, label := range Segments() {
		names[label] = true
	}
	return names
}()

// IsSegment reports whether the display has a segment with this name.
func IsSegment(name string) bool { return segmentNames[name] }
