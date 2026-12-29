package reader

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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
	s, _, err := openStore(doc, path)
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
		a.indexGlyphs(i, gs)
	}
	return a
}

// refindFrame draws a frame and then does what the loop does before the next.
func refindFrame(a *App) {
	a.draw(canvas{make([]uint32, 600*400), 600, 400}, 1)
	a.saveFound(time.Now(), func() {})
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
	refindFrame(a)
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
	refindFrame(a)
	if a.refound {
		t.Fatal("sought before the index was whole")
	}
	a.index.ready[1], a.index.left = true, 0
	refindFrame(a)
	if a.refound || a.planned[textTask(1)] != 1 {
		t.Fatal("did not wait for the page's glyphs")
	}
	a.render.done = []result{{task: textTask(1), text: pdf.Text{Glyphs: glyphs("here")}}}
	a.collect()
	a.saveFound(time.Now(), func() {})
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
	refindFrame(a)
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
	refresh := a.refresh
	a.saveFound(time.Now(), func() {})
	if a.record.Highlights[0].Moved || !refresh || !a.dirty {
		t.Fatalf("after the frame: %+v, refresh %v", a.record.Highlights[0], refresh)
	}
}

// pump runs the loop a.refind needs until it is done or frames have passed,
// giving each page asked for its text or error, the last asked for first. It
// returns the pages refind asked for, and the most it did in one frame.
func pump(t *testing.T, a *App, frames int, text func(page int) (pdf.Text, error)) (asked []int, most int) {
	t.Helper()
	for range frames {
		a.draw(canvas{make([]uint32, 600*400), 600, 400}, 1)
		n := 0
		a.render.done = nil
		for _, k := range slices.Backward(a.plan[1]) {
			if k.text {
				page := int(k.tile.Page)
				if slices.Contains(a.finding.left, page) { // not only for the view
					n++
					asked = append(asked, page)
				}
				x, err := text(page)
				a.render.done = append(a.render.done, result{task: k, text: x, err: err})
			}
		}
		most = max(most, n)
		a.collect()
		a.saveFound(time.Now(), func() {})
		if a.refound {
			return asked, most
		}
	}
	t.Fatalf("not done after %d frames, asked for %v", frames, asked)
	return
}

// Highlights on more pages than the cache holds are all found, each page
// asked for once, a few at a time, whatever order they come in.
func TestRefindMoreThanTheCache(t *testing.T) {
	const pages = 40
	var marks []Mark
	var lines [][]string
	for p := range pages {
		lines = append(lines, []string{"some text", fmt.Sprintf("words%02d here", p)})
		// Two on every page, but the first and last few pages, which the
		// view asks for itself.
		if p >= 5 {
			marks = append(marks, Mark{ID: fmt.Sprint("a", p), Page: 1, Text: fmt.Sprintf("words%02d", p), Moved: true},
				Mark{ID: fmt.Sprint("b", p), Page: p, Text: fmt.Sprintf("%02d here", p), Moved: true})
		}
	}
	a := refindApp(t, marks, lines...)
	a.cache = cache{}
	// Padded with the same glyphs on their own line, 5 MB a page: 12 fit.
	pad := make([]pdf.Glyph, 131072)
	for i := range pad {
		pad[i] = pdf.Glyph{Code: 'z', Line: 9}
	}
	text := func(p int) (pdf.Text, error) {
		return pdf.Text{Glyphs: append(glyphs(lines[p]...), pad...)}, nil
	}
	asked, most := pump(t, a, pages, text)
	if len(asked) != pages-5 || most > refindBatch {
		t.Fatalf("asked for %d pages, %d at once", len(asked), most)
	}
	if n := len(a.cache.items); n >= pages-5 {
		t.Fatalf("the cache holds %d pages: nothing was dropped", n)
	}
	r, err := a.store.load()
	if err != nil || len(r.Highlights) != len(marks) {
		t.Fatalf("stored %d: %v", len(r.Highlights), err)
	}
	for i, m := range r.Highlights {
		if m.Moved || m.Page != 5+i/2 || m.ID != marks[i].ID || m.Text != marks[i].Text || len(m.Quads) != 1 || m.Quads[0].UL.Y != 32 {
			t.Fatalf("stored %+v for %+v", m, marks[i])
		}
	}
	if want := fmt.Sprintf("Found in this version: %d highlights", len(marks)); a.msg != want {
		t.Fatalf("message %q", a.msg)
	}
}

// A page that cannot be read keeps its highlights Moved, and the others are
// still found.
func TestRefindUnreadPage(t *testing.T) {
	lines := [][]string{{"x"}, {"x"}, {"x"}, {"x"}, {"one"}, {"two"}, {"x"}}
	a := refindApp(t, []Mark{{ID: "1", Text: "one", Moved: true}, {ID: "2", Text: "two", Moved: true}, {ID: "3", Text: "gone", Moved: true}}, lines...)
	a.cache = cache{}
	asked, _ := pump(t, a, 5, func(p int) (pdf.Text, error) {
		if p == 4 {
			return pdf.Text{}, pdf.PageError("broken")
		}
		return pdf.Text{Glyphs: glyphs(lines[p]...)}, nil
	})
	h := a.record.Highlights
	if len(asked) != 2 || !h[0].Moved || h[1].Moved || !h[2].Moved {
		t.Fatalf("asked for %v, %+v", asked, h)
	}
	if a.msg != "Not found in this version: 2 of 3 highlights (page 5 cannot be read)" {
		t.Fatalf("message %q", a.msg)
	}
}

// What another window changed while the pages came stays: a part deleted
// there does not come back, and a new note and color are kept.
func TestRefindKeepsOtherEdits(t *testing.T) {
	a := refindApp(t, []Mark{
		{ID: "a", Text: "here", Note: "old", Moved: true},
		{ID: "a", Text: "gone soon", Moved: true},
		{ID: "b", Text: "placed there", Moved: true},
	}, []string{"x"}, []string{"x"}, []string{"x"}, []string{"here", "gone soon", "placed there"})
	a.cache = cache{}
	refindFrame(a)
	if a.finding == nil || a.refound {
		t.Fatal("did not wait")
	}
	placed := Mark{ID: "b", Page: 3, Text: "placed there", Note: "theirs"}
	if _, err := a.store.Save(Place{}, func(r *Record) {
		r.Highlights = []Mark{r.Highlights[0], placed}
		r.Highlights[0].Note, r.Highlights[0].Color = "new", 2
	}); err != nil {
		t.Fatal(err)
	}
	pump(t, a, 3, func(int) (pdf.Text, error) {
		return pdf.Text{Glyphs: glyphs("here", "gone soon", "placed there")}, nil
	})
	r, err := a.store.load()
	if err != nil || len(r.Highlights) != 2 {
		t.Fatalf("stored %+v: %v", r.Highlights, err)
	}
	if m := r.Highlights[0]; m.Moved || m.Page != 3 || m.Note != "new" || m.Color != 2 {
		t.Fatalf("stored %+v", m)
	}
	if !reflect.DeepEqual(r.Highlights[1], placed) || a.msg != "Found in this version: 1 highlights" {
		t.Fatalf("stored %+v, %q", r.Highlights[1], a.msg)
	}
}

// If the places found cannot be saved they are kept and saved later, with
// nothing looked for again, and the status line says so once.
func TestRefindSaveRetries(t *testing.T) {
	a := refindApp(t, []Mark{{ID: "a", Text: "here", Moved: true}}, []string{"here"})
	good := a.store
	a.store.file = filepath.Join(t.TempDir(), "gone", "a.json")
	wake := func() {}
	t0 := time.Now()
	a.draw(canvas{make([]uint32, 600*400), 600, 400}, 1)
	a.saveFound(t0, wake)
	if !strings.Contains(a.msg, "no such file") || a.refound || !a.record.Highlights[0].Moved || !a.saveTimer.Stop() {
		t.Fatalf("no failure: %q", a.msg)
	}
	a.msg, a.cache = "other", cache{}
	a.saveFound(t0.Add(saveDelay), wake)
	if a.msg != "other" || !a.saveTimer.Stop() {
		t.Fatalf("second failure: %q", a.msg)
	}
	a.store = good
	a.saveFound(t0.Add(2*saveDelay-1), wake) // too early
	if a.refound {
		t.Fatal("tried again at once")
	}
	a.saveFound(t0.Add(2*saveDelay), wake)
	if r, err := good.load(); err != nil || r.Highlights[0].Moved || !a.refound || a.finding != nil {
		t.Fatalf("stored %+v: %v", r.Highlights, err)
	}
}
