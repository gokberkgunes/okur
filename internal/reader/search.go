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
	lines       [][]int32 // where each page's lines start in text
	ready       []bool
	failed      map[int]bool // ready, but only as pages that could not be read
	left        int          // pages not yet indexed
	batch       int          // pages the plan still asks for
}

// indexBatch is how many pages the plan asks the index for at a time: a
// document of thousands of pages is not planned whole at every frame.
const indexBatch = 256

func (x *index) size(n int) {
	if len(x.ready) != n {
		*x = index{text: make([]string, n), lower: make([]string, n), lines: make([][]int32, n), ready: make([]bool, n), failed: make(map[int]bool), left: n}
	}
}

// finder is the current search.
type finder struct {
	query, needle string
	sensitive     bool      // smart case: the query has a capital letter
	hits          [][]int32 // by page, where each hit starts in its text; nil until the page is indexed
	buf           []int32   // a page's hits while they are found
	total         int
	page, at      int // the current hit is hits[page][at]; page is -1 before one is found
	from, after   int // the next hit is sought from hits[from][after] on
	dir           int
	passed        int            // pages from from on, in dir, known not to hold it
	waiting       bool           // for pages between from and the next hit to be indexed
	show          bool           // the current hit is shown once its page's glyphs are here
	marks         map[int][]Mark // the hits as marks, for the pages the last frame wanted
}

func indexTask(page int) task { return task{index: true, tile: pdf.Tile{Page: int32(page)}} }

// lower is s in lower case, letter for letter at the same byte offsets.
// ASCII letters, most of a paper, are lowered byte by byte. A page with no
// capitals shares its text.
func lower(s string) string {
	var b []byte
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				if b == nil {
					b = []byte(s)
				}
				b[i] = c + 'a' - 'A'
			}
			i++
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if l := fold(r); l != r {
			if b == nil {
				b = []byte(s)
			}
			utf8.EncodeRune(b[i:], l)
		}
		i += n
	}
	if b == nil {
		return s
	}
	return string(b)
}

// fold lowers a letter's case, unless that would change its length in bytes.
func fold(r rune) rune {
	if l := unicode.ToLower(r); utf8.RuneLen(l) == utf8.RuneLen(r) {
		return l
	}
	return r
}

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

// indexPage adds a page's search text to the index, and the page's hits to
// the search. Lower case keeps every letter's length, so a hit's offsets fit
// both; a page with no capitals shares its text. The first text counts, also
// after a failure.
func (a *App) indexPage(page int, text string, lines []int32) {
	a.index.size(len(a.l.sizes))
	repaired := a.index.failed[page]
	if a.index.ready[page] && !repaired {
		return
	}
	a.index.text[page], a.index.lower[page], a.index.lines[page] = text, lower(text), lines
	if !repaired {
		a.indexed(page)
		return
	}
	// The page was counted when it failed, with no hits.
	delete(a.index.failed, page)
	if a.finding != nil {
		a.finding.again = true
	} else if a.refound {
		a.refound, a.dirty = false, true // a highlight may be on it
	}
	if f := &a.found; f.query != "" {
		a.searchPage(page)
		// A waiting search may have passed the page: it looks again from there.
		n := len(f.hits)
		f.passed = min(f.passed, (f.dir*(page-f.from)%n+n)%n)
		a.dirty = true
	}
}

// indexFailed passes over a page that cannot be read, so searches do not
// wait for it. It is not asked for again, but text that comes for the view
// still goes in.
func (a *App) indexFailed(page int) {
	a.index.size(len(a.l.sizes))
	if !a.index.ready[page] {
		a.index.failed[page] = true
		a.indexed(page)
	}
}

// indexed counts a page as done, read or not.
func (a *App) indexed(page int) {
	a.index.ready[page] = true
	a.index.left--
	// The plan's pages are done, and no frame asked for more: draw to.
	if a.index.batch--; a.index.batch == 0 && a.index.left > 0 {
		a.dirty = true
	}
	// The whole index lets highlights from an earlier version be found
	// again, and a reference waiting for it be sought, which happens while
	// drawing: draw, even with nothing else to.
	if a.index.left == 0 && (!a.refound || a.smart != nil) {
		a.dirty = true
	}
	if a.found.query != "" {
		a.searchPage(page)
		a.settle()
		a.dirty = true
	}
}

// planIndex asks for the next indexBatch pages not yet indexed, from the
// page in view on, after all else. A search or a reference waiting for pages
// has them come right after the pages in view.
func (a *App) planIndex(first int) {
	n := len(a.l.sizes)
	a.index.size(n)
	if a.index.left == 0 {
		return
	}
	from, dir, priority := first, 1, 5
	if f := &a.found; f.waiting {
		from, dir, priority = f.from, f.dir, 1
	} else if a.smart != nil && a.smart.waiting {
		priority = 1
	}
	a.index.batch = 0
	for k := 0; k < n && a.index.batch < indexBatch; k++ {
		p := ((from+dir*k)%n + n) % n
		if a.index.ready[p] {
			continue
		}
		a.index.batch++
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
	a.found = finder{query: q, needle: q, sensitive: strings.ContainsFunc(q, unicode.IsUpper), hits: make([][]int32, n), page: -1, marks: make(map[int][]Mark)}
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
	a.smart = nil
	f := &a.found
	f.from, f.after, f.dir, f.passed, f.waiting = page, after, dir, 0, true
	a.settle()
}

// settle picks the hit after hits[from][after] in the search's direction,
// wrapping around, once every page up to it is indexed. The first page comes
// twice: from after on, and at the end whole. Pages passed are not looked at
// again as more are indexed.
func (a *App) settle() {
	f := &a.found
	if !f.waiting {
		return
	}
	n := len(f.hits)
	for ; f.passed <= n; f.passed++ {
		k := f.passed
		p := ((f.from+f.dir*k)%n + n) % n
		h := f.hits[p]
		if h == nil {
			return // not indexed yet
		}
		lo, hi := 0, len(h)-1
		if k == 0 && f.dir > 0 {
			lo = min(f.after, hi) + 1 // after a turn, after may be MaxInt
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

// searchPage finds the search's hits on an indexed page. Each is as long as
// the needle, so its start is enough, and what is kept has no room to spare.
func (a *App) searchPage(page int) {
	f := &a.found
	s := a.index.lower[page]
	if f.sensitive {
		s = a.index.text[page]
	}
	h := f.buf[:0]
	k := rarest(f.needle)
	for i := 0; ; {
		j := indexAt(s[i:], f.needle, k)
		if j < 0 {
			break
		}
		i += j
		h = append(h, int32(i)) // pdf.Client.text bounds a page's text
		i += len(f.needle)
	}
	f.buf = h
	f.hits[page] = make([]int32, len(h)) // not nil, also with no hits
	copy(f.hits[page], h)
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
	a.hit = &a.selection[0]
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

// dropMarks drops the hits' marks on pages this frame does not want: they
// are made again from the glyphs when the page is drawn.
func (a *App) dropMarks() {
	for page := range a.found.marks {
		if _, ok := a.wanted[textTask(page)]; !ok {
			delete(a.found.marks, page)
		}
	}
}

// hitMarks returns a page's hits as marks, made from its glyphs and kept
// while frames want the page.
func (a *App) hitMarks(page int, t pdf.Text) []Mark {
	f := &a.found
	if m, ok := f.marks[page]; ok {
		return m
	}
	spans := make([][2]int, len(f.hits[page]))
	for i, start := range f.hits[page] {
		spans[i] = [2]int{int(start), int(start) + len(f.needle)}
	}
	marks := make([]Mark, len(spans))
	for i, g := range pdf.Locate(t.Glyphs, spans) {
		marks[i] = selectText(t.Glyphs, g[0], g[1], page)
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
		return "searching"
	case f.page < 0:
		if f.total > 0 { // on a page read since
			return fmt.Sprintf("match 0 of %d", f.total)
		}
		return "no match"
	}
	at := f.at + 1
	for _, h := range f.hits[:f.page] {
		at += len(h)
	}
	s := fmt.Sprintf("match %d of %d", at, f.total)
	if indexing {
		s += "+"
	}
	return s
}

// unread says how many pages a search could not look at, or "".
func (x *index) unread() string {
	switch n := len(x.failed); n {
	case 0:
		return ""
	case 1:
		return ", 1 page cannot be read"
	default:
		return fmt.Sprintf(", %d pages cannot be read", n)
	}
}

// common ranks bytes by how often they come in English text: a space most,
// then e, t, a and on; bytes left out are rare.
var common = func() (r [256]uint8) {
	for i, c := range " etaoinsrhldcumfpgwybvkxjqz" {
		r[c] = uint8(64 - i)
	}
	return r
}()

// rarest is the offset of the needle's rarest byte, which a search looks
// for first, as ripgrep does: "the" stops at each h, not at each t.
func rarest(needle string) int {
	k := 0
	for i := 1; i < len(needle); i++ {
		if common[needle[i]] < common[needle[k]] {
			k = i
		}
	}
	return k
}

// indexAt is strings.Index(s, needle), stepping between the bytes at the
// needle's offset k. After many false stops it leaves the rest to
// strings.Index.
func indexAt(s, needle string, k int) int {
	if k == 0 {
		return strings.Index(s, needle) // which steps between first bytes
	}
	c, fails := needle[k], 0
	for i := 0; i+len(needle) <= len(s); {
		j := strings.IndexByte(s[i+k:len(s)-len(needle)+k+1], c)
		if j < 0 {
			return -1
		}
		i += j
		if s[i:i+len(needle)] == needle {
			return i
		}
		i++
		if fails++; fails > 4+i>>4 {
			if j := strings.Index(s[i:], needle); j >= 0 {
				return i + j
			}
			return -1
		}
	}
	return -1
}
