package reader

import (
	"context"
	"errors"
	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// flatSource renders every tile in one gray whose shade encodes the zoom.
type flatSource struct{ renders map[pdf.Tile]int }

func shade(scale float32) uint32 { return uint32(scale * 100) }
func (s flatSource) Render(t pdf.Tile) ([]uint32, error) {
	s.renders[t]++
	px := make([]uint32, t.W*t.H)
	for i := range px {
		px[i] = 0xff000000 | shade(t.Scale)*0x010101
	}
	return px, nil
}
func (flatSource) Text(int) (pdf.Text, error)   { return pdf.Text{}, nil }
func (flatSource) Search(int) (pdf.Text, error) { return pdf.Text{}, nil }

// visiblePixels counts, on each visible page, pixels in the gray of a zoom.
func visiblePixels(a *App, c canvas, scale float32) (match, total []int) {
	want := 0xff000000 | shade(scale)*0x010101
	for i := a.l.pageAt(0); i < len(a.l.sizes); i++ {
		ox, oy, w, h := a.l.frame(i)
		if oy >= a.l.height {
			break
		}
		m, n := 0, 0
		for y := max(0, oy); y < min(a.l.height, oy+h); y++ {
			for x := max(0, ox); x < min(c.w, ox+w); x++ {
				n++
				if c.pix[y*c.w+x] == want {
					m++
				}
			}
		}
		match, total = append(match, m), append(total, n)
	}
	return
}

// settle runs the worker one task per frame, the slowest the display can make
// it, and checks every frame for a page drawn only in part at the current zoom.
func settle(t *testing.T, a *App, c canvas, src flatSource) {
	t.Helper()
	for range 1000 {
		a.draw(c, 1)
		match, total := visiblePixels(a, c, float32(a.l.scale))
		for i := range match {
			if match[i] != 0 && match[i] != total[i] {
				t.Fatalf("page drawn in part: %d of %d pixels", match[i], total[i])
			}
		}
		next, ok := a.render.take(-1)
		if !ok {
			return
		}
		a.render.finish(perform(src, next))
		a.collect()
	}
	t.Fatal("rendering did not settle")
}
func TestPagesAppearWhole(t *testing.T) {
	src := flatSource{make(map[pdf.Tile]int)}
	a := newApp([]pdf.Size{{W: 612, H: 792}, {W: 612, H: 792}, {W: 612, H: 792}}, Store{}, Record{Place: Place{Zoom: 1}}, config.Default())
	c := canvas{make([]uint32, 900*720), 900, 720}
	settle(t, a, c, src)
	if match, total := visiblePixels(a, c, 1); match[0] == 0 || match[0] != total[0] {
		t.Fatalf("first page not rendered: %d of %d pixels", match[0], total[0])
	}
	a.setView(1.5, 0, 450, 300)
	a.draw(c, 1)
	if match, _ := visiblePixels(a, c, 1); match[0] == 0 {
		t.Fatal("zoom showed a blank page instead of the earlier rendering")
	}
	settle(t, a, c, src)
	if match, total := visiblePixels(a, c, 1.5); match[0] == 0 || match[0] != total[0] {
		t.Fatalf("zoomed page not rendered: %d of %d pixels", match[0], total[0])
	}
	a.l.scroll += 600
	a.l.clamp()
	a.draw(c, 1)
	if len(a.plan[0]) != 0 {
		t.Fatalf("scrolling revealed %d unrendered tiles", len(a.plan[0]))
	}
	for tile, n := range src.renders {
		if n > 1 {
			t.Fatalf("tile %+v rendered %d times", tile, n)
		}
	}
}

// J onto a page that peeked in at the bottom, before its prefetch is done:
// the page must appear whole, not as the strip that was on screen plus blank.
func TestJumpShowsPagesWhole(t *testing.T) {
	src := flatSource{make(map[pdf.Tile]int)}
	a := newApp([]pdf.Size{{W: 612, H: 792}, {W: 612, H: 792}, {W: 612, H: 792}}, Store{}, Record{Place: Place{Zoom: 1}}, config.Default())
	c := canvas{make([]uint32, 900*1000), 900, 1000}
	for a.draw(c, 1); a.waiting+a.partial > 0; a.draw(c, 1) {
		next, _ := a.render.take(-1)
		a.render.finish(perform(src, next))
		a.collect()
	}
	if a.l.pageAt(float64(a.l.height-1)) != 1 {
		t.Fatal("the second page does not peek in")
	}
	a.handle(display.Event{Kind: display.Key, Key: 'J'})
	a.draw(c, 1)
	if a.waiting == 0 {
		t.Fatal("J landed on a finished page; nothing to check")
	}
	settle(t, a, c, src)
}
func TestPlanSkipsRunningAndFinishedWork(t *testing.T) {
	r := newRenderer()
	one, two, three := textTask(0), textTask(1), textTask(2)
	r.plan([]task{one, two})
	if got, _ := r.take(-1); got != one {
		t.Fatalf("started %v", got)
	}
	r.plan([]task{one, two, three})
	if len(r.queue) != 2 || r.queue[0] != two {
		t.Fatalf("queue while running: %v", r.queue)
	}
	r.finish(result{task: one})
	r.plan([]task{one, three})
	if len(r.queue) != 1 || r.queue[0] != three {
		t.Fatalf("queue before collection: %v", r.queue)
	}
	if done := r.collect(); len(done) != 1 || done[0].task != one {
		t.Fatalf("collected %v", done)
	}
}
func TestCacheReplacesEntry(t *testing.T) {
	var c cache
	k := textTask(0)
	c.add(result{task: k})
	c.add(result{task: k})
	if c.lru.Len() != 1 || c.size != 128 {
		t.Fatalf("%d entries, %d bytes", c.lru.Len(), c.size)
	}
}

// BenchmarkDraw draws a full window of finished pages, as every scroll frame
// does: go test -bench Draw ./internal/reader/
func BenchmarkDraw(b *testing.B) {
	src := flatSource{make(map[pdf.Tile]int)}
	a := newApp([]pdf.Size{{W: 612, H: 792}, {W: 612, H: 792}, {W: 612, H: 792}}, Store{}, Record{}, config.Default())
	c := canvas{make([]uint32, 1056*1066), 1056, 1066}
	for a.draw(c, 1); ; a.draw(c, 1) {
		next, ok := a.render.take(-1)
		if !ok {
			break
		}
		a.render.finish(perform(src, next))
		a.collect()
	}
	b.ResetTimer()
	for range b.N {
		a.draw(c, 1)
	}
}

// lockedSource lets several workers share one flatSource.
type lockedSource struct {
	mu   sync.Mutex
	flat flatSource
}

func (s *lockedSource) Render(t pdf.Tile) ([]uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flat.Render(t)
}
func (s *lockedSource) Text(int) (pdf.Text, error)   { return pdf.Text{}, nil }
func (s *lockedSource) Search(int) (pdf.Text, error) { return pdf.Text{}, nil }
func (s *lockedSource) Kill()                        {}
func (s *lockedSource) Close()                       {}

// Three workers share the plan: everything gets rendered, nothing twice, and
// stop returns. Run with -race.
func TestWorkersShareThePlan(t *testing.T) {
	src := &lockedSource{flat: flatSource{make(map[pdf.Tile]int)}}
	a := newApp([]pdf.Size{{W: 612, H: 792}, {W: 612, H: 792}, {W: 612, H: 792}, {W: 612, H: 792}}, Store{}, Record{}, config.Default())
	c := canvas{make([]uint32, 900*720), 900, 720}
	woke := make(chan struct{}, 1)
	stop := a.render.start(src, func(context.Context) (worker, error) { return src, nil }, 3, func() {
		select {
		case woke <- struct{}{}:
		default:
		}
	})
	deadline := time.After(10 * time.Second)
	for a.draw(c, 1); len(slices.Concat(a.plan[:]...)) > 0; a.draw(c, 1) {
		select {
		case <-woke:
		case <-deadline:
			t.Fatal("rendering did not finish")
		}
		a.collect()
	}
	stop()
	if a.waiting+a.partial > 0 {
		t.Fatal("pages not whole")
	}
	for tile, n := range src.flat.renders {
		if n > 1 {
			t.Fatalf("tile %+v rendered %d times", tile, n)
		}
	}
}

// twoTone renders light tiles gray and dark ones navy.
type twoTone struct{ flatSource }

const lightTone, darkTone = 0xffc0c0c0, 0xff102030

func (s twoTone) Render(t pdf.Tile) ([]uint32, error) {
	s.renders[t]++
	px := make([]uint32, t.W*t.H)
	for i := range px {
		px[i] = lightTone
		if t.Dark == 1 {
			px[i] = darkTone
		}
	}
	return px, nil
}

// Dark mode swaps whole pages: the light page stays until the dark one is
// drawn, and going back to light shows the light pages at once.
func TestDarkModeSwapsWholePages(t *testing.T) {
	src := twoTone{flatSource{make(map[pdf.Tile]int)}}
	a := newApp([]pdf.Size{{W: 612, H: 792}, {W: 612, H: 792}}, Store{}, Record{Place: Place{Zoom: 1}}, config.Default())
	c := canvas{make([]uint32, 900*720), 900, 720}
	tones := func() (light, dark, other int) {
		ox, oy, w, h := a.l.frame(0)
		for y := max(0, oy); y < min(a.l.height, oy+h); y++ {
			for x := max(0, ox); x < min(c.w, ox+w); x++ {
				switch c.pix[y*c.w+x] {
				case lightTone:
					light++
				case darkTone:
					dark++
				default:
					other++
				}
			}
		}
		return
	}
	step := func() bool {
		a.draw(c, 1)
		if light, dark, other := tones(); min(light, 1)+min(dark, 1)+min(other, 1) > 1 {
			t.Fatalf("page drawn in part: %d light, %d dark, %d other", light, dark, other)
		}
		next, ok := a.render.take(-1)
		if ok {
			a.render.finish(perform(src, next))
			a.collect()
		}
		return ok
	}
	for step() {
	}
	a.key(typed('r', 1))
	a.draw(c, 1)
	if light, _, _ := tones(); light == 0 {
		t.Fatal("dark mode blanked the page while it renders")
	}
	for step() {
	}
	if _, dark, _ := tones(); dark == 0 {
		t.Fatal("page not dark")
	}
	a.key(typed('r', 1))
	a.draw(c, 1)
	if light, _, _ := tones(); light == 0 || len(a.plan[0]) != 0 {
		t.Fatal("light pages not shown at once from the cache")
	}
}

func (flatSource) Outline() ([]pdf.Entry, error)      { return nil, nil }
func (s *lockedSource) Outline() ([]pdf.Entry, error) { return nil, nil }

// dyingSource is a worker that dies on page die's tiles, as a crashed
// MuPDF process would: that call and every later one fail.
type dyingSource struct {
	*lockedSource
	die  int32
	dead atomic.Bool
}

func (s *dyingSource) Render(t pdf.Tile) ([]uint32, error) {
	if s.dead.Load() || t.Page == s.die {
		s.dead.Store(true)
		return nil, errors.New("worker gone")
	}
	return s.lockedSource.Render(t)
}

// renderPages renders a tile of each of four pages with one worker slot,
// first and then those open gives, and returns each page's error; -1 holds
// the error the UI hears when no worker is left.
func renderPages(t *testing.T, first worker, open func(context.Context) (worker, error)) map[int32]error {
	t.Helper()
	r := newRenderer()
	woke := make(chan struct{}, 1)
	stop := r.start(first, open, 1, func() {
		select {
		case woke <- struct{}{}:
		default:
		}
	})
	defer stop()
	var ts []task
	for p := range int32(4) {
		ts = append(ts, task{tile: pdf.Tile{Page: p, Scale: 1, W: 4, H: 4}})
	}
	r.plan(ts)
	got := map[int32]error{}
	deadline := time.After(10 * time.Second)
	for len(got) < 4 {
		select {
		case <-woke:
		case <-deadline:
			t.Fatalf("results so far %v", got)
		}
		for _, res := range r.collect() {
			if res.task == (task{}) {
				got[-1] = res.err
				return got
			}
			got[res.task.tile.Page] = res.err
		}
	}
	return got
}

// A worker that dies is replaced; its task is tried again. A page that kills
// two workers fails alone. With no worker left the UI hears why.
func TestWorkersDie(t *testing.T) {
	shared := &lockedSource{flat: flatSource{make(map[pdf.Tile]int)}}
	opens := 0
	healthy := func(context.Context) (worker, error) {
		opens++
		return &dyingSource{lockedSource: shared, die: -1}, nil
	}
	got := renderPages(t, &dyingSource{lockedSource: shared, die: 1}, healthy)
	if len(got) != 4 || got[0] != nil || got[1] != nil || got[2] != nil || got[3] != nil || opens != 1 {
		t.Fatalf("one death: %v, %d opened", got, opens)
	}
	opens = 0
	dying := func(context.Context) (worker, error) { opens++; return &dyingSource{lockedSource: shared, die: 1}, nil }
	got = renderPages(t, &dyingSource{lockedSource: shared, die: 1}, dying)
	var pageErr pdf.PageError
	if !errors.As(got[1], &pageErr) || !strings.Contains(got[1].Error(), "twice") || got[0] != nil || got[2] != nil || got[3] != nil || opens != 2 {
		t.Fatalf("a page that kills workers: %v, %d opened", got, opens)
	}
	none := func(context.Context) (worker, error) { return nil, errors.New("no more") }
	got = renderPages(t, &dyingSource{lockedSource: shared, die: 1}, none)
	if got[-1] == nil || got[-1].Error() != "worker gone" {
		t.Fatalf("no worker left: %v", got)
	}
	// As Doc.open fails: its nil client in a worker is not a nil worker.
	failed := func(context.Context) (worker, error) { opens++; var c *pdf.Client; return c, errors.New("no more") }
	opens = 0
	got = renderPages(t, &dyingSource{lockedSource: shared, die: 1}, failed)
	if got[-1] == nil || got[-1].Error() != "worker gone" || opens != 1 {
		t.Fatalf("replacement failed: %v, %d opened", got, opens)
	}
	opens = 0
	dead := func(context.Context) (worker, error) {
		opens++
		w := &dyingSource{lockedSource: shared, die: -1}
		w.dead.Store(true)
		return w, nil
	}
	first, _ := dead(context.Background())
	opens = 0
	got = renderPages(t, first, dead)
	if got[-1] == nil || got[-1].Error() != "worker gone" || opens != restarts {
		t.Fatalf("restarts used up: %v, %d opened", got, opens)
	}
}

// gatedSource holds its tiles back until gate closes.
type gatedSource struct {
	dyingSource
	gate chan struct{}
}

func (s *gatedSource) Render(t pdf.Tile) ([]uint32, error) {
	<-s.gate
	return s.dyingSource.Render(t)
}

// A slot whose replacement fails to open leaves the other slot working. The
// UI hears of dead workers once, when that one is gone too.
func TestWorkerSurvivesFailedReplacement(t *testing.T) {
	shared := &lockedSource{flat: flatSource{make(map[pdf.Tile]int)}}
	first := &dyingSource{lockedSource: shared}
	first.dead.Store(true)
	survivor := &gatedSource{dyingSource{lockedSource: shared, die: 9}, make(chan struct{})}
	var opens atomic.Int32
	open := func(context.Context) (worker, error) {
		switch opens.Add(1) {
		case 1:
			return survivor, nil
		case 2:
			close(survivor.gate) // first died; only now may survivor finish a page
		}
		var c *pdf.Client
		return c, errors.New("no more")
	}
	r := newRenderer()
	stop := r.start(first, open, 2, func() {})
	defer stop()
	deadline := time.Now().Add(10 * time.Second)
	until := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatal("timed out: " + what)
			}
			time.Sleep(time.Millisecond)
		}
	}
	slots := func() int { r.mu.Lock(); defer r.mu.Unlock(); return r.slots }
	until("the survivor opens", func() bool { return opens.Load() == 1 })
	var ts []task
	for p := range int32(4) {
		ts = append(ts, task{tile: pdf.Tile{Page: p, Scale: 1, W: 4, H: 4}})
	}
	r.plan(ts)
	var got []result
	until("the survivor renders every page", func() bool { got = append(got, r.collect()...); return len(got) >= 4 })
	until("the failed slot retires", func() bool { return slots() == 1 })
	got = append(got, r.collect()...)
	for _, res := range got {
		if res.err != nil || res.task == (task{}) {
			t.Fatalf("with a worker left: page %d, %v", res.task.tile.Page, res.err)
		}
	}
	if len(got) != 4 || opens.Load() != 2 {
		t.Fatalf("%d results, %d opened", len(got), opens.Load())
	}
	r.plan([]task{{tile: pdf.Tile{Page: 9, Scale: 1, W: 4, H: 4}}})
	until("the last slot retires", func() bool { return slots() == 0 })
	stop()
	got = r.collect()
	if len(got) != 1 || got[0].task != (task{}) || got[0].err == nil || got[0].err.Error() != "worker gone" || opens.Load() != 3 {
		t.Fatalf("no worker left: %v, %d opened", got, opens.Load())
	}
}

// countedSource counts how often it is closed.
type countedSource struct {
	dyingSource
	closed atomic.Int32
}

func (s *countedSource) Close() { s.closed.Add(1) }

// within fails the test if f does not return in 10 seconds.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out: " + what)
	}
}

// Closing a tab while a second worker and a replacement open cancels both
// and waits for them before it closes the file they read. A worker that
// opens all the same is closed, once.
func TestCloseJoinsOpeners(t *testing.T) {
	for _, late := range []bool{false, true} {
		f, err := os.CreateTemp(t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		shared := &lockedSource{flat: flatSource{make(map[pdf.Tile]int)}}
		first := &countedSource{dyingSource: dyingSource{lockedSource: shared}}
		opened := []*countedSource{{dyingSource: dyingSource{lockedSource: shared}}, {dyingSource: dyingSource{lockedSource: shared}}}
		entered := make(chan struct{}, 2)
		var calls, returned atomic.Int32
		open := func(ctx context.Context) (worker, error) {
			w := opened[calls.Add(1)-1]
			entered <- struct{}{}
			<-ctx.Done()
			time.Sleep(20 * time.Millisecond) // a close that does not wait is caught
			if _, err := f.Stat(); err != nil {
				t.Error("the file was closed under an opener")
			}
			returned.Add(1)
			if late {
				return w, nil
			}
			return nil, ctx.Err()
		}
		a := &App{file: f, render: newRenderer()}
		a.stop = a.render.start(first, open, 2, func() {})
		a.render.plan([]task{{tile: pdf.Tile{Scale: 1, W: 4, H: 4}}}) // kills first
		within(t, "both open", func() { <-entered; <-entered })
		within(t, "close", func() { a.close() })
		if returned.Load() != 2 || a.render.slots != 0 {
			t.Fatalf("late %v: %d openers returned, %d slots left", late, returned.Load(), a.render.slots)
		}
		if _, err := f.Stat(); err == nil {
			t.Fatal("the file is still open")
		}
		for i, w := range append(opened, first) {
			if want := i == 2 || late; (w.closed.Load() == 1) != want || w.closed.Load() > 1 {
				t.Fatalf("late %v: worker %d closed %d times", late, i, w.closed.Load())
			}
		}
		if got := a.render.collect(); len(got) != 0 {
			t.Fatalf("late %v: stopping reported %v", late, got)
		}
	}
}

// While a worker still opens, another's death is not the last: the UI hears
// of none, and the slow one renders what is left. If it fails to open, the
// UI hears then.
func TestSlowOpenIsNoFailure(t *testing.T) {
	for _, fails := range []bool{false, true} {
		shared := &lockedSource{flat: flatSource{make(map[pdf.Tile]int)}}
		entered, release := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		open := func(context.Context) (worker, error) {
			if calls.Add(1) > 1 {
				return nil, errors.New("no more")
			}
			close(entered)
			<-release
			if fails {
				return nil, errors.New("slow one failed")
			}
			return &dyingSource{lockedSource: shared, die: -1}, nil
		}
		r := newRenderer()
		woke := make(chan struct{}, 8)
		stop := r.start(&dyingSource{lockedSource: shared}, open, 2, func() { woke <- struct{}{} })
		within(t, "the slow open", func() { <-entered })
		r.plan([]task{{tile: pdf.Tile{Scale: 1, W: 4, H: 4}}})
		within(t, "the first slot retires", func() {
			for {
				r.mu.Lock()
				n := r.slots
				r.mu.Unlock()
				if n == 1 {
					return
				}
				time.Sleep(time.Millisecond)
			}
		})
		if got := r.collect(); len(got) != 0 {
			t.Fatalf("reported while a worker opens: %v", got)
		}
		close(release)
		var got []result
		within(t, "a result", func() {
			for len(got) == 0 {
				<-woke
				got = r.collect()
			}
		})
		if fails != (got[0].err != nil) || fails != (got[0].task == task{}) {
			t.Fatalf("fails %v: %+v", fails, got[0])
		}
		within(t, "stop", stop)
	}
}

// Stopping while workers die and open, at any moment, returns, leaves no
// slot and closes every worker once. Run with -race.
func TestStopWhileWorkersFail(t *testing.T) {
	for i := range 300 {
		shared := &lockedSource{flat: flatSource{make(map[pdf.Tile]int)}}
		var mu sync.Mutex
		var all []*countedSource
		dying := func() *countedSource {
			w := &countedSource{dyingSource: dyingSource{lockedSource: shared}}
			mu.Lock()
			defer mu.Unlock()
			all = append(all, w)
			return w
		}
		var calls atomic.Int32
		open := func(context.Context) (worker, error) {
			if int(calls.Add(1))%4 == i%5 {
				return nil, errors.New("no more")
			}
			return dying(), nil
		}
		r := newRenderer()
		stop := r.start(dying(), open, 4, func() {})
		var ts []task
		for x := range int32(20) {
			ts = append(ts, task{tile: pdf.Tile{X: x, Scale: 1, W: 4, H: 4}})
		}
		r.plan(ts)
		time.Sleep(time.Duration(i%30) * 5 * time.Microsecond)
		within(t, "stop", stop)
		if r.slots != 0 || r.workers != 0 {
			t.Fatalf("run %d: %d slots, %d workers left", i, r.slots, r.workers)
		}
		for _, w := range all {
			if n := w.closed.Load(); n != 1 {
				t.Fatalf("run %d: a worker closed %d times", i, n)
			}
		}
	}
}

// A 4K window prefetches less, so its cache stays within maxCache and the
// tiles in view are never pushed out by those prefetched: rendering settles.
func TestBigWindowCache(t *testing.T) {
	var sizes []pdf.Size
	for range 12 {
		sizes = append(sizes, pdf.Size{W: 612, H: 792})
	}
	for _, zoom := range []float64{0, 1, 3} {
		src := flatSource{make(map[pdf.Tile]int)}
		a := newApp(sizes, Store{}, Record{Place: Place{Page: 5, Y: 300, Zoom: zoom}}, config.Default())
		c := canvas{make([]uint32, 3840*2160), 3840, 2160}
		settle(t, a, c, src)
		if a.cache.limit > maxCache || a.cache.size > a.cache.limit {
			t.Fatalf("zoom %g: cache %d MiB of %d, the most %d", zoom, a.cache.size>>20, a.cache.limit>>20, maxCache>>20)
		}
		for tile, n := range src.renders {
			if n > 1 {
				t.Fatalf("zoom %g: tile %+v rendered %d times", zoom, tile, n)
			}
		}
	}
}

// finish hands the renderer a result, as a worker does.
func (r *renderer) finish(res result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishLocked(res)
}
