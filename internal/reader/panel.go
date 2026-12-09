package reader

import (
	"fmt"
	"math"

	"okur/internal/display"
)

// The panel takes the whole window, as zathura's index does: the outline, or
// the bookmarks. Keys move through it as they move through pages: j and k an
// entry, d and u a screen, gg and G to the ends. Return opens the entry; the
// panel's own key, or Escape, closes it. A click opens an entry, the wheel
// scrolls.

const (
	noPanel = iota
	outlinePanel
	bookmarkPanel
)

type panel struct {
	kind    int
	at, top int // the entry the cursor is on; the first entry shown
}

// row is a panel entry as shown: a key column, the text indented by level,
// and the page on the right.
type row struct {
	key, text string
	level     int
	page      string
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
	}
	return rows
}

// openPanel shows kind, with the cursor on the outline entry of the section
// in view. The panel's key closes it again.
func (a *App) openPanel(kind int) {
	if a.panel.kind == kind {
		a.panel = panel{}
		return
	}
	a.panel = panel{kind: kind}
	if kind == outlinePanel {
		a.panel.at = max(0, a.sectionAt(a.l.place(a.zoom)))
	}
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

// panelFirst is where the panel's entries start, under its header.
func panelFirst(u ui) int { return 2*u.pad + u.step }

// panelRows is how many entries fit in a body h pixels high.
func panelRows(h int, u ui) int { return max(1, (h-panelFirst(u)-u.pad)/u.step) }

// panelAction does a key's action in the open panel.
func (a *App) panelAction(action string, count int, numbered bool) {
	p := &a.panel
	n := len(a.rows())
	rows := panelRows(a.l.height, a.ui())
	switch action {
	case "scroll_down", "next_page":
		p.at += max(1, count)
	case "scroll_up", "previous_page":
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
	case "quit":
		a.quit = true
	}
	p.at = max(0, min(p.at, n-1))
}

// openEntry jumps to the entry under the cursor and closes the panel. An
// outline entry keeps the view's sideways place.
func (a *App) openEntry() {
	switch a.panel.kind {
	case outlinePanel:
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
	a.panel = panel{}
}

// panelPointer handles the pointer while the panel is open: a click opens an
// entry, the wheel moves through them.
func (a *App) panelPointer(e display.Event) {
	u := a.ui()
	first, lead := panelFirst(u), (u.step-u.line)/2 // lead: a row's room above its text
	switch e.Kind {
	case display.Press:
		if e.Key != display.LeftButton || e.Y >= float64(a.l.height) {
			return
		}
		i := a.panel.top + int(math.Floor((e.Y-float64(first-lead))/float64(u.step)))
		if e.Y >= float64(first-lead) && i < len(a.rows()) {
			a.panel.at = i
			a.openEntry()
		}
	case display.Scroll:
		steps := int(math.Round(e.X / float64(u.step)))
		if steps == 0 {
			steps = int(math.Copysign(1, e.X))
		}
		a.panel.at = max(0, min(a.panel.at+steps, len(a.rows())-1))
	}
}

// paintPanel draws the open panel over the body: a header, then the entries,
// the cursor's on the selection color.
func (a *App) paintPanel(c canvas, u ui) {
	p := &a.panel
	rows := a.rows()
	fit := panelRows(c.h, u)
	p.at = max(0, min(p.at, len(rows)-1))
	p.top = max(0, min(p.top, p.at), p.at-fit+1)
	bar, text := 0xff000000|a.cfg.Bar, 0xff000000|a.cfg.Text
	c.rect(0, 0, c.w, c.h, bar)
	margin, gap, lead, first := 2*u.pad, u.f.Width("  "), (u.step-u.line)/2, panelFirst(u)
	title := "OUTLINE"
	switch {
	case p.kind == outlinePanel && !a.outlined:
		title += "    reading..."
	case p.kind == outlinePanel && len(rows) == 0:
		title += "    this PDF has none"
	}
	c.text(u, clip(u, title, c.w-2*margin), margin, first-u.step, text)
	for i := p.top; i < min(len(rows), p.top+fit); i++ {
		r := rows[i]
		y := first + (i-p.top)*u.step
		color := text
		if i == p.at {
			c.rect(0, y-lead, c.w, u.step, 0xff000000|a.cfg.Selection)
			color = bar
		}
		x := margin
		if r.key != "" {
			x = c.text(u, r.key, x, y, color) + gap
		}
		indent, page := min(r.level, 8)*gap, u.f.Width(r.page)
		c.text(u, clip(u, r.text, c.w-margin-x-indent-page-gap), x+indent, y, color)
		c.text(u, r.page, c.w-margin-page, y, color)
	}
}
