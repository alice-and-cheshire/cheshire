package logging

import (
	"slices"
	"strings"
	"testing"
)

// Lines are assembled from chunks, \r\n is stripped, a long tail without a newline goes out as is.
func TestLines(t *testing.T) {
	var got []string
	w := Lines(8, func(l string) { got = append(got, l) })
	for _, chunk := range []string{"one\r", "\ntw", "o\nthr", "ee", "\n", strings.Repeat("x", 9)} {
		if n, err := w.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatal(n, err)
		}
	}
	if want := []string{"one", "two", "three", "xxxxxxxxx"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}
