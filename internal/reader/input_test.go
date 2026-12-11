package reader

import (
	"testing"

	"okur/internal/display"
	"okur/internal/pdf"
)

// click presses and releases button at (x, y), far from the last click.
func click(a *App, button int, x, y float64) {
	a.lastClick = a.lastClick.AddDate(-1, 0, 0)
	a.handle(display.Event{Kind: display.Press, Key: button, X: x, Y: y})
	a.handle(display.Event{Kind: display.Release, Key: button, X: x, Y: y})
}

func TestExternalLinks(t *testing.T) {
	a := searchApp("x")
	a.ready = true
	var opened []string
	a.open = func(uri string) error { opened = append(opened, uri); return nil }
	link := func(x float32, uri string) pdf.Link {
		return pdf.Link{X0: x, Y0: 0, X1: x + 50, Y1: 20, Page: -1, URI: uri}
	}
	a.cache.add(result{task: textTask(0), text: pdf.Text{Links: []pdf.Link{
		link(0, "https://example.org/paper"), link(100, "file:///etc/passwd"),
		link(200, "javascript:alert(1)"), link(300, "HTTP://example.org/old"),
	}}})
	// Pointing at a link shows where it goes before any click.
	a.handle(display.Event{Kind: display.Motion, X: 110, Y: 10})
	if a.hover == nil || a.hover.URI != "file:///etc/passwd" {
		t.Fatalf("hover %+v", a.hover)
	}
	click(a, display.LeftButton, 10, 10)
	click(a, display.LeftButton, 110, 10)
	click(a, display.LeftButton, 210, 10)
	click(a, display.LeftButton, 310, 10)
	if len(opened) != 2 || opened[0] != "https://example.org/paper" || opened[1] != "HTTP://example.org/old" {
		t.Fatalf("opened %q", opened)
	}
	click(a, display.LeftButton, 110, 10)
	if a.msg != "Not opened: file:///etc/passwd" {
		t.Fatalf("message %q", a.msg)
	}
	// A right click shows the address without opening it.
	click(a, display.RightButton, 10, 10)
	if len(opened) != 2 || a.msg != "https://example.org/paper" || a.preview != nil {
		t.Fatalf("right click: opened %q, message %q", opened, a.msg)
	}
}

func TestBoxSelection(t *testing.T) {
	for _, start := range []struct {
		button, mods int
	}{{display.RightButton, 0}, {display.LeftButton, 1}, {display.LeftButton, 2}} {
		a := searchApp("x")
		a.ready = true
		a.cache.add(result{task: textTask(0), text: pdf.Text{Glyphs: glyphs("left col  right col", "more left more right")}})
		a.handle(display.Event{Kind: display.Press, Key: start.button, Mods: start.mods, X: 8, Y: 18})
		a.handle(display.Event{Kind: display.Motion, Mods: start.mods, X: 57, Y: 45})
		a.handle(display.Event{Kind: display.Release, Key: start.button, Mods: start.mods, X: 57, Y: 45})
		if len(a.selection) != 1 || len(a.selection[0].Quads) != 1 || a.selectedText() != "left col more left" {
			t.Fatalf("button %d, mods %d: %q", start.button, start.mods, a.selectedText())
		}
	}
}

func TestRightClickKeepsSelection(t *testing.T) {
	a := searchApp("x")
	a.ready = true
	a.selection = []Mark{{Page: 0, Text: "kept"}}
	a.handle(display.Event{Kind: display.Press, Key: display.RightButton, X: 300, Y: 300})
	if a.selectedText() != "kept" {
		t.Fatal("a right press dropped the selection")
	}
}

// A copy joins lines as search does: a word broken by a hyphen comes whole,
// other lines and pages join with a space.
func TestCopyJoinsLines(t *testing.T) {
	a := searchApp("", "")
	one := glyphs("Flow over a vege-", "tated bed and")
	two := glyphs("  a drag  ")
	a.selection = []Mark{selectText(one, 5, len(one)-1, 0), selectText(two, 0, len(two)-1, 1)}
	if got := a.selectedText(); got != "over a vegetated bed and a drag" {
		t.Fatalf("copied %q", got)
	}
}
