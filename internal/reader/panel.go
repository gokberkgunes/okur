package reader

import (
	"fmt"
	"math"

	"okur/internal/display"
)

// Two lists, each in a box in the middle of the window: the outline, as
// zathura's index, and the marks, as neovim's quickfix list, which ' and b
// both open. In the marks list the page shows the mark under the cursor as
// the cursor moves; the box takes at most half the window, so the mark's
// line, a quarter down, shows above it. Keys move through either list as
// they move through pages: j and k an entry, d and u a screen, gg and G to
// the ends. Return or l opens the outline's entry, or jumps to the mark; d
// or Delete removes a mark. Escape or q closes the outline, and takes the
// marks list back to where it was opened; '' there goes back, as in lf. A
// click opens an entry, a click outside the box closes it, the wheel moves.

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
			page := fmt.Sprint("p.", b.Page+1)
			if !a.placed(b) {
				page = "p.?"
			}
			rows = append(rows, row{sign: b.Key, text: a.label(b), page: page})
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

// listBox is where the open panel's box lies in a body w × h: its
// rectangle, its padding, where its entries start, how many fit, and the
// marks list's columns, the page's and the line's.
type listBox struct {
	x, y, w, h, pad, first, fit int
	pageX, lineX                int
}

func (a *App) listBox(cw, ch int, u ui, rows []row, title string) listBox {
	pad, gap, zero := 2*u.pad, u.f.Width("  "), u.f.Width("0")
	b := listBox{pad: pad}
	// The marks' columns: the letter, the page, the line.
	content := 0
	for _, r := range rows {
		b.pageX, b.lineX = max(b.pageX, u.f.Width(r.sign)), max(b.lineX, u.f.Width(r.page))
	}
	b.pageX += gap
	b.lineX += b.pageX + gap
	for _, r := range rows {
		if a.panel.kind == bookmarkPanel {
			content = max(content, b.lineX+u.f.Width(r.text))
		} else {
			content = max(content, min(r.level, 8)*gap+u.f.Width(r.text)+2*gap+u.f.Width(r.page))
		}
	}
	most := max(1, min(cw-4*u.pad, 100*zero))
	b.w = min(most, max(content, u.f.Width(title), 40*zero)+2*pad)
	room := ch - 4*u.pad // the box leaves a margin
	if a.panel.kind == bookmarkPanel {
		room = ch / 2
	}
	b.fit = max(1, (room-2*pad+u.step-u.line)/u.step-1)
	shown := min(len(rows), b.fit)
	b.h = (1+shown)*u.step - (u.step - u.line) + 2*pad
	b.x, b.y = max(0, (cw-b.w)/2), max(0, (ch-b.h)/2)
	b.first = b.y + pad + u.step
	return b
}

// box is the open panel's box in the window's body.
func (a *App) box() listBox {
	return a.listBox(a.l.width, a.l.height, a.ui(), a.rows(), a.panelTitle())
}

// panelTitle heads the open panel's box.
func (a *App) panelTitle() string {
	n := len(a.rows())
	switch {
	case a.panel.kind == bookmarkPanel && n == 0:
		return "MARKS    none yet: m marks the line under the pointer"
	case a.panel.kind == bookmarkPanel:
		return fmt.Sprint("MARKS ", n)
	case !a.outlined:
		return "OUTLINE    reading..."
	case n == 0:
		return "OUTLINE    this PDF has none"
	}
	return "OUTLINE"
}

// panelAction does a key's action in the open panel.
func (a *App) panelAction(action string, count int, numbered bool) {
	p := &a.panel
	n := len(a.rows())
	fit := a.box().fit
	was := p.at
	switch action {
	case "scroll_down", "next_page", "next_mark":
		p.at += max(1, count)
	case "scroll_up", "previous_page", "previous_mark":
		p.at -= max(1, count)
	case "screen_down", "half_down":
		p.at += fit
	case "screen_up", "half_up":
		p.at -= fit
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
	case "mark_load":
		if p.kind == bookmarkPanel { // '' goes back, as in lf
			a.backOut()
			a.visit(&a.history, &a.future)
		} else {
			a.openPanel(bookmarkPanel)
		}
		return
	case "delete_highlight":
		if p.kind == bookmarkPanel {
			a.removeBookmark()
		}
	case "quit":
		a.backOut()
		return
	}
	p.at = max(0, min(p.at, len(a.rows())-1)) // the list may have changed
	if bs := a.listed(); p.kind == bookmarkPanel && p.at != was && p.at < len(bs) {
		a.goMark(bs[p.at], false)
	}
}

// openEntry jumps to the outline entry under the cursor, keeping the view's
// sideways place, or to the mark, and closes the panel.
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
	case bookmarkPanel:
		if bs := a.listed(); a.panel.at < len(bs) && !a.goMark(bs[a.panel.at], false) {
			return // the list stays, to remove the mark
		}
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
// entry opens it, or in the marks list shows it; a click outside the box
// closes it where the page is. The wheel moves the cursor.
func (a *App) panelPointer(e display.Event) {
	u := a.ui()
	b := a.box()
	lead := (u.step - u.line) / 2 // a row's room above its text
	switch e.Kind {
	case display.Press:
		if e.Key != display.LeftButton || e.Y >= float64(a.l.height) {
			return
		}
		if e.X < float64(b.x) || e.X >= float64(b.x+b.w) || e.Y < float64(b.y) || e.Y >= float64(b.y+b.h) {
			a.closePanel()
			return
		}
		i := a.panel.top + int(math.Floor((e.Y-float64(b.first-lead))/float64(u.step)))
		if e.Y < float64(b.first-lead) || i >= len(a.rows()) {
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

// paintPanel draws the open panel's box: a header, then the entries, the
// cursor's on the selection color. A mark's letter is in mark_color.
func (a *App) paintPanel(c canvas, u ui) {
	p := &a.panel
	rows, title := a.rows(), a.panelTitle()
	b := a.listBox(c.w, c.h, u, rows, title)
	p.at = max(0, min(p.at, len(rows)-1))
	p.top = max(0, min(p.top, p.at), p.at-b.fit+1)
	bar, text, mark := 0xff000000|a.cfg.Bar, 0xff000000|a.cfg.Text, 0xff000000|a.cfg.MarkColor
	c.rect(b.x, b.y, b.w, b.h, bar)
	x, right, gap, lead := b.x+b.pad, b.x+b.w-b.pad, u.f.Width("  "), (u.step-u.line)/2
	c.text(u, clip(u, title, right-x), x, b.first-u.step, text)
	for i := p.top; i < min(len(rows), p.top+b.fit); i++ {
		r := rows[i]
		y := b.first + (i-p.top)*u.step
		color, sign := text, mark
		if i == p.at {
			c.rect(b.x, y-lead, b.w, u.step, 0xff000000|a.cfg.Selection)
			color, sign = bar, bar
		}
		if p.kind == bookmarkPanel {
			c.text(u, r.sign, x, y, sign)
			c.text(u, r.page, x+b.pageX, y, color)
			c.text(u, clip(u, r.text, right-x-b.lineX), x+b.lineX, y, color)
			continue
		}
		indent, page := min(r.level, 8)*gap, u.f.Width(r.page)
		c.text(u, clip(u, r.text, right-x-indent-page-gap), x+indent, y, color)
		c.text(u, r.page, right-page, y, color)
	}
}
