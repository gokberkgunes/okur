package reader

import (
	"math"

	"time"
	"unicode"

	"okur/internal/display"
	"okur/internal/pdf"
)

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
		a.selection = []Mark{{Page: a.startPage, Quads: []pdf.Quad{q}}}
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
func (a *App) handle(e display.Event) {
	a.dirty = true
	if !a.ready {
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
			a.moved = true
			a.selectionTo(e.X, e.Y)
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
		if e.Key == display.RightButton {
			a.preview = a.linkAt(page, p)
			if a.preview == nil && len(a.selection) > 0 {
				a.saveMark()
			}
			return
		}
		if e.Key != display.LeftButton {
			return
		}
		a.msg = ""
		a.selectedID = ""
		a.editingNote = false
		a.selection = nil
		a.dragging = true
		a.moved = false
		a.downX, a.downY = e.X, e.Y
		a.startPage, a.start = page, p
		a.area = e.Mods&2 != 0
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
		if e.Key == display.LeftButton && a.dragging {
			a.dragging = false
			if !a.moved {
				if m := a.markAt(a.startPage, a.start); m != nil {
					a.selectedID = m.ID
					a.note = m.Note
					a.msg = "e note  c color  dh delete"
					if m.Note != "" {
						a.msg += "   " + m.Note
					}
				} else if l := a.linkAt(a.startPage, a.start); l != nil {
					a.jump(int(l.Page), l.X, l.Y)
				}
			}
		}
	case display.Scroll:
		if e.Mods&1 != 0 {
			factor := 1.12
			if e.X > 0 {
				factor = 1 / factor
			}
			a.setView(a.l.scale/float64(a.l.dpi)*factor, a.rotation, a.mx, a.my)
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
	if zoom != 0 {
		zoom = max(.05, min(16, zoom))
	}
	a.zoom, a.rotation = zoom, rotation
	a.l.rebuild(a.l.width, a.l.height, a.l.dpi, zoom, rotation)
	a.l.anchor(i, p, x, y)
}
func (a *App) key(e display.Event) {
	k := e.Key
	if k == 0xff1b {
		a.selectedID = ""
		a.prefix = ""
		a.editingNote = false
		a.editing = false
		a.found = finder{}
		a.preview = nil
		a.selection = nil
		a.msg = ""
		a.digits = ""
		return
	}
	if a.editing || a.editingNote {
		if e.Mods&^2 != 0 {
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
		case 0xff08:
			r := []rune(*field)
			if len(r) > 0 {
				*field = string(r[:len(r)-1])
			}
		default:
			r := rune(k)
			if k>>24 == 1 {
				r = rune(k & 0xffffff)
			}
			if (k < 256 || k>>24 == 1) && unicode.IsPrint(r) && len(*field) < 1024 {
				*field += string(r)
			}
		}
		return
	}
	a.normalKey(e)
}
