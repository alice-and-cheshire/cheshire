package rutext

import "testing"

// The three-form rule used to be written anew in pick, decimalWords and femNoun; now they all
// go through PluralForm. The table is what they gave before the merge.
func TestPluralRuleUsers(t *testing.T) {
	oldOne := func(n int) bool { return n%10 == 1 && n%100 != 11 }
	oldFew := func(n int) bool { return n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14) }
	u := unit{one: "o", few: "f", many: "m"}
	for n := range 1200 {
		want := "m"
		if oldOne(n) {
			want = "o"
		} else if oldFew(n) {
			want = "f"
		}
		if got := pick(n, caseNom, u); got != want {
			t.Fatalf("pick(%d) = %s, was %s", n, got, want)
		}
		wantGen := "m"
		if oldOne(n) {
			wantGen = "f"
		}
		if got := pick(n, caseGen, u); got != wantGen {
			t.Fatalf("pick(%d, gen.) = %s, was %s", n, got, wantGen)
		}
	}
	for _, c := range []struct {
		n    int
		want string
	}{
		{1, "одна секунда"}, {2, "две секунды"}, {5, "пять секунд"}, {11, "одиннадцать секунд"},
		{12, "двенадцать секунд"}, {21, "двадцать одна секунда"}, {22, "двадцать две секунды"},
		{111, "сто одиннадцать секунд"}, {114, "сто четырнадцать секунд"}, {124, "сто двадцать четыре секунды"},
	} {
		if got := femNoun(c.n, "секунд"); got != c.want {
			t.Fatalf("femNoun(%d) = %q, expected %q", c.n, got, c.want)
		}
	}
	for _, c := range []struct {
		n    int
		frac string
		want string
	}{
		{1, "1", "одна целая одна десятая"}, {11, "11", "одиннадцать целых одиннадцать сотых"},
		{21, "5", "двадцать одна целая пять десятых"}, {2, "21", "две целых двадцать одна сотая"},
	} {
		if got := decimalWords(c.n, c.frac, caseNom); got != c.want {
			t.Fatalf("decimalWords(%d,%s) = %q, expected %q", c.n, c.frac, got, c.want)
		}
	}
}
