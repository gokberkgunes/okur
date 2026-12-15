package reader

import (
	"testing"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
)

func TestFractionalScale(t *testing.T) {
	a := newApp([]pdf.Size{{W: 600, H: 800}, {W: 600, H: 800}}, Store{}, Record{Place: Place{Zoom: 1}}, config.Default())
	c := canvas{make([]uint32, 900*600), 900, 600}
	a.draw(c, 1.5)
	if a.l.scale != 1.5 || a.l.tops[1] != 800*1.5+18 {
		t.Fatalf("scale %v, second page at %v", a.l.scale, a.l.tops[1])
	}
	// The status line is a line of the font at 1.5 times its size, two
	// pixels above and below.
	bar := 0xff000000 | config.Default().Bar
	u := a.ui()
	h := u.bar
	if u.line < 20 || h != u.line+4 || c.pix[(600-h)*900+899] != bar || c.pix[(600-h-1)*900+899] == bar {
		t.Fatalf("status line %d high, its text %d", h, u.line)
	}
	a.handle(display.Event{Kind: display.Key, Key: 'j', Text: 'j'})
	if a.l.scroll != 128*1.5 {
		t.Fatalf("j moved %v pixels", a.l.scroll)
	}
}
