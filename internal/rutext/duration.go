package rutext

// duration.go spells out durations: the stopwatch and a snoozed alarm read aloud.

import "strings"

// Seconds spells out seconds with the right cases:
// «две минуты тридцать секунд», «пять минут», «сорок секунд».
func Seconds(sec int) string {
	switch {
	case sec <= 0:
		return "ноль секунд"
	case sec < 60:
		return femNoun(sec, "секунд")
	}
	m, s := sec/60, sec%60
	if s == 0 {
		return femNoun(m, "минут")
	}
	return femNoun(m, "минут") + " " + femNoun(s, "секунд")
}

// Remaining spells out what is left on a timer in the unit that fits it (issue #4): seconds under
// a minute («сорок секунд», not «ноль минут»), minutes and seconds under ten minutes («две минуты
// десять секунд»), whole minutes under an hour («двенадцать минут», not «семьсот двадцать секунд»;
// seconds are noise there and change while the answer is spoken), hours and minutes beyond
// («один час двадцать минут», «два часа»).
func Remaining(sec int) string {
	switch {
	case sec <= 0:
		return "ноль секунд"
	case sec < 10*60:
		return Seconds(sec)
	}
	minutes := (sec + 30) / 60 // to the nearest minute
	if minutes < 60 {
		return Minutes(minutes)
	}
	h, m := minutes/60, minutes%60
	if m == 0 {
		return Hours(h)
	}
	return Hours(h) + " " + Minutes(m)
}

// Hours spells out hours: «один час», «два часа», «пять часов», «двадцать один час».
func Hours(n int) string {
	switch PluralForm(int64(n)) {
	case 0:
		return Num2WordsInt(n) + " час"
	case 1:
		return Num2WordsInt(n) + " часа"
	default:
		return Num2WordsInt(n) + " часов"
	}
}

// Minutes spells out minutes: «одна минута», «две минуты», «пять минут».
func Minutes(n int) string { return femNoun(n, "минут") }

// femNoun is a numeral plus a feminine noun:
// 1 → «одна секунда», 2 → «две секунды», 5 → «пять секунд»,
// 21 → «двадцать одна секунда». Num2WordsInt numerals are masculine
// («два», «один»), so the endings are replaced with feminine ones.
func femNoun(n int, stem string) string {
	var one, few string
	switch stem {
	case "секунд":
		one, few = "одна секунда", "секунды"
	case "минут":
		one, few = "одна минута", "минуты"
	}
	switch PluralForm(int64(n)) {
	case 0:
		if n == 1 {
			return one
		}
		return femOne(Num2WordsInt(n)) + " " + stem + "а"
	case 1:
		if n == 2 {
			return "две " + stem + "ы"
		}
		return femTwo(Num2WordsInt(n)) + " " + few
	default:
		return Num2WordsInt(n) + " " + stem
	}
}

// femOne turns «один» into «одна» (21 → двадцать одна): only the last word.
func femOne(w string) string { return replaceLastWord(w, "один", "одна") }

// femTwo turns «два» into «две» (22 → двадцать две). Only the last word: replacing the first
// occurrence turned «двадцать два» into «дведцать два».
func femTwo(w string) string { return replaceLastWord(w, "два", "две") }

func replaceLastWord(w, from, to string) string {
	i := strings.LastIndexByte(w, ' ')
	if w[i+1:] == from {
		return w[:i+1] + to
	}
	return w
}
