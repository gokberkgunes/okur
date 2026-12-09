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
		a.indexPage(i, gs)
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
	if a.msg != "Highlights not found in this version: 1 of 4" {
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
