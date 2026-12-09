package reader

import (
	"slices"
	"testing"
)

func TestFontHasEveryCharacter(t *testing.T) {
	for r := rune('!'); r < 0x7f; r++ {
		if _, ok := font[r]; !ok {
			t.Errorf("no glyph for %q", r)
		}
	}
	for _, r := range "çğıöşüÇĞİÖŞÜ•…" {
		if _, ok := font[r]; !ok {
			t.Errorf("no glyph for %q", r)
		}
	}
	if len(font) != len(glyphRows) {
		t.Error("a character has two glyphs")
	}
}

func TestWrap(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"a long note  that wraps", []string{"a long", "note that", "wraps"}},
		{"https://example.org/x", []string{"https://ex", "ample.org/", "x"}},
		{"", []string{""}},
	} {
		if got := wrap(c.in, 10); !slices.Equal(got, c.want) {
			t.Errorf("wrap(%q) = %q", c.in, got)
		}
	}
}
