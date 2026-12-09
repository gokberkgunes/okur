package reader

import (
	"fmt"
	"math"

	"okur/internal/display"
)

// Two panels. The outline takes the whole window, as zathura's index does.
// The marks list takes the bottom, as neovim's quickfix list: the page above
// shows the mark under the cursor as the cursor moves. Keys move through
// either as they move through pages: j and k an entry, d and u a screen, gg
// and G to the ends. Return opens the outline's entry, or keeps the mark's
// place; the panel's own key does too. Escape closes the outline, and takes
// the marks list back to where it was opened. A click opens an entry, the
// wheel moves.

const (
	noPanel = iota
	outlinePanel
	bookmarkPanel
)

type panel struct {
	kind    int
	at, top int   // the entry the cursor is on; the first entry shown
	from    Place // where the marks list was opened
}

// row is a panel entry as shown: a sign column, the text indented by level,
// and the page.
type row struct {
	sign, text string
	level      int
	page       string
}

var outlineTask = task{outline: true}

// rows lists the open panel's entries.
func (a *App) rows() []row {
	var rows []row
	switch a.panel.kind {
	case outlinePanel:
		for _, e := range a.outline {
			page := ""
			if e.Page >= 0 {
				page = fmt.Sprint(e.Page + 1)
			}
			rows = append(rows, row{text: e.Title, level: e.Level, page: page})
		}
	case bookmarkPanel:
		for _, b := range a.listed() {
			rows = append(rows, row{sign: sign(b), text: a.label(b), page: fmt.Sprint("p.", b.Page+1)})
		}
	}
	return rows
}

// openPanel shows kind: the outline with the cursor on the section in view,
// the marks with it on the mark nearest above. The panel's key closes it
// again.
func (a *App) openPanel(kind int) {
	if a.panel.kind == kind {
		a.closePanel()
		return
	}
	a.panel = panel{kind: kind, from: a.l.place(a.zoom)}
	switch kind {
	case outlinePanel:
		a.panel.at = max(0, a.sectionAt(a.l.place(a.zoom)))
	case bookmarkPanel:
		a.panel.at = max(0, a.bookmarkAt())
	}
}

// closePanel closes the panel where it is. Leaving the marks list elsewhere
// than it was opened keeps the way back there.
func (a *App) closePanel() {
	if a.panel.kind == bookmarkPanel && a.l.place(a.zoom) != a.panel.from {
		a.history = append(a.history, a.panel.from)
		a.future = nil
	}
	a.panel = panel{}
}

// sectionAt is the outline entry whose section holds the place: the last
// entry starting before it, or -1.
func (a *App) sectionAt(p Place) int {
	at := -1
	for i, e := range a.outline {
		if e.Page >= 0 && (e.Page < p.Page || e.Page == p.Page && float64(e.Y) <= p.Y+1) {
			at = i
		}
	}
	return at
}

// geometry is where the open panel's entries start in a body h pixels high,
// how many fit, and where the panel's own top is. A header row comes first.
func (a *App) geometry(h int) (first, fit, top int) {
	u := a.ui()
	if a.panel.kind == outlinePanel {
		first = 2*u.pad + u.step
		return first, max(1, (h-first-u.pad)/u.step), 0
	}
	fit = max(1, min(10, (h/2-2*u.pad)/u.step-1))
	shown := max(1, min(len(a.rows()), fit))
	top = h - (shown+1)*u.step - 2*u.pad
	return top + u.pad + u.step, fit, top
}

// panelAction does a key's action in the open panel.
func (a *App) panelAction(action string, count int, numbered bool) {
	p := &a.panel
	n := len(a.rows())
	_, rows, _ := a.geometry(a.l.height)
	was := p.at
	switch action {
	case "scroll_down", "next_page", "next_mark":
		p.at += max(1, count)
	case "scroll_up", "previous_page", "previous_mark":
		p.at -= max(1, count)
	case "screen_down", "half_down":
		p.at += rows
	case "screen_up", "half_up":
		p.at -= rows
	case "first_page", "last_page":
		switch {
		case numbered:
			p.at = count - 1
		case action == "first_page":
			p.at = 0
		default:
			p.at = n - 1
		}
	case "numbered_page", "pan_right":
		a.openEntry()
		return
	case "toggle_outline":
		a.openPanel(outlinePanel)
		return
	case "toggle_bookmarks":
		a.openPanel(bookmarkPanel)
		return
	case "delete_highlight":
		if p.kind == bookmarkPanel {
			a.removeBookmark()
		}
	case "edit_note":
		if bs := a.listed(); p.kind == bookmarkPanel && p.at < len(bs) {
			a.startNaming(&bs[p.at])
		}
	case "quit":
		a.quit = true
	}
	p.at = max(0, min(p.at, len(a.rows())-1)) // the list may have changed
	if bs := a.listed(); p.kind == bookmarkPanel && p.at != was && p.at < len(bs) {
		a.goMark(bs[p.at], false)
	}
}

// openEntry jumps to the outline entry under the cursor, keeping the view's
// sideways place, or keeps the mark the list shows, and closes the panel.
func (a *App) openEntry() {
	if a.panel.kind == outlinePanel {
		if a.panel.at >= len(a.outline) {
			return
		}
		e := a.outline[a.panel.at]
		if e.Page < 0 {
			a.msg = "Not in this document: " + e.Title
			return
		}
		pan := a.l.pan
		a.jump(e.Page, e.X, e.Y)
		a.l.pan = pan
		a.l.clamp()
	}
	a.closePanel()
}

// backOut closes the panel with Escape: the marks list goes back to where
// it was opened.
func (a *App) backOut() {
	if a.panel.kind == bookmarkPanel {
		a.restore(a.panel.from)
	}
	a.panel = panel{}
}

// panelPointer handles the pointer while a panel is open: a click on an
// entry opens it, or in the marks list shows it; a click above the marks
// list closes it there. The wheel moves the cursor.
func (a *App) panelPointer(e display.Event) {
	u := a.ui()
	first, _, top := a.geometry(a.l.height)
	lead := (u.step - u.line) / 2 // a row's room above its text
	switch e.Kind {
	case display.Press:
		if e.Key != display.LeftButton || e.Y >= float64(a.l.height) {
			return
		}
		if e.Y < float64(top) {
			a.closePanel()
			return
		}
		i := a.panel.top + int(math.Floor((e.Y-float64(first-lead))/float64(u.step)))
		if e.Y < float64(first-lead) || i >= len(a.rows()) {
			return
		}
		if a.panel.kind == outlinePanel {
			a.panel.at = i
			a.openEntry()
		} else if i != a.panel.at {
			a.panel.at = i
			a.goMark(a.listed()[i], false)
		}
	case display.Scroll:
		steps := int(math.Round(e.X / float64(u.step)))
		if steps == 0 {
			steps = int(math.Copysign(1, e.X))
		}
		if steps > 0 {
			a.panelAction("scroll_down", steps, false)
		} else {
			a.panelAction("scroll_up", -steps, false)
		}
	}
}

// paintPanel draws the open panel over the body: a header, then the entries,
// the cursor's on the selection color.
func (a *App) paintPanel(c canvas, u ui) {
	p := &a.panel
	rows := a.rows()
	first, fit, top := a.geometry(c.h)
	p.at = max(0, min(p.at, len(rows)-1))
	p.top = max(0, min(p.top, p.at), p.at-fit+1)
	bar, text := 0xff000000|a.cfg.Bar, 0xff000000|a.cfg.Text
	c.rect(0, top, c.w, c.h-top, bar)
	margin, gap, lead := 2*u.pad, u.f.Width("  "), (u.step-u.line)/2
	title := "OUTLINE"
	switch {
	case p.kind == bookmarkPanel && len(rows) == 0:
		title = "MARKS    none yet: m marks the line under the pointer, M names one"
	case p.kind == bookmarkPanel:
		title = fmt.Sprintf("MARKS %d    Return keeps, Esc goes back, e renames, Delete removes", len(rows))
	case !a.outlined:
		title += "    reading..."
	case len(rows) == 0:
		title += "    this PDF has none"
	}
	c.text(u, clip(u, title, c.w-2*margin), margin, first-u.step, text)
	// The quickfix list's columns: sign, page, line.
	pageX, lineX := margin+u.f.Width("W")+gap, 0
	for _, r := range rows {
		lineX = max(lineX, u.f.Width(r.page))
	}
	lineX += pageX + gap
	for i := p.top; i < min(len(rows), p.top+fit); i++ {
		r := rows[i]
		y := first + (i-p.top)*u.step
		color := text
		if i == p.at {
			c.rect(0, y-lead, c.w, u.step, 0xff000000|a.cfg.Selection)
			color = bar
		}
		if p.kind == bookmarkPanel {
			c.text(u, r.sign, margin, y, color)
			c.text(u, r.page, pageX, y, color)
			c.text(u, clip(u, r.text, c.w-margin-lineX), lineX, y, color)
			continue
		}
		indent, page := min(r.level, 8)*gap, u.f.Width(r.page)
		c.text(u, clip(u, r.text, c.w-2*margin-indent-page-gap), margin+indent, y, color)
		c.text(u, r.page, c.w-margin-page, y, color)
	}
}
