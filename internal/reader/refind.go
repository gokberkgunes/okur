package reader

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"okur/internal/pdf"
)

// A new version of a paper, saved where the old one was, takes over the old
// version's record (Store.inherit). Its highlights come Moved: their pages
// and quads are the old version's. Once the whole document is indexed, refind
// looks for each by its text on the page nearest where it was, takes the
// match nearest its old place, and saves them all at once. A highlight not
// found stays Moved: kept in the record, not drawn.

// indexForm is a highlight's text as the index holds it: lines joined as
// pdf.SearchText joins them, so a word broken across lines in one version matches
// it whole in the other.
func indexForm(text string) string {
	var gs []pdf.Glyph
	for i, line := range strings.Split(text, "\n") {
		for _, r := range line {
			gs = append(gs, pdf.Glyph{Code: r, Line: int32(i)})
		}
	}
	return strings.TrimSpace(pdf.SearchText(gs))
}

// refindPage is the indexed page nearest m's old page whose text holds
// m's, or -1. A shorter version may not have the old page: the search then
// starts from its last.
func (a *App) refindPage(m Mark) int {
	want := indexForm(m.Text)
	n := len(a.index.text)
	if want == "" || n == 0 {
		return -1
	}
	from := max(0, min(m.Page, n-1))
	for k := range 2 * n {
		p := from + (k+1)/2
		if k%2 == 0 {
			p = from - k/2
		}
		if p >= 0 && p < n && strings.Contains(a.index.text[p], want) {
			return p
		}
	}
	return -1
}

// placeOn makes m anew on page from its glyphs, at the match of its text
// nearest its old first quad. A box, one quad over several lines, stays a
// box around the match.
func placeOn(m Mark, page int, gs []pdf.Glyph) (Mark, bool) {
	want := indexForm(m.Text)
	text := pdf.SearchText(gs)
	var spans [][2]int
	for i := 0; ; {
		j := strings.Index(text[i:], want)
		if j < 0 {
			break
		}
		i += j
		spans = append(spans, [2]int{i, i + len(want)})
		i += len(want)
	}
	best, far := Mark{}, math.Inf(1)
	for _, g := range pdf.Locate(gs, spans) {
		c := selectText(gs, g[0], g[1], page)
		if len(c.Quads) == 0 {
			continue
		}
		d := 0.0
		if len(m.Quads) > 0 {
			d = math.Hypot(float64(c.Quads[0].UL.X-m.Quads[0].UL.X), float64(c.Quads[0].UL.Y-m.Quads[0].UL.Y))
		}
		if d < far {
			best, far = c, d
		}
	}
	if far == math.Inf(1) {
		return m, false
	}
	if len(m.Quads) == 1 && strings.Contains(m.Text, "\n") {
		best.Quads = []pdf.Quad{box(best.Quads)}
	}
	best.ID, best.Note, best.Color = m.ID, m.Note, m.Color
	return best, true
}

// box is the rectangle around quads.
func box(qs []pdf.Quad) pdf.Quad {
	x0, y0, x1, y1 := float32(math.Inf(1)), float32(math.Inf(1)), float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, q := range qs {
		for _, p := range []pdf.Point{q.UL, q.UR, q.LL, q.LR} {
			x0, y0, x1, y1 = min(x0, p.X), min(y0, p.Y), max(x1, p.X), max(y1, p.Y)
		}
	}
	return pdf.Quad{UL: pdf.Point{X: x0, Y: y0}, UR: pdf.Point{X: x1, Y: y0}, LL: pdf.Point{X: x0, Y: y1}, LR: pdf.Point{X: x1, Y: y1}}
}

// refindBatch is how many pages refind asks for at a time. It uses each
// page's glyphs as they come, so the cache need not hold them all.
const refindBatch = 4

// markKey is a Moved highlight's part, whatever its note and color become.
type markKey struct {
	id, text string
	page     int
}

// refinding is what refind has done so far. Only the new places are kept,
// not the glyphs they came from.
type refinding struct {
	left      []int                 // the pages whose glyphs are still to come
	marks     map[int][]Mark        // by such a page, the highlights on it
	bookmarks map[int][]Bookmark    // and the marks
	placed    map[markKey]Mark      // highlights found
	marked    map[Bookmark]Bookmark // marks found, by what they were
	unread    []int                 // pages whose glyphs cannot be read
	again     bool                  // a page was read since that had failed: look once more
	failed    bool                  // a save failed, and the status line said so
	retry     time.Time             // when to save again, after that
}

// startRefind finds the page of each Moved highlight and mark in the index.
// It returns nil if there are none.
func (a *App) startRefind() *refinding {
	f := &refinding{marks: map[int][]Mark{}, bookmarks: map[int][]Bookmark{}, placed: map[markKey]Mark{}, marked: map[Bookmark]Bookmark{}}
	moved := false
	// on is the page m is on now, or -1.
	on := func(m Mark) int {
		moved = true
		page := a.refindPage(m)
		if page >= 0 && !slices.Contains(f.left, page) {
			f.left = append(f.left, page)
		}
		return page
	}
	for _, m := range a.record.Highlights {
		if m.Moved {
			if p := on(m); p >= 0 {
				f.marks[p] = append(f.marks[p], m)
			}
		}
	}
	for _, b := range a.record.Bookmarks {
		if b.Moved {
			if p := on(b.mark()); p >= 0 {
				f.bookmarks[p] = append(f.bookmarks[p], b)
			}
		}
	}
	if !moved {
		return nil
	}
	return f
}

// mark is b's line as a highlight, to be found the same way.
func (b Bookmark) mark() Mark {
	return Mark{Page: b.Page, Text: b.Text, Quads: []pdf.Quad{b.Line}}
}

// place places what is on page by its glyphs, if it waits for them. err is
// why they cannot be read: what is on the page stays Moved.
func (f *refinding) place(page int, gs []pdf.Glyph, err error) {
	i := slices.Index(f.left, page)
	if i < 0 {
		return
	}
	f.left = slices.Delete(f.left, i, i+1)
	if err != nil {
		f.unread = append(f.unread, page)
	} else {
		for _, m := range f.marks[page] {
			if c, ok := placeOn(m, page, gs); ok {
				f.placed[markKey{m.ID, m.Text, m.Page}] = c
			}
		}
		for _, b := range f.bookmarks[page] {
			if c, ok := placeOn(b.mark(), page, gs); ok {
				q := box(c.Quads)
				n := b
				n.Page, n.X, n.Y, n.Line, n.Moved = c.Page, float64(q.UL.X), float64(q.UL.Y), q, false
				f.marked[b] = n
			}
		}
	}
	delete(f.marks, page)
	delete(f.bookmarks, page)
}

// refind places the Moved highlights and marks once the index is whole,
// asking for the glyphs of a few of their pages at a time: collect places
// what is on a page as its glyphs come, before the cache may drop them. Once
// all have, saveFound saves the new places. It is done once a session.
func (a *App) refind() {
	if a.refound || a.index.left > 0 || len(a.index.ready) == 0 {
		return
	}
	if a.finding == nil {
		if a.finding = a.startRefind(); a.finding == nil {
			a.refound = true
			return
		}
		for _, p := range slices.Clone(a.finding.left) {
			if r, ok := a.cache.get(textTask(p)); ok {
				a.finding.place(p, r.text.Glyphs, r.err)
			}
		}
		// Nothing to wait for: the loop saves before the next frame.
		a.refresh = a.refresh || len(a.finding.left) == 0
	}
	for _, p := range a.finding.left[:min(refindBatch, len(a.finding.left))] {
		a.request(textTask(p), 1)
	}
}

// saveFound saves what refind found, once it has looked for everything. If
// that fails it is tried again after saveDelay, when wake brings the loop
// back.
func (a *App) saveFound(now time.Time, wake func()) {
	f := a.finding
	if f == nil || len(f.left) > 0 || now.Before(f.retry) {
		return
	}
	// Only the place changes in the record as it is now: what was deleted
	// meanwhile stays so, and a new note or color stays.
	var marks, bookmarks, lostMarks, lostBookmarks int
	msg := a.msg
	warn, ok := a.save(func(r *Record) {
		for i, m := range r.Highlights {
			if !m.Moved {
				continue
			}
			marks++
			if c, ok := f.placed[markKey{m.ID, m.Text, m.Page}]; ok {
				c.Note, c.Color = m.Note, m.Color
				r.Highlights[i] = c
			} else {
				lostMarks++
			}
		}
		for i, b := range r.Bookmarks {
			if !b.Moved {
				continue
			}
			bookmarks++
			if n, ok := f.marked[b]; ok {
				r.Bookmarks[i] = n
			} else {
				lostBookmarks++
			}
		}
	})
	if !ok {
		if f.failed {
			a.msg = msg // said once
		} else {
			f.failed, a.dirty = true, true
		}
		f.retry = now.Add(saveDelay)
		a.wakeLater(wake)
		return
	}
	a.finding, a.refound, a.dirty = nil, !f.again, true
	var lost, found []string
	for _, c := range []struct {
		lost, moved int
		what        string
	}{{lostMarks, marks, "highlights"}, {lostBookmarks, bookmarks, "marks"}} {
		if c.lost > 0 {
			lost = append(lost, fmt.Sprintf("%d of %d %s", c.lost, c.moved, c.what))
		}
		if c.moved > 0 {
			found = append(found, fmt.Sprintf("%d %s", c.moved, c.what))
		}
	}
	switch {
	case len(lost) > 0:
		a.msg = "Not found in this version: " + strings.Join(lost, ", ")
		if len(f.unread) > 0 {
			slices.Sort(f.unread)
			a.msg += fmt.Sprintf(" (page %d cannot be read", f.unread[0]+1)
			if n := len(f.unread) - 1; n > 0 {
				a.msg += fmt.Sprintf(", nor can %d more", n)
			}
			a.msg += ")"
		}
		a.msg += warn
	case len(found) > 0:
		a.msg = "Found in this version: " + strings.Join(found, ", ") + warn
	}
}
