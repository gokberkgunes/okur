package reader

import (
	"fmt"
	"math/rand"
	"okur/internal/config"
	"okur/internal/pdf"
	"strings"
	"testing"
	"unsafe"
)

// glyphs sets lines of text as glyphs, 5 points wide and a line 12 apart.
func glyphs(lines ...string) []pdf.Glyph {
	var gs []pdf.Glyph
	for i, line := range lines {
		x, y := float32(10), float32(20+12*i)
		for _, r := range line {
			q := pdf.Quad{UL: pdf.Point{X: x, Y: y}, UR: pdf.Point{X: x + 5, Y: y}, LL: pdf.Point{X: x, Y: y + 10}, LR: pdf.Point{X: x + 5, Y: y + 10}}
			gs = append(gs, pdf.Glyph{Quad: q, Code: r, Line: int32(i)})
			x += 5
		}
	}
	return gs
}

// Lower case keeps every letter's length, so one offset fits both.
func TestFold(t *testing.T) {
	if lower := strings.Map(fold, "KELVIN \u212a"); lower != "kelvin \u212a" {
		t.Fatalf("fold %q", lower)
	}
	// lower is strings.Map(fold, s), faster; a text with no capitals is
	// shared.
	r := rand.New(rand.NewSource(1))
	parts := []string{"a", "Z", "ş", "Ş", "İ", "ı", "\u212a", "Σ", " ", "É"}
	for range 100000 {
		var b strings.Builder
		for range r.Intn(12) {
			b.WriteString(parts[r.Intn(len(parts))])
		}
		if s := b.String(); lower(s) != strings.Map(fold, s) {
			t.Fatalf("lower(%q) = %q, want %q", s, lower(s), strings.Map(fold, s))
		}
	}
	// A broken byte stays, so offsets still fit.
	if got := lower("A\xffB"); got != "a\xffb" {
		t.Fatalf("lower broken text: %q", got)
	}
	if s := "no capitals here"; unsafe.StringData(lower(s)) != unsafe.StringData(s) {
		t.Fatal("lower copied a text with no capitals")
	}
}

// searchApp is a window 400 pixels high on pages 800 high, at page 1.
func searchApp(pages ...string) *App {
	a := &App{planned: make(map[task]int), wanted: make(map[task]bool)}
	a.useConfig(config.Default())
	for range pages {
		a.l.sizes = append(a.l.sizes, pdf.Size{W: 600, H: 800})
	}
	a.l.rebuild(600, 400, 1, 1, 0)
	return a
}
func (a *App) current() (int, int) { return a.found.page, a.found.at }

func TestSearchWaitsForEarlierPages(t *testing.T) {
	pages := []string{"nothing here", "a Flow", "flow and flow", "FLOW"}
	a := searchApp(pages...)
	a.indexGlyphs(2, glyphs(pages[2]))
	a.query = "flow"
	a.find(1)
	// Page 1 is not indexed: a hit on page 2 cannot be the next one yet.
	if !a.found.waiting || a.found.status(true) != "searching" {
		t.Fatal("did not wait for pages 1 and 2")
	}
	a.indexGlyphs(1, glyphs(pages[1]))
	if !a.found.waiting {
		t.Fatal("did not wait for page 1")
	}
	a.indexGlyphs(0, glyphs(pages[0]))
	if p, i := a.current(); p != 1 || i != 0 || a.found.waiting || !a.found.show {
		t.Fatal("first hit", p, i)
	}
	if s := a.found.status(true); s != "match 1 of 3+" {
		t.Fatal(s)
	}
	a.indexGlyphs(3, glyphs(pages[3]))
	if s := a.found.status(false); s != "match 1 of 4" {
		t.Fatal(s)
	}
	var got []string
	for range 5 {
		a.next(1)
		p, i := a.current()
		got = append(got, fmt.Sprint(p, i))
	}
	a.next(-1)
	p, i := a.current()
	got = append(got, fmt.Sprint(p, i))
	if s := strings.Join(got, ","); s != "2 0,2 1,3 0,1 0,2 0,1 0" {
		t.Fatal("n and N", s)
	}
}

func TestSmartCase(t *testing.T) {
	pages := []string{"nothing here", "a Flow", "flow and flow", "FLOW"}
	a := searchApp(pages...)
	for i, p := range pages {
		a.indexGlyphs(i, glyphs(p))
	}
	for _, c := range []struct {
		query     string
		dir, page int
		total     int
	}{{"flow", 1, 1, 4}, {"Flow", 1, 1, 1}, {"FLOW", 1, 3, 1}, {"flow", -1, 3, 4}, {"flows", 1, -1, 0}} {
		a.query = c.query
		a.find(c.dir)
		if a.found.page != c.page || a.found.total != c.total {
			t.Fatalf("%q %d: page %d, %d hits", c.query, c.dir, a.found.page, a.found.total)
		}
	}
	if a.found.status(false) != "no match" {
		t.Fatal(a.found.status(false))
	}
}

// A hit broken across lines is selected across them, its hyphen included,
// and the view moves to it only if it is out of view.
func TestShowHit(t *testing.T) {
	a := searchApp("", "", "")
	page := glyphs("over a vege-", "tated bed")
	a.indexPage(0, "", nil)
	a.indexGlyphs(1, page)
	a.indexPage(2, "", nil)
	a.cache.add(result{task: textTask(1), text: pdf.Text{Glyphs: page}})
	a.query = "vegetated"
	a.find(1)
	a.showHit()
	if len(a.selection) != 1 || a.selection[0].Text != "vege-\ntated" || len(a.selection[0].Quads) != 2 {
		t.Fatalf("selection %+v", a.selection)
	}
	if a.l.pageAt(0) != 1 {
		t.Fatal("did not move to the hit")
	}
	scroll := a.l.scroll
	a.next(1) // the same hit, on screen
	a.showHit()
	if a.l.scroll != scroll {
		t.Fatal("moved to a hit in view")
	}
}

// textSource gives each page the text "page N" and keeps the order of extractions.
type textSource struct {
	flatSource
	order *[]task
}

func (s textSource) Text(p int) (pdf.Text, error) {
	*s.order = append(*s.order, textTask(p))
	gs := glyphs(fmt.Sprint("page ", p+1))
	return pdf.Text{Glyphs: gs, Search: pdf.SearchText(gs)}, nil
}
func (s textSource) Search(p int) (pdf.Text, error) {
	*s.order = append(*s.order, indexTask(p))
	return pdf.Text{Search: fmt.Sprint("page ", p+1), Lines: []int32{0}}, nil
}

// The index is built after the pages in view are whole, from each page's
// text once, and a search waiting for pages has them extracted first. A page
// whose text was extracted for the view is not extracted for the index.
func TestIndexComesLast(t *testing.T) {
	src := textSource{flatSource{make(map[pdf.Tile]int)}, new([]task)}
	sizes := make([]pdf.Size, 12)
	for i := range sizes {
		sizes[i] = pdf.Size{W: 612, H: 792}
	}
	a := newApp(sizes, Store{}, Record{}, config.Default())
	c := canvas{make([]uint32, 900*720), 900, 720}
	step := func() bool {
		a.draw(c, 1)
		next, ok := a.render.take(-1)
		if ok {
			if next.index && a.waiting+a.partial > 0 {
				t.Fatal("indexing before the view is whole")
			}
			a.render.finish(perform(src, next))
			a.collect()
		}
		return ok
	}
	for range 4 {
		step()
	}
	// Search for the last page before it is indexed: it is extracted next.
	a.query = "page 12"
	a.find(1)
	for a.found.waiting {
		step()
	}
	if last := (*src.order)[len(*src.order)-1]; !last.index || last.tile.Page != 11 {
		t.Fatalf("search waited for %+v", last)
	}
	for step() {
	}
	if a.index.left != 0 || a.found.page != 11 || a.l.pageAt(0) != 11 {
		t.Fatalf("index left %d, hit on page %d, view on page %d", a.index.left, a.found.page, a.l.pageAt(0))
	}
	seen := make(map[int32]bool)
	for _, k := range *src.order {
		if k.index && seen[k.tile.Page] {
			t.Fatalf("page %d extracted again for the index", k.tile.Page+1)
		}
		seen[k.tile.Page] = true
	}
}

func (textSource) Outline() ([]pdf.Entry, error) { return nil, nil }

// A long document is planned for the index a batch at a time; an idle
// window draws once a batch is done, and so indexes it all.
func TestIndexBatches(t *testing.T) {
	src := textSource{flatSource{make(map[pdf.Tile]int)}, new([]task)}
	sizes := make([]pdf.Size, 3*indexBatch)
	for i := range sizes {
		sizes[i] = pdf.Size{W: 612, H: 792}
	}
	a := newApp(sizes, Store{}, Record{}, config.Default())
	c := canvas{make([]uint32, 900*720), 900, 720}
	a.dirty = true
	draws := 0
	for range 10 * len(sizes) {
		if a.dirty {
			a.dirty = false
			a.draw(c, 1)
			draws++
			if len(a.plan[5]) > indexBatch {
				t.Fatalf("%d pages planned for the index", len(a.plan[5]))
			}
		}
		next, ok := a.render.take(-1)
		if !ok {
			break
		}
		a.render.finish(perform(src, next))
		a.collect()
	}
	if a.index.left != 0 || draws > 20 {
		t.Fatalf("%d pages left after %d draws", a.index.left, draws)
	}
}

// indexAt finds what strings.Index finds, whichever byte it steps between,
// also where false stops send it on to strings.Index.
func TestIndexAt(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 200000 {
		alpha := "ehz "[:1+r.Intn(4)]
		b := make([]byte, r.Intn(300))
		for i := range b {
			b[i] = alpha[r.Intn(len(alpha))]
		}
		n := make([]byte, 1+r.Intn(5))
		for i := range n {
			n[i] = alpha[r.Intn(len(alpha))]
		}
		s, needle := string(b), string(n)
		for k := range needle {
			if got, want := indexAt(s, needle, k), strings.Index(s, needle); got != want {
				t.Fatalf("indexAt(%q, %q, %d) = %d, want %d", s, needle, k, got, want)
			}
		}
	}
	if k := rarest("the"); k != 1 {
		t.Fatalf("rarest of the is %d", k)
	}
}

// indexGlyphs indexes a page made of gs, as the worker would.
func (a *App) indexGlyphs(page int, gs []pdf.Glyph) {
	text, lines := pdf.SearchLines(gs)
	a.indexPage(page, text, lines)
}

// nextHit is the hit a search from hits[from][after] on in dir comes to, or
// page -1 for none, looking at every page anew; ok is false if a page before
// it is not indexed.
func nextHit(hits [][]int32, from, after, dir int) (page, at int, ok bool) {
	n := len(hits)
	for k := 0; k <= n; k++ {
		p := ((from+dir*k)%n + n) % n
		if hits[p] == nil {
			return 0, 0, false
		}
		for i := range hits[p] {
			if dir < 0 {
				i = len(hits[p]) - 1 - i
			}
			if k > 0 || dir > 0 && i > after || dir < 0 && i < after {
				return p, i, true
			}
		}
	}
	return -1, 0, true
}

// A search waiting for pages comes to the hit it would come to looking at
// every page anew, in whatever order they come, some unreadable at first,
// and with n and N pressed meanwhile.
func TestWaitingSearchFindsTheNextHit(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	texts := []string{"", "", "", "x", "x x"}
	for range 2000 {
		n := 1 + r.Intn(7)
		a := searchApp(make([]string, n)...)
		a.l.scroll = a.l.tops[r.Intn(n)]
		dir := 1 - 2*r.Intn(2)
		started, waiting := false, false
		check := func(what string) {
			t.Helper()
			f := &a.found
			if !started || !waiting {
				return
			}
			page, at, ok := nextHit(f.hits, f.from, f.after, f.dir)
			if f.waiting == ok || ok && (f.page != page || page >= 0 && f.at != at) {
				t.Fatalf("%s: %+v, want page %d hit %d, found %v", what, *f, page, at, ok)
			}
			waiting = f.waiting
		}
		press := func() {
			a.query = "x"
			if started {
				a.next(dir)
			} else {
				a.find(dir)
			}
			started, waiting = true, true
			check("pressed")
		}
		var failed []int
		for _, p := range r.Perm(n) {
			if r.Intn(3) == 0 {
				press()
				dir = 1 - 2*r.Intn(2)
			}
			if r.Intn(3) == 0 {
				a.indexFailed(p)
				failed = append(failed, p)
			} else {
				a.indexPage(p, texts[r.Intn(len(texts))], nil)
			}
			check("indexed")
			if len(failed) > 0 && r.Intn(3) == 0 {
				// The search goes on when the next page comes.
				a.indexPage(failed[0], texts[r.Intn(len(texts))], nil)
				failed = failed[1:]
			}
		}
		if waiting {
			t.Fatal("still waiting with every page indexed")
		}
		press()
		press()
	}
}

// The only hit may be on the page the search starts from, before where it
// starts: it is come to last, around the whole document, either way.
func TestOnlyHitOnTheFirstPage(t *testing.T) {
	for _, dir := range []int{1, -1} {
		a := searchApp("", "", "", "")
		a.l.scroll = a.l.tops[1]
		a.indexPage(1, "x", nil)
		a.query = "x"
		a.find(1)
		a.next(dir)
		for i, p := range []int{3, 0, 2} {
			if !a.found.waiting {
				t.Fatalf("dir %d: done with %d pages to come", dir, 3-i)
			}
			a.indexPage(p, "", nil)
		}
		if p, at := a.current(); p != 1 || at != 0 || a.found.waiting {
			t.Fatalf("dir %d: hit %d on page %d", dir, at, p)
		}
	}
}

// A waiting search looks at each page once, not at all of them again as each
// comes: it does not notice that the hits of those behind it are taken away.
// The first page alone is looked at again, at the end.
func TestWaitingSearchLooksOnce(t *testing.T) {
	const n = 50
	for _, dir := range []int{1, -1} {
		a := searchApp(make([]string, n)...)
		a.query = "x"
		a.find(dir)
		for k := range n {
			p := (dir*k + n) % n
			a.indexPage(p, "abc", nil)
			if k < n-1 && (!a.found.waiting || a.found.passed != k+1) {
				t.Fatalf("dir %d: %d pages passed after %d came", dir, a.found.passed, k+1)
			}
			if k > 0 {
				a.found.hits[p] = nil
			}
		}
		if a.found.waiting || a.found.page != -1 {
			t.Fatalf("dir %d: looked at a page twice", dir)
		}
	}
}

// Turning forward while a backward search waits goes on after the page it
// started from, and showing the hit does not crash.
func TestTurnWhileWaiting(t *testing.T) {
	a := searchApp("", "")
	a.query = "x"
	a.find(-1)
	a.next(1)
	for p, text := range []string{"x", "x"} {
		gs := glyphs(text)
		a.indexGlyphs(p, gs)
		a.cache.add(result{task: textTask(p), text: pdf.Text{Glyphs: gs}})
	}
	a.showHit()
	if p, at := a.current(); p != 1 || at != 0 || len(a.selection) != 1 {
		t.Fatalf("hit %d on page %d, selection %+v", at, p, a.selection)
	}
}
