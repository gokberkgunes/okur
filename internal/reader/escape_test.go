package reader

import (
	"testing"

	"okur/internal/display"
	"okur/internal/pdf"
)

// Escape closes only the top thing; the search under it goes last, with its
// current hit.
func TestEscapeClosesTop(t *testing.T) {
	setup := func() *App {
		a := refindApp(t, []Mark{{ID: "h", Note: "saved"}}, []string{"a flow"}, []string{"flow"})
		a.ready = true
		a.l.rebuild(600, 400, 1, 1, 0)
		a.press("/flow")
		a.handle(typed(0xff0d, 0))
		a.showHit()
		if a.found.total != 2 || len(a.selection) != 1 {
			t.Fatalf("search: %d hits, selection %v", a.found.total, a.selection)
		}
		return a
	}
	esc := func(a *App) { a.handle(typed(escape, 0)) }
	for name, c := range map[string]struct {
		open   func(*App)
		opened func(*App) bool
	}{
		"count":    {func(a *App) { a.press("3") }, func(a *App) bool { return a.digits != "" }},
		"sequence": {func(a *App) { a.press("g") }, func(a *App) bool { return a.prefix != "" }},
		"query":    {func(a *App) { a.press("/other") }, func(a *App) bool { return a.editing }},
		"list":     {func(a *App) { a.press("b") }, func(a *App) bool { return a.panel.kind != noPanel }},
		"waiting":  {func(a *App) { a.smart = &smartJump{} }, func(a *App) bool { return a.smart != nil }},
		"preview":  {func(a *App) { a.preview = &pdf.Link{Page: 1} }, func(a *App) bool { return a.preview != nil }},
		"message":  {func(a *App) { a.msg = "Copied" }, func(a *App) bool { return a.msg != "" }},
		"highlight": {func(a *App) { a.selectedID, a.msg = "h", "e note" }, func(a *App) bool {
			return a.selectedID != "" || a.msg != ""
		}},
	} {
		a := setup()
		c.open(a)
		if !c.opened(a) {
			t.Fatalf("%s: not opened", name)
		}
		esc(a)
		if c.opened(a) || a.found.query != "flow" || len(a.selection) != 1 {
			t.Errorf("%s: open %v, search %q, selection %v", name, c.opened(a), a.found.query, a.selection)
		}
		esc(a)
		if a.found.query != "" || a.selection != nil {
			t.Errorf("%s: the second Escape left search %q, selection %v", name, a.found.query, a.selection)
		}
	}

	// Text the user selects goes before the search.
	a := setup()
	a.handle(display.Event{Kind: display.Press, Key: display.LeftButton, X: 12, Y: 25})
	a.handle(display.Event{Kind: display.Motion, X: 40, Y: 25})
	a.handle(display.Event{Kind: display.Release, Key: display.LeftButton, X: 40, Y: 25})
	if len(a.selection) == 0 {
		t.Fatal("nothing selected")
	}
	esc(a)
	if a.selection != nil || a.found.query != "flow" {
		t.Fatalf("selection %v, search %q", a.selection, a.found.query)
	}

	// A preview over a selected highlight whose note is edited: one each.
	a = setup()
	a.selectedID, a.note = "h", "saved"
	a.preview = &pdf.Link{Page: 1}
	a.press("e")
	a.press("x")
	esc(a)
	if a.editingNote || a.note != "saved" || a.preview == nil || a.selectedID != "h" {
		t.Fatalf("note: editing %v, %q, preview %v, selected %q", a.editingNote, a.note, a.preview, a.selectedID)
	}
	esc(a)
	if a.preview != nil || a.selectedID != "h" {
		t.Fatal("the preview did not close alone")
	}
	esc(a)
	if a.selectedID != "" || a.found.query != "flow" {
		t.Fatal("the highlight did not go alone")
	}
}
