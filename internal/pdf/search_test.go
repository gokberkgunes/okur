package pdf

import (
	"slices"
	"strings"
	"testing"
)

// lines sets lines of text as glyphs, a line each.
func lines(ls ...string) []Glyph {
	var gs []Glyph
	for i, l := range ls {
		for _, r := range l {
			gs = append(gs, Glyph{Code: r, Line: int32(i)})
		}
	}
	return gs
}

func TestSearchText(t *testing.T) {
	gs := lines("Flow over a vege-", "tated  bed", " Drag here")
	text := SearchText(gs)
	if want := "Flow over a vegetated bed Drag here"; text != want {
		t.Fatalf("text %q", text)
	}
	// The hyphen is gone, and the word goes on with the next line's glyphs;
	// a hit across it takes the hyphen's glyph too. The space between lines
	// has none.
	i := strings.Index(text, "vegetated")
	got := Locate(gs, [][2]int{{i, i + 9}, {i + 9, i + 10}, {i + 10, i + 13}})
	if got[0] != [2]int{12, 21} || got[1] != [2]int{22, 22} || got[2] != [2]int{24, 26} {
		t.Fatalf("located %v", got)
	}
	if j := strings.Index(text, " Drag"); Locate(gs, [][2]int{{j, j + 1}})[0] != [2]int{-1, -1} {
		t.Fatal("a space between lines has a glyph")
	}
	// A hyphen before a space, or at the end, stays; so does a line of only
	// a hyphen's start.
	for in, want := range map[string]string{
		"a- \nb":  "a- b",
		"a-":      "a-",
		"-\nb":    "b",
		" \n \na": "a",
		"ş\nİ":    "ş İ",
	} {
		if got := SearchText(lines(strings.Split(in, "\n")...)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestSearchLines(t *testing.T) {
	gs := lines("Flow over a vege-", "tated  bed", " Drag here")
	text, starts := SearchLines(gs)
	if text != SearchText(gs) || !slices.Equal(starts, []int32{0, 16, 26}) {
		t.Fatalf("%q lines %v", text, starts)
	}
	// The hyphen left out is where the word goes on; a glyph past the end
	// is at the end.
	for g, want := range map[int]int{0: 0, 12: 12, 16: 16, 17: 16, 27: 26, 99: len(text)} {
		if _, got := (Text{Glyphs: gs}).SearchAt(g); got != want {
			t.Errorf("glyph %d at %d, want %d", g, got, want)
		}
	}
}

// The worker's search text is used as it came, but only if it follows the
// glyphs.
func TestSearchAt(t *testing.T) {
	gs := lines("Şekil 2 vege-", "tated İ")
	want := SearchText(gs)
	at := strings.Index(want, "tated")
	for _, search := range []string{
		want, "", want[:len(want)-1], want + "x", "S" + want[len("Ş"):],
		strings.Replace(want, "2", "3", 1), want[:3], "Ş\xc5",
	} {
		text, got := Text{Glyphs: gs, Search: search}.SearchAt(13)
		if text != want || got != at {
			t.Errorf("%q: %q at %d, want %q at %d", search, text, got, want, at)
		}
	}
	good := Text{Glyphs: gs, Search: want}
	if n := testing.AllocsPerRun(10, func() { good.SearchAt(13) }); n > 0 {
		t.Errorf("%v allocations with the text at hand", n)
	}
	if text, got := (Text{Search: "stray"}).SearchAt(0); text != "" || got != 0 {
		t.Errorf("no glyphs: %q at %d", text, got)
	}
}

// JoinLines gives plain text what SearchText gives the same lines of glyphs.
func TestJoinLines(t *testing.T) {
	for in, want := range map[string]string{
		"":                          "",
		"vege-\ntated  bed":         "vegetated bed",
		"a-\n\nb":                   "ab",
		"a\n\n b":                   "a b",
		"a- \nb":                    "a- b",
		"a-\n":                      "a-",
		"öğ\u00ad\nren‐\nme\u00a0İ": "öğrenme İ",
		"a\xffb":                    "a\ufffdb",
	} {
		if got := JoinLines(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	// Every short text of these.
	parts := []string{"a", "ş", "-", "\u00ad", " ", "\t", "\n"}
	texts := []string{""}
	for range 6 {
		var longer []string
		for _, s := range texts {
			if got, want := JoinLines(s), SearchText(lines(strings.Split(s, "\n")...)); got != want {
				t.Fatalf("%q: %q, want %q", s, got, want)
			}
			for _, p := range parts {
				longer = append(longer, s+p)
			}
		}
		texts = longer
	}
}
