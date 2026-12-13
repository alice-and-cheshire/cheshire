// Package redact strips personal data from text that leaves the home: the problem reports the hub
// files as public GitHub issues (internal/hub/reporting). It is deterministic on purpose: it runs
// before the model sees anything and again over what the model wrote, so a model that ignores its
// instructions cannot put back what was taken out.
//
// Two kinds of things go:
//
//   - what only this home knows, from a Dictionary: people and users, stations and rooms, Home
//     Assistant entities with their friendly names and aliases. They become stable placeholders
//     (person-1, station-1, room-1, light.entity-1), numbered in order of first appearance, so a
//     reader still sees that the same lamp was meant twice. Russian names are matched in all their
//     grammatical cases by a crude stem («Маша», «Машу», «Машей»), and people also by their Latin
//     transliteration («Masha»);
//   - what has a recognisable shape: e-mail addresses, phone numbers, IPv4/IPv6 and MAC addresses,
//     URLs and host names (except a short list of public services), bearer tokens and API keys,
//     long hex and base64 strings, coordinates and street addresses.
//
// A Scrubber is safe for concurrent use; one Scrubber per report keeps the numbering consistent
// between its passes.
package redact

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Kinds of dictionary groups and their placeholders.
const (
	KindPerson  = "person"
	KindStation = "station"
	KindRoom    = "room"
	KindEntity  = "entity"
)

// Group is one thing the home knows under several words: a person's name and nicknames, a
// station's name and device id, an entity's id, friendly name and aliases.
type Group struct {
	Kind string
	// EntityID is the Home Assistant entity id of a KindEntity group ("light.bathroom"): its domain
	// stays in the placeholder ("light.entity-1"), and the id itself is replaced too.
	EntityID string
	// Words are the names to find; each may be several words («лампа в ванной»).
	Words []string
}

// Dictionary is what the scrubber looks for besides the shapes.
type Dictionary struct {
	Groups []Group
	// Points are the home's coordinates (zone.home): any number near one of them goes (places.go).
	Points []Point
	// Keep are exact strings never touched (model names, the hub version): a model name like
	// "Qwen3-235B-A22B" looks like a key to the shape rules.
	Keep []string
}

// Scrubber replaces personal data in text.
type Scrubber struct {
	terms  []term
	points []Point
	keep   []string
	groups []Group
	// entityOf maps a known entity id to its group, so the id and its name get one placeholder.
	entityOf map[string]int

	mu    sync.Mutex
	label map[int]string // group index → placeholder, assigned at first appearance
	extra map[string]string
	next  map[string]int // kind → last number
}

// term is one dictionary phrase: its words as stems.
type term struct {
	group int
	words []stem
	runes int
}

// stem is a normalised word and how many letters may follow it (case endings).
type stem struct {
	base  string
	slack int
}

// New builds a scrubber for d.
func New(d Dictionary) *Scrubber {
	s := &Scrubber{entityOf: map[string]int{}, label: map[int]string{}, extra: map[string]string{}, next: map[string]int{}}
	for gi, g := range d.Groups {
		if g.EntityID != "" {
			s.entityOf[strings.ToLower(g.EntityID)] = gi
		}
		words := g.Words
		if g.Kind == KindPerson {
			words = withTranslit(words)
		}
		for _, w := range words {
			if t, ok := newTerm(gi, g.Kind, w); ok {
				s.terms = append(s.terms, t)
			}
		}
	}
	// Longer phrases first: «лампа в ванной» before «ванной».
	slices.SortStableFunc(s.terms, func(a, b term) int {
		if len(a.words) != len(b.words) {
			return len(b.words) - len(a.words)
		}
		return b.runes - a.runes
	})
	for _, k := range d.Keep {
		if len(k) >= 3 {
			s.keep = append(s.keep, k)
		}
	}
	slices.SortFunc(s.keep, func(a, b string) int { return len(b) - len(a) })
	s.groups = d.Groups
	s.points = append([]Point(nil), d.Points...)
	return s
}

// Scrub returns text with personal data replaced.
func (s *Scrubber) Scrub(text string) string {
	if s == nil || text == "" {
		return text
	}
	s.reserve(text)
	text, kept := s.protect(text)
	for _, r := range shapeRules {
		text = r.apply(text, s)
	}
	text = s.scrubPoints(text)
	text = s.replaceTerms(text)
	return restore(text, kept)
}

var placeholderRe = regexp.MustCompile(`\b(person|station|room|entity)-(\d{1,6})\b`)

// reserve moves the numbering past the placeholders already in text: text an admin edited, or a
// model wrote, may carry person-3 that this scrubber never assigned, and a new person must not
// become person-3 too.
func (s *Scrubber) reserve(text string) {
	ms := placeholderRe.FindAllStringSubmatch(text, -1)
	if ms == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range ms {
		if n, err := strconv.Atoi(m[2]); err == nil && n > s.next[m[1]] {
			s.next[m[1]] = n
		}
	}
}

// placeholder returns the label of group gi, assigning the next number of its kind.
func (s *Scrubber) placeholder(gi int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.label[gi]; ok {
		return l
	}
	g := s.groups[gi]
	kind := g.Kind
	if kind == "" {
		kind = KindPerson
	}
	s.next[kind]++
	l := kind + "-" + strconv.Itoa(s.next[kind])
	if kind == KindEntity {
		l = entityLabel(g.EntityID, s.next[kind])
	}
	s.label[gi] = l
	return l
}

// unknownEntity returns the label of an entity id the dictionary does not know.
func (s *Scrubber) unknownEntity(id string) string {
	id = strings.ToLower(id)
	if gi, ok := s.entityOf[id]; ok {
		return s.placeholder(gi)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.extra[id]; ok {
		return l
	}
	s.next[KindEntity]++
	l := entityLabel(id, s.next[KindEntity])
	s.extra[id] = l
	return l
}

// entityLabel is "light.entity-3", or "entity-3" without a domain.
func entityLabel(id string, n int) string {
	label := "entity-" + strconv.Itoa(n)
	if domain, _, ok := strings.Cut(id, "."); ok && domain != "" {
		return strings.ToLower(domain) + "." + label
	}
	return label
}

// protect hides the Keep strings behind markers the rules cannot match.
func (s *Scrubber) protect(text string) (string, []string) {
	var kept []string
	for _, k := range s.keep {
		if !strings.Contains(text, k) {
			continue
		}
		marker := keepMarker(len(kept))
		kept = append(kept, k)
		text = strings.ReplaceAll(text, k, marker)
	}
	return text, kept
}

func restore(text string, kept []string) string {
	for i, k := range kept {
		text = strings.ReplaceAll(text, keepMarker(i), k)
	}
	return text
}

// keepMarker is made of private-use runes: neither letters, digits nor anything a rule matches.
func keepMarker(i int) string { return string([]rune{0xE000, rune(0xE100 + i), 0xE000}) }

// newTerm splits a dictionary phrase of a group of kind into stems; false for an empty one and for
// one made of ordinary words only (common.go).
func newTerm(group int, kind, phrase string) (term, bool) {
	words := splitWords(normalize(phrase))
	if len(words) == 0 {
		return term{}, false
	}
	texts := make([]string, len(words))
	for i, w := range words {
		texts[i] = w.text
	}
	if generic(kind, texts) {
		return term{}, false
	}
	t := term{group: group}
	for _, w := range words {
		t.words = append(t.words, stemOf(w.text))
		t.runes += utf8.RuneCountInString(w.text)
	}
	return t, true
}

// Endings stripped from a dictionary word to get its stem: vowels and soft/hard signs of Russian
// case and gender endings, and Latin vowels («Anna» → «Ann», so «Anna's» still matches).
const endings = "аяоеёиыуюйьъaeiouy"

// stemOf strips up to two ending letters from a word of four letters or more, keeping at least
// three; a shorter word must match exactly. The slack (letters allowed after the stem) covers
// «Маш|еньке» but not unrelated longer words.
func stemOf(w string) stem {
	r := []rune(w)
	if len(r) < 4 {
		return stem{base: w}
	}
	n := len(r)
	for i := 0; i < 2 && n > 3 && strings.ContainsRune(endings, r[n-1]); i++ {
		n--
	}
	return stem{base: string(r[:n]), slack: 5}
}

func (st stem) match(word string) bool {
	if st.slack == 0 {
		return word == st.base
	}
	if !strings.HasPrefix(word, st.base) {
		return false
	}
	return utf8.RuneCountInString(word)-utf8.RuneCountInString(st.base) <= st.slack
}

// word is a run of letters and digits in the text: its normalised form and byte span.
type word struct {
	text       string
	start, end int
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// splitWords returns the words of text (already normalised: same byte offsets as the original
// only when the text did not change length, which normalize guarantees, see there).
func splitWords(text string) []word {
	var out []word
	start := -1
	for i, r := range text {
		switch {
		case isWordRune(r) && start < 0:
			start = i
		case !isWordRune(r) && start >= 0:
			out = append(out, word{text: text[start:i], start: start, end: i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, word{text: text[start:], start: start, end: len(text)})
	}
	return out
}

// normalize lowercases and folds ё to е rune by rune; a rune whose lower case has another byte
// length is kept as is, so byte offsets in the result are the offsets in the input.
func normalize(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		l := unicode.ToLower(r)
		if l == 'ё' {
			l = 'е'
		}
		if utf8.RuneLen(l) != utf8.RuneLen(r) {
			l = r
		}
		b.WriteRune(l)
	}
	return b.String()
}

// joiner reports whether the text between two words of one phrase may join them: spaces, hyphens,
// underscores.
func joiner(between string) bool {
	if between == "" {
		return false
	}
	for _, r := range between {
		if r != ' ' && r != '-' && r != '_' && r != '\t' {
			return false
		}
	}
	return true
}

// replaceTerms replaces every dictionary phrase in text, longest first, left to right.
func (s *Scrubber) replaceTerms(text string) string {
	if len(s.terms) == 0 {
		return text
	}
	norm := normalize(text)
	words := splitWords(norm)
	inPlaceholder := placeholderWords(norm, words)
	var b strings.Builder
	last := 0
	for i := 0; i < len(words); {
		t, n := s.matchAt(norm, words, inPlaceholder, i)
		if n == 0 {
			i++
			continue
		}
		b.WriteString(text[last:words[i].start])
		b.WriteString(s.placeholder(t.group))
		last = words[i+n-1].end
		i += n
	}
	b.WriteString(text[last:])
	return b.String()
}

// placeholderSpanRe is a placeholder with its domain: light.entity-1, room-2.
var placeholderSpanRe = regexp.MustCompile(`\b(?:[a-z_]+\.)?(?:person|station|room|entity)-\d{1,6}\b`)

// placeholderWords marks the words that belong to a placeholder already in the text. A second pass
// must not take them for dictionary words: "light" of light.entity-1 is not the lamp named
// "Light" (it made light.entity-2.entity-1).
func placeholderWords(norm string, words []word) []bool {
	marks := make([]bool, len(words))
	spans := placeholderSpanRe.FindAllStringIndex(norm, -1)
	for i, w := range words {
		for _, sp := range spans {
			if w.start < sp[1] && w.end > sp[0] {
				marks[i] = true
				break
			}
		}
	}
	return marks
}

// matchAt returns the first term (in priority order) that matches the words from i, and how many
// words it took.
func (s *Scrubber) matchAt(norm string, words []word, inPlaceholder []bool, i int) (term, int) {
	for _, t := range s.terms {
		if i+len(t.words) > len(words) {
			continue
		}
		ok := true
		for j, st := range t.words {
			w := words[i+j]
			if inPlaceholder[i+j] || !st.match(w.text) || (j > 0 && !joiner(norm[words[i+j-1].end:w.start])) {
				ok = false
				break
			}
		}
		if ok {
			return t, len(t.words)
		}
	}
	return term{}, 0
}
