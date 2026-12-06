package rutext

import "testing"

func TestCollapseRepeats(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Алиса, громкость 80. Алиса, громкость 80. Алиса, громкость 80.", "Алиса, громкость 80."},
		{"Нет. Нет.", "Нет. Нет."},
		{"Да. Стоп! стоп. Стоп? Ладно.", "Да. Стоп! Ладно."},
		{"Раз. Два. Три.", "Раз. Два. Три."},
		{"", ""},
	} {
		if got := CollapseRepeats(c.in, 3); got != c.want {
			t.Errorf("CollapseRepeats(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
