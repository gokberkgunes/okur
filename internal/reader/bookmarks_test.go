package reader

import (
	"testing"

	"okur/internal/config"
	"okur/internal/display"
)

// markApp shows four pages 800 high at 100% in a window 400 high, each with
// lines "pN first", "pN second", "pN third", 12 apart from 20 down.
func markApp(t *testing.T) *App {
	var pages [][]string
	for _, p := range []string{"p1", "p2", "p3", "p4"} {
		pages = append(pages, []string{p + " first", p + " second", p + " third"})
	}
	a := refindApp(t, nil, pages...)
	a.ready, a.zoom = true, 1
	return a
}

func (a *App) press(s string) {
	for _, r := range s {
		a.handle(typed(int(r), 0))
	}
}

func TestLineMarks(t *testing.T) {
	a := markApp(t)
	// The pointer on a line marks it.
	a.l.scroll = a.l.tops[1]
	a.handle(display.Event{Kind: display.Motion, X: 30, Y: 37})
	a.press("m")
	// With the pointer out of the window, the first whole line in view.
	a.handle(display.Event{Kind: display.Leave})
	a.l.scroll = a.l.tops[2] + 10
	a.press("m")
	got := map[string]Bookmark{}
	for _, b := range a.record.Bookmarks {
		got[b.Key] = b
	}
	if b := got["a"]; b.Page != 1 || b.Text != "p2 second" || b.Y != 32 || b.Line.LL.Y != 42 {
		t.Fatalf("a: %+v", b)
	}
	if b := got["b"]; b.Page != 2 || b.Text != "p3 first" {
		t.Fatalf("b: %+v", b)
	}
	// A jump puts the line a quarter down the view.
	a.press("'")
	a.handle(typed(0xff0d, 0))
	if a.l.scroll != a.l.tops[1]+32-100 {
		t.Fatalf("'a: scroll %v", a.l.scroll)
	}
	// The marked line is underlined, its sign in the margin.
	c := canvas{make([]uint32, 600*400), 600, 400}
	a.draw(c, 1)
	color := 0xff000000 | config.Default().MarkColor
	if c.pix[(100-32+42+1)*600+20] != color {
		t.Fatal("no underline under the marked line")
	}
	if r, _ := a.store.load(); len(r.Bookmarks) != 2 {
		t.Fatal("marks not saved")
	}
}

func TestNextMark(t *testing.T) {
	a := markApp(t)
	a.l.scroll = a.l.tops[1]
	a.handle(display.Event{Kind: display.Motion, X: 30, Y: 37})
	a.press("m")
	a.l.scroll = a.l.tops[2]
	a.press("m")
	a.l.scroll = 0
	at := func(want float64, msg string) {
		t.Helper()
		if a.l.scroll != want || a.msg != msg {
			t.Fatalf("scroll %v, %q; want %v, %q", a.l.scroll, a.msg, want, msg)
		}
	}
	a.press("]")
	at(a.l.tops[1]+32-100, "(1 of 2) p2 second")
	a.press("]")
	at(a.l.tops[2]+32-100, "(2 of 2) p3 second")
	a.press("]")
	at(a.l.tops[2]+32-100, "No mark below")
	a.press("[")
	at(a.l.tops[1]+32-100, "(1 of 2) p2 second")
	a.l.scroll = 0
	a.press("2]")
	at(a.l.tops[2]+32-100, "(2 of 2) p3 second")
	a.press(string(rune(0xff08))) // BackSpace: ] keeps the way back
	if a.l.scroll != 0 {
		t.Fatal("] left no way back")
	}
}

// b lists the marks at the bottom, as neovim's quickfix list: the page
// follows the cursor; Return keeps the place, Escape goes back.
func TestMarkList(t *testing.T) {
	a := markApp(t)
	a.l.scroll = a.l.tops[1]
	a.handle(display.Event{Kind: display.Motion, X: 30, Y: 37})
	a.press("m")
	a.l.scroll = a.l.tops[2]
	a.press("Mmethods")
	a.handle(typed(0xff0d, 0))
	a.l.scroll = 0
	a.press("b")
	rows := a.rows()
	if len(rows) != 2 || rows[0].sign != "a" || rows[0].text != "p2 second" || rows[1].sign != "•" || rows[1].text != "methods" || rows[1].page != "p.3" {
		t.Fatalf("rows %+v", rows)
	}
	history := len(a.history)
	a.press("j")
	if a.l.scroll != a.l.tops[2]+32-100 || len(a.history) != history {
		t.Fatalf("the page did not follow: %v", a.l.scroll)
	}
	a.handle(typed(0xff1b, 0))
	if a.panel.kind != noPanel || a.l.scroll != 0 {
		t.Fatalf("Escape: panel %d, scroll %v", a.panel.kind, a.l.scroll)
	}
	a.press("bj")
	a.handle(typed(0xff0d, 0))
	if a.panel.kind != noPanel || a.l.scroll != a.l.tops[2]+32-100 {
		t.Fatal("Return did not keep the place")
	}
	a.handle(typed(0xff08, 0))
	if a.l.scroll != 0 {
		t.Fatal("no way back from the list")
	}
	// e renames, dh removes; the list stays.
	a.press("bje")
	for range "methods" {
		a.handle(typed(0xff08, 0))
	}
	a.press("results")
	a.handle(typed(0xff0d, 0))
	a.press("kdh")
	if r, _ := a.store.load(); len(r.Bookmarks) != 1 || r.Bookmarks[0].Name != "results" || a.panel.kind != bookmarkPanel {
		t.Fatalf("after rename and remove %+v", r.Bookmarks)
	}
}

// ' opens the mark menu: j and k move, Return jumps, d removes, ” goes
// back.
func TestMarkMenu(t *testing.T) {
	a := markApp(t)
	for _, p := range []int{1, 2} {
		a.l.scroll = a.l.tops[p]
		a.press("m")
	}
	if a.msg != "Mark b: page 3" {
		t.Fatalf("m: %q", a.msg)
	}
	elsewhere := a.l.tops[3]
	a.l.scroll = elsewhere
	a.press("'")
	if !a.markMenu.open || a.markMenu.at != 0 {
		t.Fatalf("' opened %+v", a.markMenu)
	}
	a.handle(display.Event{Kind: display.Key, Key: 0xffe1}) // Shift alone
	a.press("jjx")                                          // the cursor stops at the end; x does nothing
	a.handle(typed(0xff0d, 0))
	if a.markMenu.open || a.l.scroll != a.l.tops[2]+20-100 {
		t.Fatalf("Return went to %v", a.l.scroll)
	}
	a.press("''")
	if a.markMenu.open || a.l.scroll != elsewhere {
		t.Fatal("'' did not go back")
	}
	a.press("`")
	a.handle(typed(0xff54, 0)) // Down
	a.handle(typed(0xff52, 0)) // Up
	a.press("d")
	if len(a.record.Bookmarks) != 1 || a.record.Bookmarks[0].Key != "b" || a.msg != "Mark a removed" || !a.markMenu.open {
		t.Fatalf("d: %+v %q", a.record.Bookmarks, a.msg)
	}
	a.handle(typed(0xffff, 0)) // Delete
	a.press("d")               // nothing left
	if len(a.record.Bookmarks) != 0 || !a.markMenu.open {
		t.Fatalf("Delete: %+v", a.record.Bookmarks)
	}
	a.handle(typed(0xff1b, 0))
	if a.markMenu.open {
		t.Fatal("Escape left the menu open")
	}
	a.press("'q")
	if a.markMenu.open {
		t.Fatal("q left the menu open")
	}
	if a.l.scroll != elsewhere {
		t.Fatal("the menu moved the page")
	}
}

// m takes the first free key, and removes the mark on a marked line.
func TestQuickmarkKeys(t *testing.T) {
	a := markApp(t)
	keys := func() map[string]int {
		got := map[string]int{}
		for _, b := range a.record.Bookmarks {
			got[b.Key] = b.Page
		}
		return got
	}
	for _, p := range []int{0, 1, 2} {
		a.l.scroll = a.l.tops[p]
		a.press("m")
	}
	if got := keys(); len(got) != 3 || got["a"] != 0 || got["b"] != 1 || got["c"] != 2 {
		t.Fatalf("m three times: %v", got)
	}
	a.l.scroll = a.l.tops[1]
	a.press("m")
	if got := keys(); len(got) != 2 || a.msg != "Mark b removed" {
		t.Fatalf("m on b's line: %v %q", got, a.msg)
	}
	a.l.scroll = a.l.tops[3]
	a.press("m")
	if got := keys(); got["b"] != 3 {
		t.Fatalf("m did not take the free b: %v", got)
	}
	// With every key taken, m says so.
	var bs []Bookmark
	for _, r := range markKeys {
		bs = append(bs, Bookmark{Key: string(r), Page: 3, Y: 700})
	}
	a.saveBookmarks(func([]Bookmark) []Bookmark { return bs })
	a.l.scroll = a.l.tops[0]
	a.press("m")
	if len(a.record.Bookmarks) != len(markKeys) || a.msg != "No free mark: ' then d removes one" {
		t.Fatalf("m with every key taken: %d marks, %q", len(a.record.Bookmarks), a.msg)
	}
}

// The mark menu is a box in the middle: the cursor's row on the selection
// color, the other keys in mark_color.
func TestMarkMenuBox(t *testing.T) {
	a := markApp(t)
	for _, p := range []int{1, 2} {
		a.l.scroll = a.l.tops[p]
		a.press("m")
	}
	c := canvas{make([]uint32, 600*400), 600, 400}
	cfg := config.Default()
	// boxed counts the pixels across the middle of the body in the box's
	// color, the selection's and reddish ones.
	boxed := func() (n, cursor, keys int) {
		for y := 0; y < a.l.height; y++ {
			for x := 100; x < 300; x++ {
				switch c.pix[y*600+x] {
				case 0xff000000 | cfg.Bar:
					n++
				case 0xff000000 | cfg.Selection:
					cursor++
				}
				// The keys are anti-aliased: reddish, as mark_color.
				if p := c.pix[y*600+x]; int(p>>16&0xff)-int(p&0xff) > 60 {
					keys++
				}
			}
		}
		return n, cursor, keys
	}
	a.draw(c, 1)
	if n, cursor, _ := boxed(); n+cursor != 0 {
		t.Fatal("box shown before '")
	}
	a.press("'")
	a.draw(c, 1)
	if n, cursor, keys := boxed(); n == 0 || cursor == 0 || keys == 0 {
		t.Fatalf("menu: %d pixels, %d of the cursor, %d of keys", n, cursor, keys)
	}
	if c.pix[(a.l.height/2)*600+5] == 0xff000000|cfg.Bar || c.pix[(a.l.height-2)*600+300] == 0xff000000|cfg.Bar {
		t.Fatal("the box is not in the middle")
	}
}
