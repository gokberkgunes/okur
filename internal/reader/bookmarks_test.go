package reader

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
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
	// A jump puts the line a quarter down the view. ' opens the list on b,
	// the mark above.
	a.press("'k")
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

// b lists the marks, as neovim's quickfix list: the page follows the
// cursor; Return keeps the place, Escape goes back.
func TestMarkList(t *testing.T) {
	a := markApp(t)
	a.l.scroll = a.l.tops[1]
	a.handle(display.Event{Kind: display.Motion, X: 30, Y: 37})
	a.press("m")
	a.l.scroll = a.l.tops[2]
	a.press("m")
	a.l.scroll = 0
	a.press("b")
	rows := a.rows(0, a.entries())
	if len(rows) != 2 || rows[0].sign != "a" || rows[0].text != "p2 second" || rows[1].sign != "b" || rows[1].page != "p.3" {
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
	// d removes; the list stays.
	a.press("bd")
	if r, _ := a.store.load(); len(r.Bookmarks) != 1 || a.panel.kind != bookmarkPanel {
		t.Fatalf("after remove %+v", r.Bookmarks)
	}
}

// ' opens the same list: k moves up, Return jumps, d or Delete removes, q
// or Escape goes back, and ' again goes back where the last jump came from.
func TestMarkListKeys(t *testing.T) {
	a := markApp(t)
	for _, p := range []int{1, 2} {
		a.l.scroll = a.l.tops[p]
		a.press("m")
	}
	elsewhere := a.l.tops[3]
	a.l.scroll = elsewhere
	a.press("'")
	if a.panel.kind != bookmarkPanel || a.panel.at != 1 {
		t.Fatalf("' opened %+v", a.panel)
	}
	a.press("k")
	a.handle(typed(0xff0d, 0))
	if a.panel.kind != noPanel || a.l.scroll != a.l.tops[1]+20-100 {
		t.Fatalf("Return went to %v", a.l.scroll)
	}
	a.press("''")
	if a.panel.kind != noPanel || a.l.scroll != elsewhere {
		t.Fatalf("'' went to %v", a.l.scroll)
	}
	a.press("`")
	a.handle(typed(0xff54, 0)) // Down: already on the last
	a.handle(typed(0xff52, 0)) // Up
	a.press("d")
	if len(a.record.Bookmarks) != 1 || a.record.Bookmarks[0].Key != "b" || a.panel.kind != bookmarkPanel {
		t.Fatalf("d: %+v", a.record.Bookmarks)
	}
	a.handle(typed(0xffff, 0)) // Delete
	a.press("d")               // nothing left
	if len(a.record.Bookmarks) != 0 || a.panel.kind != bookmarkPanel {
		t.Fatalf("Delete: %+v", a.record.Bookmarks)
	}
	a.handle(typed(0xff1b, 0))
	if a.panel.kind != noPanel || a.l.scroll != elsewhere {
		t.Fatal("Escape did not go back")
	}
	a.press("'q")
	if a.panel.kind != noPanel || a.quit {
		t.Fatal("q did not close the list")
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

// The marks list is a box in the middle: the cursor's row on the selection
// color, the other letters in mark_color.
func TestMarkBox(t *testing.T) {
	a := markApp(t)
	for _, p := range []int{1, 2} {
		a.l.scroll = a.l.tops[p]
		a.press("m")
	}
	a.l.scroll = 0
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
				// The letters are anti-aliased: reddish, as mark_color.
				if p := c.pix[y*600+x]; int(p>>16&0xff)-int(p&0xff) > 60 {
					keys++
				}
			}
		}
		return n, cursor, keys
	}
	a.draw(c, 1)
	if n, cursor, _ := boxed(); n+cursor != 0 {
		t.Fatal("box shown before b")
	}
	a.press("b")
	a.draw(c, 1)
	if n, cursor, keys := boxed(); n == 0 || cursor == 0 || keys == 0 {
		t.Fatalf("list: %d pixels, %d of the cursor, %d of letters", n, cursor, keys)
	}
	if c.pix[(a.l.height/2)*600+5] == 0xff000000|cfg.Bar || c.pix[(a.l.height-2)*600+300] == 0xff000000|cfg.Bar {
		t.Fatal("the box is not in the middle")
	}
	// A click outside the box closes it.
	a.handle(display.Event{Kind: display.Press, Key: display.LeftButton, X: 5, Y: 5})
	if a.panel.kind != noPanel {
		t.Fatal("a click outside left the list open")
	}
}

// A mark from an earlier version that this one has no place for, not
// found by its text or on a page it lacks, stays in the list to be removed;
// jumps to it say so, and ] passes it by.
func TestUnplacedMarks(t *testing.T) {
	a := markApp(t)
	at := func(page int, y float32, text, key string, moved bool) Bookmark {
		q := pdf.Quad{UL: pdf.Point{X: 20, Y: y}, UR: pdf.Point{X: 200, Y: y}, LL: pdf.Point{X: 20, Y: y + 10}, LR: pdf.Point{X: 200, Y: y + 10}}
		return Bookmark{Key: key, Page: page, X: 20, Y: float64(y), Line: q, Text: text, Moved: moved}
	}
	marks := []Bookmark{at(0, 20, "p1 first", "a", false), at(9, 100, "gone", "y", true), {Key: "z", Page: 9, Y: 300}}
	a.saveBookmarks(func([]Bookmark) []Bookmark { return marks })
	a.press("bj")
	if a.msg != "Mark y is not in this version" || a.l.scroll != 0 {
		t.Fatalf("j onto y: %q, scroll %v", a.msg, a.l.scroll)
	}
	if rows := a.rows(0, a.entries()); rows[1].page != "p.?" || rows[2].page != "p.?" {
		t.Fatalf("rows %+v", rows)
	}
	a.handle(typed(0xff0d, 0))
	if a.panel.kind != bookmarkPanel {
		t.Fatal("Return on an unplaced mark closed the list")
	}
	a.press("jd")
	if len(a.record.Bookmarks) != 2 {
		t.Fatalf("d left %+v", a.record.Bookmarks)
	}
	a.handle(typed(0xff1b, 0))
	a.l.scroll = 0
	a.press("]")
	if a.msg != "No mark below" {
		t.Fatalf("]: %q", a.msg)
	}
}

// At the paper's end the view stops before a mark's line comes a quarter
// down: ] and [ count from the mark they went to.
func TestNextMarkAtTheEnd(t *testing.T) {
	a := markApp(t)
	at := func(y float32, text, key string) Bookmark {
		q := pdf.Quad{UL: pdf.Point{X: 20, Y: y}, UR: pdf.Point{X: 200, Y: y}, LL: pdf.Point{X: 20, Y: y + 10}, LR: pdf.Point{X: 200, Y: y + 10}}
		return Bookmark{Key: key, Page: 3, X: 20, Y: float64(y), Line: q, Text: text}
	}
	a.record.Bookmarks = []Bookmark{at(700, "x", "a"), at(760, "y", "b")}
	for _, c := range []struct{ key, want string }{
		{"]", "(1 of 2) x"}, {"]", "(2 of 2) y"}, {"]", "No mark below"},
		{"[", "(1 of 2) x"}, {"[", "No mark above"},
	} {
		a.press(c.key)
		if a.msg != c.want {
			t.Fatalf("%s: %q, want %q", c.key, a.msg, c.want)
		}
	}
	// Once the view moves, ] counts from the quarter line again.
	a.l.scroll = 0
	a.press("]")
	if a.msg != "(1 of 2) x" {
		t.Fatalf("] after moving: %q", a.msg)
	}
}

// When the record cannot be saved, the status line says why, and no mark
// is said to be made or removed.
func TestMarkSaveErrors(t *testing.T) {
	a := markApp(t)
	a.l.scroll = a.l.tops[1]
	a.press("m")
	good := a.store
	a.store = Store{file: filepath.Join(t.TempDir(), "gone", "record.json"), path: good.path}
	failed := func(what string) {
		t.Helper()
		if !strings.Contains(a.msg, "no such file") {
			t.Fatalf("%s: %q", what, a.msg)
		}
	}
	a.l.scroll = a.l.tops[2]
	a.press("m")
	failed("m")
	a.l.scroll = a.l.tops[1]
	a.press("m") // on a's line
	failed("m on a marked line")
	a.press("bd")
	failed("d in the list")
	if len(a.record.Bookmarks) != 1 {
		t.Fatalf("marks %+v", a.record.Bookmarks)
	}
}

// The place is saved once the view stays put for saveDelay, not at every
// move, and not on opening.
func TestPlaceSavedWhileReading(t *testing.T) {
	a := markApp(t)
	wakes := 0
	wake := func() { wakes++ }
	stored := func() Place {
		r, err := a.store.load()
		if err != nil {
			t.Fatal(err)
		}
		return r.Place
	}
	t0 := time.Now()
	a.savePlace(t0, wake) // where it opened: nothing to save
	before := stored()
	a.l.scroll = a.l.tops[2]
	a.savePlace(t0.Add(time.Second), wake)
	a.savePlace(t0.Add(3*time.Second), wake)
	if stored() != before {
		t.Fatal("saved while still moving")
	}
	a.savePlace(t0.Add(4*time.Second), wake)
	if got := stored(); got != a.l.place(a.zoom) || got.Page != 2 {
		t.Fatalf("saved %+v", got)
	}
	a.saveTimer.Stop()
	// Away and back before the delay: nothing to save.
	a.l.scroll = a.l.tops[1]
	a.savePlace(t0.Add(5*time.Second), wake)
	a.l.scroll = a.l.tops[2]
	a.savePlace(t0.Add(6*time.Second), wake)
	a.saveTimer.Stop()
	if a.seen != a.saved {
		t.Fatal("back at the saved place, still waiting to save")
	}
}
