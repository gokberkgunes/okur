package pdf

import (
	"unicode"
	"unicode/utf8"
)

// A page's text as search sees it: lines join with a space, or with nothing
// after a hyphen, as in Sioyek, so phrases and words broken across lines
// match. White space becomes one space. The worker builds it for the search
// index; the window walks the glyphs the same way to find a hit's glyphs.

// walk gives each rune of gs's search text in order, with its glyph, or -1
// for a space between lines. A hyphen waits for the next glyph: at a line's
// end it goes.
func walk(gs []Glyph, emit func(r rune, g int)) {
	var last, hr rune // the last rune given; a hyphen waiting
	hg, started := -1, false
	put := func(r rune, g int) {
		if hg >= 0 {
			emit(hr, hg)
			last, hg, started = hr, -1, true
		}
		if r == '-' || r == '\u00ad' || r == '‐' {
			hr, hg = r, g
			return
		}
		emit(r, g)
		last, started = r, true
	}
	for i, g := range gs {
		if i > 0 && g.Line != gs[i-1].Line {
			if hg >= 0 {
				hg = -1
			} else if started && last != ' ' {
				put(' ', -1)
			}
		}
		r := rune(g.Code)
		if !utf8.ValidRune(r) {
			r = utf8.RuneError
		}
		if unicode.IsSpace(r) {
			if hg < 0 && (!started || last == ' ') {
				continue
			}
			r = ' '
		}
		put(r, i)
	}
	if hg >= 0 {
		emit(hr, hg)
	}
}

// SearchText is gs's text as search sees it.
func SearchText(gs []Glyph) string {
	b := make([]byte, 0, len(gs)+len(gs)/16)
	walk(gs, func(r rune, _ int) { b = utf8.AppendRune(b, r) })
	return string(b)
}

// SearchLines is SearchText(gs) and where each of its lines starts, in
// bytes: a caption, a heading, a bibliography entry starts a line.
func SearchLines(gs []Glyph) (string, []int32) {
	b := make([]byte, 0, len(gs)+len(gs)/16)
	var lines []int32
	line := int32(-1)
	walk(gs, func(r rune, g int) {
		if g >= 0 && (len(lines) == 0 || gs[g].Line != line) {
			lines = append(lines, int32(len(b)))
			line = gs[g].Line
		}
		b = utf8.AppendRune(b, r)
	})
	return string(b), lines
}

// SearchAt is SearchText(t.Glyphs) and where glyph g is in it, in bytes: for
// a glyph left out, a space or a hyphen at a line's end, where the text goes
// on. It is t.Search, unless that is missing or does not follow the glyphs.
func (t Text) SearchAt(g int) (string, int) {
	at, found, same := 0, -1, true
	walk(t.Glyphs, func(r rune, i int) {
		if found < 0 && i >= g {
			found = at
		}
		n := utf8.RuneLen(r)
		if same {
			s, size := utf8.DecodeRuneInString(t.Search[at:])
			same = s == r && size == n
		}
		at += n
	})
	if found < 0 {
		found = at
	}
	if !same || at != len(t.Search) {
		return SearchText(t.Glyphs), found
	}
	return t.Search, found
}

// Locate finds the glyphs of spans of SearchText(gs), given as byte offsets
// [start, end) in order and apart: each span's first and last glyph, or -1
// and -1 for a span with none. One walk serves them all.
func Locate(gs []Glyph, spans [][2]int) [][2]int {
	out := make([][2]int, len(spans))
	for i := range out {
		out[i] = [2]int{-1, -1}
	}
	k, at := 0, 0
	walk(gs, func(r rune, g int) {
		end := at + utf8.RuneLen(r)
		for k < len(spans) && spans[k][1] <= at {
			k++
		}
		if k < len(spans) && g >= 0 && end > spans[k][0] {
			if out[k][0] < 0 {
				out[k][0] = g
			}
			out[k][1] = g
		}
		at = end
	})
	return out
}
