package reader

import (
	"fmt"
	"math"
	"okur/internal/pdf"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Search follows Sioyek's super fast search. After the pages in view, the
// workers extract every page's text in the background into an index of one
// string per page. A search scans the whole index at once, so it finds and
// counts every hit in about a millisecond, and n and N step through them. A
// search that reaches pages not yet indexed waits for them, and they are
// extracted next.

// index holds each page's text as search sees it, and in lower case.
type index struct {
	text, lower []string
	ready       []bool
	left        int // pages not yet indexed
}

func (x *index) size(n int) {
	if len(x.ready) != n {
		*x = index{text: make([]string, n), lower: make([]string, n), ready: make([]bool, n), left: n}
	}
}

// span is a hit's bytes in its page's indexed text.
type span struct{ start, end int }

// finder is the current search.
type finder struct {
	query, needle string
	sensitive     bool     // smart case: the query has a capital letter
	hits          [][]span // by page; nil until the page is indexed
	total         int
	page, at      int // the current hit is hits[page][at]; page is -1 before one is found
	from, after   int // the next hit is sought from hits[from][after] on
	dir           int
	waiting       bool           // for pages between from and the next hit to be indexed
	show          bool           // the current hit is shown once its page's glyphs are here
	marks         map[int][]Mark // the hits as marks, by page, made when first drawn
}

func indexTask(page int) task { return task{index: true, tile: pdf.Tile{Page: int32(page)}} }

// pageText is a page's text as search sees it. Lines join with a space, or
// with nothing after a hyphen, as in Sioyek, so phrases and words broken
// across lines match. White space becomes one space. lower is the text in
// lower case, byte for byte. glyph is each byte's glyph, or -1 for a space
// between lines.
func pageText(gs []pdf.Glyph) (text, lower string, glyph []int32) {
	t := make([]byte, 0, len(gs)+len(gs)/16)
	l := make([]byte, 0, cap(t))
	glyph = make([]int32, 0, cap(t))
	add := func(r rune, g int) {
		t = utf8.AppendRune(t, r)
		l = utf8.AppendRune(l, fold(r))
		for len(glyph) < len(t) {
			glyph = append(glyph, int32(g))
		}
	}
	for i, g := range gs {
		if i > 0 && g.Line != gs[i-1].Line {
			if last, n := utf8.DecodeLastRune(t); hyphen(last) {
				t, l, glyph = t[:len(t)-n], l[:len(l)-n], glyph[:len(glyph)-n]
			} else if n > 0 && last != ' ' {
				add(' ', -1)
			}
		}
		r := rune(g.Code)
		if !utf8.ValidRune(r) {
			r = utf8.RuneError
		}
		if unicode.IsSpace(r) {
			if len(t) == 0 || t[len(t)-1] == ' ' {
				continue
			}
			r = ' '
		}
		add(r, i)
	}
	return string(t), string(l), glyph
}

// fold lowers a letter's case, unless that would change its length in bytes.
func fold(r rune) rune {
	if l := unicode.ToLower(r); utf8.RuneLen(l) == utf8.RuneLen(r) {
		return l
	}
	return r
}
func hyphen(r rune) bool { return r == '-' || r == '­' || r == '‐' }

// normalize turns each run of white space in a query into one space, as in the index.
func normalize(q string) string {
	var b strings.Builder
	space := false
	for _, r := range q {
		if unicode.IsSpace(r) {
			if space {
				continue
			}
			r = ' '
		}
		space = r == ' '
		b.WriteRune(r)
	}
	return b.String()
}

// indexPage adds a page's text to the index, and the page's hits to the search.
func (a *App) indexPage(page int, gs []pdf.Glyph) {
	a.index.size(len(a.l.sizes))
	if a.index.ready[page] {
		return
	}
	a.index.text[page], a.index.lower[page], _ = pageText(gs)
	a.index.ready[page] = true
	a.index.left--
	// The whole index lets highlights from an earlier version be found
	// again, which happens while drawing: draw, even with nothing else to.
	if a.index.left == 0 && !a.refound {
		a.dirty = true
	}
	if a.found.query != "" {
		a.searchPage(page)
		a.settle()
		a.dirty = true
	}
}

// planIndex asks for the pages not yet indexed, from the page in view on,
// after all else. A search waiting for pages has them come right after the
// pages in view.
func (a *App) planIndex(first int) {
	n := len(a.l.sizes)
	a.index.size(n)
	if a.index.left == 0 {
		return
	}
	from, dir, priority := first, 1, 5
	if f := &a.found; f.waiting {
		from, dir, priority = f.from, f.dir, 1
	}
	for k := range n {
		p := ((from+dir*k)%n + n) % n
		if a.index.ready[p] {
			continue
		}
		// A page whose text is coming for the view is indexed from it.
		if _, ok := a.planned[textTask(p)]; ok {
			a.request(textTask(p), priority)
		} else {
			a.request(indexTask(p), priority)
		}
	}
}

// find searches for a.query from the page in view, forward or backward.
func (a *App) find(dir int) {
	q := normalize(a.query)
	if q == "" {
		return
	}
	n := len(a.l.sizes)
	a.index.size(n)
	a.found = finder{query: q, needle: q, sensitive: strings.ContainsFunc(q, unicode.IsUpper), hits: make([][]span, n), page: -1, marks: make(map[int][]Mark)}
	if !a.found.sensitive {
		a.found.needle = strings.Map(fold, q)
	}
	for p := range n {
		if a.index.ready[p] {
			a.searchPage(p)
		}
	}
	after := -1
	if dir < 0 {
		after = math.MaxInt
	}
	a.msg = ""
	a.seek(a.l.pageAt(0), after, dir)
}

// next moves to the next hit forward or backward: n and N.
func (a *App) next(dir int) {
	f := &a.found
	switch {
	case f.query == "":
		a.find(dir)
	case f.page >= 0:
		a.seek(f.page, f.at, dir)
	default:
		a.seek(f.from, f.after, dir)
	}
}
func (a *App) seek(page, after, dir int) {
	f := &a.found
	f.from, f.after, f.dir, f.waiting = page, after, dir, true
	a.settle()
}

// settle picks the hit after hits[from][after] in the search's direction,
// wrapping around, once every page up to it is indexed.
func (a *App) settle() {
	f := &a.found
	if !f.waiting {
		return
	}
	n := len(f.hits)
	for k := 0; k <= n; k++ {
		p := ((f.from+f.dir*k)%n + n) % n
		h := f.hits[p]
		if h == nil {
			return // not indexed yet
		}
		lo, hi := 0, len(h)-1
		if k == 0 && f.dir > 0 {
			lo = f.after + 1
		} else if k == 0 {
			hi = min(hi, f.after-1)
		}
		if lo <= hi {
			f.page, f.at = p, lo
			if f.dir < 0 {
				f.at = hi
			}
			f.waiting, f.show = false, true
			return
		}
	}
	f.waiting = false
	f.page = -1
}

// searchPage finds the search's hits on an indexed page.
func (a *App) searchPage(page int) {
	f := &a.found
	s := a.index.lower[page]
	if f.sensitive {
		s = a.index.text[page]
	}
	h := []span{}
	for i := 0; ; {
		j := strings.Index(s[i:], f.needle)
		if j < 0 {
			break
		}
		i += j
		h = append(h, span{i, i + len(f.needle)})
		i += len(f.needle)
	}
	f.hits[page] = h
	f.total += len(h)
}

// showHit selects the current hit and scrolls to it if it is out of view,
// once its page's glyphs are here.
func (a *App) showHit() {
	f := &a.found
	if !f.show {
		return
	}
	t, ok := a.text(f.page)
	if !ok {
		return // drawing asks for the text
	}
	f.show = false
	marks := a.hitMarks(f.page, t)
	if f.at >= len(marks) || len(marks[f.at].Quads) == 0 {
		return
	}
	m := marks[f.at]
	a.selection = []Mark{m}
	if q := m.Quads[0]; !a.onScreen(f.page, q) {
		a.jump(f.page, q.UL.X, q.UL.Y)
	}
}
func (a *App) onScreen(page int, q pdf.Quad) bool {
	ox, oy := a.l.origin(page)
	for _, p := range []pdf.Point{q.UL, q.UR, q.LL, q.LR} {
		x, y := a.l.rotated(page, p)
		x, y = x*a.l.scale+ox, y*a.l.scale+oy
		if x < 0 || y < 0 || x > float64(a.l.width) || y > float64(a.l.height) {
			return false
		}
	}
	return true
}

// hitMarks returns a page's hits as marks, made from its glyphs once.
func (a *App) hitMarks(page int, t pdf.Text) []Mark {
	f := &a.found
	if m, ok := f.marks[page]; ok {
		return m
	}
	_, _, glyph := pageText(t.Glyphs)
	marks := make([]Mark, len(f.hits[page]))
	for i, h := range f.hits[page] {
		g0, g1 := -1, -1
		for _, g := range glyph[min(h.start, len(glyph)):min(h.end, len(glyph))] {
			if g >= 0 {
				if g0 < 0 {
					g0 = int(g)
				}
				g1 = int(g)
			}
		}
		marks[i] = selectText(t.Glyphs, g0, g1, page)
	}
	f.marks[page] = marks
	return marks
}

// paintHits tints the search's hits on a page, but the current one, which is the selection.
func (a *App) paintHits(c canvas, l *layout, page int) {
	f := &a.found
	if page >= len(f.hits) || len(f.hits[page]) == 0 {
		return
	}
	t, ok := a.text(page)
	if !ok {
		return
	}
	for i, m := range a.hitMarks(page, t) {
		if page == f.page && i == f.at {
			continue
		}
		for _, q := range m.Quads {
			c.overlay(l, page, q, a.cfg.Search, a.dark)
		}
	}
}

// status says how the search is going.
func (f *finder) status(indexing bool) string {
	switch {
	case f.waiting:
		return "SEARCHING"
	case f.page < 0:
		return "NO MATCH"
	}
	at := f.at + 1
	for _, h := range f.hits[:f.page] {
		at += len(h)
	}
	s := fmt.Sprintf("MATCH %d OF %d", at, f.total)
	if indexing {
		s += "+"
	}
	return s
}
