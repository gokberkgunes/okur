package font

import (
	"testing"
	"time"
)

func TestFont(t *testing.T) {
	start := time.Now()
	f, err := Open("monospace:size=11")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	t.Logf("opened in %v: ascent %d, height %d", time.Since(start), f.Ascent(), f.Height())
	// 11 points at 96 dpi are about 15 pixels.
	if f.Height() < 14 || f.Height() > 25 || f.Ascent() >= f.Height() {
		t.Fatalf("ascent %d, height %d", f.Ascent(), f.Height())
	}
	g := f.Glyph('A')
	ink := 0
	for _, a := range g.Pix {
		ink += int(a)
	}
	if ink == 0 || g.Top <= 0 || g.Advance <= 0 {
		t.Fatalf("A: %+v", g)
	}
	if f.Width("mmmm") != 4*f.Width("i") {
		t.Fatal("monospace is not monospaced")
	}
	// Turkish letters and the lists' signs.
	for _, r := range "çğıöşüÇĞİÖŞÜ•…" {
		if g := f.Glyph(r); len(g.Pix) == 0 {
			t.Errorf("no glyph for %q", r)
		}
	}
	// At scale 2 everything doubles.
	h := f.Height()
	f.Scale(2)
	if d := f.Height() - 2*h; d < -2 || d > 2 {
		t.Fatalf("height %d at scale 2, %d at 1", f.Height(), h)
	}
	if _, err := Open("monospace:size=x"); err == nil {
		t.Fatal("a bad name opened")
	}
}
