package reader

import (
	"fmt"
	"testing"

	"okur/internal/config"
	"okur/internal/pdf"
)

// BenchmarkPanel repaints an open list of 1,000 highlights.
func BenchmarkPanel(b *testing.B) {
	var ms []Mark
	for i := range 1000 {
		y := float32(i % 700)
		ms = append(ms, Mark{ID: fmt.Sprint(i), Page: i % 3, Text: "a highlight consisting of a phrase or a single sentence",
			Quads: []pdf.Quad{{UL: pdf.Point{X: 10, Y: y}, UR: pdf.Point{X: 60, Y: y}, LL: pdf.Point{X: 10, Y: y + 10}, LR: pdf.Point{X: 60, Y: y + 10}}}})
	}
	size := pdf.Size{W: 612, H: 792}
	a := newApp([]pdf.Size{size, size, size}, Store{}, Record{Highlights: ms}, config.Default())
	c := canvas{make([]uint32, 1056*1066), 1056, 1066}
	a.draw(c, 1)
	a.openPanel(highlightPanel)
	u := a.uiAt(1)
	a.paintPanel(c, u)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		a.paintPanel(c, u)
	}
}
