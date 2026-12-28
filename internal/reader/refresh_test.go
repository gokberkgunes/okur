package reader

import (
	"context"
	"okur/internal/config"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNextRefresh(t *testing.T) {
	vsync := time.Unix(100, 0)
	for _, c := range []struct {
		name string
		done time.Duration
		want time.Duration
	}{
		{"at the start", 0, frame},
		{"before a refresh", frame - 1, frame},
		{"right on a refresh", frame, 2 * frame},
		{"after a refresh", frame + 1, 2 * frame},
		// Drawing from 16 to 18 ms misses the refresh at 16.67 ms.
		{"begun before, finished after", 18 * time.Millisecond, 2 * frame},
		{"three refreshes later", 3*frame + frame/2, 4 * frame},
	} {
		if got := nextRefresh(vsync, vsync.Add(c.done)).Sub(vsync); got != c.want {
			t.Errorf("%s: on screen at %v, want %v", c.name, got, c.want)
		}
	}
}

// A frame begun just before a refresh is on screen only after it was drawn.
func TestFrameShownAfterDrawing(t *testing.T) {
	a := newApp([]pdf.Size{{W: 612, H: 792}}, Store{}, Record{}, config.Default())
	r := &speedRun{t: t, a: a, c: canvas{make([]uint32, speedW*speedH), speedW, speedH}, wake: make(chan struct{}, 1)}
	for range 20 {
		a.dirty, r.pending, r.drawing = true, time.Time{}, 0
		start := time.Now()
		r.vsync = start.Add(20*time.Microsecond - frame)
		if !r.frame(start.Add(time.Second)) {
			t.Fatal("nothing drawn")
		}
		if done := start.Add(r.drawing); !r.pending.After(done) {
			t.Fatalf("on screen %v before it was drawn", done.Sub(r.pending))
		}
	}
}

func TestMedian(t *testing.T) {
	for _, c := range []struct {
		in   []time.Duration
		want time.Duration
	}{{nil, 0}, {[]time.Duration{5}, 5}, {[]time.Duration{9, 1, 4}, 4}, {[]time.Duration{8, 2, 6, 4}, 6}} {
		if got := median(c.in); got != c.want {
			t.Errorf("median of %v: %v, want %v", c.in, got, c.want)
		}
	}
}

// Every paper make speed can write opens, and its second page is not blank.
func TestPapersRender(t *testing.T) {
	for name, p := range papers {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "paper.pdf")
			if err := os.WriteFile(path, p.write(2), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			c, err := pdf.Open(context.Background(), f)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if len(c.Pages) != 2 {
				t.Fatalf("%d pages, want 2", len(c.Pages))
			}
			tile := pdf.Tile{Page: 1, Scale: 1, W: 612, H: 384}
			pix, err := c.Render(tile)
			if err != nil {
				t.Fatal(err)
			}
			inked := 0
			for _, v := range pix {
				if v&0xffffff != 0xffffff {
					inked++
				}
			}
			if inked < len(pix)/50 {
				t.Errorf("%d of %d pixels drawn on", inked, len(pix))
			}
		})
	}
}
