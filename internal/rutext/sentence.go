package rutext

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// sentenceEnd are the runes that end a sentence for the ear and for TTS: full stop,
// exclamation, question, a single-character ellipsis.
const sentenceEnd = ".!?…"

// sentenceClosers are closing quotes and brackets that may stand
// after a terminator («Привет!»): the sentence boundary comes after the whole
// run, otherwise a quote would be cut right in the middle.
const sentenceClosers = "»\"')]" + "”’"

var (
	mdLinkRe   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	urlRe      = regexp.MustCompile(`https?://\S+|www\.\S+`)
	listMarkRe = regexp.MustCompile(`^\s*(?:[-*•]|\d+[.)])\s+`)
	headingRe  = regexp.MustCompile(`^\s*#+\s*`)
	emphasisRe = regexp.MustCompile("[*_`~]+")
	spaceRe    = regexp.MustCompile(`\s+`)
)

// Speech prepares the agent's answer for synthesis: no markdown and links (TTS
// reads them aloud any old way), lines are joined into sentences, since a list
// item or a heading has no full stop of its own and without one the synthesiser runs them
// together into a tongue-twister. Numbers, units, signs, abbreviations and emoji become words
// (Normalize). The hub's TTS chain has no per-sentence limit.
func Speech(s string) string {
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = urlRe.ReplaceAllString(s, "")
	var parts []string
	for _, line := range strings.Split(s, "\n") {
		line = listMarkRe.ReplaceAllString(line, "")
		line = headingRe.ReplaceAllString(line, "")
		line = strings.TrimSpace(Normalize(emphasisRe.ReplaceAllString(line, "")))
		if line == "" {
			continue
		}
		if last, _ := utf8.DecodeLastRuneInString(line); !strings.ContainsRune(sentenceEnd+",:;", last) {
			line += "."
		}
		parts = append(parts, line)
	}
	return strings.TrimSpace(spaceRe.ReplaceAllString(strings.Join(parts, " "), " "))
}

// SplitSentences cuts text into sentences for TTS: the agent streams text in
// finished sentences, synthesis starts from the first (design.md §5.2), and
// a whole sentence goes out in one Synthesize call. The boundary is a run
// of terminators («?!», «...», «…») plus closing quotes/brackets, and
// only before a space or the end of the text: the dot in «3.5» or «т.д.»
// is not a boundary. Non-empty text always gives at least one sentence,
// empty text an empty slice.
func SplitSentences(s string) []string {
	runes := []rune(s)
	var phrases []string
	start, i := 0, 0
	for i < len(runes) {
		if !strings.ContainsRune(sentenceEnd, runes[i]) {
			i++
			continue
		}
		// Consume the run of terminators («?!», «...») and the tail of quotes/brackets.
		for i < len(runes) && strings.ContainsRune(sentenceEnd, runes[i]) {
			i++
		}
		for i < len(runes) && strings.ContainsRune(sentenceClosers, runes[i]) {
			i++
		}
		if i < len(runes) && !unicode.IsSpace(runes[i]) {
			continue // not a boundary: a dot inside a number, an abbreviation and the like
		}
		if ph := strings.TrimSpace(string(runes[start:i])); ph != "" {
			phrases = append(phrases, ph)
		}
		start = i
	}
	if ph := strings.TrimSpace(string(runes[start:])); ph != "" {
		phrases = append(phrases, ph)
	}
	return phrases
}
