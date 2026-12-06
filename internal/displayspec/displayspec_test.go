package displayspec

import "testing"

func TestSegmentsAreAddressable(t *testing.T) {
	names := Segments()
	if len(names) != 45 {
		t.Fatalf("%d segments, want 45", len(names))
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Fatalf("name %q twice", name)
		}
		seen[name] = true
		if !IsSegment(name) {
			t.Fatalf("IsSegment(%q) = false", name)
		}
	}
	for _, bad := range []string{"", "a5", "a0", "A1", "../a1", "deg1"} {
		if IsSegment(bad) {
			t.Fatalf("IsSegment(%q) = true", bad)
		}
	}
}

func TestGlyph(t *testing.T) {
	if got := Glyph('1'); len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Fatalf("Glyph('1') = %q", got)
	}
	if !HasGlyph(' ') || len(Glyph(' ')) != 0 {
		t.Fatal("space must be an empty glyph")
	}
	if HasGlyph('Я') || Glyph('Я') != nil {
		t.Fatal("the display has no Cyrillic")
	}
	for r := range glyphs {
		for _, seg := range Glyph(r) {
			if !IsSegment(seg + "1") {
				t.Fatalf("glyph %q: no segment %q", r, seg+"1")
			}
		}
	}
}
