// normalize.go makes the answer text fit for the ear: digits, units, signs, abbreviations and emoji
// in words, as a person would read them. Qwen3-TTS reads simple numbers itself («минус 2
// градуса», «7:30», «61%»), but breaks on the rest; a round trip through
// tools/speech-eval (2026-11-29): «19 км/ч» → «один нецать кэм», «21 °C» → «21 дегро
// цельсия», «18:05» → «восемнадцать пять», «2,5» → «два пять», «3 €» → «три ора»,
// «т.д.» → «те», «S41» → «шторик один», emoji 💡 → «то…». The model is told to write
// numbers in words, but HA, announcements, jokes and the model itself sometimes use digits.
//
// The case comes from the nearest context: a preposition before the number (до, от, с, около…)
// makes it genitive, the word after it gives the unit, the gender («одна минута») and the ordinal
// («23 ноября», «в 2026 году», «на 3-м этаже»). What the rules do not know stays in the
// nominative, which is how the synthesiser would read it too, only without stumbling.
package rutext

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Normalize spells out numbers, units, signs, abbreviations, Latin acronyms and emoji
// in words. Speech removes markdown and links before it.
func Normalize(s string) string {
	s = stripEmoji(s)
	s = expandAbbrev(s)
	s = dateRe.ReplaceAllStringFunc(s, spellDate)
	s = dottedRe.ReplaceAllStringFunc(s, func(m string) string {
		return strings.ReplaceAll(m, ".", " точка ")
	})
	s = thousandsRe.ReplaceAllStringFunc(s, func(m string) string {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, m)
	})
	s = latinNumRe.ReplaceAllStringFunc(s, func(m string) string {
		g := latinNumRe.FindStringSubmatch(m)
		return spellLetters(g[1]) + " " + g[2]
	})
	s = numLatinRe.ReplaceAllStringFunc(s, func(m string) string {
		g := numLatinRe.FindStringSubmatch(m)
		return g[1] + " " + spellLetters(g[2])
	})
	s = capsRe.ReplaceAllStringFunc(s, spellAbbrev)
	s = numbers(s)
	s = symbols(s)
	// Line breaks stay: Speech and jokes split sentences on them.
	s = hspaceRe.ReplaceAllString(s, " ")
	s = spaceBeforePunctRe.ReplaceAllString(s, "$1")
	return strings.TrimSpace(s)
}

var (
	hspaceRe           = regexp.MustCompile(`[ \t]+`)
	spaceBeforePunctRe = regexp.MustCompile(`[ \t]+([.,!?;:…»)])`)
)

// --- emoji

// stripEmoji removes pictographs, modifiers and joiners: the synthesiser does not
// skip them but says something of its own. Signs that have a reading (°, №, €, ©)
// stay.
func stripEmoji(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 0x1F000 && r <= 0x1FAFF, // emoji, flags, skin tones
			r >= 0x2600 && r <= 0x27BF,   // ☀ ✅ ❤ ✨
			r >= 0x2B00 && r <= 0x2BFF,   // ⭐ ⬆
			r >= 0x2300 && r <= 0x23FF,   // ⏱ ⌛
			r >= 0xE0000 && r <= 0xE007F, // flag tags
			r == 0xFE0F, r == 0xFE0E, r == 0x200D, r == 0x20E3:
			return '\x00'
		}
		return r
	}, s)
	// An emoji between sentences stood in for a full stop: «Отлично 👍 Таймер…»; for the synthesiser
	// that is a boundary, otherwise it runs the sentences together without a pause.
	s = emojiBoundaryRe.ReplaceAllString(s, "$1. $2")
	return strings.ReplaceAll(s, "\x00", "")
}

var emojiBoundaryRe = regexp.MustCompile(`([\pL\d])[ \x00]*\x00[ \x00]*(\p{Lu})`)

// --- abbreviations

var abbrevs = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(^|[^\pL])т\.\s?е\.`), "${1}то есть"},
	{regexp.MustCompile(`(^|[^\pL])т\.\s?д\.`), "${1}так далее"},
	{regexp.MustCompile(`(^|[^\pL])т\.\s?п\.`), "${1}тому подобное"},
	{regexp.MustCompile(`(^|[^\pL])т\.\s?к\.`), "${1}так как"},
	{regexp.MustCompile(`(^|[^\pL])и\s+др\.`), "${1}и другие"},
	{regexp.MustCompile(`(^|[^\pL])напр\.`), "${1}например"},
	{regexp.MustCompile(`(^|[^\pL])ул\.\s?`), "${1}улица "},
}

// expandAbbrev expands abbreviations. An abbreviation's full stop at the end of a sentence («…сыр и
// т.д. Потом») is also the end of the sentence: it stays.
func expandAbbrev(s string) string {
	for _, a := range abbrevs {
		for {
			loc := a.re.FindStringSubmatchIndex(s)
			if loc == nil {
				break
			}
			repl := string(a.re.ExpandString(nil, a.with, s, loc))
			rest := s[loc[1]:]
			if strings.HasSuffix(s[loc[0]:loc[1]], ".") && sentenceEnds(rest) {
				repl += "."
			}
			s = s[:loc[0]] + repl + rest
		}
	}
	return s
}

// sentenceEnds reports that the end of the text or a new capitalised sentence follows the position.
func sentenceEnds(rest string) bool {
	t := strings.TrimLeft(rest, " ")
	if t == "" || t == "\n" || strings.HasPrefix(t, "\n") {
		return true
	}
	if len(t) == len(rest) { // no space: the word continues or a sign follows
		return false
	}
	r, _ := utf8.DecodeRuneInString(t)
	return unicode.IsUpper(r)
}

// --- Latin

var (
	// S41, U2, M41, A4: letters and a number as one word, «эс сорок один».
	latinNumRe = regexp.MustCompile(`\b([A-Z]{1,3})-?(\d{1,4})\b`)
	// 5G, 4K: a number and a letter, «пять джи».
	numLatinRe = regexp.MustCompile(`\b(\d{1,4})([A-Z])\b`)
	// HA, BVG, AC/DC, USB: 2–4 capitals, letter by letter.
	capsRe = regexp.MustCompile(`\b[A-Z]{2,4}(?:/[A-Z]{2,4})?\b`)
)

// letterNames are English letter names as Russian speakers say them (USB is «ю эс би»).
var letterNames = map[rune]string{
	'A': "эй", 'B': "би", 'C': "си", 'D': "ди", 'E': "и", 'F': "эф", 'G': "джи", 'H': "эйч",
	'I': "ай", 'J': "джей", 'K': "кей", 'L': "эл", 'M': "эм", 'N': "эн", 'O': "оу", 'P': "пи",
	'Q': "кью", 'R': "ар", 'S': "эс", 'T': "ти", 'U': "ю", 'V': "ви", 'W': "дабл-ю", 'X': "экс",
	'Y': "уай", 'Z': "зед",
}

// abbrevWords are acronyms read as a word, not letter by letter.
var abbrevWords = map[string]string{
	"OK": "окей", "HA": "Home Assistant", "NASA": "наса", "IKEA": "икеа", "FIFA": "фифа", "UEFA": "уефа",
	"ABBA": "абба", "NATO": "нато", "WiFi": "вай-фай", "PIN": "пин", "SIM": "сим", "ASAP": "эсап",
}

func spellAbbrev(m string) string {
	if w, ok := abbrevWords[m]; ok {
		return w
	}
	parts := strings.Split(m, "/")
	for i, p := range parts {
		parts[i] = spellLetters(p)
	}
	return strings.Join(parts, " ")
}

func spellLetters(s string) string {
	names := make([]string, 0, len(s))
	for _, r := range s {
		if n, ok := letterNames[r]; ok {
			names = append(names, n)
		}
	}
	// Separated by spaces: with hyphens («би-ви-джи») the synthesiser pauses at each one.
	return strings.Join(names, " ")
}

// --- dates

var (
	// 23.11.2026 (23.11.26 is left alone: a two-digit year is ambiguous).
	dateRe      = regexp.MustCompile(`\b(\d{1,2})\.(\d{1,2})\.(\d{4})\b`)
	thousandsRe = regexp.MustCompile(`\b\d{1,3}(?:[  ]\d{3})+\b`)
	// Versions and addresses: 3.11.4, 10.0.0.40 are read part by part with «точка».
	dottedRe = regexp.MustCompile(`\b\d+(?:\.\d+){2,}\b`)
)

func spellDate(m string) string {
	g := dateRe.FindStringSubmatch(m)
	d, _ := strconv.Atoi(g[1])
	mo, _ := strconv.Atoi(g[2])
	if d < 1 || d > 31 || mo < 1 || mo > 12 {
		return m
	}
	// From here it is «23 ноября 2026 года»: numbers handles the day and the year.
	return g[1] + " " + MonthGenitive(time.Month(mo)) + " " + g[3] + " года"
}

// --- symbols without numbers

var symbolRepl = strings.NewReplacer(
	" & ", " и ", "&", " и ",
	"№", "номер ",
	" ≈ ", " примерно ", "≈", "примерно ",
	" = ", " равно ",
	" + ", " плюс ",
	"→", " — ", "←", " — ",
	"§", "параграф ",
	" ", " ", " ", " ",
)

var slashWordsRe = regexp.MustCompile(`(\pL)/(\pL)`)

func symbols(s string) string {
	s = symbolRepl.Replace(s)
	// «вкл/выкл», «AC/DC» are already read; a remaining «/» between words reads as a pause.
	return slashWordsRe.ReplaceAllString(s, "$1 $2")
}

// --- numbers

type gramCase int

const (
	caseNom gramCase = iota
	caseGen
)

type gender int

const (
	masc gender = iota
	fem
	neut
)

// genPreps are prepositions taking the genitive: «до пяти градусов», «от минус одного».
var genPreps = map[string]bool{
	"до": true, "от": true, "с": true, "со": true, "около": true, "после": true, "без": true,
	"из": true, "для": true, "у": true, "кроме": true, "более": true, "менее": true,
	"больше": true, "меньше": true, "свыше": true, "возле": true, "среди": true, "вместо": true,
}

// unit is a unit after a number: the forms for «один / два / пять» and the genitive singular.
type unit struct {
	one, few, many string
	g              gender
	suffix         string // «в час» for км/ч
}

// units are abbreviations after a number, longer before shorter.
var units = []struct {
	abbr string
	u    unit
}{
	{"км/ч", unit{"километр", "километра", "километров", masc, " в час"}},
	{"м/с", unit{"метр", "метра", "метров", masc, " в секунду"}},
	{"кВт·ч", unit{"киловатт-час", "киловатт-часа", "киловатт-часов", masc, ""}},
	{"мм рт. ст.", unit{"миллиметр ртутного столба", "миллиметра ртутного столба", "миллиметров ртутного столба", masc, ""}},
	{"°C", unit{"градус", "градуса", "градусов", masc, ""}},
	{"°С", unit{"градус", "градуса", "градусов", masc, ""}}, // Cyrillic С
	{"° C", unit{"градус", "градуса", "градусов", masc, ""}},
	{"℃", unit{"градус", "градуса", "градусов", masc, ""}},
	{"°F", unit{"градус по Фаренгейту", "градуса по Фаренгейту", "градусов по Фаренгейту", masc, ""}},
	{"°", unit{"градус", "градуса", "градусов", masc, ""}},
	{"%", unit{"процент", "процента", "процентов", masc, ""}},
	{"км", unit{"километр", "километра", "километров", masc, ""}},
	{"см", unit{"сантиметр", "сантиметра", "сантиметров", masc, ""}},
	{"мм", unit{"миллиметр", "миллиметра", "миллиметров", masc, ""}},
	{"кг", unit{"килограмм", "килограмма", "килограммов", masc, ""}},
	{"мл", unit{"миллилитр", "миллилитра", "миллилитров", masc, ""}},
	{"кВт", unit{"киловатт", "киловатта", "киловатт", masc, ""}},
	{"Вт", unit{"ватт", "ватта", "ватт", masc, ""}},
	{"ГГц", unit{"гигагерц", "гигагерца", "гигагерц", masc, ""}},
	{"МГц", unit{"мегагерц", "мегагерца", "мегагерц", masc, ""}},
	{"кГц", unit{"килогерц", "килогерца", "килогерц", masc, ""}},
	{"Гц", unit{"герц", "герца", "герц", masc, ""}},
	{"ГБ", unit{"гигабайт", "гигабайта", "гигабайт", masc, ""}},
	{"МБ", unit{"мегабайт", "мегабайта", "мегабайт", masc, ""}},
	{"гПа", unit{"гектопаскаль", "гектопаскаля", "гектопаскалей", masc, ""}},
	{"мин.", unit{"минута", "минуты", "минут", fem, ""}},
	{"мин", unit{"минута", "минуты", "минут", fem, ""}},
	{"сек.", unit{"секунда", "секунды", "секунд", fem, ""}},
	{"сек", unit{"секунда", "секунды", "секунд", fem, ""}},
	{"ч.", unit{"час", "часа", "часов", masc, ""}},
	{"ч", unit{"час", "часа", "часов", masc, ""}},
	{"м", unit{"метр", "метра", "метров", masc, ""}},
	{"л", unit{"литр", "литра", "литров", masc, ""}},
	{"тыс.", unit{"тысяча", "тысячи", "тысяч", fem, ""}},
	{"млн", unit{"миллион", "миллиона", "миллионов", masc, ""}},
	{"млрд", unit{"миллиард", "миллиарда", "миллиардов", masc, ""}},
	{"руб.", unit{"рубль", "рубля", "рублей", masc, ""}},
	{"₽", unit{"рубль", "рубля", "рублей", masc, ""}},
	{"€", unit{"евро", "евро", "евро", neut, ""}},
	{"$", unit{"доллар", "доллара", "долларов", masc, ""}},
	{"£", unit{"фунт", "фунта", "фунтов", masc, ""}},
}

// currencyBefore is a currency sign before a number: «€5», «$10».
var currencyBefore = map[rune]string{'€': "€", '$': "$", '£': "£", '₽': "₽"}

// femStems / neutStems are words that change the gender of «один» and «два»: «одна минута»,
// «две лампы», «одно окно». Matched by word prefix in lower case.
var femStems = []string{"минут", "секунд", "недел", "тысяч", "ламп", "штук", "комнат", "песн",
	"книг", "сери", "станци", "остановк", "попытк", "задач", "розетк", "колонк", "камер",
	"двер", "штор", "ноч", "строк", "страниц", "глав", "единиц", "точк", "таблетк", "порци",
	"чашк", "ложк", "бутылк", "пачк", "банк", "копе", "крон", "гривн", "песен", "серия",
	"целая", "десят", "сот", "лошад", "кошк", "собак", "игр", "команд", "машин", "квартир",
	"градусник", "секция", "минута", "минуты"}
var neutStems = []string{"окн", "мест", "яйц", "блюд", "сообщени", "письм", "устройств",
	"утр", "очк", "слов", "предложени", "событи", "напоминани", "дел", "кресл", "колес"}

// ordinalSuffix is an ordinal ending after a hyphen: «3-м» → «третьем».
var ordinalSuffix = map[string]string{
	"й": "nom_m", "ый": "nom_m", "ой": "nom_m", "ий": "nom_m",
	"я": "nom_f", "ая": "nom_f",
	"е": "nom_n", "ое": "nom_n", "ье": "nom_n",
	"го": "gen", "ого": "gen", "его": "gen",
	"му": "dat", "ому": "dat", "ему": "dat",
	"м": "prep", "ом": "prep", "ем": "prep",
	"ми": "ins_pl", "ыми": "ins_pl",
	"х": "gen_pl", "ых": "gen_pl",
	"ю": "acc_f", "ую": "acc_f",
	"ые": "nom_pl",
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

// numbers walks the text: every number with its context on the left and right.
func numbers(s string) string {
	src := []rune(s)
	var out []rune
	i := 0
	for i < len(src) {
		r := src[i]
		if !isDigit(r) || (i > 0 && (unicode.IsLetter(src[i-1]) || isDigit(src[i-1]) || src[i-1] == '_')) {
			out = append(out, r)
			i++
			continue
		}
		words, next, trim := spellNumberAt(src, out, i)
		if words == "" {
			out = append(out, r)
			i++
			continue
		}
		// The sign and currency before the number are already in out: spellNumberAt read them, here they are removed.
		out = append(out[:len(out)-trim], []rune(words)...)
		i = next
	}
	return string(out)
}

// signBefore matches «-5», «−5», «+14» at the start of a word (not a range «20-22»).
func signBefore(out []rune) (sign string, cur string, n int) {
	j := len(out)
	if j > 0 {
		if c, ok := currencyBefore[out[j-1]]; ok {
			cur, j, n = c, j-1, 1
		}
	}
	if j > 0 && strings.ContainsRune("-−–+", out[j-1]) && (j == 1 || unicode.IsSpace(out[j-2]) || out[j-2] == '(') {
		if out[j-1] == '+' {
			sign = "плюс "
		} else {
			sign = "минус "
		}
		n++
	}
	return sign, cur, n
}

// prevWord is the word before the position (without a sign), in lower case; «минус»/«плюс»
// are skipped: «до минус 5» is genitive.
func prevWord(out []rune) string {
	words := strings.FieldsFunc(strings.ToLower(string(out)), func(r rune) bool { return !unicode.IsLetter(r) })
	for k := len(words) - 1; k >= 0; k-- {
		if words[k] == "минус" || words[k] == "плюс" {
			continue
		}
		// The word must be right next to it: «до 5», not «до. 5».
		return words[k]
	}
	return ""
}

// nextWord is the word after position p (across spaces), letters only, and where it ends.
func nextWord(src []rune, p int) (string, int) {
	j := p
	for j < len(src) && src[j] == ' ' {
		j++
	}
	k := j
	for k < len(src) && unicode.IsLetter(src[k]) {
		k++
	}
	return string(src[j:k]), k
}

// spellNumberAt reads the number at position i: the words, the position after what was read and
// how many runes of sign/currency before the number to remove from what was already written.
func spellNumberAt(src, out []rune, i int) (string, int, int) {
	j := i
	for j < len(src) && isDigit(src[j]) {
		j++
	}
	digits := string(src[i:j])
	sign, cur, trim := signBefore(out)
	prev := prevWord(out[:len(out)-trim])
	c := caseNom
	if genPreps[prev] {
		c = caseGen
	}

	// Time 18:05.
	if w, end, ok := clockAt(src, j, digits, c); ok {
		return sign + w, end, trim
	}
	// Leading zeros and long numbers digit by digit: «007», a phone number.
	if (len(digits) > 1 && digits[0] == '0') || len(digits) > 9 {
		return sign + digitByDigit(digits), j, trim
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return "", i, 0
	}
	a := numAt{src: src, j: j, n: n, c: c, sign: sign, cur: cur, prev: prev}
	if w, end, ok := a.decimal(); ok {
		return w, end, trim
	}
	if w, end, ok := a.ordinal(); ok {
		return w, end, trim
	}
	if w, end, ok := a.counted(); ok {
		return w, end, trim
	}
	if w, end, ok := a.span(); ok {
		return w, end, trim
	}
	w, end := a.plain()
	return w, end, trim
}

// clockAt is the time «18:05» after the hours digits ending at j.
func clockAt(src []rune, j int, digits string, c gramCase) (string, int, bool) {
	if j+3 > len(src) || src[j] != ':' || !isDigit(src[j+1]) || !isDigit(src[j+2]) || (j+3 < len(src) && isDigit(src[j+3])) {
		return "", 0, false
	}
	h, _ := strconv.Atoi(digits)
	m, _ := strconv.Atoi(string(src[j+1 : j+3]))
	if h > 24 || m > 59 || len(digits) > 2 {
		return "", 0, false
	}
	return clockWords(h, m, c), j + 3, true
}

// numAt is the parsed integer n ending at position j and what is known about it
// from the output: sign, currency before it, case and the previous word.
type numAt struct {
	src             []rune
	j, n            int
	c               gramCase
	sign, cur, prev string
}

// decimal is a decimal fraction 2,5 / 3.7 (at most three digits after the point).
func (a numAt) decimal() (string, int, bool) {
	src, j := a.src, a.j
	if j+1 >= len(src) || (src[j] != ',' && src[j] != '.') || !isDigit(src[j+1]) {
		return "", 0, false
	}
	k := j + 1
	for k < len(src) && isDigit(src[k]) {
		k++
	}
	frac := string(src[j+1 : k])
	if len(frac) > 3 {
		return "", 0, false
	}
	w := a.sign + decimalWords(a.n, frac, a.c)
	end := k
	if u, e, ok := unitAt(src, k); ok {
		w += " " + u.few + u.suffix // after a fraction, the genitive singular
		end = e
	}
	if a.cur != "" {
		w += " " + unitFor(a.cur).few
	}
	return w, end, true
}

// ordinal is an ordinal with an ending: 3-м, 1-й, 2-го.
func (a numAt) ordinal() (string, int, bool) {
	src, j := a.src, a.j
	if j+1 >= len(src) || src[j] != '-' || !unicode.IsLetter(src[j+1]) {
		return "", 0, false
	}
	k := j + 1
	for k < len(src) && unicode.IsLetter(src[k]) {
		k++
	}
	form, ok := ordinalSuffix[string(src[j+1:k])]
	if !ok {
		return "", 0, false
	}
	return a.sign + ordinalWords(a.n, form), k, true
}

// counted is a number with a unit after it or a currency before it.
func (a numAt) counted() (string, int, bool) {
	if u, e, ok := unitAt(a.src, a.j); ok {
		return a.sign + countWords(a.n, a.c, u.g) + " " + pick(a.n, a.c, u) + u.suffix, e, true
	}
	if a.cur != "" {
		u := unitFor(a.cur)
		return a.sign + countWords(a.n, a.c, u.g) + " " + pick(a.n, a.c, u), a.j, true
	}
	return "", 0, false
}

// span is a range with a dash: «20–22 ноября» or «20–22 градуса».
func (a numAt) span() (string, int, bool) {
	src, j := a.src, a.j
	if j+1 >= len(src) || !strings.ContainsRune("-–—", src[j]) || !isDigit(src[j+1]) {
		return "", 0, false
	}
	k := j + 1
	for k < len(src) && isDigit(src[k]) {
		k++
	}
	// A date range «20–22 ноября»: both numbers are ordinals of the same form.
	if w, _ := nextWord(src, k); isMonthGenitive(w) {
		m, _ := strconv.Atoi(string(src[j+1 : k]))
		form := dateForm(a.prev)
		return ordinalWords(a.n, form) + " – " + ordinalWords(m, form), k, true
	}
	// Any other range «20–22 градуса»: a dash with spaces is a pause, not «минус».
	return a.sign + countWords(a.n, a.c, masc) + " – ", j + 1, true
}

// plain is a number read by the word after it: a date, a year or a quantity.
func (a numAt) plain() (string, int) {
	src, j, n := a.src, a.j, a.n
	next, e := nextWord(src, j)
	low := strings.ToLower(next)
	// A date «23 ноября»: a neuter ordinal.
	if isMonthGenitive(low) && n >= 1 && n <= 31 {
		return ordinalWords(n, dateForm(a.prev)), j
	}
	// A year: «в 2026 году», «2026 год», «с 2020 года», «2026 г.».
	if form, ok := yearForm(low, a.prev); ok && n >= 1000 && n <= 2100 {
		w := ordinalWords(n, form)
		if low == "г" {
			return yearAbbr(src, w, form, e)
		}
		return w, j
	}
	return a.sign + countWords(n, a.c, genderOf(low)), j
}

// yearAbbr is year w with the abbreviation «г» (ending at e): «г.» becomes the word
// «год» in form form, and the abbreviation's full stop at the end of a sentence stays a full stop.
func yearAbbr(src []rune, w, form string, e int) (string, int) {
	noun := " " + yearNoun(form)
	if e < len(src) && src[e] == '.' {
		e++
		if sentenceEnds(string(src[e:])) {
			noun += "." // the abbreviation's full stop was also the end of the sentence
		}
	}
	return w + noun, e
}

func unitFor(sym string) unit {
	for _, u := range units {
		if u.abbr == sym {
			return u.u
		}
	}
	return unit{}
}

// unitAt is a unit abbreviation at position p (after an optional space) not followed
// by a letter: «19 км/ч», «21°C», «61%», but not «5 мин» in «5 минут».
func unitAt(src []rune, p int) (unit, int, bool) {
	j := p
	if j < len(src) && (src[j] == ' ' || src[j] == ' ' || src[j] == ' ') {
		j++
	}
	rest := string(src[j:])
	for _, u := range units {
		if !strings.HasPrefix(rest, u.abbr) {
			continue
		}
		end := j + utf8.RuneCountInString(u.abbr)
		if end < len(src) && unicode.IsLetter(src[end]) {
			continue
		}
		// One-letter «м», «л», «ч» only right next to the number, or after a space before the end
		// of a sentence or a sign, so that «5 м» does not swallow «5 мая».
		return u.u, end, true
	}
	return unit{}, p, false
}

func pick(n int, c gramCase, u unit) string {
	form := PluralForm(int64(n))
	if c == caseGen {
		if form == 0 {
			return u.few
		}
		return u.many
	}
	return [3]string{u.one, u.few, u.many}[form]
}

func genderOf(word string) gender {
	for _, st := range femStems {
		if strings.HasPrefix(word, st) {
			return fem
		}
	}
	for _, st := range neutStems {
		if strings.HasPrefix(word, st) {
			return neut
		}
	}
	return masc
}

func dateForm(prev string) string {
	switch prev {
	case "сегодня", "завтра", "вчера", "послезавтра", "позавчера", "на", "в", "по", "за", "это", "было", "будет":
		return "nom_n"
	case "к":
		return "dat"
	}
	return "gen" // «встреча двадцать третьего ноября», «до двадцать третьего»
}

func yearForm(noun, prev string) (string, bool) {
	switch noun {
	case "год", "годы":
		return "nom_m", true
	case "года", "годов":
		return "gen", true
	case "году":
		if prev == "к" || prev == "по" {
			return "dat", true
		}
		return "prep", true
	case "годом":
		return "ins", true
	case "г":
		switch prev {
		case "в":
			return "prep", true
		case "по", "на", "за":
			return "nom_m", true
		}
		return "gen", true
	}
	return "", false
}

func yearNoun(form string) string {
	switch form {
	case "prep":
		return "году"
	case "nom_m":
		return "год"
	case "ins":
		return "годом"
	case "dat":
		return "году"
	}
	return "года"
}

func digitByDigit(d string) string {
	ws := make([]string, 0, len(d))
	for _, r := range d {
		ws = append(ws, intWords(int(r-'0')))
	}
	return strings.Join(ws, " ")
}

// clockWords — «18:05» → «восемнадцать ноль пять», «7:00» → «семь ноль ноль».
func clockWords(h, m int, c gramCase) string {
	hw := countWords(h, c, masc)
	switch {
	case m == 0:
		return hw + " ноль ноль"
	case m < 10:
		return hw + " ноль " + countWords(m, c, masc)
	}
	return hw + " " + countWords(m, c, masc)
}

// decimalWords — «2,5» → «две целых пять десятых».
func decimalWords(n int, frac string, c gramCase) string {
	m, _ := strconv.Atoi(frac)
	denom := map[int][3]string{1: {"десятая", "десятых", "десятой"}, 2: {"сотая", "сотых", "сотой"},
		3: {"тысячная", "тысячных", "тысячной"}}[len(frac)]
	intOne := PluralForm(int64(n)) == 0
	fracOne := PluralForm(int64(m)) == 0
	whole, part := "целых", denom[1]
	if c == caseGen {
		if intOne {
			whole = "целой"
		}
		if fracOne {
			part = denom[2]
		}
	} else {
		if intOne {
			whole = "целая"
		}
		if fracOne {
			part = denom[0]
		}
	}
	return countWords(n, c, fem) + " " + whole + " " + countWords(m, c, fem) + " " + part
}

// countWords is a cardinal in the nominative or genitive, with the gender of the last word.
func countWords(n int, c gramCase, g gender) string {
	w := strings.Fields(intWords(n))
	if c == caseGen {
		for k, x := range w {
			if gw, ok := genitive[x]; ok {
				w[k] = gw
			}
		}
		// «тысяча» after two/three/four becomes «тысяч»: «двух тысяч».
		for k := range w {
			if w[k] == "тысячи" || w[k] == "тысяча" {
				if k == 0 || w[k-1] != "одной" {
					w[k] = "тысяч"
				} else {
					w[k] = "тысячи"
				}
			}
		}
	}
	if len(w) > 0 {
		last := &w[len(w)-1]
		switch {
		case g == fem && *last == "один":
			*last = "одна"
		case g == fem && *last == "два":
			*last = "две"
		case g == neut && *last == "один":
			*last = "одно"
		case g == fem && *last == "одного":
			*last = "одной"
		}
	}
	return strings.Join(w, " ")
}

var genitive = map[string]string{
	"ноль": "нуля", "один": "одного", "одна": "одной", "два": "двух", "две": "двух", "три": "трёх",
	"четыре": "четырёх", "пять": "пяти", "шесть": "шести", "семь": "семи", "восемь": "восьми",
	"девять": "девяти", "десять": "десяти", "одиннадцать": "одиннадцати", "двенадцать": "двенадцати",
	"тринадцать": "тринадцати", "четырнадцать": "четырнадцати", "пятнадцать": "пятнадцати",
	"шестнадцать": "шестнадцати", "семнадцать": "семнадцати", "восемнадцать": "восемнадцати",
	"девятнадцать": "девятнадцати", "двадцать": "двадцати", "тридцать": "тридцати", "сорок": "сорока",
	"пятьдесят": "пятидесяти", "шестьдесят": "шестидесяти", "семьдесят": "семидесяти",
	"восемьдесят": "восьмидесяти", "девяносто": "девяноста", "сто": "ста", "двести": "двухсот",
	"триста": "трёхсот", "четыреста": "четырёхсот", "пятьсот": "пятисот", "шестьсот": "шестисот",
	"семьсот": "семисот", "восемьсот": "восьмисот", "девятьсот": "девятисот",
	"миллион": "миллиона", "миллиона": "миллионов", "миллионов": "миллионов",
}

// ordinal is an ordinal's stem and ending type: hard «-ый», stressed «-ой», «третий».
type ordinal struct {
	stem  string
	kind  byte // 'h' (первый), 's' (второй), 't' (третий)
	value int
}

var ordinals = []ordinal{
	{"перв", 'h', 1}, {"втор", 's', 2}, {"трет", 't', 3}, {"четвёрт", 'h', 4}, {"пят", 'h', 5},
	{"шест", 's', 6}, {"седьм", 's', 7}, {"восьм", 's', 8}, {"девят", 'h', 9}, {"десят", 'h', 10},
	{"одиннадцат", 'h', 11}, {"двенадцат", 'h', 12}, {"тринадцат", 'h', 13}, {"четырнадцат", 'h', 14},
	{"пятнадцат", 'h', 15}, {"шестнадцат", 'h', 16}, {"семнадцат", 'h', 17}, {"восемнадцат", 'h', 18},
	{"девятнадцат", 'h', 19}, {"двадцат", 'h', 20}, {"тридцат", 'h', 30}, {"сороков", 's', 40},
	{"пятидесят", 'h', 50}, {"шестидесят", 'h', 60}, {"семидесят", 'h', 70}, {"восьмидесят", 'h', 80},
	{"девяност", 'h', 90}, {"сот", 'h', 100}, {"двухсот", 'h', 200}, {"трёхсот", 'h', 300},
	{"четырёхсот", 'h', 400}, {"пятисот", 'h', 500}, {"шестисот", 'h', 600}, {"семисот", 'h', 700},
	{"восьмисот", 'h', 800}, {"девятисот", 'h', 900}, {"тысячн", 'h', 1000}, {"двухтысячн", 'h', 2000},
	{"трёхтысячн", 'h', 3000},
}

var ordinalEndings = map[string][3]string{
	//         hard     stressed  третий
	"nom_m":  {"ый", "ой", "ий"},
	"nom_f":  {"ая", "ая", "ья"},
	"nom_n":  {"ое", "ое", "ье"},
	"nom_pl": {"ые", "ые", "ьи"},
	"gen":    {"ого", "ого", "ьего"},
	"dat":    {"ому", "ому", "ьему"},
	"ins":    {"ым", "ым", "ьим"},
	"prep":   {"ом", "ом", "ьем"},
	"acc_f":  {"ую", "ую", "ью"},
	"gen_pl": {"ых", "ых", "ьих"},
	"ins_pl": {"ыми", "ыми", "ьими"},
}

// ordinalWords is an ordinal: the last significant part declines, the rest is
// cardinal («две тысячи двадцать шестом»). Round thousands are one word.
func ordinalWords(n int, form string) string {
	if n <= 0 {
		return intWords(n)
	}
	end := ordinalEndings[form]
	suffix := func(o ordinal) string {
		switch o.kind {
		case 's':
			return o.stem + end[1]
		case 't':
			return o.stem + end[2]
		}
		return o.stem + end[0]
	}
	find := func(v int) (ordinal, bool) {
		for _, o := range ordinals {
			if o.value == v {
				return o, true
			}
		}
		return ordinal{}, false
	}
	if o, ok := find(n); ok {
		return suffix(o)
	}
	// Split off the last significant part: 2026 → 2000 + 26 → 20 + 6.
	var last int
	switch {
	case n%10 != 0 && n%100 >= 20:
		last = n % 10
	case n%100 != 0 && n%100 < 20:
		last = n % 100
	case n%100 != 0:
		last = n % 100
	case n%1000 != 0:
		last = n % 1000
	default:
		return intWords(n) // 5000 and the like: «пятитысячный» is not built
	}
	o, ok := find(last)
	if !ok {
		return intWords(n)
	}
	head := n - last
	if head == 0 {
		return suffix(o)
	}
	// «тысяча девятьсот девяностых», not «одна тысяча…».
	return strings.TrimPrefix(intWords(head), "одна ") + " " + suffix(o)
}
