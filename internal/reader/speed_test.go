package reader

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"okur/internal/config"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
//	make speed PAPER="scan alpha"       other generated papers, see papers
//	make speed WORKERS=1                 another number of workers
//
// The times are simulated: they end at the display's next refresh after the
// frame was drawn. The compositor and the real screen are not measured.
//
// It fails if a page is ever drawn half-way, or if a page reached at reading
// pace is not whole on the first frame.
func TestSpeed(t *testing.T) {
	paths, names := strings.Fields(os.Getenv("OKUR_SPEED_PDF")), strings.Fields(os.Getenv("OKUR_SPEED_PAPER"))
	if len(paths)+len(names) == 0 {
		if os.Getenv("OKUR_SPEED") == "" {
			t.Skip("make speed runs this")
		}
		names = []string{"generated"}
	}
	for _, name := range names {
		p, ok := papers[name]
		if !ok {
			t.Fatalf("no paper %q: there are generated, scan, alpha, vector and long", name)
		}
		path := filepath.Join(t.TempDir(), name+".pdf")
		if err := os.WriteFile(path, p.write(p.pages), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) { speed(t, path) })
	}
}

const frame = time.Second / 60 // a vsync every 16.7 ms

// nextRefresh is when a frame finished at done reaches the screen: the first
// refresh after it, counted from the one at vsync. A frame finished right on a
// refresh waits for the next.
func nextRefresh(vsync, done time.Time) time.Time {
	return vsync.Add((done.Sub(vsync)/frame + 1) * frame)
}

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
	crossed int           // draws that a refresh passed by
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
			done := time.Now()
			r.drawing += done.Sub(now)
			r.a.dirty, r.a.refresh = r.a.refresh, false
			r.pending = nextRefresh(r.vsync, done)
			if r.pending.After(nextRefresh(r.vsync, now)) {
				r.crossed++
			}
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
	fmt.Fprintf(&out, "\n%s: %d pages, %d workers, window %dx%d at scale 1, 60 Hz simulated, %s\n", filepath.Base(path), pages, n, speedW, speedH-21, runtime.Version())
	fmt.Fprintf(&out, "%-12s %-40s %-7s %s\n", "action", "ms from input to whole frame, each press", "median", "frames not whole, half-drawn")
	row := func(name string, took []time.Duration, notWhole, half int) {
		var s []string
		for _, d := range took {
			s = append(s, fmt.Sprint(d.Milliseconds()))
		}
		mid := "-"
		if len(took) > 0 {
			mid = fmt.Sprint(median(took).Milliseconds())
		}
		fmt.Fprintf(&out, "%-12s %-40s %-7s %d, %d\n", name, strings.Join(s, " "), mid, notWhole, half)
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

	fmt.Fprintf(&out, "window: %d frames drawn, %.2f ms each; %d missed a refresh while drawn\n", r.draws, ms(r.drawing, r.draws), r.crossed)
	work.mu.Lock()
	fmt.Fprintf(&out, "time inside worker calls, not from input: %d tiles, %.2f ms each; %d page texts, %.2f ms each; %d pages indexed, %.2f ms each\n", work.tiles, ms(work.tileTime, work.tiles), work.texts, ms(work.textTime, work.texts), work.indexed, ms(work.indexTime, work.indexed))
	work.mu.Unlock()
	fmt.Print(out.String())
}

// median is the middle one, or the later of the middle two; 0 for none.
func median(d []time.Duration) time.Duration {
	if len(d) == 0 {
		return 0
	}
	d = slices.Sorted(slices.Values(d))
	return d[len(d)/2]
}
func ms(d time.Duration, n int) float64 { return float64(d.Microseconds()) / 1000 / float64(max(n, 1)) }

// papers are what make speed can write itself. All but the first are asked for
// with PAPER, as they are slow.
var papers = map[string]struct {
	pages int
	write func(pages int) []byte
}{
	"generated": {12, generatedPaper},
	"scan":      {12, scanPaper},
	"alpha":     {12, alphaPaper},
	"vector":    {12, vectorPaper},
	"long":      {600, generatedPaper},
}

// generatedPaper writes a two-column paper: dense text on every page and a
// plot of many short lines on every other one, so rendering costs show.
func generatedPaper(pages int) []byte {
	seed := uint32(1)
	random := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>8) % n }
	words := strings.Fields("flow vegetation turbulent boundary layer velocity the of and in drag canopy wake shear stress measured model patch channel sediment a to with is")
	return paper(pages, nil, func(p int) (string, string) {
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
		return "", s.String()
	})
}

// scanPaper writes pages that are one gray 200 dpi JPEG each, with no text.
func scanPaper(pages int) []byte {
	const w, h = 1700, 2200
	seed := uint32(1)
	random := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>8) % n }
	var images []string
	for range pages {
		img := image.NewGray(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				ink := x > 150 && x < w-150 && y > 150 && y < h-150 && y%30 < 18 && x/7*7919%5 > 1 && (x+y/4)%7 < 4
				shade := 225 + random(20)
				if ink {
					shade = 30 + random(40)
				}
				img.SetGray(x, y, color.Gray{Y: uint8(shade)})
			}
		}
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, nil); err != nil {
			panic(err)
		}
		images = append(images, fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n%s\nendstream", w, h, b.Len(), b.String()))
	}
	return paper(pages, images, func(p int) (string, string) {
		return fmt.Sprintf(" /XObject << /I %d 0 R >>", 4+p), "q 612 0 0 792 0 0 cm /I Do Q\n"
	})
}

// alphaPaper writes text under many see-through shapes, half of them blended.
func alphaPaper(pages int) []byte {
	seed := uint32(1)
	random := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>8) % n }
	states := []string{"<< /Type /ExtGState /ca 0.3 >>", "<< /Type /ExtGState /ca 0.5 /BM /Multiply >>"}
	return paper(pages, states, func(p int) (string, string) {
		var s strings.Builder
		s.WriteString("BT /T 12 Tf 14 TL 54 740 Td\n")
		for range 48 {
			s.WriteString("(measured shear stress under the canopy, layer over layer over layer) Tj T*\n")
		}
		s.WriteString("ET\n")
		for i := range 60 {
			x, y, w := random(400), random(550), 80+random(130)
			fmt.Fprintf(&s, "/G%d gs 0.%d 0.%d 0.%d rg %d %d m %d %d %d %d %d %d c h f\n", i%2, random(10), random(10), random(10), x, y, x, y+w, x+w, y+w, x+w, y)
		}
		return " /ExtGState << /G0 4 0 R /G1 5 0 R >>", s.String()
	})
}

// vectorPaper writes a map on every page: thousands of small filled and
// outlined shapes.
func vectorPaper(pages int) []byte {
	seed := uint32(1)
	random := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>8) % n }
	return paper(pages, nil, func(p int) (string, string) {
		var s strings.Builder
		s.WriteString("0.3 w\n")
		for range 8000 {
			x, y := 40+random(520), 40+random(700)
			fmt.Fprintf(&s, "0.%d 0.%d 0.%d rg %d %d m %d %d l %d %d l %d %d l b\n", random(10), random(10), random(10), x, y, x+random(12), y+random(12), x+random(12), y-random(12), x-random(12), y-random(12))
		}
		return "", s.String()
	})
}

// paper writes a PDF of letter pages. extra are objects from number 4 on;
// page gives a page's resources besides the font /T, and its content.
func paper(pages int, extra []string, page func(p int) (resources, content string)) []byte {
	objs := append([]string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Times-Roman >>"}, extra...)
	var kids []string
	for p := range pages {
		resources, content := page(p)
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /T 3 0 R >>%s >> /Contents %d 0 R >>", resources, len(objs)+2),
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
