package pdf

import (
	"unicode"
	"unicode/utf8"
)

// A page's text as search sees it: lines join with a space, or with nothing
// after a hyphen, as in Sioyek, so phrases and words broken across lines
// match. White space becomes one space. The worker builds it for the search
// index; the window walks the glyphs the same way to find a hit's glyphs.

// joiner makes search text of runes and line ends given in order: emit gets
// each rune of it, with the place given with it, or -1 for a space between
// lines. A hyphen waits for what comes next: at a line's end it goes.
type joiner struct {
	emit     func(r rune, at int)
	last     rune // the last rune given
	hyphen   rune // waiting, if hyphenAt is not -1
	hyphenAt int
	started  bool
}

func (j *joiner) flush() {
	if j.hyphenAt >= 0 {
		j.emit(j.hyphen, j.hyphenAt)
		j.last, j.hyphenAt, j.started = j.hyphen, -1, true
	}
}

// line ends a line that more text follows.
func (j *joiner) line() {
	if j.hyphenAt >= 0 {
		j.hyphenAt = -1
	} else if j.started && j.last != ' ' {
		j.emit(' ', -1)
		j.last = ' '
	}
}

func (j *joiner) add(r rune, at int) {
	if unicode.IsSpace(r) {
		if j.hyphenAt < 0 && (!j.started || j.last == ' ') {
			return
		}
		r = ' '
	}
	j.flush()
	if r == '-' || r == '\u00ad' || r == '‐' {
		j.hyphen, j.hyphenAt = r, at
		return
	}
	j.emit(r, at)
	j.last, j.started = r, true
}

// walk gives each rune of gs's search text in order, with its glyph, or -1
// for a space between lines.
func walk(gs []Glyph, emit func(r rune, g int)) {
	j := joiner{emit: emit, hyphenAt: -1}
	for i, g := range gs {
		if i > 0 && g.Line != gs[i-1].Line {
			j.line()
		}
		r := rune(g.Code)
		if !utf8.ValidRune(r) {
			r = utf8.RuneError
		}
		j.add(r, i)
	}
	j.flush()
}

// JoinLines is plain text, its lines apart by \n, as search sees it: what
// SearchText gives for the same lines of glyphs.
func JoinLines(text string) string {
	b := make([]byte, 0, len(text))
	j := joiner{emit: func(r rune, _ int) { b = utf8.AppendRune(b, r) }, hyphenAt: -1}
	ended := false // empty lines have no glyphs: they end a line only once
	for i, r := range text {
		if r == '\n' {
			ended = true
			continue
		}
		if ended {
			j.line()
			ended = false
		}
		j.add(r, i)
	}
	j.flush()
	return string(b)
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
