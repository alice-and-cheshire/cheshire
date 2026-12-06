package rnnt

import (
	"strings"
	"testing"
)

func TestDictionaryText(t *testing.T) {
	d, err := ReadDictionary(strings.NewReader("▁Алиса 100\n▁включи 20\n▁свет 30\n"))
	if err != nil || d.Len() != 3 {
		t.Fatalf("dictionary: %v, len=%d", err, d.Len())
	}
	text, err := d.Text([]int{4, 5, 6})
	if err != nil || text != "Алиса включи свет" {
		t.Fatalf("text = %q, %v", text, err)
	}
	text, err = d.Text([]int{0, 1, 2, 3, 4})
	if err != nil || text != "Алиса" {
		t.Fatalf("special IDs = %q, %v", text, err)
	}
	if _, err := d.Text([]int{99}); err == nil {
		t.Fatal("an unknown token must give an error")
	}
}
