package pdf

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// The search text of any page, its line starts, SearchAt and Locate agree on
// which glyph is where. code goes in place of glyph at, as a PDF may give a
// glyph any code; cuts are spans to locate, each the runes to skip and then
// to take.
func FuzzSearchText(f *testing.F) {
	f.Add("Flow over a vege-\ntated  bed\n Drag here", 0, int32('F'), []byte{12, 9, 1, 3})
	f.Add("a- \nb\n-\n\n\u00ad\nc-", 2, int32(0xd800), []byte{0, 1, 0, 1})
	f.Add("Şekil 2‐\nİ\u00a0\t\xff", 3, int32(-1), []byte{3, 0, 0, 200})
	f.Add(" \n \na", 1, int32(0x110000), []byte{0, 1})
	f.Add("", 0, int32(0), []byte{0, 1})
	f.Fuzz(func(t *testing.T, page string, at int, code int32, cuts []byte) {
		if len(page) > 512 || len(cuts) > 64 {
			t.Skip()
		}
		gs := lines(strings.Split(page, "\n")...)
		text := SearchText(gs)
		if got := JoinLines(page); got != text {
			t.Fatalf("JoinLines %q, SearchText %q", got, text)
		}
		if at >= 0 && at < len(gs) {
			gs[at].Code = code
			text = SearchText(gs)
		}
		if !utf8.ValidString(text) || strings.Contains(text, "  ") || strings.HasPrefix(text, " ") {
			t.Fatalf("text %q", text)
		}

		// Each rune is its glyph's, in order; only a space may have none.
		var runes [][2]int
		for i, r := range text {
			runes = append(runes, [2]int{i, i + utf8.RuneLen(r)})
		}
		glyphs := Locate(gs, runes)
		var starts []int32
		last := -1 // the last rune's glyph
		for i, g := range glyphs {
			r, _ := utf8.DecodeRuneInString(text[runes[i][0]:])
			if g[0] != g[1] || g[0] < 0 && r != ' ' {
				t.Fatalf("%q: rune %d has glyphs %v", text, i, g)
			}
			if g[0] < 0 {
				continue
			}
			want := gs[g[0]].Code
			if unicode.IsSpace(want) {
				want = ' '
			} else if !utf8.ValidRune(want) {
				want = utf8.RuneError
			}
			if g[0] <= last || r != want {
				t.Fatalf("%q: rune %d, %q, has glyph %d, %q, after %d", text, i, r, g[0], want, last)
			}
			if last < 0 || gs[last].Line != gs[g[0]].Line {
				starts = append(starts, int32(runes[i][0]))
			}
			// A glyph left out is where the text goes on.
			for left := last + 1; left <= g[0]; left++ {
				for _, search := range []string{text, ""} {
					if got, at := (Text{Glyphs: gs, Search: search}).SearchAt(left); got != text || at != runes[i][0] {
						t.Fatalf("glyph %d: %q at %d, want %q at %d", left, got, at, text, runes[i][0])
					}
				}
			}
			last = g[0]
		}
		if got, lines := SearchLines(gs); got != text || !slices.Equal(lines, starts) {
			t.Fatalf("lines of %q: %q %v, want %v", text, got, lines, starts)
		}

		// A span has its runes' first and last glyphs, whatever is asked
		// with it.
		var spans, want [][2]int
		for i := 0; len(cuts) > 1; cuts = cuts[2:] {
			from := min(len(runes), i+int(cuts[0]))
			i = min(len(runes), from+int(cuts[1]))
			if from == i {
				continue
			}
			spans = append(spans, [2]int{runes[from][0], runes[i-1][1]})
			g := [2]int{-1, -1}
			for _, one := range glyphs[from:i] {
				if one[0] >= 0 {
					if g[0] < 0 {
						g[0] = one[0]
					}
					g[1] = one[0]
				}
			}
			want = append(want, g)
		}
		if got := Locate(gs, spans); !slices.Equal(got, want) {
			t.Fatalf("%q: spans %v at glyphs %v, want %v", text, spans, got, want)
		}
	})
}
