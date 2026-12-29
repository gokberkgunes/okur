package display

import (
	"fmt"
	"math"
	"testing"
)

func surfaces(version uint32) global {
	return global{name: 10, iface: "wl_compositor", version: version}
}
func output(n uint32, scale int32) global {
	return global{name: outputName + n, iface: "wl_output", version: 4, scale: scale}
}

var fractional = []global{{name: 11, iface: "wp_viewporter", version: 1},
	{name: 12, iface: "wp_fractional_scale_manager_v1", version: 1}}

// present draws a frame, and returns it as the compositor got it.
func present(t *testing.T, c *compositor, w *Window) commit {
	t.Helper()
	pix, x, y, _ := w.Pixels()
	if pix == nil {
		t.Fatal("no buffer to draw in")
	}
	n := len(c.shown)
	w.Present()
	c.turn(w)
	if len(c.shown) != n+1 {
		t.Fatalf("%d commits, want 1", len(c.shown)-n)
	}
	f := c.shown[n]
	if int(f.w) != x || int(f.h) != y {
		t.Fatalf("drew %dx%d, the compositor got %dx%d", x, y, f.w, f.h)
	}
	return f
}

// again ends the last frame, its buffer given back, and presents the next.
func again(t *testing.T, c *compositor, w *Window) commit {
	t.Helper()
	c.frameDone()
	c.release(c.shown[len(c.shown)-1].buffer)
	c.turn(w)
	return present(t, c, w)
}

func has(events []Event, kind int) bool {
	for _, e := range events {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

// Every way a compositor can tell the scale, at 100 to 200%: the buffer's
// size, the window's, and where the pointer is.
func TestScales(t *testing.T) {
	const width, height = 801, 603
	fraction := func(c *compositor, scale int) { c.preferFraction(uint32(scale * 120 / 100)) }
	enter := func(c *compositor, scale int) { c.enter(outputName) }
	for _, path := range []struct {
		name    string
		globals []global
		tell    func(c *compositor, scale int)
		whole   bool // no fractions
		most    int
	}{
		{"fractional", append([]global{surfaces(6)}, fractional...), fraction, false, 200},
		{"fractional, surface 5", append([]global{surfaces(5)}, fractional...), fraction, false, 200},
		{"preferred, surface 6", []global{surfaces(6)}, func(c *compositor, scale int) { c.prefer(int32(scale / 100)) }, true, 200},
		{"output, surface 5", []global{surfaces(5)}, enter, true, 200},
		{"output, surface 3", []global{surfaces(3)}, enter, true, 200},
		{"output, surface 2", []global{surfaces(2)}, enter, true, 100},
		{"output, no viewporter", []global{surfaces(5), fractional[1]}, enter, true, 200},
	} {
		for _, scale := range []int{100, 125, 150, 200} {
			t.Run(fmt.Sprintf("%s/%d%%", path.name, scale), func(t *testing.T) {
				if path.whole && scale%100 != 0 {
					t.Skip("whole scales only")
				}
				if scale > path.most {
					t.Skip("the surface cannot set a scale: see TestOldSurfaceStaysAtOne")
				}
				c, w := connect(t, append(path.globals, output(0, int32(scale/100)))...)
				c.configure(width, height)
				c.turn(w)
				present(t, c, w)
				path.tell(c, scale)
				if events := c.turn(w); has(events, Configure) != (scale != 100) {
					t.Fatalf("events %v", events)
				}
				f := again(t, c, w)
				s := float64(scale) / 100
				if x, y := math.Round(width*s), math.Round(height*s); float64(f.w) != x || float64(f.h) != y {
					t.Errorf("buffer %dx%d, want %vx%v", f.w, f.h, x, y)
				}
				// The size on the screen, in window units.
				x, y := f.w/f.scale, f.h/f.scale
				if !path.whole {
					x, y = f.dest[0], f.dest[1]
				}
				if x != width || y != height {
					t.Errorf("window %dx%d, want %dx%d", x, y, width, height)
				}
				c.pointAt(100.5, 60.25)
				events := c.turn(w)
				if len(events) != 1 || events[0].Kind != Motion || events[0].X != 100.5*s || events[0].Y != 60.25*s {
					t.Errorf("pointer %v, want %v, %v", events, 100.5*s, 60.25*s)
				}
			})
		}
	}
}

// set_buffer_scale came with version 3: an older surface must stay at 1.
func TestOldSurfaceStaysAtOne(t *testing.T) {
	c, w := connect(t, surfaces(2), output(0, 2))
	c.configure(800, 600)
	c.turn(w)
	present(t, c, w)
	c.enter(outputName)
	c.turn(w)
	if f := again(t, c, w); f.w != 800 || f.h != 600 {
		t.Fatalf("buffer %dx%d", f.w, f.h)
	}
}

// Where the compositor tells the scale itself, the outputs do not count.
func TestOutputsComeLast(t *testing.T) {
	for name, globals := range map[string][]global{
		"preferred":  {surfaces(6)},
		"fractional": append([]global{surfaces(5)}, fractional...),
	} {
		t.Run(name, func(t *testing.T) {
			c, w := connect(t, append(globals, output(0, 3))...)
			c.configure(800, 600)
			c.enter(outputName)
			c.turn(w)
			if f := present(t, c, w); f.w != 800 {
				t.Errorf("buffer %d wide", f.w)
			}
		})
	}
}

// Without a preferred scale the window takes the largest one of the outputs
// it is on, as they come, go and change.
func TestOutputChanges(t *testing.T) {
	c, w := connect(t, output(1, 1), surfaces(5), output(2, 2))
	c.configure(800, 600)
	c.turn(w)
	present(t, c, w)
	for _, step := range []struct {
		name  string
		do    func()
		scale int32
	}{
		{"enter 1", func() { c.enter(outputName + 1) }, 1},
		{"enter 2 too", func() { c.enter(outputName + 2) }, 2},
		{"leave 2", func() { c.leave(outputName + 2) }, 1},
		{"back on 2", func() { c.enter(outputName + 2) }, 2},
		{"2 unplugged", func() { c.unplug(outputName + 2) }, 1},
		{"1 rescaled", func() { c.rescale(outputName+1, 3) }, 3},
		{"3 plugged in", func() { c.plug(output(3, 4)) }, 3},
		{"enter 3", func() { c.enter(outputName + 3) }, 4},
		{"leave 3", func() { c.leave(outputName + 3) }, 3},
		{"on none", func() { c.leave(outputName + 1) }, 3},
		{"1 rescaled unseen", func() { c.rescale(outputName+1, 1) }, 3},
		{"1 unplugged", func() { c.unplug(outputName + 1) }, 3},
		{"enter 3 again", func() { c.enter(outputName + 3) }, 4},
	} {
		before := c.shown[len(c.shown)-1].scale
		step.do()
		if events := c.turn(w); has(events, Configure) != (step.scale != before) {
			t.Errorf("%s: events %v", step.name, events)
		}
		if f := again(t, c, w); f.scale != step.scale || f.w != 800*step.scale || f.h != 600*step.scale {
			t.Fatalf("%s: buffer %dx%d at scale %d, want scale %d", step.name, f.w, f.h, f.scale, step.scale)
		}
	}
	if len(c.outputs) != 1 {
		t.Errorf("%d outputs still bound, want 1", len(c.outputs))
	}
}

func TestFirstConfigure(t *testing.T) {
	c, w := connect(t, surfaces(6))
	if pix, _, _, _ := w.Pixels(); pix != nil {
		t.Fatal("a buffer before the first configure")
	}
	c.configure(0, 0) // the client chooses
	if !has(c.turn(w), Configure) {
		t.Fatal("no configure event")
	}
	if f := present(t, c, w); f.w != 900 || f.h != 760 {
		t.Fatalf("buffer %dx%d", f.w, f.h)
	}
}

// A frame is drawn once the last one is shown and a buffer is free, whichever
// comes first.
func TestFramesAndReleases(t *testing.T) {
	c, w := connect(t, surfaces(6))
	c.configure(800, 600)
	c.turn(w)
	waits := func(why string) {
		t.Helper()
		c.turn(w)
		if pix, _, _, _ := w.Pixels(); pix != nil {
			t.Fatal("a buffer while ", why)
		}
	}
	first := present(t, c, w)
	waits("the frame is not shown")
	c.release(first.buffer)
	waits("the frame is not shown, its buffer released")
	c.frameDone()
	c.turn(w)

	first = present(t, c, w)
	c.frameDone() // and no release
	c.turn(w)
	second := present(t, c, w)
	if second.buffer == first.buffer {
		t.Fatal("drew in a held buffer")
	}
	c.frameDone()
	waits("both are held")
	c.release(first.buffer)
	c.turn(w)
	if f := present(t, c, w); f.buffer != first.buffer {
		t.Fatalf("drew in buffer %d, want the released %d", f.buffer, first.buffer)
	}
	c.release(second.buffer)
	waits("the frame is not shown, the other buffer free")
}

// The size and the scale change together while the compositor holds a buffer:
// the next frame has both, and the held buffer lives until its release.
func TestResizeAndRescale(t *testing.T) {
	c, w := connect(t, surfaces(5), output(0, 2))
	c.configure(800, 600)
	c.turn(w)
	old := present(t, c, w)
	c.configure(700, 500)
	c.enter(outputName)
	c.configure(640, 480)
	c.turn(w)
	if pix, _, _, _ := w.Pixels(); pix != nil {
		t.Fatal("drew before the last frame was shown")
	}
	c.frameDone()
	c.turn(w)
	if f := present(t, c, w); f.w != 1280 || f.h != 960 || f.scale != 2 {
		t.Fatalf("buffer %dx%d at scale %d", f.w, f.h, f.scale)
	}
	if c.buffers[uint32(old.buffer)] == nil {
		t.Fatal("the held buffer is gone")
	}
	c.release(old.buffer)
	c.frameDone()
	c.turn(w)
	if f := present(t, c, w); f.w != 1280 || f.h != 960 {
		t.Fatalf("buffer %dx%d", f.w, f.h)
	}
	if len(c.buffers) != 2 {
		t.Errorf("%d buffers, want 2", len(c.buffers))
	}
}
