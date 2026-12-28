package reader

import (
	"fmt"
	"runtime"
	"slices"
	"testing"

	"okur/internal/config"
	"okur/internal/pdf"
)

// TestPreviewLayout: the preview's layout is the one rebuilt from nothing
// for its height, and placing it leaves the main view's alone.
func TestPreviewLayout(t *testing.T) {
	sizes := []pdf.Size{{W: 612, H: 792}, {W: 321.5, H: 780.25}, {W: 1000, H: 400}, {W: 595, H: 842}, {W: 612, H: 792}}
	const w, h, ph = 900, 720, 340
	for rotation := range 4 {
		for _, zoom := range []float64{0, 0.3, 1.25, 4} {
			for _, dpi := range []float64{1, 1.25, 1.5, 2} {
				main := layout{sizes: sizes}
				main.rebuild(w, h, dpi, zoom, rotation)
				main.anchor(2, pdf.Point{X: 700, Y: 300}, 20, 30)
				before, tops := main, slices.Clone(main.tops)
				for page := range sizes {
					for _, y := range []float64{0, float64(sizes[page].H)} {
						fresh := layout{sizes: sizes}
						fresh.rebuild(w, ph, dpi, zoom, rotation)
						got := main.pane(ph)
						for _, l := range []*layout{&fresh, &got} {
							l.anchor(page, pdf.Point{X: 50, Y: float32(y)}, w/2, 12)
						}
						name := fmt.Sprintf("rotation %d, zoom %v, dpi %v, page %d at %v", rotation, zoom, dpi, page, y)
						if !sameLayout(got, fresh) {
							t.Fatalf("%s: %+v, rebuilt %+v", name, got, fresh)
						}
						if !sameLayout(main, before) || !slices.Equal(main.tops, tops) {
							t.Fatalf("%s: the main layout changed: %+v, was %+v", name, main, before)
						}
					}
				}
			}
		}
	}
}

func sameLayout(a, b layout) bool {
	return slices.Equal(a.sizes, b.sizes) && slices.Equal(a.tops, b.tops) &&
		a.scale == b.scale && a.pan == b.pan && a.scroll == b.scroll && a.dpi == b.dpi &&
		a.rotation == b.rotation && a.width == b.width && a.height == b.height
}

// TestRebuildReusesTops: a rebuild over old offsets, longer or shorter, gives
// what one from nothing does, and allocates nothing if they fit.
func TestRebuildReusesTops(t *testing.T) {
	sizes := []pdf.Size{{W: 612, H: 792}, {W: 321.5, H: 780.25}, {W: 1000, H: 400}}
	var l layout
	for _, n := range []int{2, 3, 1, 3} {
		l.sizes = sizes[:n]
		for i := range l.tops {
			l.tops[i] = -1
		}
		l.rebuild(900, 720, 1.5, 0, n%4)
		fresh := layout{sizes: l.sizes}
		fresh.rebuild(900, 720, 1.5, 0, n%4)
		if !sameLayout(l, fresh) {
			t.Fatalf("%d pages: %+v, from nothing %+v", n, l, fresh)
		}
	}
	if n := testing.AllocsPerRun(10, func() { l.rebuild(900, 720, 1, 1, 1) }); n != 0 {
		t.Fatalf("a rebuild made %v allocations", n)
	}
}

// previewApp has n pages, all indexed, and a preview open on the last one.
func previewApp(n int, c canvas) *App {
	a := newApp(slices.Repeat([]pdf.Size{{W: 612, H: 792}}, n), Store{}, Record{}, config.Default())
	a.outlined = true
	for p := range n {
		a.indexPage(p, "abc", nil)
	}
	a.draw(c, 1)
	a.preview = &pdf.Link{Page: int32(n - 1), X: 100, Y: 300}
	a.draw(c, 1)
	return a
}

// TestPreviewFrameAllocations: a frame with a preview does not allocate by
// the document's length, and leaves the view where it was.
func TestPreviewFrameAllocations(t *testing.T) {
	c := canvas{make([]uint32, 900*720), 900, 720}
	a := previewApp(100_000, c)
	place, scroll := a.l.place(a.zoom), a.l.scroll
	if _, ok := a.planned[textTask(99_999)]; !ok {
		t.Fatal("the preview does not show its page")
	}
	const frames = 10
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range frames {
		a.draw(c, 1)
	}
	runtime.ReadMemStats(&after)
	if n := (after.TotalAlloc - before.TotalAlloc) / frames; n > 100_000 {
		t.Fatalf("a frame allocates %d bytes", n)
	}
	if a.l.place(a.zoom) != place || a.l.scroll != scroll {
		t.Fatal("the preview moved the view")
	}
}

// BenchmarkPreview draws a frame with a preview open.
func BenchmarkPreview(b *testing.B) {
	for _, n := range []int{1, 100_000} {
		b.Run(fmt.Sprint("pages=", n), func(b *testing.B) {
			c := canvas{make([]uint32, 900*720), 900, 720}
			a := previewApp(n, c)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				a.draw(c, 1)
			}
		})
	}
}
