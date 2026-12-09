package reader

import (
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
