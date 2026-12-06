package rutext

import (
	"slices"
	"testing"
)

func TestFold(t *testing.T) {
	for in, want := range map[string]string{
		"":              "",
		"Ёлка":          "елка",
		"ЕЩЁ ВСЁ":       "еще все",
		"Молоко 3,2%":   "молоко 3,2%",
		"Shopping List": "shopping list",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWords(t *testing.T) {
	if got := Words("Ещё раз: «Алиса», громкость 40!"); !slices.Equal(got, []string{"еще", "раз", "алиса", "громкость", "40"}) {
		t.Fatalf("Words: %q", got)
	}
	if got := Words(" .,! "); len(got) != 0 {
		t.Fatalf("Words without words: %q", got)
	}
}

func TestWordMatch(t *testing.T) {
	const phrase = "Проверка связи. Колонка слышит и говорит."
	for _, c := range []struct {
		got  string
		want float64
	}{
		{"проверка связи колонка слышит и говорит", 1},
		{"Проверка связи. Колонка слышит, и говорит.", 1},
		{"проверка связи колонка слышит", 4.0 / 6},
		{"", 0},
	} {
		if got := WordMatch(phrase, c.got); got != c.want {
			t.Errorf("%q: %v, want %v", c.got, got, c.want)
		}
	}
	if got := WordMatch("", "что угодно"); got != 0 {
		t.Fatalf("empty want: %v", got)
	}
	if got := WordMatch("да да нет", "да нет"); got != 2.0/3 {
		t.Fatalf("repeated word: %v", got)
	}
}
