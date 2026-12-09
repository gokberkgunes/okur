package reader

import (
	"fmt"
	"okur/internal/config"
	"okur/internal/pdf"
	"strings"
	"testing"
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

func TestPageText(t *testing.T) {
	text, lower, glyph := pageText(glyphs("Flow over a vege-", "tated  bed", " Drag here"))
	if want := "Flow over a vegetated bed Drag here"; text != want || lower != strings.ToLower(want) {
		t.Fatalf("text %q, lower %q", text, lower)
	}
	if len(glyph) != len(text) {
		t.Fatal("glyph per byte")
	}
	// The hyphen is gone, and the word goes on with the next line's glyphs.
	if i := strings.Index(text, "tated"); glyph[i] != 17 || glyph[i-1] != 15 {
		t.Fatal("hyphen join", glyph[i-1], glyph[i])
	}
	if i := strings.Index(text, " Drag"); glyph[i] != -1 {
		t.Fatal("space between lines", glyph[i])
	}
	// Lower case keeps every letter's length, so one offset fits both.
	text, lower, _ = pageText(glyphs("KELVIN K"))
	if len(lower) != len(text) || lower != "kelvin K" {
		t.Fatalf("fold %q", lower)
	}
}

// searchApp is a window 400 pixels high on pages 800 high, at page 1.
func searchApp(pages ...string) *App {
	a := &App{planned: make(map[task]int)}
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
	a.indexPage(2, glyphs(pages[2]))
	a.query = "flow"
	a.find(1)
	// Page 1 is not indexed: a hit on page 2 cannot be the next one yet.
	if !a.found.waiting || a.found.status(true) != "SEARCHING" {
		t.Fatal("did not wait for pages 1 and 2")
	}
	a.indexPage(1, glyphs(pages[1]))
	if !a.found.waiting {
		t.Fatal("did not wait for page 1")
	}
	a.indexPage(0, glyphs(pages[0]))
	if p, i := a.current(); p != 1 || i != 0 || a.found.waiting || !a.found.show {
		t.Fatal("first hit", p, i)
	}
	if s := a.found.status(true); s != "MATCH 1 OF 3+" {
		t.Fatal(s)
	}
	a.indexPage(3, glyphs(pages[3]))
	if s := a.found.status(false); s != "MATCH 1 OF 4" {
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
		a.indexPage(i, glyphs(p))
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
	if a.found.status(false) != "NO MATCH" {
		t.Fatal(a.found.status(false))
	}
}

// A hit broken across lines is selected across them, its hyphen included,
// and the view moves to it only if it is out of view.
func TestShowHit(t *testing.T) {
	a := searchApp("", "", "")
	page := glyphs("over a vege-", "tated bed")
	a.indexPage(0, nil)
	a.indexPage(1, page)
	a.indexPage(2, nil)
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
	return pdf.Text{Glyphs: glyphs(fmt.Sprint("page ", p+1))}, nil
}
func (s textSource) Glyphs(p int) ([]pdf.Glyph, error) {
	*s.order = append(*s.order, indexTask(p))
	return glyphs(fmt.Sprint("page ", p+1)), nil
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
