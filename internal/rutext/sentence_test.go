package rutext

import (
	"slices"
	"testing"
)

func TestSplitSentences(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"spaces only", "  \t\n ", nil},
		{"no terminator", "нет терминала в конце", []string{"нет терминала в конце"}},
		{"simple boundaries", "Один. Два! Три?", []string{"Один.", "Два!", "Три?"}},
		{"ellipsis as three dots", "Подожди... Что?!", []string{"Подожди...", "Что?!"}},
		{"ellipsis as one character", "Подожди… Что?!", []string{"Подожди…", "Что?!"}},
		{"guillemets", "Он сказал: «Привет!» и ушёл.", []string{"Он сказал: «Привет!»", "и ушёл."}},
		{"straight quotes", "Она ответила: \"Нет.\" Затем ушла.", []string{`Она ответила: "Нет."`, "Затем ушла."}},
		{"typographic quotes", "Он сказал: “Стоп.” Дальше.", []string{"Он сказал: “Стоп.”", "Дальше."}},
		{"numbers are not split", "3.5 литра. Хватит.", []string{"3.5 литра.", "Хватит."}},
		{"abbreviation inside", "и т.д. дальше", []string{"и т.д.", "дальше"}},
		{"brackets", "Крик (громко!). Точка.", []string{"Крик (громко!).", "Точка."}},
		{"extra spaces", "  Первая .  Вторая?  ", []string{"Первая .", "Вторая?"}},
		{"terminator at the very end", "Одна фраза.", []string{"Одна фраза."}},
	}
	for _, tc := range cases {
		got := SplitSentences(tc.in)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: SplitSentences(%q) = %#v, want %#v", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestSpeech(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"spaces", "  \n ", ""},
		{
			"markdown throughout",
			"# Секция\n- **жирный** текст\n[ссылка](https://x.example)\nсм. https://x.example/page\nОбычная строка",
			"Секция. жирный текст. ссылка. см. Обычная строка.",
		},
		{
			"numbered list",
			"1. первый\n2) второй",
			"первый. второй.",
		},
		{
			"own punctuation is not doubled",
			"Готово!\nКак так?",
			"Готово! Как так?",
		},
		{
			"colon at the end of a line",
			"Список покупок:",
			"Список покупок:",
		},
	}
	for _, tc := range cases {
		if got := Speech(tc.in); got != tc.want {
			t.Errorf("%s: Speech(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

// TestSpeechToPhrases: the full chain that prepares the agent's answer, markdown
// cleanup, then splitting into sentences for TTS.
func TestSpeechToPhrases(t *testing.T) {
	in := "# Инструкция\n- **Шаг один:** перезагрузи роутер.\n- Шаг два: проверь свет.\nСсылка: [тут](https://x.example)"
	got := SplitSentences(Speech(in))
	want := []string{
		"Инструкция.",
		"Шаг один: перезагрузи роутер.",
		"Шаг два: проверь свет.",
		"Ссылка: тут.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("SplitSentences(Speech(...)) = %#v, want %#v", got, want)
	}
}
