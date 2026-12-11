package reader

import (
	"math"
	"okur/internal/pdf"
	"strings"
	"testing"
)

func TestFindRef(t *testing.T) {
	for _, c := range []struct {
		text, at    string // the click is on at's first letter
		kind, label string
	}{
		{"as shown in Figure 3, the flow", "Figure", "figure", "3"},
		{"as shown in Figure 3, the flow", "3,", "figure", "3"},
		{"see Fig. 3a for the wake", "3a", "figure", "3"},
		{"in Figs. 4 and 5 we", "5 we", "figure", "5"},
		{"in Figs. 4 and 5 we", "Figs", "figure", "4"},
		{"from Table 2.", "Table", "table", "2"},
		{"by Theorem 2.1 and", "2.1", "theorem", "2.1"},
		{"follows from Eq. (4) with", "(4)", "equation", "4"},
		{"follows from (4) with", "4)", "equation", "4"},
		{"of equation (A.2) we", "A.2", "equation", "A.2"},
		{"in Section 3.2 we", "Section", "section", "3.2"},
		{"see §4 for", "4 for", "section", "4"},
		{"in Appendix B we", "B we", "appendix", "B"},
		{"in Section IV we", "IV", "section", "IV"},
		{"earlier work [14] found", "14]", "cite", "14"},
		{"earlier work [3, 14–16] found", "14", "cite", "14"},
		{"earlier work [3, 14–16] found", "16", "cite", "16"},
		{"earlier work [3, 14–16] found", "[3", "cite", "3"},
		{"as in [Smi20, p. 4] the", "Smi20", "cite", "Smi20"},
		{"as Smith et al. (2020) found", "Smith", "author", "Smith"},
		{"found (Smith and Jones, 2019; Doe, 2021).", "Doe", "author", "Doe"},
		{"found (Smith and Jones, 2019; Doe, 2021).", "2019", "author", "Smith"},
		{"as Smith et al. 2020 found", "et al", "author", "Smith"},
		{"found [Jones et al., 1994; Doe, 2004].", "Doe", "author", "Doe"},
		{"as (Ball, Stansby & Allison 1996) did", "Allison", "author", "Ball"},
	} {
		at := strings.Index(c.text, c.at)
		r, ok := findRef(c.text, at)
		if !ok || r.kind != c.kind || r.label != c.label {
			t.Errorf("%q at %q: %+v %v, want %s %s", c.text, c.at, r, ok, c.kind, c.label)
		}
	}
	for _, c := range []struct{ text, at string }{
		{"In 2019 we found", "In"},
		{"the configuration 3 is", "configuration"},
		{"plain words here", "words"},
		{"a suitable 3 here", "suitable"},
		{"Downloaded [03/04/2026]", "03"},
	} {
		if r, ok := findRef(c.text, strings.Index(c.text, c.at)); ok {
			t.Errorf("%q at %q: %+v", c.text, c.at, r)
		}
	}
}

func TestSmartJump(t *testing.T) {
	pages := [][]string{
		{"Intro: see Figure 2 and Fig. 1 and", "Table 1, by Theorem 3 and Eq. (2) as", "in [2] and Smith et al. (2020) and", "Section 2 and Appendix A here.", "(Yen, 2002) and van Rijn (1993) too"},
		{"Figure 1: the setup.", "the flow is given by", "u = v + w (2)", "Figure 2 shows the wake again.", "Theorem 3. Every flow is laminar."},
		{"2 Method And More", "Table 1: results.", "Figure 2: the wake.", "A Proofs Of Things"},
		{"References", "[1] Doe, J. A study. 2019.", "[2] Roe, R. Another. 2018.", "Smith, J., Jones, K. (2020).", "Turbulence. Journal.", "7. Yen, B. C. (2002). Flow.", "Van Rijn, L. C. 1993. Sand."},
	}
	a := refindApp(t, nil, pages...)
	a.ready, a.zoom = true, 1
	at := func(page int, s string) target {
		text := a.index.text[page]
		i := strings.Index(text, s)
		return target{page, i, i + len(s)}
	}
	for _, c := range []struct {
		click string
		want  target
	}{
		{"Figure 2", at(2, "Figure 2")}, // the caption, not the mention on page 2
		{"Fig. 1", at(1, "Figure 1")},
		{"Table 1", at(2, "Table 1")},
		{"Theorem 3", at(1, "Theorem 3")},
		{"(2)", at(1, "(2)")},
		{"[2]", at(3, "[2]")},
		{"Smith", at(3, "Smith")},
		{"Yen", at(3, "Yen")},
		{"Rijn", at(3, "Rijn")},
		{"Section 2", at(2, "2")},
		{"Appendix A", func() target { t := at(2, "A Proofs"); t.end = t.start + 1; return t }()},
	} {
		i := strings.Index(a.index.text[0], c.click)
		r, ok := findRef(a.index.text[0], i)
		if !ok {
			t.Errorf("%s: no reference", c.click)
			continue
		}
		got, ok := a.resolve(r, 0)
		if !ok || got != c.want {
			t.Errorf("%s (%+v): %+v %v, want %+v", c.click, r, got, ok, c.want)
		}
	}
	// A click on "Figure 2" goes there, the caption low on the screen; Back
	// comes back.
	a.l.rebuild(600, 400, 1, 1, 0)
	from := a.l.place(a.zoom)
	if !a.smartFollow(0, pdf.Point{X: 10 + 5*12, Y: 25}, false) || a.smart == nil {
		t.Fatal("no smart jump")
	}
	a.landSmart()
	if a.smart != nil || len(a.history) != 1 || a.history[0] != from {
		t.Fatalf("not gone: %+v, history %v", a.smart, a.history)
	}
	caption := a.l.tops[2] + (20+24)*a.l.scale - a.l.scroll
	if math.Abs(caption-0.75*400) > 1 {
		t.Fatalf("caption at %v of 400", caption)
	}
	// A right click shows it instead.
	a.smartFollow(0, pdf.Point{X: 10 + 5*12, Y: 25}, true)
	a.landSmart()
	if a.preview == nil || a.preview.Page != 2 || !a.previewAbove {
		t.Fatalf("preview %+v", a.preview)
	}
	// Plain words are no reference; a reference with no target says so.
	if a.smartFollow(0, pdf.Point{X: 12, Y: 25}, false) {
		t.Fatal("a reference in plain words")
	}
	a.index.text[3], a.index.lower[3] = "", ""
	if !a.smartFollow(0, pdf.Point{X: 10 + 5*4, Y: 49}, false) || a.smart != nil || !strings.Contains(a.msg, "not found") {
		t.Fatalf("missing target: %q", a.msg)
	}
}
