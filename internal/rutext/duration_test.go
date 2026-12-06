package rutext

import "testing"

func TestSeconds(t *testing.T) {
	for sec, want := range map[int]string{
		0:    "ноль секунд",
		1:    "одна секунда",
		2:    "две секунды",
		5:    "пять секунд",
		21:   "двадцать одна секунда",
		22:   "двадцать две секунды",
		60:   "одна минута",
		150:  "две минуты тридцать секунд",
		660:  "одиннадцать минут",
		1380: "двадцать три минуты",
	} {
		if got := Seconds(sec); got != want {
			t.Errorf("%d: %q, want %q", sec, got, want)
		}
	}
}

func TestMinutes(t *testing.T) {
	for n, want := range map[int]string{1: "одна минута", 3: "три минуты", 9: "девять минут", 21: "двадцать одна минута"} {
		if got := Minutes(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}
