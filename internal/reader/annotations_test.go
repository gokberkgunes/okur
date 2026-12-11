package reader

import (
	"math"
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
	a.press("H")
	id := a.record.Highlights[0].ID
	a.selectedID = id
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
