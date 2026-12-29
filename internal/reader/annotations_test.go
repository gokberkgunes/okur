package reader

import (
	"math"
	"reflect"
	"slices"
	"testing"

	"okur/internal/config"
	"okur/internal/pdf"
)

// noteApp shows one page with a highlight at (10, 20)-(60, 30) whose note is
// note.
func noteApp(note string) (*App, canvas) {
	a := newApp([]pdf.Size{{W: 600, H: 800}}, Store{}, Record{Place: Place{Zoom: 1}, Highlights: []Mark{{
		ID: "n", Page: 0, Note: note, Quads: []pdf.Quad{{UL: pdf.Point{X: 10, Y: 20}, UR: pdf.Point{X: 60, Y: 20}, LL: pdf.Point{X: 10, Y: 30}, LR: pdf.Point{X: 60, Y: 30}}},
	}}}, config.Default())
	return a, canvas{make([]uint32, 600*400), 600, 400}
}

func TestNoteShowsOnThePage(t *testing.T) {
	bar := 0xff000000 | config.Default().Bar
	a, c := noteApp("look at this")
	a.mx, a.my = 300, 300
	a.draw(c, 1)
	if c.pix[17*600+7] != bar {
		t.Fatal("no mark on a highlight with a note")
	}
	// The note's box starts its padding under the highlight.
	box := (30+a.ui().pad+2)*600 + 12
	if c.pix[box] == bar {
		t.Fatal("note shown with nothing selected or pointed at")
	}
	// Under the pointer, or selected, the note shows under the highlight.
	a.mx, a.my = 30, 25
	a.draw(c, 1)
	if c.pix[box] != bar {
		t.Fatal("pointed-at note not shown")
	}
	a.mx, a.my = 300, 300
	a.selectedID = "n"
	a.draw(c, 1)
	if c.pix[box] != bar {
		t.Fatal("selected note not shown")
	}
	a, c = noteApp("")
	a.mx, a.my = 30, 25
	a.draw(c, 1)
	if c.pix[17*600+7] == bar || c.pix[box] == bar {
		t.Fatal("a highlight without a note shows one")
	}
}

func TestHighlightColors(t *testing.T) {
	a := App{}
	a.useConfig(config.Default())
	a.cfg.Highlights = []uint32{1, 2, 3}
	if a.highlightColor(Mark{Color: 4}) != 2 {
		t.Fatal("a color past the list should wrap")
	}
}

// gh lists the highlights in paper order, one per highlight even across
// pages; the page follows the cursor and selects it; d deletes it; those
// not in this version come last.
func TestHighlightList(t *testing.T) {
	a := markApp(t)
	q := func(y float32) []pdf.Quad {
		return []pdf.Quad{{UL: pdf.Point{X: 10, Y: y}, UR: pdf.Point{X: 50, Y: y}, LL: pdf.Point{X: 10, Y: y + 10}, LR: pdf.Point{X: 50, Y: y + 10}}}
	}
	if _, err := a.store.Save(a.l.place(a.zoom), func(r *Record) {
		r.Highlights = []Mark{
			{ID: "late", Page: 2, Text: "p3 first", Quads: q(20)},
			{ID: "gone", Page: 0, Text: "old text", Quads: q(20), Moved: true},
			{ID: "two", Page: 1, Text: "p2 third", Quads: q(44), Note: "why"},
			{ID: "two", Page: 2, Text: "p3 second", Quads: q(32)},
			{ID: "early", Page: 0, Text: "p1 sec-\nond", Quads: q(32), Color: 1},
		}
	}); err != nil {
		t.Fatal(err)
	}
	a.record, _ = a.store.load()
	a.press("gh")
	if a.panel.kind != highlightPanel {
		t.Fatal("gh did not open the highlights")
	}
	rows := a.rows(0, a.entries())
	var got []string
	for _, r := range rows {
		got = append(got, r.page+" "+r.text)
	}
	want := []string{"p.1 p1 second", "p.2 p2 third p3 second  — why", "p.3 p3 first", "p.? old text"}
	if !slices.Equal(got, want) {
		t.Fatalf("rows %q", got)
	}
	c := canvas{make([]uint32, 600*400), 600, 400}
	a.draw(c, 1)
	if !slices.Contains(c.pix, 0xff000000|a.highlightColor(Mark{Color: 1})) {
		t.Fatal("no highlight color in the list")
	}
	a.press("gg")
	a.press("j")
	if a.selectedID != "two" || a.l.pageAt(float64(a.l.height)/4) != 1 {
		t.Fatalf("cursor on %q, page %d", a.selectedID, a.l.pageAt(float64(a.l.height)/4))
	}
	a.press("d")
	if a.entries() != 3 || slices.ContainsFunc(a.record.Highlights, func(m Mark) bool { return m.ID == "two" }) {
		t.Fatal("d did not delete both parts")
	}
	a.press("G")
	a.handle(typed(0xff0d, 0)) // Return on one not in this version: the list stays
	if a.panel.kind != highlightPanel {
		t.Fatal("jumped to a highlight not in this version")
	}
	a.press("gg")
	from := a.panel.from
	a.handle(typed(0xff1b, 0))
	if a.panel.kind != noPanel || a.l.place(a.zoom) != from || a.selectedID != "" {
		t.Fatal("Escape did not go back")
	}
	// u brings both parts back, saved and selected; then nothing.
	a.press("u")
	saved, _ := a.store.load()
	if a.selectedID != "two" || len(saved.Highlights) != 5 || a.msg != "Highlight restored" {
		t.Fatalf("undo: selected %q, %d saved, %q", a.selectedID, len(saved.Highlights), a.msg)
	}
	a.handle(typed('z', 1))
	if a.msg != "Nothing to undo" || len(a.record.Highlights) != 5 {
		t.Fatalf("second undo: %q", a.msg)
	}
}

func TestUndo(t *testing.T) {
	a := markApp(t)
	q := []pdf.Quad{{UL: pdf.Point{X: 10, Y: 20}, UR: pdf.Point{X: 50, Y: 20}, LL: pdf.Point{X: 10, Y: 30}, LR: pdf.Point{X: 50, Y: 30}}}
	a.selection = []Mark{{Page: 0, Text: "a", Quads: q}}
	a.note = "another's"
	a.press("H")
	id := a.record.Highlights[0].ID
	if a.selectedID != id || a.note != "" {
		t.Fatalf("new highlight %q: selected %q, note %q", id, a.selectedID, a.note)
	}
	a.press("c")
	a.note = "why"
	a.changeMark('e')
	if m := a.record.Highlights[0]; m.Color != 1 || m.Note != "why" {
		t.Fatalf("changed %+v", m)
	}
	a.press("u") // the note
	if m := a.record.Highlights[0]; m.Color != 1 || m.Note != "" {
		t.Fatalf("after one undo %+v", m)
	}
	a.press("u") // the color
	if m := a.record.Highlights[0]; m.Color != 0 || a.selectedID != id {
		t.Fatalf("after two undos %+v", m)
	}
	a.press("u") // the highlight itself
	if saved, _ := a.store.load(); len(saved.Highlights) != 0 || a.selectedID != "" || a.msg != "Highlight removed" {
		t.Fatalf("after three undos %d saved, %q", len(saved.Highlights), a.msg)
	}
	// 150, then Ctrl+z, still zooms.
	a.press("150")
	a.handle(typed('z', 1))
	if math.Abs(a.l.scale/a.l.dpi-1.5) > 1e-9 || a.msg != "Highlight removed" {
		t.Fatalf("150 ctrl+z: scale %v, %q", a.l.scale/a.l.dpi, a.msg)
	}
}

// Undo takes back only what this window changed: another window's edits to
// the same highlight stay, and one that stands in the way stops the undo,
// which can be tried again.
func TestUndoKeepsOtherWindowsEdits(t *testing.T) {
	quads := func(y float32) []pdf.Quad {
		return []pdf.Quad{{UL: pdf.Point{X: 10, Y: y}, UR: pdf.Point{X: 50, Y: y}, LL: pdf.Point{X: 10, Y: y + 10}, LR: pdf.Point{X: 50, Y: y + 10}}}
	}
	// open is a window on a highlight of two parts with another before,
	// between and after them, and the other window's store.
	open := func(t *testing.T) (*App, Store) {
		a := markApp(t)
		other := Store{a.store.file, a.store.path}
		r, err := other.Save(Place{}, func(r *Record) {
			r.Highlights = []Mark{
				{ID: "x", Page: 0, Text: "x", Quads: quads(20)},
				{ID: "two", Page: 1, Text: "head", Note: "old", Quads: quads(44)},
				{ID: "y", Page: 1, Text: "y", Quads: quads(20)},
				{ID: "two", Page: 2, Text: "tail", Note: "old", Color: 1, Quads: quads(20)},
				{ID: "z", Page: 3, Text: "z", Quads: quads(20)},
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		a.record, a.selectedID, a.note = r, "two", "old"
		return a, other
	}
	load := func(t *testing.T, s Store) []Mark {
		t.Helper()
		r, err := s.load()
		if err != nil {
			t.Fatal(err)
		}
		return r.Highlights
	}
	edit := func(t *testing.T, s Store, f func(*Record)) {
		t.Helper()
		if _, err := s.Save(Place{}, f); err != nil {
			t.Fatal(err)
		}
	}
	each := func(f func(*Mark)) func(*Record) {
		return func(r *Record) {
			for i := range r.Highlights {
				if r.Highlights[i].ID == "two" {
					f(&r.Highlights[i])
				}
			}
		}
	}
	note := func(a *App, s string) {
		a.note = s
		a.changeMark('e')
	}

	t.Run("another field", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			change func(*App)
			other  func(*Mark)
		}{
			{"color", func(a *App) { a.press("c") }, func(m *Mark) { m.Note, m.Quads = "theirs", quads(80) }},
			{"note", func(a *App) { note(a, "mine") }, func(m *Mark) { m.Color, m.Quads = 2, quads(80) }},
		} {
			a, other := open(t)
			want := Record{Highlights: load(t, other)}
			each(c.other)(&want)
			c.change(a)
			edit(t, other, each(c.other))
			a.press("u")
			if got := load(t, other); !reflect.DeepEqual(got, want.Highlights) {
				t.Fatalf("%s: %+v, want %+v", c.name, got, want.Highlights)
			}
			if len(a.undo) != 0 || a.msg != "Highlight restored" || a.selectedID != "two" || a.note != want.Highlights[1].Note {
				t.Fatalf("%s: %d to undo, %q, note %q", c.name, len(a.undo), a.msg, a.note)
			}
		}
	})

	t.Run("conflict", func(t *testing.T) {
		create := func(a *App) {
			a.selection = []Mark{{Page: 0, Text: "new", Quads: quads(32)}}
			a.press("H")
			a.selectedID = a.undo[0].id
		}
		last := func(f func(*Mark)) func(*Record) {
			return func(r *Record) { f(&r.Highlights[len(r.Highlights)-1]) }
		}
		dropTail := func(r *Record) { r.Highlights = slices.Delete(r.Highlights, 3, 4) }
		for _, c := range []struct {
			name   string
			change func(*App)
			other  func(*Record)
		}{
			{"same color", func(a *App) { a.press("c") }, each(func(m *Mark) { m.Color = 3 })},
			{"one part's color", func(a *App) { a.press("c") }, func(r *Record) { r.Highlights[3].Color = 3 }},
			{"same note", func(a *App) { note(a, "mine") }, each(func(m *Mark) { m.Note = "theirs" })},
			{"color, part gone", func(a *App) { a.press("c") }, dropTail},
			{"note, part gone", func(a *App) { note(a, "mine") }, dropTail},
			{"color, all gone", func(a *App) { a.press("c") }, func(r *Record) {
				r.Highlights = slices.DeleteFunc(r.Highlights, func(m Mark) bool { return m.ID == "two" })
			}},
			{"new, noted", create, last(func(m *Mark) { m.Note = "theirs" })},
			{"new, gone", create, func(r *Record) { r.Highlights = r.Highlights[:len(r.Highlights)-1] }},
			{"deleted, back", func(a *App) { a.changeMark('d') }, func(r *Record) {
				r.Highlights = append(r.Highlights, Mark{ID: "two", Note: "theirs"})
			}},
		} {
			a, other := open(t)
			c.change(a)
			mine := load(t, other)
			edit(t, other, c.other)
			theirs := load(t, other)
			a.press("u")
			if got := load(t, other); !reflect.DeepEqual(got, theirs) {
				t.Fatalf("%s: undo changed %+v to %+v", c.name, theirs, got)
			}
			if len(a.undo) != 1 || a.msg != "Not undone: another window changed this highlight" || !reflect.DeepEqual(a.record.Highlights, theirs) {
				t.Fatalf("%s: %d to undo, %q", c.name, len(a.undo), a.msg)
			}
			// Once the other window's change is gone, the undo works.
			edit(t, other, func(r *Record) { r.Highlights = mine })
			a.press("u")
			if len(a.undo) != 0 || a.msg == "Not undone: another window changed this highlight" {
				t.Fatalf("%s: retried: %d to undo, %q", c.name, len(a.undo), a.msg)
			}
		}
	})

	t.Run("all the way back", func(t *testing.T) {
		a, other := open(t)
		was := load(t, other)
		a.press("cc")
		note(a, "mine")
		a.changeMark('d')
		edit(t, other, func(r *Record) { r.Highlights[0].Note = "theirs" })
		a.press("u")
		if got := load(t, other); len(got) != 5 || got[3].Text != "head" || got[4].Text != "tail" || got[4].Note != "mine" {
			t.Fatalf("deleted parts not back: %+v", got)
		}
		a.press("uuu")
		// The deleted parts came back last; the rest is as it was.
		was[0].Note = "theirs"
		want := []Mark{was[0], was[2], was[4], was[1], was[3]}
		if got := load(t, other); !reflect.DeepEqual(got, want) || len(a.undo) != 0 {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}
