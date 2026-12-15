package reader

import (
	"path/filepath"
	"testing"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
)

func newTabs(t *testing.T, names ...string) *session {
	s := &session{cfg: config.Default(), press: -1, bar: 20, w: 300}
	dir := t.TempDir() // closing a tab saves its place
	for _, n := range names {
		a := newApp([]pdf.Size{{W: 600, H: 800}}, Store{file: filepath.Join(dir, n+".json")}, Record{}, s.cfg)
		a.path, a.stop, a.ready = "/papers/"+n, func() {}, false
		s.tabs = append(s.tabs, a)
	}
	return s
}

func names(s *session) (n []string) {
	for _, t := range s.tabs {
		n = append(n, t.path[len("/papers/"):])
	}
	return n
}

// Ctrl+2 shows the second tab, a click on the bar shows that tab, a middle
// click closes it, and q closes the tab shown.
func TestTabs(t *testing.T) {
	s := newTabs(t, "a.pdf", "b.pdf", "c.pdf")
	for _, a := range s.tabs {
		a.ready = true // drawn once: it takes keys
		a.l.rebuild(300, 400, 1, 0, 0)
	}
	s.handle(display.Event{Kind: display.Key, Key: '2', Mods: 1, Y: 100})
	if s.at != 1 {
		t.Fatalf("Ctrl+2 shows tab %d", s.at)
	}
	s.handle(display.Event{Kind: display.Press, Key: display.LeftButton, X: 250, Y: 5})
	s.handle(display.Event{Kind: display.Release, Key: display.LeftButton, X: 250, Y: 5})
	if s.at != 2 {
		t.Fatalf("a click on the third name shows tab %d", s.at)
	}
	s.handle(display.Event{Kind: display.Press, Key: display.MiddleButton, X: 10, Y: 5})
	if got := names(s); len(got) != 2 || got[0] != "b.pdf" || s.at != 1 {
		t.Fatalf("middle click on a.pdf: tabs %v, at %d", got, s.at)
	}
	s.handle(display.Event{Kind: display.Key, Key: 'q', Y: 100})
	if got := names(s); len(got) != 1 || got[0] != "b.pdf" || s.at != 0 {
		t.Fatalf("q on c.pdf: tabs %v, at %d", got, s.at)
	}
	s.handle(display.Event{Kind: display.Key, Key: '5', Mods: 1, Y: 100})
	if s.at != 0 {
		t.Fatal("Ctrl+5 with one tab")
	}
}

// Clicks below the bar reach the tab shown, moved up by the bar's height.
func TestTabBarShiftsClicks(t *testing.T) {
	s := newTabs(t, "a.pdf", "b.pdf")
	a := s.tabs[0]
	a.ready = true
	a.l.rebuild(300, 400, 1, 0, 0)
	s.handle(display.Event{Kind: display.Motion, X: 50, Y: 120})
	if a.my != 100 {
		t.Fatalf("pointer at %v, want 100", a.my)
	}
	s.handle(display.Event{Kind: display.Motion, X: 50, Y: 10})
	if a.my != 100 || !s.onBar {
		t.Fatal("the tab bar's motion reached the page")
	}
}
