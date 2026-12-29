package reader

import (
	"context"
	"math"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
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

// openStore finds doc's record as opening it does.
func openStore(doc *os.File, path string) (Store, Record, error) {
	info, err := doc.Stat()
	if err != nil {
		return Store{}, Record{}, err
	}
	sum, err := hashFile(context.Background(), doc, info.Size())
	if err != nil {
		return Store{}, Record{}, err
	}
	return OpenStore(sum, path)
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
	s, _, err := openStore(doc, path)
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
	_, r, err := openStore(doc, dest)
	if err != nil || len(r.Highlights) != 2 || r.Highlights[0].ID == r.Highlights[1].ID {
		t.Fatalf("stored marks %v: %v", r.Highlights, err)
	}
}

// A new version saved over the old one takes over its record; the old record
// stays for the old version.
func TestNewVersionInheritsRecord(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	path := filepath.Join(dir, "paper.pdf")
	open := func(content string) (Store, Record) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		doc, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer doc.Close()
		s, r, err := openStore(doc, path)
		if err != nil {
			t.Fatal(err)
		}
		return s, r
	}
	s, _ := open("version one")
	marks := []Mark{{ID: "a", Page: 1, Text: "vege-\ntated"}, {ID: "b", Page: 2}}
	if _, err := s.Save(Place{Page: 3}, func(r *Record) {
		r.Highlights, r.Bookmarks = marks, []Bookmark{{Key: "a", Page: 2}}
	}); err != nil {
		t.Fatal(err)
	}
	old := s.file
	if err := os.Chtimes(old, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	// A highlight without text, a box on a scanned page, has nothing to be
	// found by: it stays where it was.
	s, r := open("version two")
	if s.file == old || r.Place.Page != 3 || len(r.Highlights) != 2 || !r.Highlights[0].Moved || r.Highlights[1].Moved || len(r.Bookmarks) != 1 {
		t.Fatalf("inherited %+v", r)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("the old version's record is gone")
	}
	// The newest record for the path wins.
	if _, err := s.Save(Place{Page: 5}, nil); err != nil {
		t.Fatal(err)
	}
	if _, r = open("version three"); r.Place.Page != 5 {
		t.Fatalf("inherited from the older record: %+v", r.Place)
	}
	if _, r = open("version two"); r.Place.Page != 5 || !r.Highlights[0].Moved {
		t.Fatal("version two lost its own record")
	}
	other := filepath.Join(dir, "other.pdf")
	if err := os.WriteFile(other, []byte("version four"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, _ := os.Open(other)
	defer doc.Close()
	if _, r, _ := openStore(doc, other); len(r.Highlights) != 0 || r.Place.Page != 0 {
		t.Fatal("another path inherited")
	}
}
