package reader

import (
	"math"
	"net/url"
	"os/exec"
	"syscall"
	"time"
	"unicode"

	"okur/internal/display"
	"okur/internal/pdf"
)

// jump goes to a place and keeps the way back. It leaves a.smart alone: a
// search's hit may come while a later reference waits.
func (a *App) jump(page int, x, y float32) {
	a.history = append(a.history, a.l.place(a.zoom))
	a.future = nil
	a.l.anchor(page, pdf.Point{X: x, Y: y}, float64(a.l.width)/2, 0)
	a.preview = nil
}
func (a *App) selectionTo(x, y float64) {
	page := a.l.pageAt(y)
	p := a.l.point(page, x, y)
	a.selection = nil
	if a.area {
		p = a.l.point(a.startPage, x, y)
		x0, x1 := min(a.start.X, p.X), max(a.start.X, p.X)
		y0, y1 := min(a.start.Y, p.Y), max(a.start.Y, p.Y)
		q := pdf.Quad{UL: pdf.Point{X: x0, Y: y0}, UR: pdf.Point{X: x1, Y: y0}, LL: pdf.Point{X: x0, Y: y1}, LR: pdf.Point{X: x1, Y: y1}}
		m := Mark{Page: a.startPage, Quads: []pdf.Quad{q}}
		if t, ok := a.text(a.startPage); ok {
			m.Text = boxText(t.Glyphs, x0, y0, x1, y1)
		}
		a.selection = []Mark{m}
		return
	}
	lo, hi := a.startPage, page
	first, last := a.start, p
	if lo > hi {
		lo, hi = hi, lo
		first, last = last, first
	}
	for i := lo; i <= hi; i++ {
		t, ok := a.text(i)
		if !ok {
			continue
		}
		start, end := 0, len(t.Glyphs)-1
		if i == lo {
			start = nearest(t.Glyphs, first)
		}
		if i == hi {
			end = nearest(t.Glyphs, last)
		}
		m := selectText(t.Glyphs, start, end, i)
		if len(m.Quads) > 0 {
			a.selection = append(a.selection, m)
		}
	}
}
func (a *App) linkAt(page int, p pdf.Point) *pdf.Link {
	t, _ := a.text(page)
	for _, l := range t.Links {
		if p.X >= l.X0 && p.X <= l.X1 && p.Y >= l.Y0 && p.Y <= l.Y1 {
			return &l
		}
	}
	return nil
}

// follow opens a link out of the document in the browser. Only web links
// open: a PDF can name any scheme, and the handlers of the others (file:,
// smb:, an app's own) can do more than show a page.
func (a *App) follow(uri string) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		a.msg = "Not opened: " + uri
		return
	}
	if err := a.open(uri); err != nil {
		a.msg = err.Error()
		return
	}
	a.msg = "Opened " + uri
}

// browse opens uri with xdg-open, in its own session so it outlives okur.
// No shell reads the URI.
func browse(uri string) error {
	cmd := exec.Command("xdg-open", uri)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// inPreview reports whether the pointer is on the preview, or below it.
func (a *App) inPreview() bool {
	return a.preview != nil && a.my >= float64(a.l.height)/2
}

// pointAt finds the link under the pointer and shapes the cursor: a hand on
// a link, a cross while selecting a box.
func (a *App) pointAt() {
	a.hover = nil
	if !a.dragging && !a.inPreview() && a.panel.kind == noPanel && a.my < float64(a.l.height) {
		page := a.l.pageAt(a.my)
		a.hover = a.linkAt(page, a.l.point(page, a.mx, a.my))
	}
	shape := display.Arrow
	switch {
	case a.dragging && a.moved && a.area:
		shape = display.Cross
	case a.hover != nil:
		shape = display.Hand
	}
	if a.win != nil {
		a.win.Cursor(shape)
	}
}

// unselect forgets the selection and the selected highlight.
func (a *App) unselect() {
	a.msg = ""
	a.selectedID = ""
	a.editingNote = false
	a.selection = nil
}

// pointed is what a frame shows that depends on where the pointer is: the
// status line, which may name a link's address, and the highlight whose note
// is open.
func (a *App) pointed() (string, *Mark) {
	m, note := a.shownNote()
	if note == "" {
		m = nil
	}
	return a.status(), m
}

// handle takes an event. All but the pointer's moves have a frame drawn; a
// move does only if it changes what is shown.
func (a *App) handle(e display.Event) {
	if !a.ready {
		a.dirty = true
		return
	}
	if e.Kind == display.Motion || e.Kind == display.Leave {
		status, note := a.pointed()
		defer func() {
			a.pointAt()
			if s, n := a.pointed(); s != status || n != note {
				a.dirty = true
			}
		}()
	} else {
		a.dirty = true
		defer a.pointAt()
	}
	switch e.Kind {
	case display.Motion, display.Press:
		a.pointerIn = true
	case display.Leave:
		a.pointerIn = false
		return
	}
	if a.panel.kind != noPanel && e.Kind != display.Key {
		a.mx, a.my, a.dragging = e.X, e.Y, false
		a.panelPointer(e)
		return
	}
	if e.Kind == display.Press {
		a.prefix = ""
		a.digits = ""
	}
	switch e.Kind {
	case display.Motion:
		a.mx, a.my = e.X, e.Y
		if a.dragging && math.Hypot(e.X-a.downX, e.Y-a.downY) > 3 {
			if a.right && !a.moved {
				a.unselect()
			}
			a.moved = true
			a.selectionTo(e.X, e.Y)
			a.dirty = true
		}
	case display.Press:
		a.mx, a.my = e.X, e.Y
		if a.preview != nil {
			a.preview = nil
			return
		}
		if e.Y >= float64(a.l.height) {
			return
		}
		page := a.l.pageAt(e.Y)
		p := a.l.point(page, e.X, e.Y)
		if e.Key == display.MiddleButton {
			a.saveMark()
			return
		}
		if e.Key != display.LeftButton && e.Key != display.RightButton {
			return
		}
		a.dragging = true
		a.moved = false
		a.downX, a.downY = e.X, e.Y
		a.startPage, a.start = page, p
		// A right drag selects a box, as old zathura did, and so does a drag
		// with Ctrl or Shift. A right click without a drag keeps the
		// selection: see the release.
		a.right = e.Key == display.RightButton
		a.area = a.right || e.Mods&3 != 0
		if a.right {
			return
		}
		a.unselect()
		if time.Since(a.lastClick) < 400*time.Millisecond && math.Hypot(e.X-a.lastX, e.Y-a.lastY) < 5 {
			t, _ := a.text(page)
			i := nearest(t.Glyphs, p)
			if i >= 0 {
				j := i
				for i > 0 && t.Glyphs[i-1].Line == t.Glyphs[j].Line && !unicode.IsSpace(rune(t.Glyphs[i-1].Code)) {
					i--
				}
				for j+1 < len(t.Glyphs) && t.Glyphs[j+1].Line == t.Glyphs[i].Line && !unicode.IsSpace(rune(t.Glyphs[j+1].Code)) {
					j++
				}
				a.selection = []Mark{selectText(t.Glyphs, i, j, page)}
				a.moved = true
			}
		}
		a.lastClick = time.Now()
		a.lastX, a.lastY = e.X, e.Y
	case display.Release:
		if !a.dragging || e.Key != display.LeftButton && e.Key != display.RightButton || (e.Key == display.RightButton) != a.right {
			return
		}
		a.dragging = false
		switch l := a.linkAt(a.startPage, a.start); {
		case a.moved:
			// What is selected is offered for a middle click elsewhere.
			if text := a.selectedText(); text != "" && a.win != nil {
				a.win.Select(text)
			}
		case a.right && l != nil && l.Page >= 0:
			a.smart = nil
			a.preview, a.previewAbove, a.previewBy = l, false, 0 // where the link goes, in the lower half
		case a.right && l != nil:
			a.msg = l.URI
		case a.right && len(a.selection) > 0:
			a.saveMark()
		case a.right:
			a.smartFollow(a.startPage, a.start, true)
		case a.markAt(a.startPage, a.start) != nil:
			m := a.markAt(a.startPage, a.start)
			a.selectedID = m.ID
			a.note = m.Note
			a.msg = "e note  c color  dh delete"
		case l != nil && l.Page >= 0:
			a.smart = nil
			a.jump(int(l.Page), l.X, l.Y)
		case l != nil:
			a.follow(l.URI)
		default:
			a.smartFollow(a.startPage, a.start, false)
		}
	case display.Scroll:
		if e.Mods&1 != 0 {
			factor := 1.12
			if e.X > 0 {
				factor = 1 / factor
			}
			a.setView(a.l.scale/a.l.dpi*factor, a.rotation, a.mx, a.my)
		} else if a.inPreview() {
			if e.Key != 1 && e.Mods&2 == 0 {
				a.previewBy += e.X * 3 / a.l.scale
			}
		} else {
			if e.Key == 1 || e.Mods&2 != 0 {
				a.l.pan += e.X * 3
			} else {
				a.l.scroll += e.X * 3
			}
			a.l.clamp()
			if a.dragging {
				a.selectionTo(a.mx, a.my)
			}
		}
	case display.Key:
		a.reload()
		a.key(e)
	}
}
func (a *App) setView(zoom float64, rotation int, x, y float64) {
	i := a.l.pageAt(y)
	p := a.l.point(i, x, y)
	if zoom > 0 {
		zoom = max(.05, min(16, zoom))
	}
	a.zoom, a.rotation = zoom, rotation
	a.l.fit = i
	a.l.rebuild(a.l.width, a.l.height, a.l.dpi, zoom, rotation)
	a.l.anchor(i, p, x, y)
}

// closeTop closes the top thing only, for Escape: a count or a key sequence
// begun, the line typed, the list, the reference waited for, the preview,
// what is selected with the message, and last the search. The search's
// current hit is a selection too, but goes with the search.
func (a *App) closeTop() {
	hit := len(a.selection) > 0 && &a.selection[0] == a.hit
	switch {
	case a.prefix != "" || a.digits != "":
		a.prefix, a.digits = "", ""
	case a.editing:
		a.editing = false
	case a.editingNote:
		a.editingNote = false
		if parts := a.record.parts(a.selectedID); len(parts) > 0 {
			a.note = parts[0].Note // not what was typed
		}
	case a.panel.kind != noPanel:
		a.backOut()
		a.msg = ""
	case a.smart != nil:
		a.smart = nil
	case a.preview != nil:
		a.preview = nil
	case a.selectedID != "" || a.msg != "" || len(a.selection) > 0 && !hit:
		kept := a.selection
		a.unselect()
		if hit {
			a.selection = kept
		}
	default:
		a.found = finder{}
		a.selection = nil
	}
}
func (a *App) key(e display.Event) {
	if a.panel.kind == tabsPanel {
		a.tabsKey(e)
		return
	}
	k := e.Key
	if k == escape {
		a.closeTop()
		return
	}
	if a.editing || a.editingNote {
		if e.Mods&^3 != 0 {
			return
		}
		field := &a.query
		if a.editingNote {
			field = &a.note
		}
		switch k {
		case 0xff0d:
			if a.editingNote {
				a.editingNote = false
				a.changeMark('e')
			} else {
				a.editing = false
				dir := 1
				if a.reverseQuery {
					dir = -1
				}
				a.find(dir)
			}
		default:
			if pasteKey(e) {
				a.paste = true
				return
			}
			*field, a.at = edit(*field, a.at, e, 1024)
		}
		return
	}
	a.normalKey(e)
}
