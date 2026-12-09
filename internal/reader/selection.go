package reader

import (
	"math"
	"okur/internal/pdf"
	"strings"
)

func nearest(gs []pdf.Glyph, p pdf.Point) int {
	best := math.Inf(1)
	index := -1
	for i, g := range gs {
		q := g.Quad
		left := min(q.UL.X, q.LL.X, q.UR.X, q.LR.X)
		right := max(q.UL.X, q.LL.X, q.UR.X, q.LR.X)
		top := min(q.UL.Y, q.LL.Y, q.UR.Y, q.LR.Y)
		bottom := max(q.UL.Y, q.LL.Y, q.UR.Y, q.LR.Y)
		dx := float64(max(left-p.X, p.X-right, float32(0)))
		dy := float64(max(top-p.Y, p.Y-bottom, float32(0)))
		d := dx*dx + dy*dy
		if d < best {
			best = d
			index = i
			if d == 0 {
				break
			}
		}
	}
	return index
}
func selectText(gs []pdf.Glyph, a, b int, page int) Mark {
	m := Mark{Page: page}
	if a < 0 || b < 0 || a >= len(gs) || b >= len(gs) {
		return m
	}
	if a > b {
		a, b = b, a
	}
	var text strings.Builder
	for i := a; i <= b; i++ {
		g := gs[i]
		if i == a || g.Line != gs[i-1].Line {
			if i > a {
				text.WriteByte('\n')
			}
			m.Quads = append(m.Quads, g.Quad)
		} else {
			// Join neighbouring glyphs along the line's baseline, including RTL runs.
			q := &m.Quads[len(m.Quads)-1]
			dx, dy := q.UR.X-q.UL.X, q.UR.Y-q.UL.Y
			if (g.Quad.UL.X-q.UL.X)*dx+(g.Quad.UL.Y-q.UL.Y)*dy < 0 {
				q.UL, q.LL = g.Quad.UL, g.Quad.LL
			} else {
				q.UR, q.LR = g.Quad.UR, g.Quad.LR
			}
		}
		text.WriteRune(rune(g.Code))
	}
	m.Text = text.String()
	return m
}

// boxText is the text of the glyphs whose centres lie in the box, a line per
// text line, as old zathura copied a box.
func boxText(gs []pdf.Glyph, x0, y0, x1, y1 float32) string {
	var lines []string
	var line strings.Builder
	at := int32(-1)
	for _, g := range gs {
		q := g.Quad
		x, y := (q.UL.X+q.UR.X+q.LL.X+q.LR.X)/4, (q.UL.Y+q.UR.Y+q.LL.Y+q.LR.Y)/4
		if x < x0 || x > x1 || y < y0 || y > y1 {
			continue
		}
		if at >= 0 && g.Line != at {
			lines = append(lines, strings.TrimSpace(line.String()))
			line.Reset()
		}
		at = g.Line
		line.WriteRune(rune(g.Code))
	}
	if at >= 0 {
		lines = append(lines, strings.TrimSpace(line.String()))
	}
	return strings.Join(lines, "\n")
}
