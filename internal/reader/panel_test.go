package reader

import (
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
	key(0xff09)
	if a.panel.kind != outlinePanel || a.panel.at != 1 {
		t.Fatalf("Tab opened %+v", a.panel)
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
	// A click opens the entry under it: rows start 28 pixels down, 12 apart.
	key(0xff09)
	u := a.ui()
	a.handle(display.Event{Kind: display.Press, Key: display.LeftButton, X: 50, Y: float64(panelFirst(u) + u.step + u.line/2)})
	if a.panel.kind != noPanel || a.l.scroll != a.l.tops[1]+100 {
		t.Fatalf("click: panel %+v, scroll %v", a.panel, a.l.scroll)
	}
	key(0xff09)
	key(0xff09)
	if a.panel.kind != noPanel {
		t.Fatal("Tab did not close the outline")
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
