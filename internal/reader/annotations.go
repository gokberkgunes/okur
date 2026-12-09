package reader

import (
	"crypto/rand"
	"encoding/hex"
	"slices"

	"okur/internal/pdf"
)

func (a *App) saveMark() {
	if len(a.selection) == 0 {
		return
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		a.msg = err.Error()
		return
	}
	for i := range a.selection {
		a.selection[i].ID = hex.EncodeToString(id[:])
	}
	r, err := a.store.Save(a.l.place(a.zoom), func(r *Record) { r.Highlights = append(r.Highlights, a.selection...) })
	if err != nil {
		a.msg = err.Error()
		return
	}
	a.record = r
	a.selection = nil
	a.selectedID = ""
	a.msg = "Highlight saved"
}
func (a *App) markAt(page int, p pdf.Point) *Mark {
	for i := len(a.record.Highlights) - 1; i >= 0; i-- {
		m := &a.record.Highlights[i]
		if m.Page != page {
			continue
		}
		for _, q := range m.Quads {
			corners := [4]pdf.Point{q.UL, q.UR, q.LR, q.LL}
			pos, neg := false, false
			for i, v := range corners {
				next := corners[(i+1)%4]
				cross := (next.X-v.X)*(p.Y-v.Y) - (next.Y-v.Y)*(p.X-v.X)
				pos = pos || cross > 0
				neg = neg || cross < 0
			}
			if pos != neg {
				return m
			}
		}
	}
	return nil
}
func (a *App) changeMark(key int) {
	r, err := a.store.Save(a.l.place(a.zoom), func(r *Record) {
		if key == 'd' {
			r.Highlights = slices.DeleteFunc(r.Highlights, func(m Mark) bool { return m.ID == a.selectedID })
			return
		}
		for i := range r.Highlights {
			m := &r.Highlights[i]
			if m.ID == a.selectedID {
				if key == 'e' {
					m.Note = a.note
				} else {
					m.Color = (m.Color%len(a.cfg.Highlights) + 1) % len(a.cfg.Highlights)
				}
			}
		}
	})
	if err != nil {
		a.msg = err.Error()
		return
	}
	a.record = r
	if key == 'd' {
		a.selectedID = ""
		a.msg = "Highlight deleted"
	} else {
		a.msg = "Highlight updated"
	}
}

// highlightColor is a highlight's color from the config's list. A list made
// shorter wraps around.
func (a *App) highlightColor(m Mark) uint32 {
	return a.cfg.Highlights[max(0, m.Color)%len(a.cfg.Highlights)]
}
