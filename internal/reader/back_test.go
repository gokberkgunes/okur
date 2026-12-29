package reader

import (
	"fmt"
	"slices"
	"testing"

	"okur/internal/config"
	"okur/internal/pdf"
)

// Reading backward at reading pace shows whole pages at once, as forward: on
// pages too tall to be rendered whole too, and over the end of the page before.
func TestScreensAppearWhole(t *testing.T) {
	const pageUp, pageDown, shiftSpace = 0xff55, 0xff56, ' '
	for _, zoom := range []float64{0, 3, 5, 8} {
		for _, move := range []struct {
			name      string
			key, mods int
		}{{"screen_up", pageUp, 0}, {"screen_down", pageDown, 0}, {"half_up", shiftSpace, 2}} {
			src := flatSource{make(map[pdf.Tile]int)}
			a := newApp(slices.Repeat([]pdf.Size{{W: 612, H: 792}}, 20), Store{}, Record{Place: Place{Page: 10, Y: 300, Zoom: zoom}}, config.Default())
			c := canvas{make([]uint32, 1200*800), 1200, 800}
			work(t, a, c, src)
			for press := range 12 {
				from := a.l.scroll
				a.handle(typed(move.key, move.mods))
				a.draw(c, 1)
				if a.l.scroll == from {
					t.Fatalf("%s at zoom %v did not move", move.name, zoom)
				}
				if a.waiting+a.partial > 0 {
					t.Errorf("%s at zoom %v, press %d: %d pages not whole", move.name, zoom, press+1, a.waiting+a.partial)
				}
				work(t, a, c, src)
			}
			once(t, src)
		}
	}
}

// shades gives each page one flat shade, so that the order in which rescaled
// tiles overlap does not show. The page bad cannot be rendered.
type shades struct {
	pagesWorker
	bad int32
}

func (s shades) Render(k pdf.Tile) ([]uint32, error) {
	if k.Page == s.bad {
		return nil, pdf.PageError("no")
	}
	return slices.Repeat([]uint32{0xff000000 | uint32(k.Page*40+1)}, int(k.W*k.H)), nil
}

// A buffer comes back with an old frame in it. None of that may stay: every
// frame is the one drawn on a buffer cleared to the background before.
func TestNoStalePixels(t *testing.T) {
	sizes := []pdf.Size{{W: 612, H: 792}, {W: 321.5, H: 180.25}, {W: 1000, H: 400}, {W: 200, H: 90}, {W: 595, H: 842}}
	cfg := config.Default()
	// Over the edges of its page on every side.
	over := pdf.Quad{UL: pdf.Point{X: -30, Y: -30}, UR: pdf.Point{X: 700, Y: -30}, LL: pdf.Point{X: -30, Y: 900}, LR: pdf.Point{X: 700, Y: 900}}
	record := Record{Highlights: []Mark{{ID: "a", Page: 1, Quads: []pdf.Quad{over}, Note: "n"}}}
	for _, src := range []source{shades{bad: -1}, shades{bad: 1}} {
		a := newApp(sizes, Store{}, record, cfg)
		check := func(name string, w, h int) {
			t.Helper()
			var want []uint32
			for i, old := range []uint32{0xff000000 | cfg.Background, 0xff123456, 0xffabcdef} {
				c := canvas{slices.Repeat([]uint32{old}, w*h), w, h}
				a.draw(c, 1)
				if i == 0 {
					want = c.pix
				} else if !slices.Equal(c.pix, want) {
					at := 0
					for c.pix[at] == want[at] {
						at++
					}
					t.Fatalf("%+v, %s, %dx%d: %x at %d, %d, want %x", src, name, w, h, c.pix[at], at%w, at/w, want[at])
				}
			}
		}
		for _, size := range [][2]int{{900, 720}, {640, 1000}, {301, 97}} {
			w, h := size[0], size[1]
			for _, zoom := range []float64{0, 0.1, 0.7, 2} {
				for rotation := range 4 {
					for _, scroll := range []float64{0, 350, 1e9} {
						a.dark = rotation == 1
						a.draw(canvas{make([]uint32, w*h), w, h}, 1)
						a.setView(zoom, rotation, float64(w)/2, 0)
						a.l.scroll, a.l.pan = scroll, 40
						a.l.clamp()
						name := fmt.Sprintf("zoom %v, rotation %d, scroll %v", zoom, rotation, scroll)
						check(name+", blank or rescaled", w, h)
						// One tile, so that a page may be there in part.
						if next, ok := a.render.take(-1); ok {
							a.render.finish(perform(src, next))
							a.collect()
						}
						check(name+", one tile", w, h)
						work(t, a, canvas{make([]uint32, w*h), w, h}, src)
						check(name+", whole", w, h)
						a.preview = &pdf.Link{Page: 3}
						check(name+", preview", w, h)
						a.preview = nil
					}
				}
			}
		}
	}
}
