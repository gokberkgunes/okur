package reader

import (
	"math"
	"strings"

	"okur/internal/font"
	"okur/internal/pdf"
)

// ui is the UI font at the window's scale and the measures that follow
// from it, in screen pixels: a line of text, a row of a list, and the space
// around text in bars and boxes.
type ui struct {
	f                    *font.Font
	line, step, pad, bar int
}

// barPad is the room above and below the text of a bar, in screen pixels.
const barPad = 2

func (a *App) ui() ui { return a.uiAt(a.l.dpi) }

// uiAt opens the configured font on first use, which Run does at its start,
// and sets it to dpi pixels to a window unit.
func (a *App) uiAt(dpi float64) ui {
	if a.font == nil {
		f, err := font.Open(a.cfg.Font)
		if err != nil {
			panic(err) // Run opened it already
		}
		a.font = f
	}
	a.font.Scale(max(1, dpi))
	return measures(a.font)
}

func measures(f *font.Font) ui {
	line := f.Height()
	return ui{f, line, line + line/5, max(2, line/4), line + 2*barPad}
}

type canvas struct {
	pix  []uint32
	w, h int
}

// rect fills one row and copies it to the rest: copy is far faster than a
// loop over every pixel.
func (c canvas) rect(x, y, w, h int, color uint32) {
	x0, x1, y0, y1 := max(0, x), min(c.w, x+w), max(0, y), min(c.h, y+h)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	first := c.pix[y0*c.w+x0 : y0*c.w+x1]
	for i := range first {
		first[i] = color
	}
	for i := y0 + 1; i < y1; i++ {
		copy(c.pix[i*c.w+x0:i*c.w+x1], first)
	}
}

// overlay tints the transformed quadrilateral by scanline, keeping slanted
// baselines. On a light page color multiplies, as a highlighter on paper; on
// a dark page it is laid over at three eighths, as multiplying dark paper
// would barely show.
func (c canvas) overlay(l *layout, page int, q pdf.Quad, color uint32, dark bool) {
	ox, oy := l.origin(page)
	var xs, ys [4]float64
	for i, p := range []pdf.Point{q.UL, q.UR, q.LR, q.LL} {
		x, y := l.rotated(page, p)
		xs[i] = x*l.scale + ox
		ys[i] = y*l.scale + oy
	}
	cr, cg, cb := int(color>>16&255), int(color>>8&255), int(color&255)
	low := max(0, int(math.Floor(min(ys[0], ys[1], ys[2], ys[3]))))
	high := min(c.h, int(math.Ceil(max(ys[0], ys[1], ys[2], ys[3]))))
	for y := low; y < high; y++ {
		sy := float64(y) + .5
		lo, hi := math.Inf(1), math.Inf(-1)
		for i := range xs {
			j := (i + 1) % 4
			if (ys[i] > sy) == (ys[j] > sy) {
				continue
			}
			v := xs[i] + (sy-ys[i])*(xs[j]-xs[i])/(ys[j]-ys[i])
			lo = min(lo, v)
			hi = max(hi, v)
		}
		if lo > hi {
			continue
		}
		row := c.pix[y*c.w : (y+1)*c.w]
		for x := max(0, int(math.Ceil(lo-.5))); x < min(c.w, int(math.Ceil(hi-.5))); x++ {
			p := row[x]
			r, g, b := int(p>>16&255), int(p>>8&255), int(p&255)
			if dark {
				r, g, b = r+(cr-r)*3/8, g+(cg-g)*3/8, b+(cb-b)*3/8
			} else {
				r, g, b = r*(cr+1)>>8, g*(cg+1)>>8, b*(cb+1)>>8
			}
			row[x] = 0xff000000 | uint32(r)<<16 | uint32(g)<<8 | uint32(b)
		}
	}
}

// tile copies a tile's rows, already in the window's pixel format.
func (c canvas) tile(key pdf.Tile, pix []uint32, x, y int) {
	dx, dy := max(0, -x), max(0, -y)
	w, h := int(key.W), int(key.H)
	x1 := min(w, c.w-x)
	if dx >= x1 {
		return
	}
	for j := dy; j < min(h, c.h-y); j++ {
		copy(c.pix[(j+y)*c.w+x+dx:(j+y)*c.w+x+x1], pix[j*w+dx:j*w+x1])
	}
}

// scaledBounds is where a tile rendered at another zoom lands at scale on a
// page whose origin is (ox, oy), clipped to clip (x0, y0, x1, y1).
func scaledBounds(t pdf.Tile, scale float64, ox, oy int, clip [4]int) (x0, y0, x1, y1 int) {
	k := scale / float64(t.Scale)
	x0 = max(clip[0], ox+int(math.Floor(float64(t.X)*k)))
	y0 = max(clip[1], oy+int(math.Floor(float64(t.Y)*k)))
	x1 = min(clip[2], ox+int(math.Ceil(float64(t.X+t.W)*k)))
	y1 = min(clip[3], oy+int(math.Ceil(float64(t.Y+t.H)*k)))
	return
}

// scaled draws a tile rendered at another zoom, resampled to scale.
func (c canvas) scaled(t pdf.Tile, pix []uint32, scale float64, ox, oy int, clip [4]int) {
	x0, y0, x1, y1 := scaledBounds(t, scale, ox, oy, clip)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	k := float64(t.Scale) / scale
	w, h := int(t.W), int(t.H)
	cols := make([]int, x1-x0)
	for i := range cols {
		cols[i] = max(0, min(w-1, int((float64(x0+i-ox)+.5)*k)-int(t.X)))
	}
	for y := y0; y < y1; y++ {
		src := pix[w*max(0, min(h-1, int((float64(y-oy)+.5)*k)-int(t.Y))):]
		dst := c.pix[y*c.w+x0 : y*c.w+x1]
		for i, sx := range cols {
			dst[i] = src[sx]
		}
	}
}

// text writes s in the UI font, its line's top at y, and returns where it
// ends.
func (c canvas) text(u ui, s string, x, y int, color uint32) int {
	return c.marked(u, s, x, y, color, color, nil)
}

// marked writes s as text does, the letters at the byte offsets marks in
// mark.
func (c canvas) marked(u ui, s string, x, y int, color, mark uint32, marks []int) int {
	pen, base := x*64, y+u.f.Ascent()
	for i, r := range s {
		if (pen+32)>>6 >= c.w {
			break
		}
		g := u.f.Glyph(r)
		ink := color
		if len(marks) > 0 && marks[0] <= i {
			if marks[0] == i {
				ink = mark
			}
			for len(marks) > 0 && marks[0] <= i {
				marks = marks[1:]
			}
		}
		c.glyph(g, (pen+32)>>6+g.Left, base-g.Top, ink)
		pen += g.Advance
	}
	return (pen + 32) >> 6
}

// glyph lays color over the canvas as much as the glyph covers each pixel.
func (c canvas) glyph(g font.Glyph, x, y int, color uint32) {
	for row := max(0, -y); row < g.H && y+row < c.h; row++ {
		dst := c.pix[(y+row)*c.w:]
		for col := max(0, -x); col < g.W && x+col < c.w; col++ {
			switch k := uint32(g.Pix[row*g.W+col]); k {
			case 0:
			case 255:
				dst[x+col] = color
			default:
				// Red and blue at once, then green: k/256 of color.
				d, k := dst[x+col], k+1
				rb := (color&0xff00ff*k + d&0xff00ff*(256-k)) >> 8 & 0xff00ff
				green := (color&0xff00*k + d&0xff00*(256-k)) >> 8 & 0xff00
				dst[x+col] = 0xff000000 | rb | green
			}
		}
	}
}

// clip shortens s with … to fit w pixels.
func clip(u ui, s string, w int) string {
	if u.f.Width(s) <= w {
		return s
	}
	// Advances are in 64ths of a pixel, rounded as Width rounds them.
	ell, pen, cut := u.f.Glyph('…').Advance, 0, 0
	for i, r := range s {
		if (pen+ell+32)>>6 > w {
			break
		}
		cut = i
		pen += u.f.Glyph(r).Advance
	}
	return s[:cut] + "…"
}

// wrap breaks s into lines at most w wide, at spaces where it can.
func wrap(s string, width func(string) int, w int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && width(line+" "+word) > w {
			lines = append(lines, line)
			line = ""
		}
		for line == "" && width(word) > w {
			r := []rune(word)
			n := 1
			for n < len(r) && width(string(r[:n+1])) <= w {
				n++
			}
			lines = append(lines, string(r[:n]))
			word = string(r[n:])
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" || len(lines) == 0 {
		lines = append(lines, line)
	}
	return lines
}
