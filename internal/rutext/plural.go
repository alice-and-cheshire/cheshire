package rutext

// PluralForm is which of the word's three forms goes with integer n: 0 for «одна тысяча» (1, 21, 101),
// 1 for «две тысячи» (2–4, 22–24), 2 for «пять тысяч» (0, 5–20, 25–30, and 11–14 at the end
// of any number). The sign does not matter.
func PluralForm(n int64) int {
	if n < 0 {
		n = -n
	}
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return 2
	case n%10 == 1:
		return 0
	case n%10 >= 2 && n%10 <= 4:
		return 1
	}
	return 2
}
