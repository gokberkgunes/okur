package reader

import (
	"math"
	"okur/internal/display"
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

// A reference followed whose page's glyphs are not in yet is dropped by
// Escape and by going elsewhere, not by a worker's reply or a scroll.
func TestSmartJumpCancelled(t *testing.T) {
	const x, y = 10 + 5*17, 25 // on "Figure 2"
	setup := func(button int) (*App, result) {
		a := refindApp(t, nil, []string{"Şekil: see Figure 2 here", "and Figure 9"}, []string{"plain"}, []string{"Figure 2: the wake."}, []string{"more"})
		a.ready = true
		r, _ := a.cache.get(textTask(2))
		a.cache.drop(textTask(2))
		click(a, button, x, y)
		if a.smart == nil || a.smart.page != 2 {
			t.Fatalf("not waiting: %+v, %q", a.smart, a.msg)
		}
		return a, r
	}
	key := func(k int) func(*App) {
		return func(a *App) { a.handle(display.Event{Kind: display.Key, Key: k}) }
	}
	link := func(button int) func(*App) {
		return func(a *App) {
			r, _ := a.cache.get(textTask(0))
			r.text.Links = []pdf.Link{{X0: 300, Y0: 0, X1: 350, Y1: 50, Page: 3}}
			a.cache.add(r)
			click(a, button, 310, 20)
		}
	}
	for _, button := range []int{display.LeftButton, display.RightButton} {
		for name, c := range map[string]struct {
			do      func(*App)
			history int
			preview bool
		}{
			"escape":       {key(0xff1b), 0, false},
			"next page":    {key('J'), 1, false},
			"link":         {link(display.LeftButton), 1, false},
			"link preview": {link(display.RightButton), 0, true},
			"mark":         {func(a *App) { a.goMark(Bookmark{Page: 3}, true) }, 1, false},
			"highlight": {func(a *App) {
				a.goHighlight(highlight{Mark: Mark{Page: 3, Quads: []pdf.Quad{glyphs("x")[0].Quad}}})
			}, 0, false},
			"outline": {func(a *App) {
				a.outline = []pdf.Entry{{Page: 3}}
				a.panel.kind = outlinePanel
				a.openEntry()
			}, 1, false},
			"back": {func(a *App) {
				a.history = []Place{{Page: 3}}
				a.visit(&a.history, &a.future)
			}, 0, false},
			"search":                   {func(a *App) { a.query = "wake"; a.find(1); a.found.show = false }, 0, false},
			"reference with no target": {func(a *App) { click(a, display.LeftButton, 10+5*6, 37) }, 0, false},
		} {
			a, r := setup(button)
			c.do(a)
			scroll, history := a.l.scroll, len(a.history)
			a.render.finish(r)
			a.collect() // the glyphs come after all, and stay in the cache
			a.landSmart()
			if _, ok := a.text(2); !ok {
				t.Errorf("%s: the glyphs were thrown away", name)
			}
			if a.smart != nil || a.l.scroll != scroll || len(a.history) != history || history != c.history || (a.preview != nil) != c.preview || c.preview && a.preview.Page != 3 {
				t.Errorf("%s, button %d: %+v, scroll %v, was %v, history %v, preview %+v", name, button, a.smart, a.l.scroll, scroll, a.history, a.preview)
			}
		}

		// A reply for another page and a scroll leave it waiting; it lands
		// when its glyphs come.
		a, r := setup(button)
		other, _ := a.cache.get(textTask(1))
		a.render.finish(other)
		a.collect()
		key('j')(a)
		a.landSmart()
		if a.smart == nil {
			t.Fatal("dropped by a reply or a scroll")
		}
		a.render.finish(r)
		a.collect()
		a.landSmart()
		preview := button == display.RightButton
		if a.smart != nil || (a.preview != nil) != preview || (len(a.history) == 1) == preview {
			t.Fatalf("button %d did not land: %+v, history %v, preview %+v", button, a.smart, a.history, a.preview)
		}
	}
}

// A search's hit that comes late does not drop a later reference.
func TestLateHitKeepsSmartJump(t *testing.T) {
	a := refindApp(t, nil, []string{"see Figure 2 here"}, []string{"a word"}, []string{"Figure 2: the wake."})
	a.ready = true
	hit, _ := a.cache.get(textTask(1))
	a.cache.drop(textTask(1))
	a.cache.drop(textTask(2))
	a.query = "word"
	a.find(1)
	a.showHit() // waits for the glyphs
	click(a, display.LeftButton, 10+5*5, 25)
	a.cache.add(hit)
	a.showHit()
	if a.found.show || len(a.history) != 1 || a.smart == nil {
		t.Fatalf("history %v, smart jump %+v", a.history, a.smart)
	}
}

// The worker's search text finds the same references as the glyphs do, and
// one that does not follow the glyphs is not trusted.
func TestSmartFollowSearchText(t *testing.T) {
	gs := glyphs("Şekil İçin, as the vege-", "tated Figure 2 shows")
	good := pdf.SearchText(gs)
	for _, search := range []string{good, "", "Figure 1", good[:9], strings.Replace(good, "2", "1", 1), good + " Figure 1"} {
		a := refindApp(t, nil, []string{""}, []string{"Figure 1: a.", "Figure 2: b."})
		a.cache.add(result{task: textTask(0), text: pdf.Text{Glyphs: gs, Search: search}})
		if !a.smartFollow(0, pdf.Point{X: 10 + 5*8, Y: 37}, false) || a.smart == nil || a.smart.page != 1 || a.smart.start != strings.Index(a.index.text[1], "Figure 2") {
			t.Errorf("%q: %+v, %q", search, a.smart, a.msg)
		}
	}
}
