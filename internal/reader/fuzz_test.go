package reader

import (
	"bytes"
	"encoding/json"
	"math"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"testing"
)

// At any size, zoom and rotation a point on a page goes to the view and
// back, pages follow one another, the view stays in the document, and a
// place saved is the place restored.
func FuzzLayout(f *testing.F) {
	f.Add(uint16(984), uint16(740), uint8(120), 1.25, uint8(1), float32(321), float32(780), uint8(3), float32(.2), float32(.3), 13.0, 112.0)
	f.Add(uint16(1), uint16(1), uint8(0), 0.0, uint8(0), float32(1), float32(20000), uint8(0), float32(0), float32(1), 0.0, 0.0)
	f.Add(uint16(7680), uint16(4320), uint8(255), 32.0, uint8(3), float32(14400), float32(.5), uint8(20), float32(1), float32(0), -1e9, 1e12)
	f.Add(uint16(300), uint16(400), uint8(60), 0.0001, uint8(2), float32(612), float32(792), uint8(7), float32(.5), float32(.5), 1e300, -1e300)
	f.Fuzz(func(t *testing.T, width, height uint16, dpi uint8, zoom float64, rotation uint8, w, h float32, more uint8, px, py float32, pan, scroll float64) {
		// The zooms newApp lets through. A PDF page is 14,400 points at most
		// by the format; okur takes a million, where a float32 place is
		// coarser than a pixel at full zoom.
		unit := func(v float32) bool { return v >= 0 && v <= 1 }
		size := func(v float32) bool { return v >= .1 && v <= 20000 }
		if width == 0 || height == 0 || !(zoom >= 0 && zoom <= 32) || !size(w) || !size(h) || !unit(px) || !unit(py) || math.IsNaN(pan) || math.IsNaN(scroll) {
			t.Skip()
		}
		l := layout{sizes: []pdf.Size{{W: w, H: h}, {W: h, H: w}, {W: 612, H: 792}}}
		for range more % 32 {
			l.sizes = append(l.sizes, pdf.Size{W: w, H: h})
		}
		l.rebuild(int(width), int(height), 1+float64(dpi)/120, zoom, int(rotation%4))
		n := len(l.sizes)
		inside := func(what string) {
			t.Helper()
			mid, _ := l.dimensions(l.pageAt(float64(l.height) / 2))
			bound := max(0, (mid*l.scale-float64(l.width))/2)
			if !(l.scroll >= 0 && l.scroll <= max(0, l.tops[n]-float64(l.height)) && math.Abs(l.pan) <= bound) {
				t.Fatalf("%s: scroll %v of %v, pan %v of %v", what, l.scroll, l.tops[n], l.pan, bound)
			}
		}
		l.pan, l.scroll = pan, scroll
		l.clamp()
		inside("clamped")

		for i, s := range l.sizes {
			if _, _, _, high := l.frame(i); l.tops[i]+float64(high) > l.tops[i+1] {
				t.Fatalf("page %d, %d high, from %v runs over %v", i, high, l.tops[i], l.tops[i+1])
			}
			if got := l.pageAt(l.tops[i] - l.scroll + .5); got != i {
				t.Fatalf("page %d's first row is on page %d", i, got)
			}
			p := pdf.Point{X: px * s.W, Y: py * s.H}
			u, v := l.rotated(i, p)
			x, y := l.origin(i)
			got := l.point(i, x+u*l.scale, y+v*l.scale)
			// Points are float32: some rounding of the page's size.
			if off := math.Hypot(float64(got.X-p.X), float64(got.Y-p.Y)); !(off <= 1e-6*float64(s.W+s.H)) {
				t.Fatalf("page %d: %v came back as %v", i, p, got)
			}
		}

		// Restored, the view is within a pixel of where it was.
		pan, scroll = l.pan, l.scroll
		middle := l.pageAt(float64(l.height) / 2)
		p := l.place(zoom)
		l.pan, l.scroll = 0, 0
		l.anchor(p.Page, pdf.Point{X: float32(p.X), Y: float32(p.Y)}, float64(l.width)/2, 0)
		inside("restored")
		if math.Abs(l.scroll-scroll) > 1 {
			t.Fatalf("scroll %v restored as %v", scroll, l.scroll)
		}
		// The page in the middle bounds the pan: a pixel may change it.
		if l.pageAt(float64(l.height)/2) == middle && math.Abs(l.pan-pan) > 1 {
			t.Fatalf("pan %v restored as %v", pan, l.pan)
		}
	})
}

// Whatever a record's file holds, okur reads it or refuses it. One read is
// saved and read again the same; one refused, or an edit refused, leaves the
// file as it was and nothing beside it.
func FuzzRecord(f *testing.F) {
	full, err := json.Marshal(Record{Version: 1, Path: "/a.pdf", Place: Place{Page: 2, X: 1.5, Zoom: 1.25, Rotation: 1},
		Highlights: []Mark{{ID: "a", Note: "ş\n\"<", Color: 1, Text: "vege-\ntated", Quads: []pdf.Quad{{}}, Moved: true}},
		Bookmarks:  []Bookmark{{Key: "a", Page: 1, Y: 3, Text: "x"}}})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(full, "note")
	f.Add(full[:len(full)/2], "cut short")
	f.Add([]byte{}, "empty")
	f.Add([]byte("null"), "")
	f.Add([]byte(`{"Version":2}`), "newer")
	f.Add([]byte(`{"Highlights":[],"Bookmarks":[],"Other":1} trailing`), "a\xffb")
	f.Add([]byte(`{"Place":{"X":1e999}}`), "too large")
	f.Fuzz(func(t *testing.T, stored []byte, note string) {
		if len(stored) > 16<<10 || len(note) > 1<<10 {
			t.Skip()
		}
		dir := t.TempDir()
		s := Store{file: filepath.Join(dir, "a.json"), path: "/a.pdf"}
		if err := os.WriteFile(s.file, stored, 0600); err != nil {
			t.Fatal(err)
		}
		holds := func(what string, want []byte) {
			t.Helper()
			got, err := os.ReadFile(s.file)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s: the file holds %q, %v, want %q", what, got, err, want)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".record-*")); len(left) != 0 {
				t.Fatalf("%s: left behind %v", what, left)
			}
		}
		old, err := s.load()
		place := Place{Page: 7, X: 1. / 3, Zoom: 2}
		add := func(r *Record) { r.Highlights = append(r.Highlights, Mark{ID: "new", Note: note}) }
		saved, saveErr := s.Save(place, add)
		if err != nil {
			if saveErr == nil || published(saveErr) {
				t.Fatalf("a record that does not load (%v) was saved over: %v", err, saveErr)
			}
			holds("refused record", stored)
			return
		}
		if saveErr != nil || old.Version != 1 {
			t.Fatalf("version %d: %v", old.Version, saveErr)
		}
		old.Path, old.Place = s.path, place
		add(&old)
		want, err := json.Marshal(old)
		if err != nil {
			t.Fatal(err)
		}
		holds("saved", want)
		if got, _ := json.Marshal(saved); !bytes.Equal(got, want) {
			t.Fatalf("Save returned %s, want %s", got, want)
		}
		r, err := s.load()
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(r); !bytes.Equal(got, want) {
			t.Fatalf("read again %s, want %s", got, want)
		}
		// JSON has no NaN.
		if _, err := s.Save(Place{X: math.NaN()}, add); err == nil || published(err) {
			t.Fatalf("a place that is no number: %v", err)
		}
		holds("refused edit", want)
	})
}
