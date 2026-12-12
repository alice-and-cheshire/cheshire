package redact

// translit.go: Latin spellings of Russian names. The model writes the issue in English and may
// transliterate a name it should not have seen; the second pass then still finds «Masha».

import "strings"

var translitTable = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i",
	'й': "y", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t",
	'у': "u", 'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ъ': "", 'ы': "y", 'ь': "",
	'э': "e", 'ю': "yu", 'я': "ya",
}

// translit returns the Latin spelling of a Cyrillic word ("" if it has no Cyrillic letters).
func translit(s string) string {
	var b strings.Builder
	cyr := false
	for _, r := range strings.ToLower(s) {
		if t, ok := translitTable[r]; ok {
			cyr = true
			b.WriteString(t)
			continue
		}
		b.WriteRune(r)
	}
	if !cyr {
		return ""
	}
	return b.String()
}

// withTranslit adds the Latin spelling of each Cyrillic name, and the common variants of its
// endings («Юлия» → yuliya, yulia).
func withTranslit(words []string) []string {
	out := append([]string(nil), words...)
	for _, w := range words {
		t := translit(w)
		if t == "" {
			continue
		}
		out = append(out, t)
		if v := strings.ReplaceAll(t, "iya", "ia"); v != t {
			out = append(out, v)
		}
		if v := strings.ReplaceAll(t, "kh", "h"); v != t {
			out = append(out, v)
		}
	}
	return out
}
