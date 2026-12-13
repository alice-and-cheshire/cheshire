package redact

// places.go: the home's own coordinates in any spelling. The shape rule takes a pair with three
// decimals or more («52.5200, 13.4050»); a model that rounds («52.52») or writes one number at a
// time («широта 52,520») would slip past it. A number close to a known point goes whatever its
// shape.

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Point is a place the home knows: zone.home.
type Point struct {
	Lat, Lon float64
}

// pointTolerance — how near a number must be to a coordinate of a point to be taken for it: about a
// kilometre, more than any rounding a model does to two decimals.
const pointTolerance = 0.01

// reDecimal — a number with at least two decimals, by dot or comma, not part of a longer dotted run
// (a version like 52.52.1 is checked in the code: RE2 has no lookahead).
var reDecimal = regexp.MustCompile(`(^|[^\p{L}\p{N}_.])(-?\d{1,3}[.,]\d{2,})`)

// scrubPoints replaces numbers near the coordinates of the dictionary's points.
func (s *Scrubber) scrubPoints(text string) string {
	if len(s.points) == 0 {
		return text
	}
	idx := reDecimal.FindAllStringSubmatchIndex(text, -1)
	if idx == nil {
		return text
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		start, end := m[4], m[5]
		if end+1 < len(text) && text[end] == '.' && isDigit(text[end+1]) {
			continue // 52.52.1: a version, not a number
		}
		if !s.nearPoint(text[start:end]) {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString("<coordinate>")
		last = end
	}
	b.WriteString(text[last:])
	return b.String()
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (s *Scrubber) nearPoint(num string) bool {
	v, err := strconv.ParseFloat(strings.Replace(num, ",", ".", 1), 64)
	if err != nil {
		return false
	}
	for _, p := range s.points {
		if math.Abs(v-p.Lat) <= pointTolerance || math.Abs(v-p.Lon) <= pointTolerance {
			return true
		}
	}
	return false
}
