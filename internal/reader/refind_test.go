package reader

import (
	"os"
	"path/filepath"
	"testing"

	"okur/internal/pdf"
)

// refindApp shows pages of text lines, all indexed, with a reading state in
// a temporary directory holding marks.
func refindApp(t *testing.T, marks []Mark, pages ...[]string) *App {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "paper.pdf")
	if err := os.WriteFile(path, []byte("new version"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	s, _, err := OpenStore(doc, path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Save(Place{}, func(r *Record) { r.Highlights = marks })
	if err != nil {
		t.Fatal(err)
	}
	a := searchApp(make([]string, len(pages))...)
	a.store, a.record, a.render = s, r, newRenderer()
	for i, lines := range pages {
		gs := glyphs(lines...)
		a.cache.add(result{task: textTask(i), text: pdf.Text{Glyphs: gs}})
		a.indexPage(i, pdf.SearchText(gs))
	}
	return a
}

func TestRefindHighlights(t *testing.T) {
	quad := func(x, y float32) []pdf.Quad {
		return []pdf.Quad{{UL: pdf.Point{X: x, Y: y}, UR: pdf.Point{X: x + 5, Y: y}, LL: pdf.Point{X: x, Y: y + 10}, LR: pdf.Point{X: x + 5, Y: y + 10}}}
	}
	a := refindApp(t, []Mark{
		// Broken across lines in the old version, whole in the new.
		{ID: "a", Page: 2, Text: "vege-\ntated", Note: "kept", Color: 2, Moved: true, Quads: quad(10, 20)},
		// Twice on its page: the one nearest its old place.
		{ID: "b", Page: 1, Text: "bed", Moved: true, Quads: quad(40, 32)},
		{ID: "c", Page: 0, Text: "words long gone", Moved: true},
		// A box stays a box.
		{ID: "d", Page: 0, Text: "first line\nsecond line", Moved: true, Quads: quad(0, 0)},
		{ID: "e", Page: 0, Text: "nothing", Quads: quad(10, 20)},
	},
		[]string{"nothing to see", "first line", "second line"},
		[]string{"bed flow over vege-", "tated bed"},
		[]string{"vegetated land"},
	)
	c := canvas{make([]uint32, 600*400), 600, 400}
	a.draw(c, 1)
	got := map[string]Mark{}
	for _, m := range a.record.Highlights {
		got[m.ID] = m
	}
	if m := got["a"]; m.Moved || m.Page != 2 || m.Text != "vegetated" || m.Note != "kept" || m.Color != 2 || len(m.Quads) != 1 {
		t.Errorf("a: %+v", m)
	}
	if m := got["b"]; m.Moved || m.Page != 1 || m.Quads[0].UL != (pdf.Point{X: 40, Y: 32}) {
		t.Errorf("b: %+v", m)
	}
	if m := got["c"]; !m.Moved {
		t.Errorf("c was found: %+v", m)
	}
	if m := got["d"]; m.Moved || len(m.Quads) != 1 || m.Quads[0] != box(selectText(glyphs("nothing to see", "first line", "second line"), 14, 34, 0).Quads) {
		t.Errorf("d: %+v", m)
	}
	if m := got["e"]; m.Moved || m.Page != 0 {
		t.Errorf("e: %+v", m)
	}
	if a.msg != "Not found in this version: 1 of 4 highlights" {
		t.Errorf("message %q", a.msg)
	}
	// Saved: the next window sees them placed.
	r, err := a.store.load()
	if err != nil || len(r.Highlights) != 5 || r.Highlights[0].Moved || !r.Highlights[2].Moved {
		t.Fatalf("saved %+v, %v", r.Highlights, err)
	}
}

// Marks wait for the whole index, and for the glyphs of their new pages.
func TestRefindWaits(t *testing.T) {
	a := refindApp(t, []Mark{{ID: "a", Page: 0, Text: "here", Moved: true}}, []string{"x"}, []string{"here"})
	delete(a.cache.items, textTask(1))
	a.index.ready[1], a.index.left = false, 1
	c := canvas{make([]uint32, 600*400), 600, 400}
	a.draw(c, 1)
	if a.refound {
		t.Fatal("sought before the index was whole")
	}
	a.index.ready[1], a.index.left = true, 0
	a.draw(c, 1)
	if a.refound || a.planned[textTask(1)] != 1 {
		t.Fatal("did not wait for the page's glyphs")
	}
	a.cache.add(result{task: textTask(1), text: pdf.Text{Glyphs: glyphs("here")}})
	a.draw(c, 1)
	if !a.refound || a.record.Highlights[0].Moved {
		t.Fatalf("not placed: %+v", a.record.Highlights)
	}
}

// Marks in a new version are found by their line's text, as highlights are.
func TestRefindMarks(t *testing.T) {
	a := refindApp(t, nil, []string{"one"}, []string{"intro", "the marked line"})
	old := pdf.Quad{UL: pdf.Point{X: 10, Y: 20}, UR: pdf.Point{X: 50, Y: 20}, LL: pdf.Point{X: 10, Y: 30}, LR: pdf.Point{X: 50, Y: 30}}
	r, err := a.store.Save(Place{}, func(r *Record) {
		r.Bookmarks = []Bookmark{{Key: "a", Page: 0, Y: 20, Line: old, Text: "the marked line", Moved: true}, {Key: "b", Text: "gone", Moved: true}}
	})
	if err != nil {
		t.Fatal(err)
	}
	a.record = r
	a.draw(canvas{make([]uint32, 600*400), 600, 400}, 1)
	b := a.record.Bookmarks[0]
	if b.Moved || b.Page != 1 || b.Y != 32 || b.Key != "a" || !a.record.Bookmarks[1].Moved {
		t.Fatalf("marks %+v", a.record.Bookmarks)
	}
	if a.msg != "Not found in this version: 1 of 2 marks" {
		t.Fatalf("message %q", a.msg)
	}
}

// A much shorter version has no page near the old one: the text is sought
// on every page, from the nearest.
func TestRefindPageInShorterVersion(t *testing.T) {
	a := searchApp("1", "2")
	a.index.size(2)
	a.index.text = []string{"p1 first", "p2 first"}
	for _, c := range []struct{ old, want int }{{7, 0}, {2, 0}, {1, 0}, {0, 0}} {
		if got := a.refindPage(Mark{Page: c.old, Text: "p1 first"}); got != c.want {
			t.Errorf("old page %d: found on %d", c.old+1, got)
		}
	}
	a.index.text = []string{"same", "same"}
	if got := a.refindPage(Mark{Page: 9, Text: "same"}); got != 1 {
		t.Errorf("text on both pages, old page 10: found on %d, want the nearer 2", got+1)
	}
	if got := a.refindPage(Mark{Page: 0, Text: "absent"}); got != -1 {
		t.Errorf("absent text found on %d", got+1)
	}
}

// The index completing in an idle window asks for a frame, which finds the
// highlights again, and that frame asks for one more to show them.
func TestRefindWhileIdle(t *testing.T) {
	a := refindApp(t, []Mark{{ID: "a", Page: 0, Text: "bed", Moved: true}}, []string{"a bed"})
	if !a.dirty {
		t.Fatal("the whole index asked for no frame")
	}
	a.draw(canvas{make([]uint32, 600*400), 600, 400}, 1)
	if a.record.Highlights[0].Moved || !a.refresh {
		t.Fatalf("after the frame: %+v, refresh %v", a.record.Highlights[0], a.refresh)
	}
}
