package reader

import (
	"fmt"
	"math"
	"strings"

	"okur/internal/pdf"
)

// A new version of a paper, saved where the old one was, takes over the old
// version's record (Store.inherit). Its highlights come Moved: their pages
// and quads are the old version's. Once the whole document is indexed, refind
// looks for each by its text on the page nearest where it was, takes the
// match nearest its old place, and saves them all at once. A highlight not
// found stays Moved: kept in the record, not drawn.

// indexForm is a highlight's text as the index holds it: lines joined as
// pageText joins them, so a word broken across lines in one version matches
// it whole in the other.
func indexForm(text string) string {
	var gs []pdf.Glyph
	for i, line := range strings.Split(text, "\n") {
		for _, r := range line {
			gs = append(gs, pdf.Glyph{Code: r, Line: int32(i)})
		}
	}
	t, _, _ := pageText(gs)
	return strings.TrimSpace(t)
}

// refindPage is the indexed page nearest m's old page whose text holds
// m's, or -1.
func (a *App) refindPage(m Mark) int {
	want := indexForm(m.Text)
	n := len(a.index.text)
	if want == "" {
		return -1
	}
	for k := range 2 * n {
		p := m.Page + (k+1)/2
		if k%2 == 0 {
			p = m.Page - k/2
		}
		if p >= 0 && p < n && strings.Contains(a.index.text[p], want) {
			return p
		}
	}
	return -1
}

// placeOn makes m anew on page from its glyphs, at the match of its text
// nearest its old first quad. A box, one quad over several lines, stays a
// box around the match.
func placeOn(m Mark, page int, gs []pdf.Glyph) (Mark, bool) {
	want := indexForm(m.Text)
	text, _, glyph := pageText(gs)
	best, far := Mark{}, math.Inf(1)
	for i := 0; ; {
		j := strings.Index(text[i:], want)
		if j < 0 {
			break
		}
		i += j
		g0, g1 := -1, -1
		for _, g := range glyph[i : i+len(want)] {
			if g >= 0 {
				if g0 < 0 {
					g0 = int(g)
				}
				g1 = int(g)
			}
		}
		i += len(want)
		c := selectText(gs, g0, g1, page)
		if len(c.Quads) == 0 {
			continue
		}
		d := 0.0
		if len(m.Quads) > 0 {
			d = math.Hypot(float64(c.Quads[0].UL.X-m.Quads[0].UL.X), float64(c.Quads[0].UL.Y-m.Quads[0].UL.Y))
		}
		if d < far {
			best, far = c, d
		}
	}
	if far == math.Inf(1) {
		return m, false
	}
	if len(m.Quads) == 1 && strings.Contains(m.Text, "\n") {
		best.Quads = []pdf.Quad{box(best.Quads)}
	}
	best.ID, best.Note, best.Color = m.ID, m.Note, m.Color
	return best, true
}

// box is the rectangle around quads.
func box(qs []pdf.Quad) pdf.Quad {
	x0, y0, x1, y1 := float32(math.Inf(1)), float32(math.Inf(1)), float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, q := range qs {
		for _, p := range []pdf.Point{q.UL, q.UR, q.LL, q.LR} {
			x0, y0, x1, y1 = min(x0, p.X), min(y0, p.Y), max(x1, p.X), max(y1, p.Y)
		}
	}
	return pdf.Quad{UL: pdf.Point{X: x0, Y: y0}, UR: pdf.Point{X: x1, Y: y0}, LL: pdf.Point{X: x0, Y: y1}, LR: pdf.Point{X: x1, Y: y1}}
}

// refind places the Moved highlights once the index is whole and the glyphs
// of every page they are found on have come. It runs once a session.
func (a *App) refind() {
	if a.refound || a.index.left > 0 || len(a.index.ready) == 0 {
		return
	}
	type key struct {
		id, text string
		page     int
	}
	placed := map[key]Mark{}
	waiting, moved := false, 0
	for _, m := range a.record.Highlights {
		if !m.Moved {
			continue
		}
		moved++
		page := a.refindPage(m)
		if page < 0 {
			continue
		}
		t, ok := a.text(page)
		if !ok {
			a.request(textTask(page), 1)
			waiting = true
			continue
		}
		if c, ok := placeOn(m, page, t.Glyphs); ok {
			placed[key{m.ID, m.Text, m.Page}] = c
		}
	}
	if waiting {
		return
	}
	a.refound = true
	if moved == 0 {
		return
	}
	r, err := a.store.Save(a.l.place(a.zoom), func(r *Record) {
		for i, m := range r.Highlights {
			if c, ok := placed[key{m.ID, m.Text, m.Page}]; ok && m.Moved {
				r.Highlights[i] = c
			}
		}
	})
	if err != nil {
		a.msg = err.Error()
		return
	}
	a.record = r
	a.dirty = true
	switch lost := moved - len(placed); {
	case lost == 0:
		a.msg = fmt.Sprintf("Highlights found in this version: %d", moved)
	default:
		a.msg = fmt.Sprintf("Highlights not found in this version: %d of %d", lost, moved)
	}
}
