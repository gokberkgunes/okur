package reader

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"okur/internal/pdf"
)

// Marks are lines. m marks the line under the pointer, or, with the pointer
// off the pages, the first whole line in view, as a quickmark: the first
// free key of a to z, then A to Z. m on a marked line removes its mark. A
// marked line is underlined in mark_color, its key in the margin, as a sign
// in neovim.
//
// ] and [ jump to the next and the previous mark, as neovim's :cnext and
// :cprev. ' or b lists the marks in a box: see panel.go.

// markKeys are the keys m gives, in order.
const markKeys = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// quickMark marks the line newMark finds with the first free key, or removes
// the quickmark on it: m.
func (a *App) quickMark() {
	b := a.newMark()
	for _, old := range a.record.Bookmarks {
		if old.Key != "" && !old.Moved && old.Page == b.Page && old.X == b.X && old.Y == b.Y && old.Line == b.Line {
			if warn, ok := a.unmark(old); ok {
				a.msg = "Mark " + old.Key + " removed" + warn
			}
			return
		}
	}
	// The key is chosen under the store's lock: another window may have
	// taken one meanwhile.
	warn, ok := a.saveBookmarks(func(bs []Bookmark) []Bookmark {
		used := map[string]bool{}
		for _, b := range bs {
			used[b.Key] = true
		}
		b.Key = ""
		for _, r := range markKeys {
			if !used[string(r)] {
				b.Key = string(r)
				return append(bs, b)
			}
		}
		return bs
	})
	switch {
	case !ok:
	case b.Key == "":
		a.msg = "No free mark: ' then d removes one"
	default:
		a.undo = append(a.undo, change{key: 'm', mark: b})
		a.msg = fmt.Sprintf("Mark %s: page %d", b.Key, b.Page+1) + warn
	}
}

// unmark removes the mark old, for undo to bring back. It returns what save
// does.
func (a *App) unmark(old Bookmark) (warn string, ok bool) {
	found := false
	warn, ok = a.saveBookmarks(func(bs []Bookmark) []Bookmark {
		found = slices.Contains(bs, old)
		return slices.DeleteFunc(bs, func(b Bookmark) bool { return b == old })
	})
	if ok && found {
		a.undo = append(a.undo, change{key: 'm', mark: old, gone: true})
	}
	return warn, ok
}

// revertMark is revert for a mark. One removed comes back with its letter,
// unless another window has since given the letter away.
func (c change) revertMark(r *Record) bool {
	if c.gone {
		if slices.ContainsFunc(r.Bookmarks, func(b Bookmark) bool { return b == c.mark || b.Key != "" && b.Key == c.mark.Key }) {
			return false
		}
		r.Bookmarks = append(r.Bookmarks, c.mark)
		return true
	}
	i := slices.Index(r.Bookmarks, c.mark)
	if i < 0 {
		return false
	}
	r.Bookmarks = slices.Delete(r.Bookmarks, i, i+1)
	return true
}

// undoneMark ends undoChange for a mark: done tells whether c was reverted.
func (a *App) undoneMark(c change, done bool, warn string) {
	if !done {
		a.msg = "Not undone: another window changed this mark"
		return
	}
	a.undo = a.undo[:len(a.undo)-1]
	what := "removed"
	if c.gone {
		what = "restored"
	}
	a.msg = "Mark " + c.mark.Key + " " + what + warn
}

// lineOf is the line of glyph i: its box and text.
func lineOf(gs []pdf.Glyph, i, page int) Mark {
	first, last := i, i
	for first > 0 && gs[first-1].Line == gs[i].Line {
		first--
	}
	for last+1 < len(gs) && gs[last+1].Line == gs[i].Line {
		last++
	}
	m := selectText(gs, first, last, page)
	m.Text = strings.TrimSpace(m.Text)
	return m
}

// newMark is a mark on the line under the pointer, when the pointer is on a
// page, or else on the first whole line in view. With no text there, it marks
// the place in view.
func (a *App) newMark() Bookmark {
	mark := func(m Mark) Bookmark {
		q := box(m.Quads)
		return Bookmark{Page: m.Page, X: float64(q.UL.X), Y: float64(q.UL.Y), Line: q, Text: m.Text}
	}
	if a.pointerIn && a.preview == nil && a.my >= 0 && a.my < float64(a.l.height) {
		page := a.l.pageAt(a.my)
		if t, ok := a.text(page); ok {
			p := a.l.point(page, a.mx, a.my)
			if i := nearest(t.Glyphs, p); i >= 0 {
				m := lineOf(t.Glyphs, i, page)
				q := box(m.Quads)
				if h := q.LL.Y - q.UL.Y; len(m.Quads) > 0 && p.Y >= q.UL.Y-h/2 && p.Y <= q.LL.Y+h/2 {
					return mark(m)
				}
			}
		}
	}
	for page := a.l.pageAt(0); page <= a.l.pageAt(float64(a.l.height-1)); page++ {
		t, ok := a.text(page)
		if !ok {
			continue
		}
		var best Mark
		top := float64(a.l.height)
		for i := 0; i < len(t.Glyphs); i++ {
			m := lineOf(t.Glyphs, i, page)
			for i+1 < len(t.Glyphs) && t.Glyphs[i+1].Line == t.Glyphs[i].Line {
				i++
			}
			if len(m.Quads) == 0 || m.Text == "" {
				continue
			}
			if _, y0, _, _ := screenBox(&a.l, page, m.Quads); y0 >= 0 && y0 < top {
				best, top = m, y0
			}
		}
		if len(best.Quads) > 0 {
			return mark(best)
		}
	}
	p := a.l.place(a.zoom)
	return Bookmark{Page: p.Page, X: p.X, Y: p.Y}
}

// placed tells whether a mark has its place in this version of the paper:
// not still sought from an earlier version's text, on a page it has. The
// lists keep the others, to be removed.
func (a *App) placed(b Bookmark) bool {
	return !b.Moved && b.Page >= 0 && b.Page < len(a.l.sizes)
}

// goMark shows a mark: its line a quarter down the view, keeping the
// sideways place; a mark without a line, its place at the top. push keeps
// the way back. A mark not placed in this version says so instead.
func (a *App) goMark(b Bookmark, push bool) bool {
	if !a.placed(b) {
		a.msg = "Mark " + b.Key + " is not in this version"
		return false
	}
	if push {
		a.history = append(a.history, a.l.place(a.zoom))
		a.future = nil
	}
	a.preview, a.smart = nil, nil
	p := pdf.Point{X: float32(b.X), Y: float32(b.Y)}
	if !b.marksLine() {
		a.l.anchor(b.Page, p, float64(a.l.width)/2, 0)
		return true
	}
	pan := a.l.pan
	a.l.anchor(b.Page, p, float64(a.l.width)/2, float64(a.l.height)/4)
	a.l.pan = pan
	a.l.clamp()
	return true
}

// lastMark is the mark ] or [ last went to, and the view it left: at the
// paper's end the view stops before the mark's line comes a quarter down,
// and counting from there would find the same mark again.
type lastMark struct {
	b             Bookmark
	scroll, scale float64
}

// nextMark jumps count marks on (dir 1) or back (dir -1) from the line a
// quarter down the view, where jumps put a mark, or from the mark it last
// went to while the view stays there: ] and [.
func (a *App) nextMark(dir, count int) {
	var bs []Bookmark
	for _, b := range a.listed() {
		if a.placed(b) {
			bs = append(bs, b)
		}
	}
	y := float64(a.l.height) / 4
	page := a.l.pageAt(y)
	here := float64(a.l.point(page, float64(a.l.width)/2, y).Y)
	// The mark at here, as after a jump to it, is neither above nor below.
	below, above := len(bs), -1
	last := slices.Index(bs, a.lastMark.b)
	if last >= 0 && a.lastMark.scroll == a.l.scroll && a.lastMark.scale == a.l.scale {
		below, above = last+1, last-1
	} else {
		for i, b := range bs {
			switch {
			case b.Page < page || b.Page == page && b.Y < here-1:
				above = i
			case below == len(bs) && (b.Page > page || b.Y > here+1):
				below = i
			}
		}
	}
	n := max(1, count)
	switch {
	case len(bs) == 0:
		a.msg = "No marks: m marks a line"
	case dir > 0 && below == len(bs):
		a.msg = "No mark below"
	case dir < 0 && above < 0:
		a.msg = "No mark above"
	default:
		i := below + n - 1
		if dir < 0 {
			i = above - n + 1
		}
		i = max(0, min(i, len(bs)-1))
		a.goMark(bs[i], true)
		a.lastMark = lastMark{bs[i], a.l.scroll, a.l.scale}
		a.msg = fmt.Sprintf("(%d of %d) %s", i+1, len(bs), a.label(bs[i]))
	}
}

// saveBookmarks changes the bookmarks under the store's lock, so another
// window's survive. It returns what save does.
func (a *App) saveBookmarks(edit func([]Bookmark) []Bookmark) (warn string, ok bool) {
	return a.save(func(r *Record) { r.Bookmarks = edit(r.Bookmarks) })
}

// section names the outline section a place is in, or "".
func (a *App) section(page int, y float64) string {
	if i := a.sectionAt(Place{Page: page, Y: y}); i >= 0 {
		return a.outline[i].Title
	}
	return ""
}

// paintBookmarks underlines the marked lines of page in mark_color, px
// screen pixels thick, each with its sign in the margin in the UI font, on
// about the line's baseline.
func (a *App) paintBookmarks(c canvas, l *layout, page, px int, u ui) {
	color := 0xff000000 | a.cfg.MarkColor
	for _, b := range a.record.Bookmarks {
		if b.Page != page || b.Moved || !b.marksLine() {
			continue
		}
		x0, y0, x1, y1 := screenBox(l, page, []pdf.Quad{b.Line})
		c.rect(int(x0), int(y1)+px, int(x1-x0), 2*px, color)
		s := b.Key
		c.text(u, s, int(x0)-4*px-u.f.Width(s), int(y1-(y1-y0)/5)-u.f.Ascent(), color)
	}
}

// label is what the lists show for a mark: its line, or its section or page.
func (a *App) label(b Bookmark) string {
	switch {
	case b.Text != "":
		return b.Text
	case a.section(b.Page, b.Y) != "":
		return a.section(b.Page, b.Y)
	}
	return fmt.Sprint("Page ", b.Page+1)
}

// listed is every mark in the order they come in the paper.
func (a *App) listed() []Bookmark {
	bs := slices.Clone(a.record.Bookmarks)
	slices.SortStableFunc(bs, func(x, y Bookmark) int {
		return cmp.Or(cmp.Compare(x.Page, y.Page), cmp.Compare(x.Y, y.Y), cmp.Compare(x.X, y.X), cmp.Compare(x.Key, y.Key))
	})
	return bs
}

// bookmarkAt is the listed mark nearest before the line a quarter down the
// view, or -1.
func (a *App) bookmarkAt() int {
	y := float64(a.l.height) / 4
	page := a.l.pageAt(y)
	here := a.l.point(page, float64(a.l.width)/2, y)
	at := -1
	for i, b := range a.listed() {
		if b.Page < page || b.Page == page && b.Y <= float64(here.Y)+1 {
			at = i
		}
	}
	return at
}

// removeBookmark removes the listed mark under the panel's cursor.
func (a *App) removeBookmark() {
	bs := a.listed()
	if a.panel.at >= len(bs) {
		return
	}
	gone := bs[a.panel.at]
	if warn, ok := a.unmark(gone); ok {
		a.msg = "Mark removed: " + a.label(gone) + warn
	}
}
