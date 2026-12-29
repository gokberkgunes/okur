package reader

import (
	"math"
	"okur/internal/pdf"
	"sort"
)

// layout places the pages one under the next, in pixels. dpi is pixels per
// window unit: 1.5 on a display scaled by 150%.
type layout struct {
	sizes                   []pdf.Size
	tops                    []float64
	scale, pan, scroll, dpi float64
	rotation, width, height int
	fit                     int // the page fitPage fits
}

// fitPage is the zoom that fits a page whole in the window, whatever its
// size, as zoom 0 fits the width.
const fitPage = -1

func (l *layout) dimensions(page int) (float64, float64) {
	s := l.sizes[page]
	if l.rotation%2 != 0 {
		return float64(s.H), float64(s.W)
	}
	return float64(s.W), float64(s.H)
}
func (l *layout) rebuild(w, h int, dpi, zoom float64, rotation int) {
	l.width, l.height, l.dpi, l.rotation = w, h, dpi, rotation
	pw, _ := l.dimensions(0)
	l.scale = zoom * dpi
	room := max(1, float64(w)-math.Round(24*dpi))
	switch zoom {
	case 0:
		l.scale = room / pw
	case fitPage:
		pw, ph := l.dimensions(max(0, min(l.fit, len(l.sizes)-1)))
		l.scale = min(room/pw, float64(h)/ph)
	}
	l.scale = max(0.001, min(32, l.scale))
	if n := len(l.sizes) + 1; cap(l.tops) < n {
		l.tops = make([]float64, n)
	} else {
		l.tops = l.tops[:n]
	}
	l.tops[0] = 0
	for i := range l.sizes {
		_, h := l.dimensions(i)
		l.tops[i+1] = l.tops[i] + math.Ceil(h*l.scale) + math.Round(12*dpi)
	}
}

// pane is the layout for a pane of another height in the same window, to be
// placed on its own. It shares l's offsets: use it before l is rebuilt, which
// writes over them, and never rebuild it.
func (l layout) pane(height int) layout {
	l.height, l.pan, l.scroll = height, 0, 0
	return l
}
func (l *layout) origin(page int) (float64, float64) {
	w, _ := l.dimensions(page)
	return math.Round((float64(l.width)-w*l.scale)/2 - l.pan), math.Round(l.tops[page] - l.scroll)
}

// frame is a page's rectangle in view pixels.
func (l *layout) frame(page int) (x, y, w, h int) {
	fx, fy := l.origin(page)
	pw, ph := l.dimensions(page)
	return int(fx), int(fy), int(math.Ceil(pw * l.scale)), int(math.Ceil(ph * l.scale))
}
func (l *layout) pageAt(y float64) int {
	return min(len(l.sizes)-1, sort.Search(len(l.sizes), func(i int) bool { return l.tops[i+1] > l.scroll+y }))
}
func (l *layout) rotated(page int, p pdf.Point) (float64, float64) {
	s := l.sizes[page]
	switch l.rotation {
	case 1:
		return float64(s.H - p.Y), float64(p.X)
	case 2:
		return float64(s.W - p.X), float64(s.H - p.Y)
	case 3:
		return float64(p.Y), float64(s.W - p.X)
	}
	return float64(p.X), float64(p.Y)
}
func (l *layout) point(page int, x, y float64) pdf.Point {
	ox, oy := l.origin(page)
	u, v := float32((x-ox)/l.scale), float32((y-oy)/l.scale)
	s := l.sizes[page]
	switch l.rotation {
	case 1:
		return pdf.Point{X: v, Y: s.H - u}
	case 2:
		return pdf.Point{X: s.W - u, Y: s.H - v}
	case 3:
		return pdf.Point{X: s.W - v, Y: u}
	}
	return pdf.Point{X: u, Y: v}
}
func (l *layout) clamp() {
	l.scroll = max(0, min(l.scroll, l.tops[len(l.sizes)]-float64(l.height)))
	w, _ := l.dimensions(l.pageAt(float64(l.height) / 2))
	bound := max(0, (w*l.scale-float64(l.width))/2)
	l.pan = max(-bound, min(bound, l.pan))
}
func (l *layout) anchor(page int, p pdf.Point, x, y float64) {
	u, v := l.rotated(page, p)
	w, _ := l.dimensions(page)
	l.pan = (float64(l.width)-w*l.scale)/2 + u*l.scale - x
	l.scroll = l.tops[page] + v*l.scale - y
	l.clamp()
}
func (l *layout) place(zoom float64) Place {
	i := l.pageAt(0)
	p := l.point(i, float64(l.width)/2, 0)
	return Place{i, float64(p.X), float64(p.Y), zoom, l.rotation}
}
