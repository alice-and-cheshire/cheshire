package rutext

import "testing"

func TestPluralForm(t *testing.T) {
	for n, want := range map[int64]int{
		0: 2, 1: 0, 2: 1, 4: 1, 5: 2, 11: 2, 12: 2, 14: 2, 15: 2, 21: 0, 22: 1, 25: 2,
		101: 0, 111: 2, 112: 2, 122: 1, 1000: 2, 1001: 0, -1: 0, -3: 1,
	} {
		if got := PluralForm(n); got != want {
			t.Errorf("PluralForm(%d) = %d, want %d", n, got, want)
		}
	}
}
