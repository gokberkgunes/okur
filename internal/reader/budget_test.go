package reader

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
)

// work draws a and does all it plans, as fast workers would, until nothing is
// left, and returns the frames drawn. The cache must stay within its limit.
func work(t *testing.T, a *App, c canvas, src source) int {
	t.Helper()
	for frame := 1; frame <= 100; frame++ {
		a.draw(c, 1)
		if a.cache.size > a.cache.limit {
			t.Fatalf("cache %d MiB of %d", a.cache.size>>20, a.cache.limit>>20)
		}
		idle := true
		for next, ok := a.render.take(-1); ok; next, ok = a.render.take(-1) {
			a.render.finish(perform(src, next))
			a.collect()
			idle = false
		}
		if idle {
			return frame
		}
	}
	t.Fatal("rendering did not settle")
	return 0
}

// once fails the test if a tile was rendered more than once.
func once(t *testing.T, src flatSource) {
	t.Helper()
	for tile, n := range src.renders {
		if n > 1 {
			t.Fatalf("tile %+v rendered %d times", tile, n)
		}
	}
}

// shownBytes is what the tiles of the last frame take.
func shownBytes(a *App) (n int) {
	for k, shown := range a.wanted {
		if shown && !k.text {
			n += tileBytes(k.tile)
		}
	}
	return n
}

// Whatever the window and the pages, what is in view fits in the cache, what
// is prefetched takes only the room left, and rendering settles with no tile
// rendered twice. Only a view that needs more by itself passes maxCache.
func TestBigWindowCache(t *testing.T) {
	page := func(w, h float32) []pdf.Size { return slices.Repeat([]pdf.Size{{W: w, H: h}}, 12) }
	paper := page(612, 792)
	for _, c := range []struct {
		name     string
		w, h     int
		sizes    []pdf.Size
		zoom     float64
		rotation int
		preview  bool
		over     bool // may pass maxCache
	}{
		{name: "4K, fit", w: 3840, h: 2160, sizes: paper},
		{name: "4K, zoom 1", w: 3840, h: 2160, sizes: paper, zoom: 1},
		{name: "4K, zoom 3", w: 3840, h: 2160, sizes: paper, zoom: 3},
		{name: "8K, fit", w: 7680, h: 4320, sizes: paper},
		{name: "8K, zoom 1", w: 7680, h: 4320, sizes: paper, zoom: 1},
		{name: "8K, zoom 32", w: 7680, h: 4320, sizes: paper, zoom: 32},
		{name: "8K, rotated", w: 7680, h: 4320, sizes: paper, rotation: 1},
		{name: "8K, preview", w: 7680, h: 4320, sizes: paper, preview: true, over: true},
		{name: "8K, slides", w: 7680, h: 4320, sizes: page(960, 540)},
		{name: "wide", w: 7680, h: 1080, sizes: paper},
		{name: "tall", w: 1080, h: 7680, sizes: paper},
		{name: "scrolls", w: 1920, h: 1080, sizes: page(200, 14000)},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := flatSource{make(map[pdf.Tile]int)}
			a := newApp(c.sizes, Store{}, Record{Place: Place{Page: 5, Y: 300, Zoom: c.zoom, Rotation: c.rotation}}, config.Default())
			if c.preview {
				a.preview = &pdf.Link{Page: 9, Y: 200}
			}
			pix := canvas{make([]uint32, c.w*c.h), c.w, c.h}
			frames := work(t, a, pix, src)
			once(t, src)
			shown := shownBytes(a)
			if a.waiting+a.partial > 0 {
				t.Error("pages not whole")
			}
			if over := a.cache.limit > maxCache; over && (!c.over || a.cache.limit > shown+cacheSlack+1<<20) {
				t.Errorf("cache limit %d MiB with %d shown", a.cache.limit>>20, shown>>20)
			}
			t.Logf("%d frames, %d tiles, shown %d MiB, cache %d of %d", frames, len(src.renders), shown>>20, a.cache.size>>20, a.cache.limit>>20)
			if c.preview { // the exception ends with the preview
				a.preview = nil
				work(t, a, pix, src)
				if a.cache.limit > maxCache || a.cache.size > maxCache {
					t.Errorf("preview closed: cache %d MiB of %d", a.cache.size>>20, a.cache.limit>>20)
				}
			}
		})
	}
}

// bigText gives every page more text than its share of the cache.
type bigText struct{ flatSource }

func (bigText) Text(int) (pdf.Text, error) {
	return pdf.Text{Glyphs: make([]pdf.Glyph, 131072)}, nil // 5 MB
}

// Text in view counts too: many pages of it settle, each read once.
func TestTextInBudget(t *testing.T) {
	reads := map[int]int{}
	src := countText{bigText{flatSource{make(map[pdf.Tile]int)}}, reads}
	a := newApp(slices.Repeat([]pdf.Size{{W: 612, H: 792}}, 40), Store{}, Record{Place: Place{Zoom: 0.05}}, config.Default())
	c := canvas{make([]uint32, 300*1100), 300, 1100}
	for frame := 0; ; frame++ {
		if frame == 200 {
			t.Fatal("rendering did not settle")
		}
		a.draw(c, 1)
		next, ok := a.render.take(-1)
		if !ok {
			break
		}
		a.render.finish(perform(src, next))
		a.collect()
	}
	if len(reads) < 18 || a.cache.size < 18*5<<20 {
		t.Fatalf("%d pages read, cache %d MiB: too few to tell", len(reads), a.cache.size>>20)
	}
	for p, n := range reads {
		if n > 1 {
			t.Errorf("page %d read %d times", p, n)
		}
	}
	once(t, src.flatSource)
}

type countText struct {
	bigText
	reads map[int]int
}

func (s countText) Text(p int) (pdf.Text, error) { s.reads[p]++; return s.bigText.Text(p) }

// A page's search text is one string, the index's, and not counted twice.
func TestTextSharedWithIndex(t *testing.T) {
	text := strings.Repeat("word ", 1000)
	size := func(indexed string) int {
		a := newApp([]pdf.Size{{W: 600, H: 800}}, Store{}, Record{}, config.Default())
		if indexed != "" {
			a.indexPage(0, indexed, []int32{0})
		}
		a.render.finish(result{task: textTask(0), text: pdf.Text{Search: strings.Clone(text), Lines: []int32{0}}})
		a.collect()
		r, ok := a.cache.get(textTask(0))
		if !ok || r.text.Search != text {
			t.Fatal("text not kept")
		}
		return a.cache.size
	}
	if n := size(""); n > 200 {
		t.Errorf("%d bytes for text the index took", n)
	}
	if n := size(strings.Clone(text)); n > 200 {
		t.Errorf("%d bytes for text the index had", n)
	}
	if n := size("other"); n < len(text) {
		t.Errorf("%d bytes for text the index lacks", n)
	}
}

// A tab no longer shown keeps what it showed and gives back the rest: its
// queue holds nothing ahead of need, and late results do not fill it again.
func TestHiddenTabTrimmed(t *testing.T) {
	const tabs = 10
	var names []string
	for i := range tabs {
		names = append(names, fmt.Sprintf("%d.pdf", i))
	}
	s := newTabs(t, config.Default(), names...)
	c := canvas{make([]uint32, 900*720), 900, 720}
	src := flatSource{make(map[pdf.Tile]int)}
	do := func(a *App, k task) {
		a.render.finish(perform(src, k))
		a.collect()
	}
	for i, a := range s.tabs {
		a.l.sizes = slices.Repeat([]pdf.Size{{W: 612, H: 792}}, 12)
		a.record.Place, a.ready = Place{Page: 5}, false
		s.show(i)
		s.draw(c, 1)
		if i < tabs-1 { // all but the last: some finished, two under way
			for range len(a.plan[0]) + len(a.plan[1]) + 4 {
				k, _ := a.render.take(-1)
				do(a, k)
			}
			s.draw(c, 1)
		}
	}
	for i, a := range s.tabs[:tabs-1] {
		if !a.hidden || a.cache.size > shownBytes(a)+1<<20 {
			t.Fatalf("tab %d: hidden %v, cache %d of %d shown", i, a.hidden, a.cache.size, shownBytes(a))
		}
		for _, k := range a.render.queue {
			if a.planned[k] >= aheadPriority {
				t.Fatalf("tab %d: %v is still queued", i, k)
			}
		}
	}

	// One hidden with work under way, ahead of need and in view.
	a := s.tabs[tabs-1]
	seen, _ := a.render.take(-1)
	var ahead task
	for _, k := range a.plan[2] {
		if !a.wanted[k] {
			ahead = k
			break
		}
	}
	a.render.running[ahead] = true
	s.show(0)
	size := a.cache.size
	do(a, ahead)
	if a.cache.has(ahead) || a.cache.size != size {
		t.Error("a late result fills a hidden tab")
	}
	do(a, seen)
	if !a.cache.has(seen) {
		t.Error("what the tab showed did not come")
	}
	before := a.index.left
	do(a, textTask(11))
	if a.index.left != before-1 || a.cache.has(textTask(11)) {
		t.Error("late text is lost to the index, or kept")
	}
	for k, ok := a.render.take(-1); ok; k, ok = a.render.take(-1) {
		do(a, k)
	}

	// Back: whole at once, and prefetched again.
	s.show(tabs - 1)
	s.draw(c, 1)
	if a.hidden || a.waiting+a.partial > 0 || len(a.plan[0]) > 0 {
		t.Errorf("back: hidden %v, %d pages not whole", a.hidden, a.waiting+a.partial)
	}
	if len(a.plan[2]) == 0 {
		t.Error("back: nothing prefetched")
	}

	// Close nine: the one left is shown.
	for len(s.tabs) > 1 {
		s.tabs[0].stop, s.tabs[0].ready = func() {}, false
		s.closeTab(0)
	}
	if s.tabs[0] != a || a.hidden {
		t.Error("the tab left is not shown")
	}
	s.handle(display.Event{Kind: display.Leave})
}
