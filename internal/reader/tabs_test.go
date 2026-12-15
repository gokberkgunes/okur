package reader

import (
	"path/filepath"
	"testing"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
)

// newTabs makes a session of tabs and draws it once, 300 × 400, with cfg.
func newTabs(t *testing.T, cfg config.Config, names ...string) *session {
	s := &session{cfg: cfg, press: -1}
	dir := t.TempDir() // closing a tab saves its place
	for _, n := range names {
		a := newApp([]pdf.Size{{W: 600, H: 800}}, Store{file: filepath.Join(dir, n+".json")}, Record{}, s.cfg)
		a.path, a.stop = "/papers/"+n, func() {}
		s.tabs = append(s.tabs, a)
	}
	s.draw(canvas{make([]uint32, 300*400), 300, 400}, 1)
	for _, a := range s.tabs {
		a.ready = true // as if drawn: it takes keys
		a.l.rebuild(300, s.bars.bottom-s.bars.top, 1, 0, 0)
	}
	return s
}

func names(s *session) (n []string) {
	for _, t := range s.tabs {
		n = append(n, t.path[len("/papers/"):])
	}
	return n
}

// clickTab presses and releases a button on tab i's name.
func clickTab(s *session, i, button int) {
	b := s.bars
	x, y := float64(b.tabs[i][0]+b.tabs[i][1])/2, float64(b.tabY+b.bar/2)
	s.handle(display.Event{Kind: display.Press, Key: button, X: x, Y: y})
	s.handle(display.Event{Kind: display.Release, Key: button, X: x, Y: y})
	s.draw(canvas{make([]uint32, 300*400), 300, 400}, 1)
}

// Ctrl+2 shows the second tab, a click on a name shows that tab, a middle
// click closes it, and q closes the tab shown.
func TestTabs(t *testing.T) {
	s := newTabs(t, config.Default(), "a.pdf", "b.pdf", "c.pdf")
	s.handle(display.Event{Kind: display.Key, Key: '2', Mods: 1, Y: 100})
	if s.at != 1 {
		t.Fatalf("Ctrl+2 shows tab %d", s.at)
	}
	clickTab(s, 2, display.LeftButton)
	if s.at != 2 {
		t.Fatalf("a click on the third name shows tab %d", s.at)
	}
	clickTab(s, 0, display.MiddleButton)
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

// The bars go where the config puts them. By default the names sit at the
// right end of the status line, at the bottom, as dwl's bar; on a line of
// their own they are at the window's edge, the status line inside.
func TestTabBars(t *testing.T) {
	for _, c := range []struct {
		statusTop                bool
		tabbar                   string
		top, bottom, tabY, right int // in bars from the top or the bottom
	}{
		{false, "status", 0, 1, -1, 1},
		{true, "status", 1, 0, 0, 1},
		{false, "top", 1, 1, 0, 0},
		{false, "bottom", 0, 2, -1, 0},
		{true, "bottom", 1, 1, -1, 0},
		{true, "top", 2, 0, 0, 0},
	} {
		cfg := config.Default()
		cfg.StatusTop, cfg.TabBar = c.statusTop, c.tabbar
		s := newTabs(t, cfg, "a.pdf", "b.pdf")
		b := s.bars
		tabY := c.tabY * b.bar
		if c.tabY < 0 {
			tabY = 400 + c.tabY*b.bar
		}
		if b.top != c.top*b.bar || b.bottom != 400-c.bottom*b.bar || b.tabY != tabY {
			t.Errorf("%+v: pages %d to %d, names at %d (bar %d)", c, b.top, b.bottom, b.tabY, b.bar)
		}
		if right := b.tabs[1][1] == 300 && b.tabs[0][0] > 0; (c.right == 1) != right {
			t.Errorf("%+v: names %v", c, b.tabs)
		}
	}
	// B hides the status line and the names on it.
	s := newTabs(t, config.Default(), "a.pdf", "b.pdf")
	s.tabs[0].hideStatus = true
	s.draw(canvas{make([]uint32, 300*400), 300, 400}, 1)
	if s.bars.top != 0 || s.bars.bottom != 400 || s.bars.tabs != nil {
		t.Errorf("B: %+v", s.bars)
	}
}

// Events on the pages reach the tab shown, from the top of its pages; those
// on a bar do not.
func TestBarsShiftClicks(t *testing.T) {
	cfg := config.Default()
	cfg.TabBar = "top"
	s := newTabs(t, cfg, "a.pdf", "b.pdf")
	a, top := s.tabs[0], float64(s.bars.top)
	s.handle(display.Event{Kind: display.Motion, X: 50, Y: top + 100})
	if a.my != 100 {
		t.Fatalf("pointer at %v, want 100", a.my)
	}
	s.handle(display.Event{Kind: display.Motion, X: 50, Y: 2})
	if a.my != 100 || !s.onBar {
		t.Fatal("the tab bar's motion reached the page")
	}
}
