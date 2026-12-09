package reader

import "testing"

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
