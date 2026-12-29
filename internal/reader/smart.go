package reader

import (
	"math"
	"okur/internal/pdf"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Smart jump, as sioyek's: a paper without links still names what it
// refers to, "Figure 3", "Eq. (2)", "[14]", "Smith et al. (2020)". A click
// on such a name finds the target by its text in the search index, as a
// link would lead there: a left click goes, a right click shows it in the
// lower half.
//
// Targets start a line: a caption ("Figure 3: ..."), a heading ("3.2
// Method"), a statement ("Theorem 2."), a bibliography entry ("[14] Smith",
// "Smith, J. (2020)"). An equation's number ends its line.

// ref is a reference in a page's text: what it names and where it is.
type ref struct {
	kind       string // figure, table, ..., equation, section, cite, author
	label      string // "3", "2.1", "A", "14", "Smi20", or the author's name
	year       string // an author and year citation's year
	second     string // and its second author, if it names one
	pair       string // of "Ball, Stansby & Allison", Stansby: the entry may start with either
	start, end int    // in the page's text, in bytes
}

// kinds maps how a paper may write each kind of reference, lower case, to
// the kind. A word ends where the regular expression below ends it.
var kinds = []struct{ kind, words string }{
	{"figure", "figures?|figs?\\.?"},
	{"table", "tables?|tabs?\\."},
	{"algorithm", "algorithms?|algs?\\."},
	{"theorem", "theorems?|thms?\\."},
	{"lemma", "lemmas?|lems?\\."},
	{"proposition", "propositions?|props?\\."},
	{"corollary", "corollar(?:y|ies)|cors?\\."},
	{"definition", "definitions?|defs?\\."},
	{"remark", "remarks?"},
	{"example", "examples?|exs?\\."},
	{"assumption", "assumptions?"},
	{"conjecture", "conjectures?"},
	{"claim", "claims?"},
	{"listing", "listings?|lsts?\\."},
	{"section", "sections?|secs?\\.|§§?"},
	{"appendix", "appendi(?:x|ces)|apps?\\."},
	{"chapter", "chapters?|chs?\\."},
	{"equation", "equations?|eqns?\\.|eqs?\\."},
}

// A target's name as captions and headings write it: the first of each
// kind's words, and its short form.
var written = map[string][]string{
	"figure": {"figure", "fig."}, "table": {"table", "tab."}, "algorithm": {"algorithm", "alg."},
	"theorem": {"theorem", "thm."}, "lemma": {"lemma"}, "proposition": {"proposition", "prop."},
	"corollary": {"corollary", "cor."}, "definition": {"definition", "def."}, "remark": {"remark"},
	"example": {"example"}, "assumption": {"assumption"}, "conjecture": {"conjecture"},
	"claim": {"claim"}, "listing": {"listing"}, "section": {"section"}, "appendix": {"appendix"},
	"chapter": {"chapter"},
}

const refNumber = `[A-Z]?\d+(?:\.\d+)*[a-z]?|[IVX]{2,5}\b|[A-Z](?:\.\d+)*\b`

var (
	labelRe = func() *regexp.Regexp {
		var words []string
		for _, k := range kinds {
			words = append(words, k.words)
		}
		item := `\(?(?:` + refNumber + `)\)?`
		return regexp.MustCompile(`(?i:(` + strings.Join(words, "|") + `))\s?~?` + item +
			`(?:\s?(?:,|and|&|–|—|-|to)\s?` + item + `)*`)
	}()
	kindRes = func() (res []*regexp.Regexp) {
		for _, k := range kinds {
			res = append(res, regexp.MustCompile(`^(?:`+k.words+`)$`))
		}
		return res
	}()
	numberRe   = regexp.MustCompile(`\(?(` + refNumber + `)\)?`)
	equationRe = regexp.MustCompile(`\(((?:[A-Z]\.?)?\d+(?:\.\d+)*[a-z]?)\)`)
	citeRe     = regexp.MustCompile(`\[([^\[\]]{1,80})\]`)
	keyRe      = regexp.MustCompile(`([\pL\pN+]+)`)
	authorRe   = regexp.MustCompile(`((?:\p{Lu}[\pL'’-]+,\s)*)(\p{Lu}[\pL'’-]+)((?:\s(?:et al\.?|and \p{Lu}[\pL'’-]+|& \p{Lu}[\pL'’-]+))?)(,\s?\(?|\s\(|\s)((?:1[5-9]|20)\d\d[a-z]?)`)
)

// findRef finds the reference at byte at of a page's text.
func findRef(text string, at int) (ref, bool) {
	lo, hi := max(0, at-80), min(len(text), at+80)
	for lo > 0 && !utf8.RuneStart(text[lo]) {
		lo--
	}
	for hi < len(text) && !utf8.RuneStart(text[hi]) {
		hi++
	}
	near := text[lo:hi]
	at -= lo
	on := func(m []int) bool { return m[0] <= at && at < m[1] }
	// Of a list, "Figures 3 and 4", "[3, 14]", the item clicked, or else the
	// first.
	pick := func(re *regexp.Regexp, s string, from int) (string, bool) {
		var first string
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			item := s[m[2]:m[3]]
			if !strings.ContainsAny(item, "0123456789") && len(item) > 1 && !isRoman(item) {
				continue // a word in a citation: "p.", "see"
			}
			if first == "" {
				first = item
			}
			if from+m[0] <= at && at < from+m[1] {
				return item, true
			}
		}
		return first, first != ""
	}
	for _, m := range labelRe.FindAllStringSubmatchIndex(near, -1) {
		if !on(m) || m[0] > 0 && isLetter(near[:m[0]]) {
			continue
		}
		word := strings.ToLower(near[m[2]:m[3]])
		label, ok := pick(numberRe, near[m[3]:m[1]], m[3])
		if !ok {
			continue
		}
		for i, k := range kinds {
			if kindRes[i].MatchString(word) {
				if k.kind == "figure" || k.kind == "table" {
					label = strings.TrimRightFunc(label, unicode.IsLower) // 3a is in Figure 3
				}
				return ref{kind: k.kind, label: label, start: lo + m[0], end: lo + m[1]}, true
			}
		}
	}
	for _, m := range authorRe.FindAllStringSubmatchIndex(near, -1) {
		// A name and a year with only a space between is a citation only
		// after "et al.": "In 2019" is not one.
		// Groups: the names before, as "Ball, "; the name; "et al." or "&
		// Allison"; what comes between it and the year; the year.
		if on(m) && (near[m[8]:m[9]] != " " || m[7] > m[6]) && (m[0] == 0 || !isLetter(near[:m[0]])) {
			r := ref{kind: "author", label: near[m[4]:m[5]], year: near[m[10]:m[11]], start: lo + m[0], end: lo + m[1]}
			if f := strings.Fields(near[m[6]:m[7]]); len(f) == 2 && (f[0] == "&" || f[0] == "and") {
				r.second = f[1]
			}
			if m[3] > m[2] {
				r.pair = r.label
				r.label = strings.TrimSuffix(strings.Fields(near[m[2]:m[3]])[0], ",")
			}
			return r, true
		}
	}
	for _, m := range citeRe.FindAllStringSubmatchIndex(near, -1) {
		// A bracket with a slash is no citation: a date, "[03/04/2026]".
		if on(m) && !strings.Contains(near[m[0]:m[1]], "/") {
			if key, ok := pick(keyRe, near[m[2]:m[3]], m[2]); ok {
				return ref{kind: "cite", label: key, start: lo + m[0], end: lo + m[1]}, true
			}
		}
	}
	// A number in parentheses is an equation's, but not a year's, "(2015)",
	// nor a value's, "(0.22)".
	for _, m := range equationRe.FindAllStringSubmatchIndex(near, -1) {
		label := near[m[2]:m[3]]
		lead := strings.IndexFunc(label, func(r rune) bool { return !unicode.IsDigit(r) })
		if lead < 0 {
			lead = len(label)
		}
		if on(m) && label[0] != '0' && lead <= 3 {
			return ref{kind: "equation", label: label, start: lo + m[0], end: lo + m[1]}, true
		}
	}
	return ref{}, false
}

// isLetter reports whether s ends in a letter.
func isLetter(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsLetter(r)
}
func isRoman(s string) bool { return strings.Trim(s, "IVX") == "" }

// target is where a reference leads: a span of a page's text.
type target struct {
	page, start, end int
}

// lineStart reports whether byte at of page's text starts a line.
func (x *index) lineStart(page, at int) bool {
	_, ok := slices.BinarySearch(x.lines[page], int32(at))
	return ok
}

// entryStart reports whether a name at byte at of page's lower case text
// starts a bibliography entry: it starts a line, or follows the entry's
// number, "50. Yen", "[3] Yen", or a particle of the name, "van Rijn".
func (x *index) entryStart(page, at int) bool {
	ls := x.lines[page]
	i, ok := slices.BinarySearch(ls, int32(at))
	if ok {
		return true
	}
	if i == 0 || at-int(ls[i-1]) > 24 {
		return false
	}
	for _, w := range strings.Fields(x.lower[page][ls[i-1]:at]) {
		if !entryNumberRe.MatchString(w) && !slices.Contains(particles, w) {
			return false
		}
	}
	return true
}

var (
	entryNumberRe = regexp.MustCompile(`^(?:\[\d+\]|\d+\.?)$`)
	particles     = []string{"van", "von", "de", "der", "den", "di", "da", "du", "del", "della", "la", "le", "ten", "ter", "dos", "das"}
)

// lineEnd reports whether byte end of page's text ends a line.
func (x *index) lineEnd(page, end int) bool {
	t := x.text[page]
	return end >= len(t) || t[end] == ' ' && x.lineStart(page, end+1) || x.lineStart(page, end)
}

// endsInNumber reports whether the line holding byte at ends in a number:
// a line of a table of contents.
func (x *index) endsInNumber(page, at int) bool {
	ls, t := x.lines[page], x.text[page]
	i, _ := slices.BinarySearch(ls, int32(at+1))
	end := len(t)
	if i < len(ls) {
		end = int(ls[i])
	}
	line := strings.TrimSpace(t[at:end])
	r, _ := utf8.DecodeLastRuneInString(line)
	return unicode.IsDigit(r)
}

// numberAt reports whether lower case text has label at byte i, whole: not
// the start of 31 or of 3.1.
func numberAt(text string, i int, label string) bool {
	if !strings.HasPrefix(text[i:], strings.ToLower(label)) {
		return false
	}
	rest := text[i+len(label):]
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if unicode.IsDigit(r) || unicode.IsLetter(r) && !unicode.IsDigit(rune(label[len(label)-1])) {
		return false
	}
	return !(r == '.' && len(rest) > 1 && rest[1] >= '0' && rest[1] <= '9')
}

// resolve finds where r, on page from, leads: the best place in the pages
// indexed, or false.
func (a *App) resolve(r ref, from int) (target, bool) {
	to, ok := a.resolveOne(r, from)
	if !ok && r.pair != "" {
		r.label, r.pair = r.pair, ""
		return a.resolveOne(r, from)
	}
	return to, ok
}
func (a *App) resolveOne(r ref, from int) (target, bool) {
	x := &a.index
	if len(x.ready) == 0 {
		return target{}, false
	}
	self := func(p, i int) bool { return p == from && i <= r.start+len(r.label)+16 && i >= r.start-1 }
	type found struct {
		target
		score, far int // how good a target it is; how far from it its year is
	}
	var best found
	better := func(f found, last bool) {
		if f.score > best.score || f.score == best.score && f.score > 0 && (f.far < best.far || f.far == best.far && last) {
			best = f
		}
	}
	each := func(p int, text, needle string, at func(i int)) {
		for i := 0; ; {
			j := strings.Index(text[i:], needle)
			if j < 0 {
				return
			}
			at(i + j)
			i += j + max(1, len(needle))
		}
	}
	switch r.kind {
	case "equation":
		needle := "(" + strings.ToLower(r.label) + ")"
		for p := range x.ready {
			each(p, x.lower[p], needle, func(i int) {
				if !self(p, i) && x.lineEnd(p, i+len(needle)) {
					better(found{target{p, i, i + len(needle)}, 1, 0}, false)
				}
			})
		}
	case "cite":
		// The bibliography's entry, the last that starts a line: "[14]" or
		// "14.".
		for p := range x.ready {
			for _, needle := range []string{"[" + strings.ToLower(r.label) + "]", strings.ToLower(r.label) + ". "} {
				score := 2
				if needle[0] != '[' {
					score = 1
				}
				each(p, x.lower[p], needle, func(i int) {
					if !self(p, i) && x.lineStart(p, i) {
						better(found{target{p, i, i + len(needle)}, score, 0}, true)
					}
				})
			}
		}
	case "author":
		// A line that starts with the name, in any case (small capitals),
		// the second author and the year soon after: best a bibliography's
		// "Smith, J.", with the year nearest, and the last.
		name, second := strings.ToLower(r.label), strings.ToLower(r.second)
		for p := range x.ready {
			text := x.lower[p]
			each(p, text, name, func(i int) {
				entry := text[i:min(len(text), i+300)]
				far := strings.Index(entry, r.year)
				if self(p, i) || !x.entryStart(p, i) || far < 0 || !strings.Contains(entry[:far], second) {
					return
				}
				score := 1
				if strings.HasPrefix(entry[len(name):], ",") {
					score = 2
				}
				better(found{target{p, i, i + len(name)}, score, far}, true)
			})
		}
	default:
		// The first caption, heading or statement: the name and number
		// starting a line, then ":" or "." after it; else starting a line.
		// A section or chapter heading may be its number alone, "3.2 Method".
		for p := range x.ready {
			text := x.lower[p]
			for _, word := range written[r.kind] {
				each(p, text, word, func(i int) {
					if i > 0 && isLetter(text[:i]) {
						return
					}
					j := i + len(word)
					for j < len(text) && (text[j] == ' ' || text[j] == '~') {
						j++
					}
					if !numberAt(text, j, r.label) || self(p, i) {
						return
					}
					end := j + len(r.label)
					score := 0
					if x.lineStart(p, i) {
						score = 2
						if end < len(text) && strings.ContainsRune(":.|", rune(text[end])) {
							score = 3
						}
					}
					better(found{target{p, i, end}, score, 0}, false)
				})
			}
			if r.kind != "section" && r.kind != "appendix" && r.kind != "chapter" {
				continue
			}
			for _, l := range x.lines[p] {
				i := int(l)
				if !numberAt(text, i, r.label) || self(p, i) || x.endsInNumber(p, i) {
					continue
				}
				rest := strings.TrimPrefix(x.text[p][i+len(r.label):], ".")
				if len(rest) > 1 && rest[0] == ' ' && unicode.IsUpper(rune(rest[1])) {
					better(found{target{p, i, i + len(r.label)}, 2, 0}, false)
				}
			}
		}
	}
	if best.score == 0 {
		return target{}, false
	}
	return best.target, true
}

// smartJump is a reference followed, waiting for its target page's glyphs
// to know where on the page to go. Escape drops it, and so does going
// elsewhere by hand; scrolling and zooming do not. One whose target is not in
// the pages read so far first waits for the rest: until all are in, a match
// may not be the best one.
type smartJump struct {
	target
	waiting bool   // for the pages: target is not known yet
	ref     ref    // what it follows
	from    int    // the page ref is on
	name    string // ref as the page writes it
	preview bool   // show it in the lower half, not go there
	above   bool   // a figure: the caption is under what it names
}

// smartFollow finds the reference under the click at p on page, and goes to its
// target, or shows it. It reports whether a reference was there.
func (a *App) smartFollow(page int, p pdf.Point, preview bool) bool {
	t, ok := a.text(page)
	if !ok {
		return false
	}
	g := nearest(t.Glyphs, p)
	if g < 0 || !inside(t.Glyphs[g].Quad, p, 1.5) {
		return false
	}
	text, at := t.SearchAt(g)
	r, ok := findRef(text, at)
	if !ok {
		return false
	}
	a.smart = nil // this one takes its place, found or not
	s := &smartJump{ref: r, from: page, name: text[r.start:r.end], preview: preview, above: r.kind == "figure"}
	s.target, ok = a.resolve(r, page)
	switch {
	case ok:
	case a.index.left > 0:
		s.waiting = true
		a.msg = ""
	default:
		a.msg = s.name + " not found"
		return true
	}
	a.smart = s
	a.dirty = true
	return true
}

// inside reports whether p is within q's bounds, give or take margin.
func inside(q pdf.Quad, p pdf.Point, margin float32) bool {
	return p.X >= min(q.UL.X, q.LL.X)-margin && p.X <= max(q.UR.X, q.LR.X)+margin &&
		p.Y >= min(q.UL.Y, q.UR.Y)-margin && p.Y <= max(q.LL.Y, q.LR.Y)+margin
}

// landSmart goes to, or shows, the smart jump's target once its page's
// glyphs are in. A target waited for is sought once, when all pages are read.
func (a *App) landSmart() {
	s := a.smart
	if s == nil {
		return
	}
	if s.waiting {
		if a.index.left > 0 {
			return
		}
		to, ok := a.resolve(s.ref, s.from)
		if !ok {
			a.smart = nil
			a.msg = s.name + " not found"
			return
		}
		s.target, s.waiting = to, false
	}
	t, ok := a.text(s.page)
	if !ok {
		return
	}
	a.smart = nil
	g := pdf.Locate(t.Glyphs, [][2]int{{s.start, s.end}})[0][0]
	if g < 0 {
		return
	}
	q := t.Glyphs[g].Quad
	at := pdf.Point{X: min(q.UL.X, q.LL.X), Y: min(q.UL.Y, q.UR.Y)}
	if s.preview {
		a.preview = &pdf.Link{Page: int32(s.page), X: at.X, Y: at.Y}
		a.previewAbove, a.previewBy = s.above, 0
		return
	}
	a.jump(s.page, at.X, at.Y)
	if s.above {
		// The caption low on the screen, the figure above it.
		a.l.anchor(s.page, at, float64(a.l.width)/2, math.Round(0.75*float64(a.l.height)))
	} else {
		a.l.anchor(s.page, at, float64(a.l.width)/2, math.Round(0.1*float64(a.l.height)))
	}
}
