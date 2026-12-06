package rutext

import "testing"

func TestIntWords(t *testing.T) {
	for n, want := range map[int]string{
		0: "ноль", 1: "один", 15: "пятнадцать", 20: "двадцать", 42: "сорок два",
		100: "сто", 118: "сто восемнадцать", 1000: "одна тысяча",
		2026: "две тысячи двадцать шесть", 1000000: "один миллион",
	} {
		if got := intWords(n); got != want {
			t.Errorf("intWords(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestSpellNumbers(t *testing.T) {
	for in, want := range map[string]string{
		"Сейчас 14:05.":   "Сейчас четырнадцать ноль пять.",
		"Сейчас 9:30":     "Сейчас девять тридцать",
		"В спальне 21 °C": "В спальне двадцать один градус",
		"Включено":        "Включено",
		"Влажность 45%":   "Влажность сорок пять процентов",
	} {
		if got := SpellNumbers(in); got != want {
			t.Errorf("SpellNumbers(%q) = %q, want %q", in, got, want)
		}
	}
}
