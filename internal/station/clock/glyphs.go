// glyphs.go: the frame "12:34" from the display vocabulary (internal/displayspec: segment names and glyphs).
package clock

import (
	"strconv"

	"github.com/alice-and-cheshire/cheshire/internal/displayspec"
)

// litFor returns which segments are lit in a frame with the text "DD:DD" or "DDDD".
// ':' takes the position between digits 2 and 3. Returns an error on a glyph
// that is not in the table: a silently empty digit hides a typo.
func litFor(text string) (map[string]struct{}, error) {
	lit := map[string]struct{}{}
	digits := make([]rune, 0, 4)
	colon := false
	for _, r := range text {
		switch r {
		case ':':
			if len(digits) != 2 {
				return nil, ErrBadText
			}
			colon = true
		default:
			if !displayspec.HasGlyph(r) {
				return nil, ErrBadText
			}
			if len(digits) == 4 {
				return nil, ErrBadText
			}
			digits = append(digits, r)
		}
	}
	if len(digits) < 4 && colon { // "12:" without minutes is not a frame
		return nil, ErrBadText
	}
	for i, r := range digits {
		for _, seg := range displayspec.Glyph(r) {
			lit[seg+strconv.Itoa(i+1)] = struct{}{}
		}
	}
	if colon {
		lit[displayspec.ColonLo] = struct{}{}
		lit[displayspec.ColonHi] = struct{}{}
	}
	return lit, nil
}
