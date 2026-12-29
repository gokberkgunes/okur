package reader

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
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

// Q quits every tab: the window's loop ends and closes them all.
func TestQuitAll(t *testing.T) {
	s := newTabs(t, config.Default(), "a.pdf", "b.pdf", "c.pdf")
	s.handle(display.Event{Kind: display.Key, Key: 'Q', Text: 'Q', Y: 100})
	if !s.done || len(s.tabs) != 3 {
		t.Fatalf("Q: done %v, %d tabs", s.done, len(s.tabs))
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

// Tab lists the tabs: a digit shows its tab at once, Down and Return show
// the next, Delete closes the one under the cursor, the shown one too, and
// the list stays open. Letters find a tab, fuzzily.
func TestTabsList(t *testing.T) {
	s := newTabs(t, config.Default(), "armanini2005.pdf", "beal2006.pdf", "baladron2019.pdf", "dewey1990.pdf")
	key := func(k rune) {
		e := display.Event{Kind: display.Key, Key: int(k), Y: 100}
		if k < 0xff00 {
			e.Text = k
		}
		s.handle(e)
	}
	const tab, down, up, enter, del, esc = 0xff09, 0xff54, 0xff52, 0xff0d, 0xffff, 0xff1b
	key(tab)
	if s.tabs[0].panel.kind != tabsPanel || len(s.tabs[0].tabList) != 4 {
		t.Fatal("Tab opened no tabs list")
	}
	key('3')
	if s.at != 2 || s.tabs[0].panel.kind != noPanel {
		t.Fatalf("3 in the list: tab %d", s.at)
	}
	key(tab)
	key(down)
	key(enter)
	if s.at != 3 {
		t.Fatalf("Down, Return from tab 3: tab %d", s.at)
	}
	// b, l: baladron2019 (b a l) and beal2006 (b e a l) match, baladron
	// tighter; 2 is typed now, and beal2006 (b e a l 2) is the tighter.
	key(tab)
	key('b')
	key('l')
	a := s.tabs[3]
	if fs := a.tabsFound(); len(fs) != 2 || fs[0].name != "baladron2019.pdf" || fs[1].name != "beal2006.pdf" {
		t.Fatalf("bl found %+v", fs)
	}
	key('2')
	if s.at != 3 || a.panel.query != "bl2" {
		t.Fatalf("2 after letters: tab %d, query %q", s.at, a.panel.query)
	}
	key(enter)
	if s.at != 1 {
		t.Fatalf("bl2, Return: tab %d", s.at)
	}
	key(tab)
	key('J') // [keys:tabs]: J moves down, K up, not typed
	key('K')
	key(up)
	if a := s.tabs[s.at]; a.panel.query != "" || a.panel.at != 0 {
		t.Fatalf("J K Up: query %q, at %d", a.panel.query, a.panel.at)
	}
	key(del) // armanini, not the one shown
	if got := names(s); len(got) != 3 || got[0] != "beal2006.pdf" || s.at != 0 || s.tabs[0].panel.kind != tabsPanel {
		t.Fatalf("Delete on armanini: tabs %v, at %d", got, s.at)
	}
	key(del) // beal, the one shown: the list moves to the next shown
	if got := names(s); len(got) != 2 || s.tabs[s.at].panel.kind != tabsPanel {
		t.Fatalf("Delete on the tab shown: tabs %v, at %d", got, s.at)
	}
	a = s.tabs[s.at]
	key('d')
	if a.panel.query != "d" || len(a.tabsFound()) != 2 {
		t.Fatalf("d typed: query %q", a.panel.query)
	}
	key(esc)
	if a.panel.kind != tabsPanel || a.panel.query != "" {
		t.Fatal("Esc did not clear what was typed first")
	}
	key(esc)
	if a.panel.kind != noPanel || len(s.tabs) != 2 {
		t.Fatal("Esc did not close the list")
	}
	key('2') // a count again, out of the list
	if a.digits != "2" {
		t.Fatalf("2 out of the list: digits %q", a.digits)
	}
}

// redraw paints s again, as Run does after a batch of events.
func redraw(s *session) {
	s.draw(canvas{make([]uint32, 300*400), 300, 400}, 1)
}

// nameAt is the middle of tab i's name in the last frame.
func nameAt(s *session, i int) (x, y float64) {
	b := s.bars
	return float64(b.tabs[i][0]+b.tabs[i][1]) / 2, float64(b.tabY + b.bar/2)
}

// Keys on a tabs list with no match do nothing, all before a redraw.
func TestTabsListNoMatch(t *testing.T) {
	const tab, down, enter, del, back = 0xff09, 0xff54, 0xff0d, 0xffff, 0xff08
	for _, last := range []int{enter, del} {
		s := newTabs(t, config.Default(), "a.pdf", "b.pdf", "c.pdf")
		for _, k := range []int{tab, 'z', down, last} {
			e := display.Event{Kind: display.Key, Key: k, Y: 100}
			if k < 0xff00 {
				e.Text = rune(k)
			}
			s.handle(e)
		}
		a := s.tabs[0]
		if len(s.tabs) != 3 || s.at != 0 || a.panel.kind != tabsPanel || a.panel.at != 0 {
			t.Fatalf("key %#x: tabs %v, at %d, panel %+v", last, names(s), s.at, a.panel)
		}
		// The list still works once something matches again.
		for _, k := range []int{back, down, enter} {
			s.handle(display.Event{Kind: display.Key, Key: k, Y: 100})
		}
		if s.at != 1 {
			t.Fatalf("Down, Return after BackSpace: tab %d", s.at)
		}
	}
}

// A second middle press before the redraw closes nothing: the names it
// would hit are the last frame's.
func TestMiddlePressTwice(t *testing.T) {
	for _, c := range []struct {
		names []string
		i     int
		left  string
	}{
		{[]string{"a.pdf", "b.pdf"}, 1, "[a.pdf]"},
		{[]string{"a.pdf", "b.pdf", "c.pdf"}, 1, "[a.pdf c.pdf]"},
	} {
		s := newTabs(t, config.Default(), c.names...)
		top, bottom := s.bars.top, s.bars.bottom
		x, y := nameAt(s, c.i)
		for range 2 {
			s.handle(display.Event{Kind: display.Press, Key: display.MiddleButton, X: x, Y: y})
			s.handle(display.Event{Kind: display.Release, Key: display.MiddleButton, X: x, Y: y})
		}
		if got := fmt.Sprint(names(s)); got != c.left {
			t.Fatalf("two middle presses on %s: %s left, want %s", c.names[c.i], got, c.left)
		}
		if s.bars.top != top || s.bars.bottom != bottom {
			t.Fatalf("the pages' rows moved before a redraw: %+v", s.bars)
		}
		redraw(s)
		if len(s.tabs) > 1 { // the new names take clicks
			clickTab(s, 0, display.LeftButton)
			if s.at != 0 {
				t.Fatalf("a click after the redraw shows tab %d", s.at)
			}
		}
	}
}

// Closing a tab while its name is held drops the drag: a release outside
// does not detach the tab that took its place. A drag after the redraw does
// detach.
func TestCloseWhileDragged(t *testing.T) {
	for _, i := range []int{1, 2} {
		s := newTabs(t, config.Default(), "a.pdf", "b.pdf", "c.pdf")
		x, y := nameAt(s, i)
		s.handle(display.Event{Kind: display.Press, Key: display.LeftButton, X: x, Y: y})
		s.handle(display.Event{Kind: display.Key, Key: 'q', Text: 'q', Y: 100})
		s.handle(display.Event{Kind: display.Release, Key: display.LeftButton, X: -50, Y: 100})
		want := []string{"[a.pdf c.pdf]", "[a.pdf b.pdf]"}[i-1]
		if got := fmt.Sprint(names(s)); got != want || s.press != -1 {
			t.Fatalf("tab %d closed while held: %s left, want %s; press %d", i, got, want, s.press)
		}
		redraw(s)
		x, y = nameAt(s, 1)
		s.handle(display.Event{Kind: display.Press, Key: display.LeftButton, X: x, Y: y})
		s.handle(display.Event{Kind: display.Motion, X: -50, Y: 100})
		// The new window is this test binary, which exits at --new.
		s.handle(display.Event{Kind: display.Release, Key: display.LeftButton, X: -50, Y: 100})
		if got := fmt.Sprint(names(s)); got != "[a.pdf]" {
			t.Fatalf("a drag after the redraw: %s left (%s)", got, s.tabs[s.at].msg)
		}
	}
}

// A closed tab leaves no pointer to its App in the slice's array, which
// would keep its tiles and index in memory. The others keep their order.
func TestCloseTabClearsSlot(t *testing.T) {
	for i, c := range []struct {
		at   int // the tab shown after b, the second, was
		left string
	}{
		{0, "[b.pdf c.pdf]"},
		{1, "[a.pdf c.pdf]"},
		{1, "[a.pdf b.pdf]"},
	} {
		s := newTabs(t, config.Default(), "a.pdf", "b.pdf", "c.pdf")
		s.show(1)
		stops := make([]int, 3)
		for j, a := range s.tabs {
			a.stop = func() { stops[j]++ }
		}
		all := s.tabs
		s.closeTab(i)
		if got := fmt.Sprint(names(s)); got != c.left || s.at != c.at {
			t.Errorf("tab %d closed: %s left, at %d, want %s, at %d", i, got, s.at, c.left, c.at)
		}
		if &s.tabs[0] != &all[0] || all[2] != nil {
			t.Errorf("tab %d closed: the array still holds a tab past the end", i)
		}
		for j, n := range stops {
			if want := map[bool]int{true: 1}[j == i]; n != want {
				t.Errorf("tab %d closed: tab %d stopped %d times, want %d", i, j, n, want)
			}
		}
	}
}

// writePaper writes a small PDF, unlike the others by its page's width.
func writePaper(t *testing.T, path string, width int) {
	t.Helper()
	paper := fmt.Sprintf("%%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"+
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n"+
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d 800] >>\nendobj\n"+
		"trailer\n<< /Size 4 /Root 1 0 R >>\n%%%%EOF\n", width)
	if err := os.WriteFile(path, []byte(paper), 0o600); err != nil {
		t.Fatal(err)
	}
}

// openTab opens such a paper in s as Run does, with a real worker.
func openTab(t *testing.T, s *session, width int) *App {
	t.Helper()
	path := filepath.Join(t.TempDir(), fmt.Sprint(width, ".pdf"))
	writePaper(t, path, width)
	d, err := OpenDoc(context.Background(), path)
	if err == nil {
		err = d.load()
	}
	if err != nil {
		t.Fatal(err)
	}
	n := len(s.tabs)
	if s.add(d); len(s.tabs) != n+1 {
		t.Fatalf("add: %d tabs", len(s.tabs))
	}
	a := s.tabs[n]
	a.ready = true // as if drawn: it takes keys
	a.l.rebuild(300, 400, 1, 0, 0)
	return a
}

// A config read again by the tab shown goes to every tab, and to the tabs
// opened later. What a key toggled in a tab stays, unless that setting is
// what changed. workers stays as okur started.
func TestConfigReachesAllTabs(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "okur.conf")
	when := time.Now().Add(-time.Hour)
	edit := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		when = when.Add(time.Minute) // a new time even within the clock's step
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	press := func(s *session, key, mods int) {
		e := typed(key, mods)
		e.Y = 100
		s.handle(e)
	}
	cfg := config.Default()
	cfg.Workers = 1
	f, err := font.Open(cfg.Font)
	if err != nil {
		t.Fatal(err)
	}
	s := &session{cfg: cfg, cfgPath: path, font: f, press: -1}
	defer func() {
		if err := s.closeAll(); err != nil {
			t.Error(err)
		}
		s.font.Close()
	}()
	check := func(what string, step int, background uint32) {
		t.Helper()
		if s.cfg.ScrollStep != step || s.cfg.Workers != 1 {
			t.Errorf("%s: the session has scroll_step %d, workers %d", what, s.cfg.ScrollStep, s.cfg.Workers)
		}
		for i, a := range s.tabs {
			if a.cfg.ScrollStep != step || a.cfg.Background != background || a.keys.actions["o"] != "scroll_down" || a.keys.actions["j"] != "" {
				t.Errorf("%s: tab %d has scroll_step %d, background %x, o does %q, j %q", what, i,
					a.cfg.ScrollStep, a.cfg.Background, a.keys.actions["o"], a.keys.actions["j"])
			}
			if a.font != s.font || !a.cfgSeen.Equal(when) {
				t.Errorf("%s: tab %d has another font or config time", what, i)
			}
		}
	}

	openTab(t, s, 500)
	openTab(t, s, 501)
	press(s, 'r', 1) // the second tab goes dark by hand
	const live = "scroll_step = 33\nbackground = #112233\nworkers = 4\n"
	const keys = "[keys]\nscroll_down = o\n"
	edit(live + keys)
	press(s, 'o', 0)
	check("edit", 33, 0x112233)
	c := openTab(t, s, 502)
	check("tab opened after the edit", 33, 0x112233)
	if c.render.slots != 1 {
		t.Errorf("the new tab has %d workers, okur started with 1", c.render.slots)
	}
	if s.tabs[0].dark || !s.tabs[1].dark || c.dark {
		t.Error("an edit elsewhere changed which tabs are dark")
	}

	// A bad edit, first read by the new tab, changes nothing but the message.
	edit("scroll_step = 44\nzoom_step = x\n")
	press(s, 'o', 0)
	if c.msg != "bad config line 2: zoom_step" {
		t.Errorf("bad edit: message %q", c.msg)
	}
	check("bad edit", 33, 0x112233)
	openTab(t, s, 503)
	check("tab opened after a bad edit", 33, 0x112233)

	// A new font replaces the old one in every tab.
	old := s.font
	edit("font = monospace:size=20\n" + live + keys)
	press(s, 'o', 0)
	check("new font", 33, 0x112233)
	if s.font == old || s.font.Height() <= f.Height() {
		t.Error("the new font is not in use")
	}
	now := s.font
	openTab(t, s, 504)
	press(s, 'o', 0) // nothing changed: nothing is opened or closed again
	check("tab opened after the new font", 33, 0x112233)
	if s.font != now {
		t.Error("the font was opened again without an edit")
	}

	// dark_mode and statusbar themselves changed: every tab follows.
	edit("dark_mode = true\nstatusbar = false\n" + live + keys)
	press(s, 'o', 0)
	openTab(t, s, 505)
	check("dark_mode", 33, 0x112233)
	for i, a := range s.tabs {
		if !a.dark || !a.hideStatus {
			t.Errorf("dark_mode = true, statusbar = false: tab %d dark %v, status line hidden %v", i, a.dark, a.hideStatus)
		}
	}
}

func TestFuzzy(t *testing.T) {
	for _, c := range []struct {
		query, name string
		marks       []int
		ok          bool
	}{
		{"", "a.pdf", nil, true},
		{"bl", "beal2006.pdf", []int{0, 3}, true},
		{"BL", "beal2006.pdf", nil, false},    // a capital matches case
		{"al", "a-al.pdf", []int{2, 3}, true}, // the tightest run
		{"ğı", "Ğağı.pdf", []int{3, 5}, true}, // Ğ is two bytes
		{"xyz", "beal.pdf", nil, false},
	} {
		marks, _, ok := fuzzy(c.query, c.name)
		if ok != c.ok || fmt.Sprint(marks) != fmt.Sprint(c.marks) {
			t.Errorf("%q in %q: %v %v", c.query, c.name, marks, ok)
		}
	}
}
