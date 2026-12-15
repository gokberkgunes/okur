package reader

import (
	"path/filepath"
	"slices"
	"unicode"

	"okur/internal/display"
)

// The tabs list finds as it is typed into, as fzf does: the letters typed
// must come in a tab's file name in order, not side by side; case is smart,
// as in search. The tabs that match come tightest first, the letters found
// marked. The arrows, Ctrl+n and Ctrl+p, Ctrl+j and Ctrl+k move; Return
// shows the tab, Delete closes it, Tab hides the list. Escape clears what
// is typed and then hides the list, and while nothing is typed 1 to 9 show
// that tab at once.

// found is a tab the query matches: its place in tabList, its name, and the
// byte offsets in the name of the letters matched.
type found struct {
	tab   int
	name  string
	marks []int
	span  int // from the first letter matched to the last, in runes
}

// fuzzy finds query's letters in name in order, the tightest such run: for
// each place the first letter could start, the nearest of each next letter.
// It returns their byte offsets and the run's length in runes, or ok false.
func fuzzy(query, name string) (marks []int, span int, ok bool) {
	q := []rune(query)
	if len(q) == 0 {
		return nil, 0, true
	}
	exact := slices.ContainsFunc(q, unicode.IsUpper) // smart case
	fold := func(r rune) rune {
		if exact {
			return r
		}
		return unicode.ToLower(r)
	}
	type letter struct {
		r  rune
		at int // byte offset
	}
	var n []letter
	for i, r := range name {
		n = append(n, letter{fold(r), i})
	}
	for start := range n {
		if n[start].r != fold(q[0]) {
			continue
		}
		at, j := []int{n[start].at}, start
		for _, r := range q[1:] {
			for j++; j < len(n) && n[j].r != fold(r); j++ {
			}
			if j == len(n) {
				break
			}
			at = append(at, n[j].at)
		}
		if len(at) < len(q) {
			break // no later start can match either
		}
		if !ok || j-start < span {
			marks, span, ok = at, j-start, true
		}
	}
	return marks, span, ok
}

// tabsFound lists the tabs that match what is typed: all of them, in order,
// while nothing is; else the tightest matches first.
func (a *App) tabsFound() []found {
	var fs []found
	for i, t := range a.tabList {
		name := filepath.Base(t.path)
		if marks, span, ok := fuzzy(a.panel.query, name); ok {
			fs = append(fs, found{i, name, marks, span})
		}
	}
	if a.panel.query != "" {
		slices.SortStableFunc(fs, func(x, y found) int { return x.span - y.span })
	}
	return fs
}

// tabsKey takes a key in the tabs list.
func (a *App) tabsKey(e display.Event) {
	p := &a.panel
	ctrl := e.Mods&1 != 0
	n := a.entries()
	action := ""
	switch keyName(e) {
	case "Down", "Ctrl+n", "Ctrl+j":
		action = "down"
	case "Up", "Ctrl+p", "Ctrl+k":
		action = "up"
	case "Return":
		action = "show"
	case "Delete":
		action = "close"
	case "Tab":
		action = "hide"
	}
	switch {
	case e.Key == 0xff1b && p.query != "":
		p.query, p.at = "", a.tabAt
	case e.Key == 0xff1b:
		a.backOut()
	case action == "show":
		a.openEntry()
	case action == "up":
		p.at = max(0, p.at-1)
	case action == "down":
		p.at = min(n-1, p.at+1)
	case action == "close":
		if fs := a.tabsFound(); p.at < len(fs) {
			a.closing = fs[p.at].tab + 1 // the window closes it
		}
	case action == "hide":
		a.closePanel()
	case p.query == "" && !ctrl && e.Text >= '1' && e.Text <= '9':
		if i := int(e.Text - '1'); i < len(a.tabList) {
			a.panel = panel{}
			a.tab = i + 1
		}
	case pasteKey(e):
		if a.win != nil {
			p.query, _ = paste(p.query, len([]rune(p.query)), a.win.Paste(), 256)
			p.at = 0
		}
	default:
		was := p.query
		p.query, _ = edit(p.query, len([]rune(p.query)), e, 256)
		if p.query != was {
			p.at = 0 // the best match
		}
	}
}
