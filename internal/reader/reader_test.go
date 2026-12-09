package reader

import (
	"math"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestRotatedPointRoundTrip(t *testing.T) {
	l := layout{sizes: []pdf.Size{{W: 321, H: 780}, {W: 600, H: 400}}}
	for r := 0; r < 4; r++ {
		l.rebuild(984, 740, 2, 1.25, r)
		l.scroll = 112
		l.pan = 13
		p := pdf.Point{X: 53.75, Y: 172.125}
		u, v := l.rotated(1, p)
		x, y := l.origin(1)
		got := l.point(1, x+u*l.scale, y+v*l.scale)
		if math.Hypot(float64(got.X-p.X), float64(got.Y-p.Y)) > .001 {
			t.Fatalf("rotation %d: got %v", r, got)
		}
	}
}
func TestConcurrentWindowsMergeAndRename(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	path := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(path, []byte("same document"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	s, _, err := OpenStore(doc, path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, id := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Save(Place{}, func(r *Record) { r.Highlights = append(r.Highlights, Mark{ID: id}) })
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	dest := filepath.Join(dir, "renamed.pdf")
	if err = os.Rename(path, dest); err != nil {
		t.Fatal(err)
	}
	_, r, err := OpenStore(doc, dest)
	if err != nil || len(r.Highlights) != 2 || r.Highlights[0].ID == r.Highlights[1].ID {
		t.Fatalf("stored marks %v: %v", r.Highlights, err)
	}
}
