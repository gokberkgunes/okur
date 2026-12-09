package reader

import (
	"math"
	"okur/internal/pdf"
)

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

// Fill the transformed quadrilateral by scanline, preserving slanted baselines.
func (c canvas) overlay(l *layout, page int, q pdf.Quad, color int) {
	ox, oy := l.origin(page)
	var xs, ys [4]float64
	for i, p := range []pdf.Point{q.UL, q.UR, q.LR, q.LL} {
		x, y := l.rotated(page, p)
		xs[i] = x*l.scale + ox
		ys[i] = y*l.scale + oy
	}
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
			r, g, b := p>>16&255, p>>8&255, p&255
			switch color {
			case -1: // the selection
				r = r * 5 / 9
				g = g * 7 / 9
			case -2: // search hits
				g = g * 4 / 5
				b = b / 2
			case 1:
				r = r * 2 / 3
				b = b * 3 / 4
			case 2:
				g = g * 2 / 3
				b = b * 4 / 5
			default:
				g = g * 9 / 10
				b = b / 3
			}
			row[x] = 0xff000000 | r<<16 | g<<8 | b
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

// label writes s in the UI font, each font pixel scale × scale, and returns
// where the text ends. An unknown character shows as ?.
func (c canvas) label(s string, x, y, scale int, color uint32) int {
	for _, r := range s {
		if x >= c.w {
			break
		}
		if r != ' ' {
			g, ok := font[r]
			if !ok {
				g = font['?']
			}
			for row, bits := range g {
				for col := range 5 {
					if bits&(16>>col) != 0 {
						c.rect(x+col*scale, y+row*scale, scale, scale, color)
					}
				}
			}
		}
		x += 6 * scale
	}
	return x
}
