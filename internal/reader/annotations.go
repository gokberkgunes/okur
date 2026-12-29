package reader

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"math"
	"reflect"
	"slices"
	"strings"

	"okur/internal/pdf"
)

// saveMark saves the selection as a highlight and leaves it selected, for
// its note and color.
func (a *App) saveMark() {
	if len(a.selection) == 0 {
		return
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		a.msg = err.Error()
		return
	}
	for i := range a.selection {
		a.selection[i].ID = hex.EncodeToString(id[:])
	}
	warn, ok := a.save(func(r *Record) { r.Highlights = append(r.Highlights, a.selection...) })
	if !ok {
		return
	}
	a.undo = append(a.undo, change{id: a.selection[0].ID, after: a.selection})
	a.selectedID, a.note = a.selection[0].ID, ""
	a.selection = nil
	a.msg = "Highlight saved" + warn
}
func (a *App) markAt(page int, p pdf.Point) *Mark {
	for i := len(a.record.Highlights) - 1; i >= 0; i-- {
		m := &a.record.Highlights[i]
		if m.Page != page || m.Moved {
			continue
		}
		for _, q := range m.Quads {
			corners := [4]pdf.Point{q.UL, q.UR, q.LR, q.LL}
			pos, neg := false, false
			for i, v := range corners {
				next := corners[(i+1)%4]
				cross := (next.X-v.X)*(p.Y-v.Y) - (next.Y-v.Y)*(p.X-v.X)
				pos = pos || cross > 0
				neg = neg || cross < 0
			}
			if pos != neg {
				return m
			}
		}
	}
	return nil
}
func (a *App) changeMark(key int) {
	var before, after []Mark
	warn, ok := a.save(func(r *Record) {
		before = r.parts(a.selectedID)
		if key == 'd' {
			r.Highlights = slices.DeleteFunc(r.Highlights, func(m Mark) bool { return m.ID == a.selectedID })
			return
		}
		for i := range r.Highlights {
			m := &r.Highlights[i]
			if m.ID == a.selectedID {
				if key == 'e' {
					m.Note = a.note
				} else {
					m.Color = (m.Color%len(a.cfg.Highlights) + 1) % len(a.cfg.Highlights)
				}
			}
		}
		after = r.parts(a.selectedID)
	})
	if !ok {
		return
	}
	if len(before) > 0 {
		a.undo = append(a.undo, change{id: a.selectedID, key: key, before: before, after: after})
	}
	if key == 'd' {
		a.selectedID = ""
		a.msg = "Highlight deleted" + warn
	} else {
		a.msg = "Highlight updated" + warn
	}
}

// change is a change to a highlight: all its parts before it, none if the
// change made it, and after it, none if the change deleted it. key is
// changeMark's: 'e' changed only the note, 'c' only the color. Or, with key
// 'm', a line's mark made, or removed if gone is set: bookmarks.go.
type change struct {
	id            string
	key           int
	before, after []Mark
	mark          Bookmark
	gone          bool
}

// parts is every part of the highlight id, in the record's order.
func (r *Record) parts(id string) []Mark {
	var ms []Mark
	for _, m := range r.Highlights {
		if m.ID == id {
			ms = append(ms, m)
		}
	}
	return ms
}

// revert takes c back in r, or reports false and leaves r as it is when
// another window has since changed what c changed. A note or a color goes
// back alone, so the rest of the highlight stays as it is now.
func (c change) revert(r *Record) bool {
	if c.key == 'm' {
		return c.revertMark(r)
	}
	same := func(now, after Mark) bool {
		switch c.key {
		case 'e':
			return now.Note == after.Note
		case 'c':
			return now.Color == after.Color
		}
		return reflect.DeepEqual(now, after)
	}
	if !slices.EqualFunc(r.parts(c.id), c.after, same) {
		return false
	}
	if c.key != 'e' && c.key != 'c' {
		r.Highlights = slices.DeleteFunc(r.Highlights, func(m Mark) bool { return m.ID == c.id })
		r.Highlights = append(r.Highlights, c.before...)
		return true
	}
	part := 0
	for i := range r.Highlights {
		m := &r.Highlights[i]
		if m.ID != c.id {
			continue
		}
		if c.key == 'e' {
			m.Note = c.before[part].Note
		} else {
			m.Color = c.before[part].Color
		}
		part++
	}
	return true
}

// undoChange takes back the last change to a highlight or a mark: a new one
// goes, a deleted one comes back, a note or a color is as it was. Each undo goes
// one change further back. One that another window's change stands in the
// way of changes nothing and stays the next to undo.
func (a *App) undoChange() {
	if len(a.undo) == 0 {
		a.msg = "Nothing to undo"
		return
	}
	c := a.undo[len(a.undo)-1]
	done := false
	warn, ok := a.save(func(r *Record) { done = c.revert(r) })
	if !ok {
		return
	}
	if c.key == 'm' {
		a.undoneMark(c, done, warn)
		return
	}
	now := a.record.parts(c.id)
	if !done {
		if a.selectedID == c.id && len(now) > 0 {
			a.note = now[0].Note
		}
		a.msg = "Not undone: another window changed this highlight"
		return
	}
	a.undo = a.undo[:len(a.undo)-1]
	a.selectedID = ""
	a.msg = "Highlight removed" + warn
	if len(now) > 0 {
		a.selectedID, a.note = c.id, now[0].Note
		a.msg = "Highlight restored" + warn
	}
}

// highlightColor is a highlight's color from the config's list. A list made
// shorter wraps around.
func (a *App) highlightColor(m Mark) uint32 {
	return a.cfg.Highlights[max(0, m.Color)%len(a.cfg.Highlights)]
}

// selectedText is the selection's text to copy, its lines joined as search
// joins them: with a space, or with nothing after a hyphen, so a quote
// pastes as one sentence, "vegetated" whole. Pages join with a space.
func (a *App) selectedText() string {
	var parts []string
	for _, m := range a.selection {
		if t := indexForm(m.Text); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

// screenBox is where quads of page lie in the view: x0, y0, x1, y1.
func screenBox(l *layout, page int, quads []pdf.Quad) (x0, y0, x1, y1 float64) {
	ox, oy := l.origin(page)
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, q := range quads {
		for _, p := range []pdf.Point{q.UL, q.UR, q.LL, q.LR} {
			x, y := l.rotated(page, p)
			x, y = x*l.scale+ox, y*l.scale+oy
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
		}
	}
	return
}

// paintNoteMarks marks each highlight on page that has a note with a small
// square at its start.
func (a *App) paintNoteMarks(c canvas, l *layout, page, px int) {
	for _, m := range a.record.Highlights {
		if m.Page != page || m.Moved || m.Note == "" || len(m.Quads) == 0 {
			continue
		}
		x0, y0, _, _ := screenBox(l, page, m.Quads[:1])
		c.rect(int(x0)-3*px, int(y0)-3*px, 4*px, 4*px, 0xff000000|a.cfg.Bar)
	}
}

// shownNote is the highlight whose note shows on the page: the selected one,
// or else the one under the pointer. While a note is edited it shows even
// empty.
func (a *App) shownNote() (*Mark, string) {
	if a.selectedID != "" {
		first, last := a.l.pageAt(0), a.l.pageAt(float64(a.l.height-1))
		for i := range a.record.Highlights {
			m := &a.record.Highlights[i]
			if m.ID == a.selectedID && !m.Moved && m.Page >= first && m.Page <= last {
				if a.editingNote {
					return m, withCursor(a.note, a.at)
				}
				return m, m.Note
			}
		}
		return nil, ""
	}
	if a.dragging || a.my >= float64(a.l.height) {
		return nil, ""
	}
	page := a.l.pageAt(a.my)
	if m := a.markAt(page, a.l.point(page, a.mx, a.my)); m != nil {
		return m, m.Note
	}
	return nil, ""
}

// paintNote shows a highlight's note in a box under it, or over it when there
// is no room below.
func (a *App) paintNote(c canvas, u ui) {
	m, note := a.shownNote()
	if m == nil || note == "" {
		return
	}
	// At most 48 digits wide, or the window less some room.
	zero := u.f.Width("0")
	lines := wrap(note, u.f.Width, max(10*zero, min(48*zero, c.w-4*u.pad)))
	if len(lines) > 12 {
		lines = append(lines[:11], "…")
	}
	wide := 0
	for _, line := range lines {
		wide = max(wide, u.f.Width(line))
	}
	pad := 2 * u.pad
	w, h := wide+2*pad, len(lines)*u.step-(u.step-u.line)+2*pad
	x0, y0, _, y1 := screenBox(&a.l, m.Page, m.Quads)
	x := max(0, min(int(x0), c.w-w))
	y := int(y1) + u.pad
	if y+h > c.h {
		y = max(0, int(y0)-u.pad-h)
	}
	c.rect(x, y, w, h, 0xff000000|a.cfg.Bar)
	for i, line := range lines {
		c.text(u, line, x+pad, y+pad+i*u.step, 0xff000000|a.cfg.Text)
	}
}

// highlight is a highlight as the highlights list shows it: one per ID, its
// pages' parts joined, at its first part.
type highlight struct {
	Mark // the first part
	text string
}

// highlights is listHighlights of the record, kept while the panel is open
// until save replaces the record.
func (a *App) highlights() []highlight {
	if a.panel.highlights == nil {
		a.panel.highlights = listHighlights(a.record.Highlights)
	}
	return a.panel.highlights
}

// listHighlights is every highlight in the order they come in the paper;
// those not found in this version, kept but not drawn, come last.
func listHighlights(marks []Mark) []highlight {
	var hs []highlight
	at := map[string]int{}
	for _, m := range marks {
		i, ok := at[m.ID]
		if !ok {
			at[m.ID] = len(hs)
			hs = append(hs, highlight{Mark: m})
			i = len(hs) - 1
		} else if m.Page < hs[i].Page || m.Page == hs[i].Page && top(m) < top(hs[i].Mark) {
			hs[i].Mark = m
		}
		if t := indexForm(m.Text); t != "" {
			hs[i].text = strings.TrimSpace(hs[i].text + " " + t)
		}
	}
	slices.SortStableFunc(hs, func(x, y highlight) int {
		return cmp.Or(cmp.Compare(btoi(x.Moved), btoi(y.Moved)), cmp.Compare(x.Page, y.Page), cmp.Compare(top(x.Mark), top(y.Mark)))
	})
	return hs
}

// top is how far down its page a mark starts.
func top(m Mark) float32 {
	if len(m.Quads) == 0 {
		return 0
	}
	return min(m.Quads[0].UL.Y, m.Quads[0].UR.Y)
}
func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// goHighlight shows h's first line a quarter down the view, as a mark's,
// and selects it, so e, c and dh work on it.
func (a *App) goHighlight(h highlight) bool {
	if h.Moved || h.Page < 0 || h.Page >= len(a.l.sizes) || len(h.Quads) == 0 {
		a.msg = "This highlight is not in this version"
		a.selectedID = ""
		return false
	}
	a.preview, a.smart = nil, nil
	q := h.Quads[0]
	pan := a.l.pan
	a.l.anchor(h.Page, pdf.Point{X: q.UL.X, Y: top(h.Mark)}, float64(a.l.width)/2, float64(a.l.height)/4)
	a.l.pan = pan
	a.l.clamp()
	a.selectedID, a.note = h.ID, h.Note
	return true
}

// highlightAt is the listed highlight nearest before the line a quarter
// down the view, or -1.
func (a *App) highlightAt() int {
	y := float64(a.l.height) / 4
	page := a.l.pageAt(y)
	here := a.l.point(page, float64(a.l.width)/2, y)
	at := -1
	for i, h := range a.highlights() {
		if !h.Moved && (h.Page < page || h.Page == page && top(h.Mark) <= here.Y+1) {
			at = i
		}
	}
	return at
}
