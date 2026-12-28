package reader

import (
	"fmt"
	"testing"

	"okur/internal/config"
	"okur/internal/pdf"
)

// brokenSource gives each page its text, but fails as many times as fails
// says for a task, and counts how often each is asked for.
type brokenSource struct {
	flatSource
	pages []string
	fails map[task]int
	asked map[task]int
}

func (s brokenSource) get(k task) (pdf.Text, error) {
	s.asked[k]++
	if s.fails[k] > 0 {
		s.fails[k]--
		return pdf.Text{}, pdf.PageError("broken")
	}
	gs := glyphs(s.pages[k.tile.Page])
	text, lines := pdf.SearchLines(gs)
	if k.index {
		gs = nil
	}
	return pdf.Text{Glyphs: gs, Search: text, Lines: lines}, nil
}
func (s brokenSource) Text(p int) (pdf.Text, error)   { return s.get(textTask(p)) }
func (s brokenSource) Search(p int) (pdf.Text, error) { return s.get(indexTask(p)) }
func (brokenSource) Outline() ([]pdf.Entry, error)    { return nil, nil }

const always = 1 << 30

func brokenApp(fails map[task]int, pages ...string) (*App, brokenSource) {
	sizes := make([]pdf.Size, len(pages))
	for i := range sizes {
		sizes[i] = pdf.Size{W: 612, H: 792}
	}
	src := brokenSource{flatSource{make(map[pdf.Tile]int)}, pages, fails, make(map[task]int)}
	a := newApp(sizes, Store{}, Record{}, config.Default())
	a.draw(canvas{make([]uint32, 900*720), 900, 720}, 1) // lays the pages out
	return a, src
}

// settleApp draws and works until nothing is left to do.
func settleApp(t *testing.T, a *App, src source) {
	t.Helper()
	c := canvas{make([]uint32, 900*720), 900, 720}
	for range 2000 {
		a.draw(c, 1)
		next, ok := a.render.take(-1)
		if !ok {
			return
		}
		a.render.finish(perform(src, next))
		a.collect()
	}
	t.Fatal("the work never ends")
}

// checkHits compares the search's counts with its stored hits.
func checkHits(t *testing.T, a *App, total, left, failed int) {
	t.Helper()
	n := 0
	for _, h := range a.found.hits {
		n += len(h)
	}
	if n != total || a.found.total != total || a.index.left != left || len(a.index.failed) != failed {
		t.Fatalf("%d hits stored, %d counted, %d pages left, %d failed; want %d, %d, %d", n, a.found.total, a.index.left, len(a.index.failed), total, left, failed)
	}
}

// A page the index could not read is passed over, and its text, once it
// comes for the view, makes it searchable, both ways and once.
func TestTextRepairsIndex(t *testing.T) {
	pages := make([]string, 9)
	pages[2], pages[6], pages[8] = "flow", "flow and flow", "flow"
	a, src := brokenApp(map[task]int{indexTask(6): always}, pages...)
	settleApp(t, a, src)
	a.query = "flow"
	a.find(1)
	settleApp(t, a, src)
	checkHits(t, a, 2, 0, 1)
	if s := a.status(); s != "match 1 of 2, 1 page cannot be read" {
		t.Fatal(s)
	}
	if n := src.asked[indexTask(6)]; n != 1 {
		t.Fatalf("the failed page was asked for %d times", n)
	}
	a.next(1) // to page 9, past the failed one: only its neighbours' text comes
	settleApp(t, a, src)
	if a.found.page != 8 || len(a.index.failed) != 1 {
		t.Fatalf("on page %d, failed %v", a.found.page, a.index.failed)
	}
	a.jump(6, 0, 0)
	settleApp(t, a, src)
	checkHits(t, a, 4, 0, 0)
	if s := a.status(); s != "match 4 of 4" {
		t.Fatal(s)
	}
	got := ""
	for _, dir := range []int{-1, -1, -1, 1, 1, 1} {
		a.next(dir)
		settleApp(t, a, src)
		got += fmt.Sprint(a.found.page, a.found.at, len(a.selection), " ")
	}
	if got != "6 1 1 6 0 1 2 0 1 6 0 1 6 1 1 8 0 1 " {
		t.Fatal("n and N:", got)
	}
	// More text for the page changes nothing.
	a.indexGlyphs(6, glyphs("flow flow flow"))
	a.indexFailed(6)
	checkHits(t, a, 4, 0, 0)
}

// A search that found nothing says so again once a repaired page has hits,
// and n goes there.
func TestRepairAfterNoMatch(t *testing.T) {
	a := searchApp("one", "", "three")
	a.indexGlyphs(0, glyphs("one"))
	a.indexFailed(1)
	a.indexGlyphs(2, glyphs("three"))
	a.query = "two"
	a.find(1)
	if s := a.status(); s != "no match, 1 page cannot be read" {
		t.Fatal(s)
	}
	a.dirty = false
	a.indexGlyphs(1, glyphs("two"))
	if s := a.status(); s != "match 0 of 1" || !a.dirty || a.found.show {
		t.Fatal(s, a.dirty, a.found.show)
	}
	a.next(1)
	if s := a.status(); s != "match 1 of 1" || a.found.page != 1 {
		t.Fatal(s)
	}
}

// A page whose text failed is still read for the index, and its text is then
// asked for again, so its hit can be shown.
func TestIndexRepairsText(t *testing.T) {
	for _, dir := range []int{1, -1} {
		a, src := brokenApp(map[task]int{textTask(0): 1}, "a flow", "x", "x")
		a.query = "flow"
		a.find(dir)
		settleApp(t, a, src)
		checkHits(t, a, 1, 0, 0)
		if len(a.selection) != 1 || a.selection[0].Text != "flow" || len(a.selection[0].Quads) != 1 {
			t.Fatalf("selection %+v", a.selection)
		}
		if s := a.status(); s != "match 1 of 1" {
			t.Fatal(s)
		}
		if n := src.asked[textTask(0)]; n != 2 {
			t.Fatalf("text asked for %d times", n)
		}
	}
}

// Glyphs that come only after a hit was sought on their page still mark it.
func TestLateGlyphsMarkHits(t *testing.T) {
	a, src := brokenApp(map[task]int{textTask(0): 2}, "a flow")
	a.query = "flow"
	a.find(1)
	settleApp(t, a, src)
	if n := src.asked[textTask(0)]; n != 2 || len(a.found.marks[0]) != 1 || len(a.found.marks[0][0].Quads) != 0 {
		t.Fatalf("asked %d times, marks %+v", n, a.found.marks)
	}
	a.cache.drop(textTask(0)) // as when the cache is full
	settleApp(t, a, src)
	if m := a.found.marks[0]; len(m) != 1 || len(m[0].Quads) != 1 {
		t.Fatalf("marks %+v", m)
	}
}

// A page that always fails ends the search and is not asked for forever; a
// blank page is no failure.
func TestUnreadableAndBlankPages(t *testing.T) {
	for _, dir := range []int{1, -1} {
		a, src := brokenApp(map[task]int{textTask(0): always, indexTask(0): always, indexTask(5): always}, "flow", "", "", "", "", "flow")
		a.query = "flow"
		a.find(dir)
		settleApp(t, a, src)
		checkHits(t, a, 0, 0, 2)
		if a.found.waiting || !a.index.failed[0] || !a.index.failed[5] {
			t.Fatalf("waiting %v, failed %v", a.found.waiting, a.index.failed)
		}
		a.msg = ""
		if s := a.status(); s != "no match, 2 pages cannot be read" {
			t.Fatal(s)
		}
		for k, n := range src.asked {
			if n != 1 {
				t.Fatalf("%+v asked for %d times", k, n)
			}
		}
	}
}

// A highlight from an earlier version whose page the index could not read is
// looked for again once the page is read, also if that is while the others
// are being placed.
func TestRepairFindsHighlights(t *testing.T) {
	for _, during := range []bool{false, true} {
		a := refindApp(t, []Mark{{ID: "a", Page: 1, Text: "here", Moved: true}, {ID: "b", Page: 2, Text: "other", Moved: true}}, []string{"x"}, []string{"here"}, []string{"other"})
		a.index = index{}
		a.indexGlyphs(0, glyphs("x"))
		a.indexFailed(1)
		a.indexGlyphs(2, glyphs("other"))
		if during {
			a.draw(canvas{make([]uint32, 600*400), 600, 400}, 1)
			a.indexGlyphs(1, glyphs("here"))
		} else {
			refindFrame(a)
			if !a.refound || !a.record.Highlights[0].Moved || a.record.Highlights[1].Moved {
				t.Fatalf("before: %+v", a.record.Highlights)
			}
			a.indexGlyphs(1, glyphs("here"))
		}
		for range 3 {
			refindFrame(a)
		}
		if h := a.record.Highlights; h[0].Moved || h[0].Page != 1 || h[1].Moved || !a.refound {
			t.Fatalf("during %v: %+v", during, h)
		}
	}
}
