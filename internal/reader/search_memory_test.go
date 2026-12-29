package reader

import (
	"context"
	"fmt"
	"okur/internal/config"
	"okur/internal/pdf"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unsafe"
)

// searchQueries are a frequent letter, a frequent word, a mixed-case one, one
// beyond ASCII and one on no page.
var searchQueries = []string{"e", "the", "The", "ş", "absent words"}

// searchPages are n pages of some 3,000 letters.
func searchPages(n int) []string {
	line := "The search of the text keeps where each match is. Şu şehir, THE same one here. "
	pages := make([]string, n)
	for i := range pages {
		pages[i] = fmt.Sprint(i, " ", strings.Repeat(line, 36))
	}
	return pages
}

// BenchmarkFind is a search through 1,000 indexed pages.
func BenchmarkFind(b *testing.B) {
	pages := searchPages(1000)
	a := searchApp(pages...)
	for p, text := range pages {
		a.indexPage(p, text, nil)
	}
	for _, q := range searchQueries {
		b.Run(q, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				a.query = q
				a.find(1)
			}
			b.ReportMetric(float64(a.found.total), "hits")
		})
	}
}

// oldHits are the hits as spans [start, end) of a page's text, found the
// plain way.
func oldHits(text, query string) (spans [][2]int) {
	if !strings.ContainsFunc(query, unicode.IsUpper) {
		text, query = strings.Map(fold, text), strings.Map(fold, query)
	}
	for i := 0; ; {
		j := strings.Index(text[i:], query)
		if j < 0 {
			return spans
		}
		i += j
		spans = append(spans, [2]int{i, i + len(query)})
		i += len(query)
	}
}

// Hits kept as starts are the spans a plain search finds, in order, and
// take 4 bytes each.
func TestHitsAsStarts(t *testing.T) {
	pages := append(searchPages(20), "", "eee", "THE the The", "İı ŞŞşş é")
	a := searchApp(pages...)
	for p, text := range pages {
		a.indexPage(p, text, nil)
	}
	for _, q := range append(searchQueries, "ee", "Ş", "şş", "é") {
		a.query = q
		a.find(1)
		total := 0
		for p, text := range pages {
			want := oldHits(text, q)
			total += len(want)
			hits := a.found.hits[p]
			if hits == nil || len(hits) != len(want) {
				t.Fatalf("%q on page %d: %d hits, want %d", q, p, len(hits), len(want))
			}
			// Allocation sizes go up in steps of an eighth at most, or 16 bytes.
			if cap(hits) > len(hits)+len(hits)/8+4 {
				t.Errorf("%q on page %d: room for %d hits, %d kept", q, p, cap(hits), len(hits))
			}
			for i, start := range hits {
				if got := [2]int{int(start), int(start) + len(a.found.needle)}; got != want[i] {
					t.Fatalf("%q on page %d, hit %d: %v, want %v", q, p, i, got, want[i])
				}
			}
		}
		if a.found.total != total {
			t.Errorf("%q: %d hits counted, want %d", q, a.found.total, total)
		}
	}
}

// pageSource gives each page its text, as glyphs and for the index.
type pageSource struct {
	flatSource
	pages []string
}

func (s pageSource) Text(p int) (pdf.Text, error) {
	gs := glyphs(s.pages[p])
	text, lines := pdf.SearchLines(gs)
	return pdf.Text{Glyphs: gs, Search: text, Lines: lines}, nil
}
func (s pageSource) Search(p int) (pdf.Text, error) {
	t, err := s.Text(p)
	t.Glyphs = nil
	return t, err
}
func (pageSource) Outline() ([]pdf.Entry, error) { return nil, nil }

// Hits are kept as marks only near the view, however far n goes and though
// the glyphs are still cached, and are the same marks when it comes back,
// also when the glyphs had to be read again.
func TestHitMarksStayNearView(t *testing.T) {
	const n = 40
	src := pageSource{flatSource{make(map[pdf.Tile]int)}, slices.Repeat([]string{"a flow and a flow"}, n)}
	a := newApp(slices.Repeat([]pdf.Size{{W: 612, H: 792}}, n), Store{}, Record{}, config.Default())
	c := canvas{make([]uint32, 600*400), 600, 400}
	work(t, a, c, src)
	a.query = "flow"
	a.find(1)
	work(t, a, c, src)
	first := slices.Clone(a.found.marks[0])
	if len(first) != 2 || len(first[0].Quads) != 1 || first[0].Text != "flow" {
		t.Fatalf("marks %+v", first)
	}
	for k := range 2*n - 1 {
		a.next(1)
		work(t, a, c, src)
		if p, at := a.current(); p != (k+1)/2 || at != (k+1)%2 || a.selection[0].Page != p {
			t.Fatalf("press %d: hit %d on page %d, selection %+v", k, at, p, a.selection)
		}
		if len(a.found.marks) > 5 {
			t.Fatalf("press %d: marks kept for %d pages", k, len(a.found.marks))
		}
	}
	if _, ok := a.found.marks[0]; ok {
		t.Fatal("page 1's marks are kept, far from the view")
	}
	a.cache.drop(textTask(0)) // as when the cache is full
	a.next(1)
	work(t, a, c, src)
	if p, at := a.current(); p != 0 || at != 0 {
		t.Fatalf("back: hit %d on page %d", at, p)
	}
	if !reflect.DeepEqual(a.found.marks[0], first) || !reflect.DeepEqual(a.selection, first[:1]) {
		t.Fatalf("back: marks %+v, want %+v", a.found.marks[0], first)
	}
}

// closeSource is a pageSource as a worker.
type closeSource struct{ pageSource }

func (closeSource) Kill()  {}
func (closeSource) Close() {}

// Render counts nothing, so two workers may share it.
func (s closeSource) Render(t pdf.Tile) ([]uint32, error) {
	return make([]uint32, t.W*t.H), nil
}

// While the window collects nothing, finished results are at most one plan:
// the workers run dry until it plans again. Stopping does not wait for the
// results to be collected.
func TestResultsWaitingAreOnePlan(t *testing.T) {
	const n = 3 * indexBatch
	pages := searchPages(n)
	src := closeSource{pageSource{flatSource{}, pages}}
	a := newApp(slices.Repeat([]pdf.Size{{W: 612, H: 792}}, n), Store{}, Record{}, config.Default())
	c := canvas{make([]uint32, 900*720), 900, 720}
	a.draw(c, 1)
	planned := len(a.planned)
	stop := a.render.start(src, func(context.Context) (worker, error) { return src, nil }, 2, func() {})
	results := func() (done []result, idle bool) {
		a.render.mu.Lock()
		defer a.render.mu.Unlock()
		return slices.Clone(a.render.done), len(a.render.queue)+len(a.render.running) == 0
	}
	wait := func() []result {
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if done, idle := results(); idle {
				return done
			}
		}
		t.Fatal("the workers do not run dry")
		return nil
	}
	done := wait()
	if len(done) != planned {
		t.Errorf("%d results wait, %d were planned", len(done), planned)
	}
	pixels, text := 0, 0
	for _, r := range done {
		pixels += 4 * len(r.pixels)
		text += len(r.text.Search) + 4*len(r.text.Lines) + 40*len(r.text.Glyphs)
	}
	if pixels > a.cache.limit {
		t.Errorf("%d MiB of tiles wait, the cache holds %d", pixels>>20, a.cache.limit>>20)
	}
	t.Logf("%d results wait: %d KiB of tiles, %d KiB of text", len(done), pixels>>10, text>>10)

	// Collected, they are gone, and the rest is indexed.
	for a.index.left > 0 {
		a.collect()
		a.draw(c, 1)
		wait()
	}
	a.collect()
	index := 0
	for p := range pages {
		index += len(a.index.text[p]) + 4*len(a.index.lines[p])
		if unsafe.StringData(a.index.lower[p]) != unsafe.StringData(a.index.text[p]) {
			index += len(a.index.lower[p])
		}
	}
	for _, q := range searchQueries {
		a.query = q
		a.find(1)
		hits := 0
		for _, h := range a.found.hits {
			hits += 4 * cap(h)
		}
		t.Logf("%d pages, index %d KiB; %q: %d hits, %d KiB", n, index>>10, q, a.found.total, hits>>10)
	}

	// Stopped with results not collected.
	a.l.scroll = a.l.tops[n/2]
	a.draw(c, 1)
	if len(wait()) == 0 {
		t.Fatal("no results wait")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("stop waits for results to be collected")
	}
}
