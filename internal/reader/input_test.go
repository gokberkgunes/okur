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
