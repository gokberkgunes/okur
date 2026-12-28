package reader

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
)

// quietApp is a page with a line of text, a web link, a link within the
// document and a highlight with a note, nothing waiting to be drawn.
func quietApp() *App {
	a := searchApp("x", "y")
	a.ready = true
	a.cache.add(quietText())
	q := pdf.Quad{UL: pdf.Point{X: 200, Y: 100}, UR: pdf.Point{X: 300, Y: 100}, LL: pdf.Point{X: 200, Y: 120}, LR: pdf.Point{X: 300, Y: 120}}
	a.record.Highlights = []Mark{{ID: "h", Note: "a note", Quads: []pdf.Quad{q}}}
	return a
}
func quietText() result {
	return result{task: textTask(0), text: pdf.Text{Glyphs: glyphs("some words on a line"), Links: []pdf.Link{
		{X0: 200, Y0: 0, X1: 250, Y1: 20, Page: -1, URI: "https://example.org/a"},
		{X0: 300, Y0: 0, X1: 350, Y1: 20, Page: 1},
	}}}
}

// moves reports whether moving the pointer to (x, y) asks for a frame.
func moves(a *App, x, y float64) bool {
	a.dirty = false
	a.handle(display.Event{Kind: display.Motion, X: x, Y: y})
	return a.dirty
}

// Moving the pointer draws a frame only when it changes what is shown.
func TestMotionDrawsOnlyChanges(t *testing.T) {
	a := quietApp()
	for i := range 100 {
		if moves(a, float64(100+i), 300) {
			t.Fatalf("motion %d over paper draws", i)
		}
	}
	if a.mx != 199 || !a.pointerIn {
		t.Fatalf("the pointer is not followed: %v, %v", a.mx, a.pointerIn)
	}
	for _, step := range []struct {
		what  string
		x, y  float64
		draws bool
	}{
		{"onto a web link", 210, 10, true},
		{"along it", 220, 10, false},
		{"off it", 270, 10, true},
		{"onto a link to a page", 310, 10, false},
		{"off that", 370, 10, false},
		{"onto a note", 210, 110, true},
		{"along it", 220, 110, false},
		{"off it", 210, 150, true},
	} {
		if got := moves(a, step.x, step.y); got != step.draws {
			t.Errorf("%s: draws %v", step.what, got)
		}
	}
	// A highlight without a note shows nothing.
	a.record.Highlights[0].Note = ""
	if moves(a, 210, 110) {
		t.Error("onto a highlight with no note: draws")
	}
	// What an earlier event changed is still drawn.
	a.dirty = true
	a.handle(display.Event{Kind: display.Motion, X: 100, Y: 300})
	if !a.dirty {
		t.Error("a move forgot an earlier change")
	}
	a.dirty = false
	a.handle(display.Event{Kind: display.Leave})
	if a.dirty || a.pointerIn {
		t.Errorf("leaving: draws %v, pointer in %v", a.dirty, a.pointerIn)
	}
	a.handle(display.Event{Kind: display.Scroll, X: 10})
	if !a.dirty {
		t.Error("a scroll draws nothing")
	}
}

// A link whose page's text comes while the pointer rests on it shows at the
// next move, however small.
func TestMotionAfterTextComes(t *testing.T) {
	a := quietApp()
	a.cache.drop(textTask(0))
	if moves(a, 210, 10) {
		t.Fatal("no text yet: draws")
	}
	a.render = newRenderer()
	a.render.finish(quietText())
	a.collect()
	if !a.dirty {
		t.Fatal("text in view draws nothing")
	}
	if !moves(a, 211, 10) || a.status() != "https://example.org/a" {
		t.Fatalf("the link does not show: %q", a.status())
	}
}

// A drag draws as the selection follows it, not before it has begun.
func TestDragDraws(t *testing.T) {
	for _, button := range []int{display.LeftButton, display.RightButton} {
		a := quietApp()
		a.handle(display.Event{Kind: display.Press, Key: button, X: 12, Y: 25})
		if moves(a, 13, 25) {
			t.Error("a move too short to select draws")
		}
		if !moves(a, 60, 28) || len(a.selection) == 0 {
			t.Errorf("a drag: draws %v, selection %v", a.dirty, a.selection)
		}
	}
}

// Over an open list the pointer changes nothing, but clicks and the wheel do.
func TestMotionOverPanel(t *testing.T) {
	a := quietApp()
	a.outline, a.outlined = []pdf.Entry{{Title: "One"}, {Title: "Two"}}, true
	a.openPanel(outlinePanel)
	b := a.box()
	if moves(a, float64(b.x+b.pad), float64(b.first+1)) {
		t.Error("a move over the list draws")
	}
	a.handle(display.Event{Kind: display.Scroll, X: 10})
	if !a.dirty || a.panel.at != 1 {
		t.Errorf("the wheel: draws %v, cursor on %d", a.dirty, a.panel.at)
	}
}

// Going onto a bar draws only to take a link's address away.
func TestMotionOntoBar(t *testing.T) {
	cfg := config.Default()
	cfg.TabBar = "top"
	s := newTabs(t, cfg, "a.pdf", "b.pdf")
	a, top := s.tabs[0], float64(s.bars.top)
	a.cache.add(quietText())
	move := func(x, y float64) bool {
		a.dirty = false
		s.handle(display.Event{Kind: display.Motion, X: x, Y: y})
		return a.dirty
	}
	move(100, top+200)
	if move(100, 2) || move(110, 2) || move(100, top+200) {
		t.Error("onto the bar and back, over no link: draws")
	}
	// The link's middle on the screen, the page being scaled to the window.
	x, y := 225*a.l.scale, 10*a.l.scale
	ox, oy := a.l.origin(0)
	if !move(x+ox, y+oy+top) || !move(x+ox, 2) || a.status() != "" {
		t.Errorf("from a link onto the bar: draws %v, says %q", a.dirty, a.status())
	}
}

// Only the first result since the UI last collected wakes it.
func TestWakeOnce(t *testing.T) {
	r := newRenderer()
	for round := range 3 {
		for i := range 5 {
			r.mu.Lock()
			first := r.finishLocked(result{task: textTask(i)})
			r.mu.Unlock()
			if first != (i == 0) {
				t.Fatalf("round %d, result %d: wakes %v", round, i, first)
			}
		}
		if got := r.collect(); len(got) != 5 {
			t.Fatalf("collected %d of 5", len(got))
		}
	}
	// A task given to another worker is no result yet.
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finishLocked(result{task: textTask(9), err: fmt.Errorf("died")}) {
		t.Fatal("a task tried again wakes")
	}
}

// pagesWorker gives each page a line of text and flat tiles.
type pagesWorker struct{}

func (pagesWorker) Render(k pdf.Tile) ([]uint32, error) {
	px := make([]uint32, k.W*k.H)
	for i := range px {
		px[i] = 0xff000000 | uint32(k.Page*40+k.Y/8+1)
	}
	return px, nil
}
func (pagesWorker) Text(p int) (pdf.Text, error) {
	gs := glyphs(fmt.Sprintf("line of page %d end", p))
	text, lines := pdf.SearchLines(gs)
	return pdf.Text{Glyphs: gs, Search: text, Lines: lines}, nil
}
func (w pagesWorker) Search(p int) (pdf.Text, error) {
	t, err := w.Text(p)
	t.Glyphs = nil
	return t, err
}
func (pagesWorker) Outline() ([]pdf.Entry, error) { return nil, nil }
func (pagesWorker) Kill()                         {}
func (pagesWorker) Close()                        {}

// A loop that sleeps until woken, and draws late and only when asked to,
// still renders, indexes the whole document and finds moved highlights
// again; and what it left undrawn shows nowhere on the screen. Run with
// -race.
func TestIdleLoopFinishes(t *testing.T) {
	const pages = 3*indexBatch + 10
	for _, late := range []time.Duration{0, 2 * time.Millisecond} {
		var marks []Mark
		for i := range 9 { // more than two batches of refind
			marks = append(marks, Mark{ID: fmt.Sprint(i), Page: 1, Text: fmt.Sprintf("page %d end", 100+50*i), Moved: true})
		}
		a := refindApp(t, marks, []string{""}) // for its store
		sizes := slices.Repeat([]pdf.Size{{W: 612, H: 792}}, pages)
		b := newApp(sizes, a.store, a.record, config.Default())
		wake := make(chan struct{}, 1<<16)
		stop := b.render.start(pagesWorker{}, func(context.Context) (worker, error) { return pagesWorker{}, nil }, 3, func() { wake <- struct{}{} })
		c := canvas{make([]uint32, 900*720), 900, 720}
		done := func() bool {
			b.render.mu.Lock()
			defer b.render.mu.Unlock()
			return b.index.left == 0 && b.refound && b.outlined && !b.dirty && len(b.render.queue)+len(b.render.running)+len(b.render.done) == 0
		}
		draws, next := 0, time.Now()
		for limit := time.After(20 * time.Second); ; {
			b.collect()
			b.saveFound(time.Now(), func() { wake <- struct{}{} })
			if b.dirty && !time.Now().Before(next) {
				b.draw(c, 1)
				b.dirty, b.refresh = b.refresh, false
				draws++
				next = time.Now().Add(late)
			}
			if done() {
				break
			}
			var frame <-chan time.Time // the display's, only when one is wanted
			if b.dirty {
				frame = time.After(time.Until(next))
			}
			select {
			case <-wake:
			case <-frame:
			case <-limit:
				t.Fatalf("stalled: %d pages left to index, refound %v, outlined %v", b.index.left, b.refound, b.outlined)
			}
		}
		stop()
		for _, m := range b.record.Highlights {
			if m.Moved {
				t.Errorf("highlight %s was not found again", m.ID)
			}
		}
		shown := slices.Clone(c.pix)
		b.draw(c, 1)
		if !slices.Equal(shown, c.pix) {
			t.Error("the screen was left out of date")
		}
		t.Logf("late %v: %d frames", late, draws)
	}
}

// Work done ahead of need draws nothing; the same work in view does.
func TestUnseenResults(t *testing.T) {
	a := newApp(slices.Repeat([]pdf.Size{{W: 612, H: 792}}, 5), Store{}, Record{}, config.Default())
	a.draw(canvas{make([]uint32, 900*720), 900, 720}, 1)
	come := func(k task) bool {
		a.dirty = false
		a.render.finish(perform(pagesWorker{}, k))
		a.collect()
		return a.dirty
	}
	seen, ahead := slices.Clone(a.plan[0]), slices.Clone(a.plan[2])
	if len(seen) == 0 || len(ahead) == 0 {
		t.Fatalf("%d tiles in view, %d ahead", len(seen), len(ahead))
	}
	if come(ahead[0]) || come(textTask(1)) != (a.planned[textTask(1)] < aheadPriority) {
		t.Error("a result out of view draws")
	}
	if !a.cache.has(ahead[0]) {
		t.Error("it is not kept")
	}
	if !come(seen[0]) || !come(textTask(0)) {
		t.Error("a result in view draws nothing")
	}
	if come(outlineTask) || !a.outlined {
		t.Error("the outline draws with no list open")
	}
	a.panel.kind = outlinePanel
	if !come(outlineTask) {
		t.Error("the open outline stays as it was")
	}
	a.panel.kind = noPanel
	// Scrolled there since the last frame: that frame is still to come.
	a.dirty = true
	a.render.finish(perform(pagesWorker{}, ahead[1]))
	a.collect()
	if !a.dirty {
		t.Error("a result forgot an earlier change")
	}
}
