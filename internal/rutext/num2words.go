// num2words.go spells cardinal numerals (nominative); parsing
// numbers in text is in normalize.go.
package rutext

import "strings"

var (
	ones = []string{"", "один", "два", "три", "четыре", "пять", "шесть", "семь",
		"восемь", "девять", "десять", "одиннадцать", "двенадцать", "тринадцать",
		"четырнадцать", "пятнадцать", "шестнадцать", "семнадцать", "восемнадцать",
		"девятнадцать"}
	tens = []string{"", "", "двадцать", "тридцать", "сорок", "пятьдесят",
		"шестьдесят", "семьдесят", "восемьдесят", "девяносто"}
	hundreds = []string{"", "сто", "двести", "триста", "четыреста", "пятьсот",
		"шестьсот", "семьсот", "восемьсот", "девятьсот"}
	scales = []struct {
		n     int64
		forms [3]string // PluralForm
	}{
		{1_000_000, [3]string{"миллион", "миллиона", "миллионов"}},
		{1_000, [3]string{"тысяча", "тысячи", "тысяч"}},
	}
)

// intWords spells an integer 0..999999 (nominative).
func intWords(n int) string {
	if n < 0 {
		return "минус " + intWords(-n)
	}
	if n == 0 {
		return "ноль"
	}
	if n < 20 {
		return ones[n]
	}
	if n < 100 {
		return tens[n/10] + part(n%10)
	}
	if n < 1000 {
		return hundreds[n/100] + part(n%100)
	}
	var out []string
	rest := int64(n)
	for _, sc := range scales {
		if q := rest / sc.n; q > 0 {
			qw := intWords(int(q))
			// тысяча: одна/две (feminine), миллион: один (masculine)
			if sc.n == 1_000 && q == 1 {
				qw = "одна"
			}
			if sc.n == 1_000 && q == 2 {
				qw = "две"
			}
			out = append(out, qw+" "+sc.forms[PluralForm(q)])
			rest %= sc.n
		}
	}
	if rest > 0 {
		out = append(out, intWords(int(rest)))
	}
	return strings.Join(out, " ")
}

func part(n int) string {
	if n == 0 {
		return ""
	}
	return " " + intWords(n)
}

// Num2WordsInt spells a number (for direct formatting without an LLM).
func Num2WordsInt(n int) string {
	return intWords(n)
}

// SpellNumbers spells out the numbers of text for utterances the model did not write
// (HA local intent answers, jokes): «14:05» → «четырнадцать ноль пять»,
// «21 °C» → «двадцать один градус», «45%» → «сорок пять процентов». This is
// Normalize: the same parsing Speech applies to the model's answer.
func SpellNumbers(s string) string {
	return Normalize(s)
}
