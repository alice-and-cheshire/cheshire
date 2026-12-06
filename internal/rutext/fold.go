package rutext

// fold.go prepares words for comparison: the transcript, the catalog, the list and the model write them
// with different case, with and without «ё», with punctuation.

import (
	"strings"
	"unicode"
)

// Fold is the string without case and with «ё» as «е»: «Ёлка» and «елка» are the same.
func Fold(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "ё", "е")
}

// Words are the string's words after Fold: letters and digits, everything else separates.
func Words(s string) []string {
	return strings.FieldsFunc(Fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// WordMatch is the share of words of want found in got (Words: no case, ё as е, no punctuation);
// a word repeated in want counts as many times as it occurs in got.
func WordMatch(want, got string) float64 {
	w, g := Words(want), Words(got)
	if len(w) == 0 {
		return 0
	}
	have := map[string]int{}
	for _, x := range g {
		have[x]++
	}
	hit := 0
	for _, x := range w {
		if have[x] > 0 {
			have[x]--
			hit++
		}
	}
	return float64(hit) / float64(len(w))
}
