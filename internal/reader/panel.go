package reader

import (
	"fmt"
	"math"
	"path/filepath"

	"okur/internal/display"
	"okur/internal/font"
)

// Four lists, each in a box in the middle of the window: the outline, as
// zathura's index; the marks, as neovim's quickfix list, which ' and b both
// open; the highlights, gh as in sioyek; and the tabs, T, where a digit
// shows its tab at once. In the marks and highlights
// lists the page shows the entry under the cursor as the cursor moves; the
// box takes at most half the window, so the entry's line, a quarter down,
// shows above it. Keys move through any list as they move through pages: j
// and k an entry, d and u a screen, gg and G to the ends. Return or l opens
// the outline's entry, or jumps to the mark or highlight; d or Delete
// removes one. Escape or q closes the outline, and takes the other lists
// back to where they were opened; '' in the marks list goes back, as in lf.
// A click opens an entry, a click outside the box closes it, the wheel
// moves.

const (
	noPanel = iota
	outlinePanel
	bookmarkPanel
	highlightPanel
	tabsPanel
)

type panel struct {
	kind    int
	at, top int   // the entry the cursor is on; the first entry shown
	from    Place // where the list was opened
	widths  widths
	query   string // typed into the tabs list, to find a tab

	highlights []highlight // App.highlights's, nil until asked for
}

// widths are the open panel's widest entries, measured once for so many
// entries in a font, with or without the outline the marks are named from:
// a long outline is not measured at every key. A save measures them again.
type widths struct {
	n, line             int
	f                   *font.Font
	outlined            bool
	content, sign, page int
}

// row is a panel entry as shown: a sign column, in color if set, the text
// indented by level, and the page.
type row struct {
	sign, text string
	color      uint32
	level      int
	page       string
	marks      []int // byte offsets in text of letters found, marked
}

// follows reports whether the open panel is a list whose page follows its
// cursor: the marks or the highlights.
func (a *App) follows() bool {
	return a.panel.kind == bookmarkPanel || a.panel.kind == highlightPanel
}

var outlineTask = task{outline: true}

// entries counts the open panel's entries.
func (a *App) entries() int {
	switch a.panel.kind {
	case outlinePanel:
		return len(a.outline)
	case bookmarkPanel:
		return len(a.record.Bookmarks)
	case highlightPanel:
		return len(a.highlights())
	case tabsPanel:
		return len(a.tabsFound())
	}
	return 0
}

// rows lists the open panel's entries from one up to another.
func (a *App) rows(from, to int) []row {
	n := a.entries()
	from = max(0, min(from, n))
	to = max(from, min(to, n))
	var rows []row
	switch a.panel.kind {
	case outlinePanel:
		for _, e := range a.outline[from:to] {
			page := ""
			if e.Page >= 0 {
				page = fmt.Sprint(e.Page + 1)
			}
			rows = append(rows, row{text: e.Title, level: e.Level, page: page})
		}
	case bookmarkPanel:
		for _, b := range a.listed()[from:to] {
			page := fmt.Sprint("p.", b.Page+1)
			if !a.placed(b) {
				page = "p.?"
			}
			rows = append(rows, row{sign: b.Key, text: a.label(b), page: page})
		}
	case highlightPanel:
		for _, h := range a.highlights()[from:to] {
			page := fmt.Sprint("p.", h.Page+1)
			if h.Moved {
				page = "p.?"
			}
			text := h.text
			if h.Note != "" {
				text += "  — " + h.Note
			}
			rows = append(rows, row{sign: "■", color: 0xff000000 | a.highlightColor(h.Mark), text: text, page: page})
		}
	case tabsPanel:
		for _, f := range a.tabsFound()[from:to] {
			rows = append(rows, a.tabRow(f))
		}
	}
	return rows
}

// tabRow is a tab as the tabs list shows it.
func (a *App) tabRow(f found) row {
	t := a.tabList[f.tab]
	number := fmt.Sprintf("%d  ", f.tab+1)
	r := row{text: number + f.name, page: fmt.Sprintf("%d/%d", t.page, t.pages)}
	for _, m := range f.marks {
		r.marks = append(r.marks, len(number)+m)
	}
	return r
}

// allRows lists all the open panel's entries: every tab, also while typing
// finds fewer.
func (a *App) allRows() []row {
	if a.panel.kind != tabsPanel {
		return a.rows(0, a.entries())
	}
	var rows []row
	for i, t := range a.tabList {
		rows = append(rows, a.tabRow(found{tab: i, name: filepath.Base(t.path)}))
	}
	return rows
}

// openPanel shows kind: the outline with the cursor on the section in view,
// the marks with it on the mark nearest above. The panel's key closes it
// again. Another list open goes back first, so browsing it loses no place.
func (a *App) openPanel(kind int) {
	if a.panel.kind == kind {
		a.closePanel()
		return
	}
	a.backOut()
	a.panel = panel{kind: kind, from: a.l.place(a.zoom)}
	switch kind {
	case outlinePanel:
		a.panel.at = max(0, a.sectionAt(a.l.place(a.zoom)))
	case bookmarkPanel:
		a.panel.at = max(0, a.bookmarkAt())
	case highlightPanel:
		a.panel.at = max(0, a.highlightAt())
	case tabsPanel:
		a.panel.at = a.tabAt
	}
}

// closePanel closes the panel where it is. Leaving the marks list elsewhere
// than it was opened keeps the way back there.
func (a *App) closePanel() {
	if a.follows() && a.l.place(a.zoom) != a.panel.from {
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

func (a *App) listBox(cw, ch int, u ui, title string) listBox {
	pad, gap, zero := 2*u.pad, u.f.Width("  "), u.f.Width("0")
	b := listBox{pad: pad}
	n := a.entries()
	all := n
	if a.panel.kind == tabsPanel {
		// Measured whole, so the box keeps its width as typing finds fewer.
		all = len(a.tabList)
	}
	if m := &a.panel.widths; m.n != all || m.line != u.line || m.f != u.f || m.outlined != a.outlined {
		*m = widths{n: all, line: u.line, f: u.f, outlined: a.outlined}
		rows := a.allRows()
		for _, r := range rows {
			m.sign, m.page = max(m.sign, u.f.Width(r.sign)), max(m.page, u.f.Width(r.page))
		}
		for _, r := range rows {
			if a.follows() {
				m.content = max(m.content, u.f.Width(r.text))
			} else {
				m.content = max(m.content, min(r.level, 8)*gap+u.f.Width(r.text)+2*gap+u.f.Width(r.page))
			}
		}
	}
	// The marks' columns: the letter, the page, the line.
	m := a.panel.widths
	b.pageX = m.sign + gap
	b.lineX = b.pageX + m.page + gap
	content := m.content
	if a.follows() {
		content += b.lineX
	}
	most := max(1, min(cw-4*u.pad, 100*zero))
	b.w = min(most, max(content, u.f.Width(title), 40*zero)+2*pad)
	room := ch - 4*u.pad // the box leaves a margin
	if a.follows() {
		room = ch / 2
	}
	head := 1 // the title's row
	if title == "" {
		head = 0
	}
	b.fit = max(1, (room-2*pad+u.step-u.line)/u.step-head)
	shown := min(n, b.fit)
	b.h = (head+shown)*u.step - (u.step - u.line) + 2*pad
	b.x, b.y = max(0, (cw-b.w)/2), max(0, (ch-b.h)/2)
	b.first = b.y + pad + head*u.step
	return b
}

// box is the open panel's box in the window's body.
func (a *App) box() listBox {
	return a.listBox(a.l.width, a.l.height, a.ui(), a.panelTitle())
}

// panelTitle heads the open panel's box.
func (a *App) panelTitle() string {
	n := a.entries()
	switch {
	case a.panel.kind == bookmarkPanel && n == 0:
		return "MARKS    none yet: m marks the line under the pointer"
	case a.panel.kind == bookmarkPanel:
		return fmt.Sprint("MARKS ", n)
	case a.panel.kind == highlightPanel && n == 0:
		return "HIGHLIGHTS    none yet: select text and press H"
	case a.panel.kind == tabsPanel && a.panel.query != "":
		return withCursor(a.panel.query, len([]rune(a.panel.query)))
	case a.panel.kind == tabsPanel:
		return "" // the tabs list has a head only while something is typed
	case a.panel.kind == highlightPanel:
		gone := 0
		for _, h := range a.highlights() {
			gone += btoi(h.Moved)
		}
		if gone > 0 {
			return fmt.Sprintf("HIGHLIGHTS %d    %d not found in this version", n, gone)
		}
		return fmt.Sprint("HIGHLIGHTS ", n)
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
	n := a.entries()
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
	case "toggle_highlights":
		a.openPanel(highlightPanel)
		return
	case "toggle_tabs":
		a.openPanel(tabsPanel)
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
		switch p.kind {
		case bookmarkPanel:
			a.removeBookmark()
		case highlightPanel:
			if hs := a.highlights(); p.at < len(hs) {
				a.selectedID = hs[p.at].ID
				a.changeMark('d')
			}
		case tabsPanel:
			if fs := a.tabsFound(); p.at >= 0 && p.at < len(fs) {
				a.closing = fs[p.at].tab + 1 // the window closes it
			}
			return
		}
	case "quit":
		a.backOut()
		return
	}
	p.at = max(0, min(p.at, a.entries()-1)) // the list may have changed
	if p.at != was {
		a.show(p.at)
	}
}

// show shows entry i of the marks or highlights list, the cursor's.
func (a *App) show(i int) bool {
	switch a.panel.kind {
	case bookmarkPanel:
		if bs := a.listed(); i < len(bs) {
			return a.goMark(bs[i], false)
		}
	case highlightPanel:
		if hs := a.highlights(); i < len(hs) {
			return a.goHighlight(hs[i])
		}
	}
	return false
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
		a.smart = nil
		a.jump(e.Page, e.X, e.Y)
		a.l.pan = pan
		a.l.clamp()
	case tabsPanel:
		fs := a.tabsFound()
		if a.panel.at < 0 || a.panel.at >= len(fs) {
			return
		}
		a.tab = fs[a.panel.at].tab + 1 // the window shows it
	case bookmarkPanel, highlightPanel:
		if a.panel.at < a.entries() && !a.show(a.panel.at) {
			return // the list stays, to remove it
		}
		if a.panel.kind == highlightPanel {
			a.msg = "e note  c color  dh delete"
		}
	}
	a.closePanel()
}

// backOut closes the panel with Escape: the marks and highlights lists go
// back to where they were opened, and select nothing.
func (a *App) backOut() {
	if a.follows() {
		a.restore(a.panel.from)
	}
	if a.panel.kind == highlightPanel {
		a.selectedID = ""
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
		if e.Y < float64(b.first-lead) || i >= a.entries() {
			return
		}
		if a.panel.kind == outlinePanel || a.panel.kind == tabsPanel {
			a.panel.at = i
			a.openEntry()
		} else if i != a.panel.at {
			a.panel.at = i
			a.show(i)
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
	title := a.panelTitle()
	b := a.listBox(c.w, c.h, u, title)
	p.at = max(0, min(p.at, a.entries()-1))
	p.top = max(0, min(p.top, p.at), p.at-b.fit+1)
	bar, text, mark := 0xff000000|a.cfg.Bar, 0xff000000|a.cfg.Text, 0xff000000|a.cfg.MarkColor
	c.rect(b.x, b.y, b.w, b.h, bar)
	x, right, gap, lead := b.x+b.pad, b.x+b.w-b.pad, u.f.Width("  "), (u.step-u.line)/2
	if title != "" {
		c.text(u, clip(u, title, right-x), x, b.first-u.step, text)
	}
	for i, r := range a.rows(p.top, p.top+b.fit) {
		i += p.top
		y := b.first + (i-p.top)*u.step
		color, sign := text, mark
		if i == p.at {
			c.rect(b.x, y-lead, b.w, u.step, 0xff000000|a.cfg.Selection)
			color, sign = bar, bar
		}
		if r.color != 0 {
			sign = r.color // a highlight's own color, even under the cursor
		}
		if a.follows() {
			c.text(u, r.sign, x, y, sign)
			c.text(u, r.page, x+b.pageX, y, color)
			c.text(u, clip(u, r.text, right-x-b.lineX), x+b.lineX, y, color)
			continue
		}
		indent, page := min(r.level, 8)*gap, u.f.Width(r.page)
		c.marked(u, clip(u, r.text, right-x-indent-page-gap), x+indent, y, color, mark, r.marks)
		c.text(u, r.page, right-page, y, color)
	}
}
