package reader

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"okur/internal/display"
	"okur/internal/pdf"
)

// Marks are lines. m marks the line under the pointer, or, with the pointer
// off the pages, the first whole line in view, as a quickmark: the first
// free key of a to z, then A to Z. m on a marked line removes its mark. M
// marks the line with a name, as sioyek's bookmarks. A marked line is
// underlined in mark_color, its key in the margin, as a sign in neovim.
//
// ' or ` opens the mark menu, the quickmarks in a box in the middle, as lf
// lists its marks: a cursor moves through them, Return jumps, d removes, and
// '' goes back. ] and [ jump to the next and the previous mark, as neovim's
// :cnext and :cprev. b lists every mark at the bottom, as neovim's quickfix
// list: the page above follows the cursor, Return keeps the place, Escape
// goes back.

// markMenu is the mark menu while it is open: the quickmark under its
// cursor.
type markMenu struct {
	open bool
	at   int
}

// markKeys are the keys m gives, in order.
const markKeys = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// quickMark marks the line newMark finds with the first free key, or removes
// the quickmark on it: m.
func (a *App) quickMark() {
	b := a.newMark()
	for _, old := range a.record.Bookmarks {
		if old.Key != "" && !old.Moved && old.Page == b.Page && old.X == b.X && old.Y == b.Y && old.Line == b.Line {
			a.saveBookmarks(func(bs []Bookmark) []Bookmark {
				return slices.DeleteFunc(bs, func(b Bookmark) bool { return b == old })
			})
			a.msg = "Mark " + old.Key + " removed"
			return
		}
	}
	// The key is chosen under the store's lock: another window may have
	// taken one meanwhile.
	a.saveBookmarks(func(bs []Bookmark) []Bookmark {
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
	if b.Key == "" {
		a.msg = "No free mark: ' then d removes one"
		return
	}
	a.msg = fmt.Sprintf("Mark %s: page %d", b.Key, b.Page+1)
}

// menuKey moves through the mark menu. j, k, the arrows, Ctrl+n and
// Ctrl+p move; g and G go to the ends; Return or l jumps to the mark; d or
// Delete removes it; ' or ` goes back where the last jump came from, as lf's
// ”; q closes, as Escape does. Other keys do nothing.
func (a *App) menuKey(e display.Event) {
	qs := a.quickmarks()
	m := &a.markMenu
	switch keyName(e) {
	case "j", "Down", "Ctrl+n", "Ctrl+j":
		m.at++
	case "k", "Up", "Ctrl+p", "Ctrl+k":
		m.at--
	case "g", "Home":
		m.at = 0
	case "G", "End":
		m.at = len(qs) - 1
	case "Return", "l", "Right":
		if m.at < len(qs) {
			a.closeMarkMenu()
			a.goMark(qs[m.at], true)
		}
		return
	case "d", "Delete":
		if m.at < len(qs) {
			gone := qs[m.at]
			a.saveBookmarks(func(bs []Bookmark) []Bookmark {
				return slices.DeleteFunc(bs, func(b Bookmark) bool { return b == gone })
			})
			a.msg = "Mark " + gone.Key + " removed"
			qs = a.quickmarks()
		}
	case "'", "`":
		a.closeMarkMenu()
		a.visit(&a.history, &a.future)
		return
	case "q":
		a.closeMarkMenu()
		return
	}
	m.at = max(0, min(m.at, len(qs)-1))
}

func (a *App) closeMarkMenu() { a.markMenu.open = false }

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

// goMark shows a mark: its line a quarter down the view, keeping the
// sideways place; a mark without a line, its place at the top. push keeps
// the way back.
func (a *App) goMark(b Bookmark, push bool) {
	if push {
		a.history = append(a.history, a.l.place(a.zoom))
		a.future = nil
	}
	a.preview = nil
	p := pdf.Point{X: float32(b.X), Y: float32(b.Y)}
	if !b.marksLine() {
		a.l.anchor(b.Page, p, float64(a.l.width)/2, 0)
		return
	}
	pan := a.l.pan
	a.l.anchor(b.Page, p, float64(a.l.width)/2, float64(a.l.height)/4)
	a.l.pan = pan
	a.l.clamp()
}

// nextMark jumps count marks on (dir 1) or back (dir -1) from the line a
// quarter down the view, where jumps put a mark: ] and [.
func (a *App) nextMark(dir, count int) {
	var bs []Bookmark
	for _, b := range a.listed() {
		if !b.Moved {
			bs = append(bs, b)
		}
	}
	y := float64(a.l.height) / 4
	page := a.l.pageAt(y)
	here := float64(a.l.point(page, float64(a.l.width)/2, y).Y)
	// The mark at here, as after a jump to it, is neither above nor below.
	below, above := len(bs), -1
	for i, b := range bs {
		switch {
		case b.Page < page || b.Page == page && b.Y < here-1:
			above = i
		case below == len(bs) && (b.Page > page || b.Y > here+1):
			below = i
		}
	}
	n := max(1, count)
	switch {
	case len(bs) == 0:
		a.msg = "No marks: m marks a line, M names one"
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
		a.msg = fmt.Sprintf("(%d of %d) %s", i+1, len(bs), a.label(bs[i]))
	}
}

func (a *App) quickmark(k string) (Bookmark, bool) {
	for _, b := range a.record.Bookmarks {
		if b.Key == k {
			return b, true
		}
	}
	return Bookmark{}, false
}

// saveBookmarks changes the bookmarks under the store's lock, so another
// window's survive.
func (a *App) saveBookmarks(edit func([]Bookmark) []Bookmark) {
	r, err := a.store.Save(a.l.place(a.zoom), func(r *Record) { r.Bookmarks = edit(r.Bookmarks) })
	if err != nil {
		a.msg = err.Error()
		return
	}
	a.record = r
}

// quickmarks are the bookmarks with a key, in key order.
func (a *App) quickmarks() []Bookmark {
	var qs []Bookmark
	for _, b := range a.record.Bookmarks {
		if b.Key != "" {
			qs = append(qs, b)
		}
	}
	slices.SortFunc(qs, func(x, y Bookmark) int { return cmp.Compare(x.Key, y.Key) })
	return qs
}

// section names the outline section a place is in, or "".
func (a *App) section(page int, y float64) string {
	if i := a.sectionAt(Place{Page: page, Y: y}); i >= 0 {
		return a.outline[i].Title
	}
	return ""
}

// sign is a mark's character in the margin and the lists: its key, or • for
// a named mark.
func sign(b Bookmark) string {
	if b.Key != "" {
		return b.Key
	}
	return "•"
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
		s := sign(b)
		c.text(u, s, int(x0)-4*px-u.f.Width(s), int(y1-(y1-y0)/5)-u.f.Ascent(), color)
	}
}

// paintMarkBox shows the mark menu in a box in the middle of the body, as
// lf lists its marks: key, page, line. The cursor's row is on the
// selection color.
func (a *App) paintMarkBox(c canvas, u ui) {
	if !a.markMenu.open {
		return
	}
	qs := a.quickmarks()
	pad := 2 * u.pad
	fit := max(1, (c.h-2*pad)/u.step-1)
	top := max(0, a.markMenu.at-fit+1) // the first mark shown
	lines := [][3]string{{"mark", "page", "line"}}
	if len(qs) == 0 {
		lines = append(lines, [3]string{"", "", "none yet: m marks the line under the pointer"})
	}
	for _, b := range qs[top:min(len(qs), top+fit)] {
		lines = append(lines, [3]string{b.Key, fmt.Sprint(b.Page + 1), a.label(b)})
	}
	// Each column as wide as its widest entry, and two spaces: the page's
	// starts at pageX, the line's at lineX.
	gap, pageX, lineX := u.f.Width("  "), 0, 0
	for _, l := range lines {
		pageX, lineX = max(pageX, u.f.Width(l[0])), max(lineX, u.f.Width(l[1]))
	}
	pageX += gap
	lineX += pageX + gap
	room := max(u.f.Width("……"), min(80*u.f.Width("0"), c.w-4*pad)-lineX)
	wide := 0
	for i := range lines {
		lines[i][2] = clip(u, lines[i][2], room)
		wide = max(wide, lineX+u.f.Width(lines[i][2]))
	}
	w, h := wide+2*pad, len(lines)*u.step-(u.step-u.line)+2*pad
	x, y := max(0, (c.w-w)/2), max(0, (c.h-h)/2)
	bar, text, mark := 0xff000000|a.cfg.Bar, 0xff000000|a.cfg.Text, 0xff000000|a.cfg.MarkColor
	c.rect(x, y, w, h, bar)
	for i, l := range lines {
		ly := y + pad + i*u.step
		key, color := mark, text
		switch {
		case i == 0:
			key = text
		case len(qs) > 0 && top+i-1 == a.markMenu.at:
			c.rect(x, ly-(u.step-u.line)/2, w, u.step, 0xff000000|a.cfg.Selection)
			key, color = bar, bar
		}
		c.text(u, l[0], x+pad, ly, key)
		c.text(u, l[1], x+pad+pageX, ly, color)
		c.text(u, l[2], x+pad+lineX, ly, color)
	}
}

// startNaming asks for a mark's name on the status line: a new mark, on the
// line newMark finds, or old's new name. Return alone leaves a new mark
// unnamed: the lists show its line.
func (a *App) startNaming(old *Bookmark) {
	a.naming, a.renaming = true, old
	a.bookmarkName = ""
	if old != nil {
		a.bookmarkName = old.Name
	} else {
		a.namingMark = a.newMark()
	}
}

// finishNaming saves the mark the status line named.
func (a *App) finishNaming() {
	a.naming = false
	name, old, b := a.bookmarkName, a.renaming, a.namingMark
	a.renaming = nil
	b.Name = name
	a.saveBookmarks(func(bs []Bookmark) []Bookmark {
		if old == nil {
			return append(bs, b)
		}
		for i := range bs {
			if bs[i] == *old {
				bs[i].Name = name
			}
		}
		return bs
	})
	if old == nil {
		a.msg = "Marked: " + a.label(b)
	}
}

// label is what the lists show for a mark: its name, its line, or its
// section or page.
func (a *App) label(b Bookmark) string {
	switch {
	case b.Name != "":
		return b.Name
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
	a.saveBookmarks(func(bs []Bookmark) []Bookmark {
		return slices.DeleteFunc(bs, func(b Bookmark) bool { return b == gone })
	})
	a.msg = "Mark removed: " + a.label(gone)
}
