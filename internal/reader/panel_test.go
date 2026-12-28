package reader

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"okur/internal/display"
	"okur/internal/pdf"
)

// outlineApp is four pages 800 high in a window 400 high, with an outline.
func outlineApp() *App {
	a := searchApp("1", "2", "3", "4")
	a.ready, a.render, a.zoom = true, newRenderer(), 1
	a.outline, a.outlined = []pdf.Entry{
		{Level: 0, Page: 0, Title: "Introduction"},
		{Level: 0, Page: 1, Y: 100, Title: "Methods"},
		{Level: 1, Page: 2, Y: 300, Title: "Flume"},
		{Level: 0, Page: -1, Title: "Code on the web"},
	}, true
	return a
}

func TestOutlinePanel(t *testing.T) {
	a := outlineApp()
	a.l.scroll = a.l.tops[1] + 200 // in Methods
	key := func(k int) { a.handle(typed(k, 0)) }
	key('t')
	if a.panel.kind != outlinePanel || a.panel.at != 1 {
		t.Fatalf("t opened %+v", a.panel)
	}
	c := canvas{make([]uint32, 600*400), 600, 400}
	a.draw(c, 1)
	key('j')
	key(0xff0d)
	if a.panel.kind != noPanel || a.l.scroll != a.l.tops[2]+300 {
		t.Fatalf("Return: panel %+v, scroll %v", a.panel, a.l.scroll)
	}
	key(0xff08) // back where the outline was opened
	if a.l.scroll != a.l.tops[1]+200 {
		t.Fatal("the jump left no way back")
	}
	key('t')
	key('G')
	key(0xff0d)
	if a.panel.kind != outlinePanel || a.msg != "Not in this document: Code on the web" {
		t.Fatalf("an entry leading nowhere: %+v %q", a.panel, a.msg)
	}
	key(0xff1b)
	if a.panel.kind != noPanel {
		t.Fatal("Escape left the panel open")
	}
	// A click opens the entry under it.
	key('t')
	b, u := a.box(), a.ui()
	a.handle(display.Event{Kind: display.Press, Key: display.LeftButton, X: float64(b.x + b.pad), Y: float64(b.first + u.step + u.line/2)})
	if a.panel.kind != noPanel || a.l.scroll != a.l.tops[1]+100 {
		t.Fatalf("click: panel %+v, scroll %v", a.panel, a.l.scroll)
	}
	key('t')
	key('t')
	if a.panel.kind != noPanel {
		t.Fatal("t did not close the outline")
	}
}

func TestOutlineComesFromTheWorker(t *testing.T) {
	a := searchApp("1", "2")
	a.render = newRenderer()
	c := canvas{make([]uint32, 600*400), 600, 400}
	a.draw(c, 1)
	if _, ok := a.planned[outlineTask]; !ok {
		t.Fatal("outline not asked for")
	}
	a.render.finish(result{task: outlineTask, outline: []pdf.Entry{{Title: "One"}}})
	a.collect()
	a.draw(c, 1)
	if !a.outlined || len(a.outline) != 1 {
		t.Fatal("outline not kept")
	}
	if _, ok := a.planned[outlineTask]; ok {
		t.Fatal("outline asked for again")
	}
}

// The highlights list is built once and again after every save: a new, a
// changed, a deleted and a moved highlight show, also when their number
// stays, and the box fits them.
func TestHighlightListFollowsTheRecord(t *testing.T) {
	a := markApp(t)
	q := func(y float32) []pdf.Quad {
		return []pdf.Quad{{UL: pdf.Point{X: 10, Y: y}, UR: pdf.Point{X: 50, Y: y}, LL: pdf.Point{X: 10, Y: y + 10}, LR: pdf.Point{X: 50, Y: y + 10}}}
	}
	edit := func(f func(r *Record)) {
		t.Helper()
		if _, ok := a.save(f); !ok {
			t.Fatal(a.msg)
		}
	}
	edit(func(r *Record) {
		r.Highlights = []Mark{
			{ID: "b", Page: 1, Text: "ikin-\nci", Quads: q(20)},
			{ID: "a", Page: 0, Text: "first", Quads: q(20)},
			{ID: "b", Page: 2, Text: "part", Quads: q(20)},
		}
	})
	a.press("gh")
	check := func(what string, want ...string) {
		t.Helper()
		var got []string
		for _, r := range a.rows(0, a.entries()) {
			got = append(got, r.page+" "+r.text)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: rows %q, want %q", what, got, want)
		}
		if !reflect.DeepEqual(a.highlights(), listHighlights(a.record.Highlights)) {
			t.Fatalf("%s: an old list", what)
		}
		b := a.box()
		a.panel.widths = widths{}
		if fresh := a.box(); b != fresh {
			t.Fatalf("%s: box %+v, want %+v", what, b, fresh)
		}
	}
	check("opened", "p.1 first", "p.2 ikinci part")
	if hs := a.highlights(); &hs[0] != &a.highlights()[0] {
		t.Fatal("the list is built again with nothing changed")
	}
	long := strings.Repeat("a long note ", 5)
	edit(func(r *Record) { r.Highlights[1].Note = long })
	check("a note", "p.1 first  — "+long, "p.2 ikinci part")
	edit(func(r *Record) { r.Highlights[1].Note = "" })
	check("no note", "p.1 first", "p.2 ikinci part")
	edit(func(r *Record) { r.Highlights[1].Moved = true })
	check("moved", "p.2 ikinci part", "p.? first")
	if title := a.panelTitle(); title != "HIGHLIGHTS 2    1 not found in this version" {
		t.Fatalf("title %q", title)
	}
	edit(func(r *Record) { r.Highlights[1].Moved, r.Highlights[1].Page = false, 3 })
	check("found again", "p.2 ikinci part", "p.4 first")
	edit(func(r *Record) { r.Highlights[1] = Mark{ID: "c", Page: 0, Text: "other", Quads: q(20)} })
	check("replaced", "p.1 other", "p.2 ikinci part")
	a.press("gg")
	a.press("d")
	check("deleted", "p.2 ikinci part")
	a.undoChange()
	check("undone", "p.1 other", "p.2 ikinci part")
}

// The tabs list's box is measured over all tabs, whatever is typed.
func TestTabsBoxKeepsItsWidth(t *testing.T) {
	a := outlineApp()
	a.tabList = []tabInfo{{"/x/short.pdf", 1, 2}, {"/x/" + strings.Repeat("long", 12) + ".pdf", 3, 40}}
	a.openPanel(tabsPanel)
	want := a.box().w
	for _, query := range []string{"short", "zzz", ""} {
		a.panel.query, a.panel.widths = query, widths{}
		if got := a.box().w; got != want || a.panel.query != query {
			t.Fatalf("%q typed: width %d, want %d, query %q", query, got, want, a.panel.query)
		}
	}
}
