package reader

import (
	"bytes"
	"context"
	"fmt"
	"okur/internal/config"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
)

// TestSpeed measures how fast pages appear. It drives the real, sandboxed
// worker on a simulated 60 Hz display the size of a typical window, and
// replays reading through the same key handling as the window.
//
//	make speed                          a generated two-column paper
//	make speed PDF="a.pdf b.pdf"        your papers
//	make speed WORKERS=1                 another number of workers
//
// It fails if a page is ever drawn half-way, or if a page reached at reading
// pace is not whole on the first frame.
func TestSpeed(t *testing.T) {
	papers := strings.Fields(os.Getenv("OKUR_SPEED_PDF"))
	if len(papers) == 0 {
		if os.Getenv("OKUR_SPEED") == "" {
			t.Skip("make speed runs this")
		}
		path := filepath.Join(t.TempDir(), "generated.pdf")
		if err := os.WriteFile(path, generatedPaper(12), 0600); err != nil {
			t.Fatal(err)
		}
		papers = []string{path}
	}
	for _, path := range papers {
		t.Run(filepath.Base(path), func(t *testing.T) { speed(t, path) })
	}
}

const frame = time.Second / 60 // a vsync every 16.7 ms

// The window: 1056x1066 with a 22-pixel status line, at scale 1.
const speedW, speedH = 1056, 1066

// timing adds up the work of all workers.
type timing struct {
	mu                            sync.Mutex
	tiles, texts, indexed         int
	tileTime, textTime, indexTime time.Duration
}
type timedWorker struct {
	*pdf.Client
	t *timing
}

func (w timedWorker) Render(tile pdf.Tile) ([]uint32, error) {
	start := time.Now()
	b, err := w.Client.Render(tile)
	w.t.mu.Lock()
	w.t.tiles++
	w.t.tileTime += time.Since(start)
	w.t.mu.Unlock()
	return b, err
}
func (w timedWorker) Text(page int) (pdf.Text, error) {
	start := time.Now()
	t, err := w.Client.Text(page)
	w.t.mu.Lock()
	w.t.texts++
	w.t.textTime += time.Since(start)
	w.t.mu.Unlock()
	return t, err
}

func (w timedWorker) Search(page int) (pdf.Text, error) {
	start := time.Now()
	g, err := w.Client.Search(page)
	w.t.mu.Lock()
	w.t.indexed++
	w.t.indexTime += time.Since(start)
	w.t.mu.Unlock()
	return g, err
}

// speedRun plays the window: it draws when a key or a worker's result changed
// something, but never before the last frame's callback, which comes at the
// display's next vsync.
type speedRun struct {
	t       *testing.T
	a       *App
	c       canvas
	wake    chan struct{}
	draws   int
	drawing time.Duration // spent in draw
	vsync   time.Time     // frames reach the screen at vsync + k frames
	pending time.Time     // when the last frame reaches the screen
	indexed time.Time     // when the search index was complete
}

func (r *speedRun) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// frame draws the next frame as soon as the window would, or gives up at
// deadline. A drawn frame reaches the screen at r.pending.
func (r *speedRun) frame(deadline time.Time) bool {
	for {
		r.collectDirty()
		now := time.Now()
		if r.a.dirty && !now.Before(r.pending) {
			r.a.draw(r.c, 1)
			r.draws++
			r.drawing += time.Since(now)
			r.a.dirty, r.a.refresh = r.a.refresh, false
			r.pending = r.vsync.Add((now.Sub(r.vsync)/frame + 1) * frame)
			return true
		}
		if !now.Before(deadline) {
			return false
		}
		until := deadline
		if r.a.dirty && r.pending.Before(until) {
			until = r.pending
		}
		select {
		case <-r.wake:
		case <-time.After(time.Until(until)):
		}
	}
}
func (r *speedRun) idle(d time.Duration) {
	for end := time.Now().Add(d); r.frame(end); {
	}
}
func (r *speedRun) press(keys string) {
	for _, k := range keys {
		r.a.handle(typed(int(k), 0))
	}
}
func (r *speedRun) whole() bool { return r.a.waiting == 0 && r.a.partial == 0 }
func (r *speedRun) collectDirty() {
	r.a.collect()
	if r.indexed.IsZero() && r.a.index.ready != nil && r.a.index.left == 0 {
		r.indexed = time.Now()
	}
}

// find draws until a search has shown its hit, whole. It returns when that
// frame reached the screen, counted from start, and how many frames showed a
// page drawn half-way.
func (r *speedRun) find(start time.Time) (took time.Duration, half int) {
	for {
		r.collectDirty()
		if f := &r.a.found; !f.waiting && !f.show && !r.a.dirty && r.whole() {
			return max(0, r.pending.Sub(start)), half
		}
		if !r.frame(start.Add(10 * time.Second)) {
			r.t.Fatalf("search never showed its hit: %+v", r.a.found)
		}
		if r.a.partial > 0 {
			half++
		}
	}
}
func (r *speedRun) search(query string) {
	r.press("/" + query)
	r.press(string(rune(0xff0d)))
}

// newRun opens the document with n workers in a simulated window.
func newRun(t *testing.T, f *os.File, n int, work *timing) (r *speedRun, stop func()) {
	client, err := pdf.Open(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(client.Pages, Store{}, Record{}, config.Default())
	r = &speedRun{t: t, a: a, c: canvas{make([]uint32, speedW*speedH), speedW, speedH}, wake: make(chan struct{}, 1), vsync: time.Now()}
	open := func(ctx context.Context) (worker, error) {
		c, err := pdf.Open(ctx, f)
		return timedWorker{c, work}, err
	}
	return r, a.render.start(timedWorker{client, work}, open, n, r.signal)
}

// rareWord is the longest word on the last page with text, in lower case: a
// search for it from the first page crosses the whole document.
func rareWord(a *App) string {
	for p := len(a.index.text) - 1; p >= 0; p-- {
		best := ""
		for _, w := range strings.Fields(a.index.lower[p]) {
			if len([]rune(w)) > len([]rune(best)) && !strings.ContainsFunc(w, func(r rune) bool { return !unicode.IsLetter(r) }) {
				best = w
			}
		}
		if best != "" {
			return best
		}
	}
	return "the"
}

// settle draws until the visible pages are whole. It returns when that frame
// reached the screen, counted from start, how many frames before it were not
// whole, and how many showed a page drawn half-way.
func (r *speedRun) settle(start time.Time) (took time.Duration, notWhole, half int) {
	if r.collectDirty(); !r.a.dirty && r.whole() {
		return max(0, r.pending.Sub(start)), 0, 0 // the screen is already whole
	}
	for {
		if !r.frame(start.Add(10 * time.Second)) {
			r.t.Fatalf("pages never became whole: %d waiting, %d partial, page %d, message %q, worker error %v", r.a.waiting, r.a.partial, r.a.l.pageAt(0)+1, r.a.msg, r.a.workerErr)
		}
		if r.a.partial > 0 {
			half++
		}
		if r.whole() {
			return r.pending.Sub(start), notWhole, half
		}
		notWhole++
	}
}

func speed(t *testing.T, path string) {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := config.Default().Workers
	if v, err := strconv.Atoi(os.Getenv("OKUR_SPEED_WORKERS")); err == nil && v > 0 {
		n = v
	}
	work := &timing{}
	start := time.Now()
	r, stop := newRun(t, f, n, work)
	defer stop()
	pages := len(r.a.l.sizes)

	var out bytes.Buffer
	fmt.Fprintf(&out, "\n%s: %d pages, %d workers, window %dx%d, 60 Hz\n", filepath.Base(path), pages, n, speedW, speedH-21)
	fmt.Fprintf(&out, "%-12s %-40s %s\n", "action", "ms until whole on screen, each press", "frames not whole, half-drawn")
	row := func(name string, took []time.Duration, notWhole, half int) {
		var s []string
		for _, d := range took {
			s = append(s, fmt.Sprint(d.Milliseconds()))
		}
		fmt.Fprintf(&out, "%-12s %-40s %d, %d\n", name, strings.Join(s, " "), notWhole, half)
		if half > 0 {
			t.Errorf("%s: %d frames showed a page drawn half-way", name, half)
		}
	}

	took, notWhole, half := r.settle(start)
	row("open", []time.Duration{took}, notWhole, half)
	// Moves to nearby pages must show them whole on the first frame. Zoom and
	// far jumps render from scratch: they are measured, not held to it.
	for _, step := range []struct {
		name, keys string
		presses    int
		atOnce     bool
	}{
		{"J", "J", 6, true}, {"K", "K", 2, true}, {"d", "d", 3, true}, {"Space", " ", 3, true}, {"j", "j", 8, true},
		{"zoom in", "+", 2, false}, {"zoom out", "-", 2, false}, {"G", "G", 1, false}, {"gg", "gg", 1, false},
	} {
		var all []time.Duration
		blank, halfFrames := 0, 0
		for range step.presses {
			r.idle(400 * time.Millisecond) // reading
			pressed := time.Now()
			r.press(step.keys)
			took, notWhole, half := r.settle(pressed)
			all = append(all, took)
			blank += notWhole
			halfFrames += half
			if step.atOnce && notWhole > 0 {
				t.Errorf("%s at reading pace: %d frames before the page was whole", step.name, notWhole)
			}
		}
		row(step.name, all, blank, halfFrames)
	}

	// J right after scrolling, while the next page peeks in at the bottom and
	// its prefetch may not be done: it must not be drawn half-way.
	var all []time.Duration
	blank, halfFrames := 0, 0
	for range 3 {
		r.press("gg")
		r.settle(time.Now())
		r.idle(400 * time.Millisecond)
		for range 4 {
			r.press("j")
			r.idle(33 * time.Millisecond)
		}
		pressed := time.Now()
		r.press("J")
		took, notWhole, half := r.settle(pressed)
		all = append(all, took)
		blank += notWhole
		halfFrames += half
	}
	row("J after j", all, blank, halfFrames)

	// Holding J: the key repeats every 33 ms, faster than anyone reads.
	r.press("gg")
	r.settle(time.Now())
	r.idle(400 * time.Millisecond)
	shown, blank, halfFrames := 0, 0, 0
	for range min(10, pages-1) {
		r.press("J")
		for end := time.Now().Add(33 * time.Millisecond); r.frame(end); {
			shown++
			if !r.whole() {
				blank++
			}
			if r.a.partial > 0 {
				halfFrames++
			}
		}
	}
	pressed := time.Now()
	took, notWhole, half = r.settle(pressed)
	row("J, held", []time.Duration{took}, blank+notWhole, halfFrames+half)
	fmt.Fprintf(&out, "%-12s %d of %d frames were not whole while J was held\n", "", blank, shown)

	// Search, as Sioyek does: from the index, built in the background.
	for end := time.Now().Add(10 * time.Second); r.indexed.IsZero() && time.Now().Before(end); {
		r.idle(100 * time.Millisecond)
	}
	if r.indexed.IsZero() {
		t.Fatalf("index incomplete: %d pages left", r.a.index.left)
	}
	word := rareWord(r.a)
	r.press("gg")
	r.settle(time.Now())
	r.idle(400 * time.Millisecond)
	pressed = time.Now()
	r.search(word)
	scan := time.Since(pressed)
	took, half = r.find(pressed)
	row("find", []time.Duration{took}, 0, half)
	all, halfFrames = nil, 0
	for range min(3, r.a.found.total) {
		r.idle(400 * time.Millisecond)
		pressed := time.Now()
		r.press("n")
		took, half := r.find(pressed)
		all = append(all, took)
		halfFrames += half
	}
	row("n", all, 0, halfFrames)
	hits := r.a.found.total
	r.press(string(rune(0xff1b)))
	r.a.query = "the"
	common := time.Now()
	r.a.find(1)
	commonScan := time.Since(common)
	fmt.Fprintf(&out, "%-12s %q: %d hits, searched in %.2f ms; \"the\": %d hits in %.2f ms\n", "", word, hits, ms(scan, 1), r.a.found.total, ms(commonScan, 1))
	r.press(string(rune(0xff1b)))

	// Right after opening, the search waits for the index to reach the word.
	cold, stopCold := newRun(t, f, n, &timing{})
	defer stopCold()
	cold.settle(time.Now())
	pressed = time.Now()
	cold.search(word)
	took, half = cold.find(pressed)
	row("find, cold", []time.Duration{took}, 0, half)
	fmt.Fprintf(&out, "%-12s right after opening; the index took %d ms after opening, alone\n", "", r.indexed.Sub(start).Milliseconds())

	fmt.Fprintf(&out, "window: %d frames drawn, %.2f ms each\n", r.draws, ms(r.drawing, r.draws))
	work.mu.Lock()
	fmt.Fprintf(&out, "workers: %d tiles, %.2f ms each; %d page texts, %.2f ms each; %d pages indexed, %.2f ms each\n", work.tiles, ms(work.tileTime, work.tiles), work.texts, ms(work.textTime, work.texts), work.indexed, ms(work.indexTime, work.indexed))
	work.mu.Unlock()
	fmt.Print(out.String())
}
func ms(d time.Duration, n int) float64 { return float64(d.Microseconds()) / 1000 / float64(max(n, 1)) }

// generatedPaper writes a two-column paper: dense text on every page and a
// plot of many short lines on every other one, so rendering costs show.
func generatedPaper(pages int) []byte {
	seed := uint32(1)
	random := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>8) % n }
	words := strings.Fields("flow vegetation turbulent boundary layer velocity the of and in drag canopy wake shear stress measured model patch channel sediment a to with is")
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Times-Roman >>"}
	var kids []string
	for p := range pages {
		var s strings.Builder
		s.WriteString("BT /T 9 Tf 10.5 TL\n")
		for col := range 2 {
			top := 740
			if p%2 == 1 && col == 0 {
				top = 500
			}
			fmt.Fprintf(&s, "1 0 0 1 %d %d Tm\n", 54+col*262, top)
			for y := float64(top); y > 60; y -= 10.5 {
				var line []string
				for n := 0; n < 50; n += len(line[len(line)-1]) + 1 {
					line = append(line, words[random(len(words))])
				}
				fmt.Fprintf(&s, "(%s) Tj T*\n", strings.Join(line, " "))
			}
		}
		s.WriteString("ET\n")
		if p%2 == 1 {
			s.WriteString("0.4 w 0 0 0.6 RG 54 520 242 220 re S\n0.3 w 0.7 0 0 RG 54 630 m\n")
			for i := range 3000 {
				fmt.Fprintf(&s, "%.2f %d l\n", 54+float64(i)*242/3000, 540+random(180))
			}
			s.WriteString("S\n")
		}
		content := s.String()
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /T 3 0 R >> >> /Contents %d 0 R >>", len(objs)+2),
			fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
		kids = append(kids, fmt.Sprintf("%d 0 R", len(objs)-1))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pages)
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, obj := range objs {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, n := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}
