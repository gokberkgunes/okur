package font

import (
	"fmt"
	"os"
	"runtime/debug"
	"strings"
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

// resident is the memory this process has in use, in bytes.
func resident(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		t.Fatal(err)
	}
	var size, pages int
	if _, err := fmt.Sscan(string(b), &size, &pages); err != nil {
		t.Fatal(err)
	}
	return pages * os.Getpagesize()
}

// A font file that opens but cannot be set to the size, here past FreeType's
// 65535 pixels, is freed at once: not kept until Close, nor for good when it
// was to be the font itself.
func TestFailedSizeFreesFile(t *testing.T) {
	const name, huge = "monospace", "monospace:pixelsize=70000"
	_, file, index, ok := match(name, 0)
	if !ok {
		t.Fatal("no monospace font")
	}
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(huge); err == nil || !strings.Contains(err.Error(), "has no size") {
		t.Fatalf("sizing did not fail: %v", err)
	}

	// A face for a character the font lacks.
	f, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	key := fmt.Sprint(file, ":", index)
	px, kept, face := f.px, len(f.data), f.opened[key]
	delete(f.opened, key)
	f.px = 70000
	if _, err := f.open(file, index); err == nil || len(f.data) != kept || len(f.opened) != 0 {
		t.Fatalf("error %v, %d files kept, %d before", err, len(f.data), kept)
	}
	f.px = px
	if _, err := f.open(file, index); err != nil || len(f.data) != kept+1 {
		t.Fatalf("the right size after a wrong one: %v, %d files", err, len(f.data))
	}
	f.opened["first"] = face // for Close
	if g := f.Glyph('A'); len(g.Pix) == 0 {
		t.Fatal("no A after a failed face")
	}

	// The font itself: nothing is left to look at but the memory.
	tries := int(64<<20/st.Size()) + 1
	debug.FreeOSMemory()
	before := resident(t)
	for range tries {
		if _, err := Open(huge); err == nil {
			t.Fatal("sizing did not fail")
		}
	}
	debug.FreeOSMemory()
	if grown := resident(t) - before; grown > 32<<20 {
		t.Fatalf("%d failed opens of %d bytes left %d MB", tries, st.Size(), grown>>20)
	}
}
