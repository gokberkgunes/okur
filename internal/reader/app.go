package reader

import (
	"container/list"
	"errors"
	"fmt"
	"math"
	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
	"okur/internal/pdf"
	"os"
	"slices"
	"time"
)

type task struct {
	tile    pdf.Tile
	text    bool
	index   bool // search text for the index, not kept in the cache
	outline bool // the document's outline, asked for once
}
type result struct {
	task    task
	pixels  []uint32 // 0xffRRGGBB
	text    pdf.Text
	outline []pdf.Entry
	err     error
}
type cached struct {
	result result
	bytes  int
}
type cache struct {
	items map[task]*list.Element
	lru   list.List
	size  int
	limit int
}

// maxCache is the most the cache may hold, in bytes, unless a window is
// so big that a fifth of the prefetch needs more.
const maxCache = 256 << 20

func (c *cache) get(k task) (result, bool) {
	e := c.items[k]
	if e == nil {
		return result{}, false
	}
	c.lru.MoveToFront(e)
	return e.Value.(cached).result, true
}
func (c *cache) has(k task) bool { return c.items[k] != nil }
func (c *cache) drop(k task) {
	if e := c.items[k]; e != nil {
		c.size -= e.Value.(cached).bytes
		c.lru.Remove(e)
		delete(c.items, k)
	}
}
func (c *cache) add(r result) {
	b := 4*len(r.pixels) + len(r.text.Glyphs)*40 + len(r.text.Links)*48 + len(r.text.Search) + 128
	for _, l := range r.text.Links {
		b += len(l.URI)
	}
	if c.items == nil {
		c.items = make(map[task]*list.Element)
	}
	c.drop(r.task)
	c.items[r.task] = c.lru.PushFront(cached{r, b})
	c.size += b
	for c.size > max(64<<20, c.limit) {
		e := c.lru.Back()
		c.drop(e.Value.(cached).result.task)
	}
}

// view names a page in the main view (pane 0) or the reference preview (pane 1).
type view struct{ pane, page int }

type App struct {
	win                      *display.Window
	store                    Store
	record                   Record
	l                        layout
	zoom                     float64
	rotation                 int
	ready, dirty, quit       bool
	quitAll                  bool // Q: close every tab and the window
	refresh                  bool // draw once more: the frame drawn changed what to show
	cache                    cache
	render                   *renderer
	plan                     [6][]task    // visible tiles, their text, near pages, behind, near text, index
	planned                  map[task]int // each planned task's priority
	wholePage                int          // pixels of a page prefetched whole
	ahead                    float64      // how much of the prefetch margins a big window keeps
	shown, wasShown          map[view]bool
	shownScroll, shownScale  float64
	shownRotation            int
	shownTone                pdf.Tile // the colors last shown: Dark, Ink, Paper
	waiting, partial         int      // main-view pages not yet whole, last frame
	workerErr                error
	selection                []Mark
	dragging, moved          bool
	startPage                int
	start                    pdf.Point
	mx, my, downX, downY     float64
	lastClick                time.Time
	lastX, lastY             float64
	area, right              bool // a box selection; started by the right button
	preview                  *pdf.Link
	hover                    *pdf.Link  // the link under the pointer
	dark                     bool       // dark pages
	refound                  bool       // highlights from an earlier version were sought
	finding                  *refinding // while they are
	panel                    panel
	outline                  []pdf.Entry
	outlined                 bool // the outline has come
	pointerIn                bool // the pointer is in the window
	lastMark                 lastMark
	open                     func(uri string) error
	history, future          []Place
	prefix                   string
	hideStatus, reverseQuery bool
	msg                      string
	digits                   string
	selectedID, note         string
	at                       int        // the cursor in the query or note being typed
	undo                     []change   // highlight changes, the last last
	smart                    *smartJump // a reference followed, until its page's glyphs are in
	previewAbove             bool       // the preview's target is a caption: show what is above it
	editingNote              bool
	query                    string
	editing                  bool
	index                    index
	found                    finder
	cfg                      config.Config
	keys                     keymap
	cfgPath                  string
	cfgSeen                  time.Time   // the config file's time when last read
	saved, seen              Place       // the place last saved; the place last seen
	seenAt                   time.Time   // when the view came to the place last seen
	placeKnown               bool        // saved and seen are set
	saveErr                  string      // why the place is not saved, as the status line said it
	saveTimer                *time.Timer // wakes the loop to save
	font                     *font.Font
	path                     string   // the document's absolute path, the tab's name
	file                     *os.File // the document, for workers started later
	stop                     func()   // stops the workers
	tab                      int      // tab_N was pressed: N, for the window to show that tab
	detach                   bool     // detach_tab was pressed
	closing                  int      // the tabs list closes tab N: N
	tabList                  []tabInfo
	tabAt                    int // the tab shown, in tabList
}

// tabInfo is a tab as the tabs list shows it.
type tabInfo struct {
	path        string
	page, pages int
}

func newApp(pages []pdf.Size, store Store, record Record, cfg config.Config) *App {
	a := &App{store: store, record: record, dirty: true, render: newRenderer(), planned: make(map[task]int), shown: make(map[view]bool), wasShown: make(map[view]bool)}
	a.useConfig(cfg)
	a.hideStatus = !cfg.StatusBar
	a.dark = cfg.DarkMode
	a.open = browse
	a.l.sizes = pages
	a.zoom = record.Place.Zoom
	a.rotation = record.Place.Rotation
	if a.zoom < 0 || a.zoom > 32 || math.IsNaN(a.zoom) {
		a.zoom = 0
	}
	a.rotation = (a.rotation%4 + 4) % 4
	return a
}

// saveDelay is how long the view stays put before its place is saved.
const saveDelay = 3 * time.Second

// savePlace saves the place once the view has stayed put for saveDelay, so
// a crash or a kill loses at most the last few seconds of reading. wake
// brings the loop back when the delay is up. A place that could not be
// saved is tried again after the same delay; the status line says so once,
// until a save works.
func (a *App) savePlace(now time.Time, wake func()) {
	if !a.ready {
		return
	}
	p := a.l.place(a.zoom)
	switch {
	case !a.placeKnown:
		a.saved, a.seen, a.placeKnown = p, p, true // where okur opened
	case p == a.saved:
		a.seen = p // back where it was saved
	case p != a.seen:
		a.seen, a.seenAt = p, now
		a.wakeLater(wake)
	case now.Sub(a.seenAt) >= saveDelay:
		_, err := a.store.Save(p, nil)
		if !published(err) {
			a.seenAt = now
			a.wakeLater(wake)
			if a.saveErr == "" {
				a.saveErr = placeError(err).Error()
				a.msg, a.dirty = a.saveErr, true
			}
			return
		}
		a.saved = p
		if a.saveErr != "" && a.msg == a.saveErr {
			a.msg, a.dirty = "", true // no longer so
		}
		a.saveErr = ""
		if err != nil {
			a.msg, a.dirty = placeError(err).Error(), true
		}
	}
}

// wakeLater calls wake after saveDelay, once, however often it is asked to
// meanwhile.
func (a *App) wakeLater(wake func()) {
	if a.saveTimer == nil {
		a.saveTimer = time.AfterFunc(saveDelay, wake)
	} else {
		a.saveTimer.Reset(saveDelay)
	}
}

// placeError says what err, from saving the place, means for it.
func placeError(err error) error {
	switch {
	case err == nil:
		return nil
	case published(err):
		return fmt.Errorf("Place saved, but %w", err)
	}
	return fmt.Errorf("Place not saved: %w", err)
}

// save makes edit to the record, under the store's lock, and saves the
// place with it. If ok, the record is saved, and warn ends the message that
// says so: why a power cut may undo it, or "". If not, the status line says
// why, and nothing has changed.
func (a *App) save(edit func(*Record)) (warn string, ok bool) {
	r, err := a.store.Save(a.l.place(a.zoom), edit)
	if !published(err) {
		a.msg = err.Error()
		return "", false
	}
	a.record = r
	a.panel.highlights, a.panel.widths = nil, widths{} // listed anew
	if err != nil {
		warn = ", but " + err.Error()
	}
	return warn, true
}

func (a *App) collect() {
	for _, r := range a.render.collect() {
		page := int(r.task.tile.Page)
		var pageErr pdf.PageError
		if a.finding != nil && r.task.text && (r.err == nil || errors.As(r.err, &pageErr)) {
			a.finding.place(page, r.text.Glyphs, r.err)
		}
		switch {
		case r.task.index && r.err == nil:
			a.indexPage(page, r.text.Search, r.text.Lines) // redraws only for a search
			a.retryText(page)
			continue
		case r.task.index && errors.As(r.err, &pageErr):
			a.indexFailed(page)
			continue
		case r.task.outline && (r.err == nil || errors.As(r.err, &pageErr)):
			a.outline, a.outlined = r.outline, true
			if r.err != nil {
				a.msg = "Outline: " + r.err.Error()
			} else if a.unseen(r.task) {
				continue
			}
		case errors.As(r.err, &pageErr):
			a.cache.add(r)
			// A page whose text fails is still asked for the index, which
			// reads it another way.
			a.msg = pageMsg(page, r.err)
		case r.err != nil:
			if a.workerErr == nil {
				a.workerErr = r.err
				a.msg = "Worker: " + r.err.Error()
			}
		default:
			a.cache.add(r)
			if r.task.text {
				delete(a.found.marks, page) // made without glyphs, if it failed before
				a.indexPage(page, r.text.Search, r.text.Lines)
			}
			if a.unseen(r.task) {
				continue
			}
		}
		a.dirty = true
	}
}

// unseen reports whether the last frame asked for t only ahead of need, so
// that its result changes nothing on screen: the rest of the pages in view,
// the pages near them, and the outline while no list is open. What changed
// since that frame has another drawn anyway.
func (a *App) unseen(t task) bool {
	return a.planned[t] >= aheadPriority && a.panel.kind == noPanel
}

// pageMsg is the status line's message for a page's failure.
func pageMsg(page int, err error) string { return fmt.Sprintf("Page %d: %v", page+1, err) }

// retryText forgets that a page's text failed, now that the index could read
// the page: its hits need the glyphs. A page is indexed once, so its text is
// tried again once.
func (a *App) retryText(page int) {
	r, ok := a.cache.get(textTask(page))
	if !ok || r.err == nil {
		return
	}
	a.cache.drop(textTask(page))
	if a.msg == pageMsg(page, r.err) {
		a.msg = ""
	}
	a.dirty = true
}
func textTask(page int) task { return task{text: true, tile: pdf.Tile{Page: int32(page)}} }

// aheadPriority is the first priority of work the frame does not show; what
// it does show comes before.
const aheadPriority = 2

// request adds missing work to this frame's plan, or moves planned work
// earlier. Lower priorities run first.
func (a *App) request(t task, priority int) {
	if a.cache.has(t) {
		return
	}
	if p, ok := a.planned[t]; ok {
		if p <= priority {
			return
		}
		a.plan[p] = slices.DeleteFunc(a.plan[p], func(u task) bool { return u == t })
	}
	a.planned[t] = priority
	a.plan[priority] = append(a.plan[priority], t)
}
func (a *App) beginPlan() {
	for i := range a.plan {
		a.plan[i] = a.plan[i][:0]
	}
	clear(a.planned)
	a.waiting, a.partial = 0, 0
	a.wasShown, a.shown = a.shown, a.wasShown
	clear(a.shown)
	// Only scrolling may show a page in part, as it reveals new rows. After a
	// jump of half a screen or more (J, K, d, Space, G, a link) pages appear
	// whole.
	leap := math.Abs(a.l.scroll-a.shownScroll) >= float64(a.l.height)/2
	t := a.tileAt(&a.l, 0, 0, 0).tile
	tone := pdf.Tile{Dark: t.Dark, Ink: t.Ink, Paper: t.Paper}
	if leap || a.l.scale != a.shownScale || a.l.rotation != a.shownRotation || tone != a.shownTone {
		clear(a.wasShown)
	}
	a.shownScroll, a.shownScale, a.shownRotation, a.shownTone = a.l.scroll, a.l.scale, a.l.rotation, tone
}

// prefetchPage requests a page the reader is on or may move to. A page of up
// to a.wholePage pixels is rendered whole, as Zathura does, so J, K, d and
// Space land on finished pages. Of a larger page only rows [y0, y1) are, the
// part a move would show.
func (a *App) prefetchPage(page, y0, y1, priority int) {
	if page < 0 || page >= len(a.l.sizes) {
		return
	}
	ox, _, w, h := a.l.frame(page)
	x0, x1 := -ox, a.l.width-ox
	if w*h <= a.wholePage {
		x0, y0, x1, y1 = 0, 0, w, h
	}
	for _, k := range a.tilesIn(&a.l, page, x0, y0, x1, y1) {
		a.request(k, priority)
	}
}
func (a *App) text(page int) (pdf.Text, bool) {
	v, ok := a.cache.get(textTask(page))
	return v.text, ok
}
func (a *App) restore(p Place) {
	page := max(0, min(p.Page, len(a.l.sizes)-1))
	a.l.anchor(page, pdf.Point{X: float32(p.X), Y: float32(p.Y)}, float64(a.l.width)/2, 0)
}

// draw paints a window of c.w × c.h pixels, dpi pixels to a window unit,
// with its status line and no tabs.
func (a *App) draw(c canvas, dpi float64) { drawFrame(c, dpi, a, nil, 0, len(a.l.sizes)) }

// drawPages paints the pages, and the box or preview over them, on c, the
// window less its bars. The UI font scales by whole pixels: ui.
func (a *App) drawPages(c canvas, dpi float64) {
	u := a.uiAt(dpi)
	h := c.h
	if !a.ready || a.l.width != c.w || a.l.height != h || a.l.dpi != dpi {
		p := a.record.Place
		if a.ready {
			p = a.l.place(a.zoom)
		}
		a.l.rebuild(c.w, h, dpi, a.zoom, a.rotation)
		a.ready = true
		if p.Zoom != 0 || p.X != 0 || p.Y != 0 || p.Page != 0 {
			a.restore(p)
		}
	}
	// The plan asks for the screen and half a screen above it, a screen
	// below, and the pages either side, a page of up to two and a half
	// screens whole: at most some 13 screens, which the cache holds, so
	// prefetched tiles never push out the ones in view. A window too big
	// for 13 screens in maxCache prefetches less: a 4K window about half.
	screen := 4 * float64(len(c.pix))
	a.ahead = max(0.2, min(1, ((maxCache-32<<20)/screen-1.5)/11.5))
	a.wholePage = int(5 * a.ahead * float64(c.w*h) / 2)
	a.cache.limit = int(screen*(1.5+11.5*a.ahead)) + 32<<20
	a.landSmart() // it may scroll too
	a.showHit()   // it may scroll, which beginPlan must see
	a.beginPlan()
	if a.found.show {
		a.request(textTask(a.found.page), 0)
	}
	if a.smart != nil {
		a.request(textTask(a.smart.page), 0)
	}
	if !a.outlined && a.panel.kind == outlinePanel {
		a.request(outlineTask, 0)
	}
	body := c
	a.paintPages(body, &a.l, 0)
	a.paintNote(body, u)
	if a.panel.kind != noPanel {
		a.paintPanel(body, u)
	} else if a.preview != nil {
		start, head := h/2, u.bar
		ph := h - start - head
		if ph > 0 {
			pane := canvas{c.pix[(start+head)*c.w : c.w*h], c.w, ph}
			l := a.l.pane(ph)
			dest := int(a.preview.Page)
			y := 12.0
			if a.previewAbove {
				y = math.Round(0.8 * float64(ph))
			}
			l.anchor(dest, pdf.Point{X: a.preview.X, Y: a.preview.Y}, float64(c.w)/2, y)
			a.paintPages(pane, &l, 1)
			c.rect(0, start, c.w, head, 0xff000000|a.cfg.Bar)
			c.text(u, fmt.Sprintf("reference: page %d, esc closes", dest+1), 2*u.pad, start+barPad, 0xff000000|a.cfg.Text)
		}
	}
	// Then the visible pages, the next page and the previous one, and their text.
	first, last := a.l.pageAt(0), a.l.pageAt(float64(h-1))
	for i := first; i <= last; i++ {
		_, oy, _, _ := a.l.frame(i)
		a.prefetchPage(i, -int(float64(h)*a.ahead/2)-oy, h+int(float64(h)*a.ahead)-oy, 2)
	}
	a.prefetchPage(last+1, 0, max(1, int(float64(h)*a.ahead)), 2)
	a.prefetchPage(first-1, 0, max(1, int(float64(h)*a.ahead)), 3)
	for _, i := range []int{last + 1, first - 1} {
		if i >= 0 && i < len(a.l.sizes) {
			a.request(textTask(i), 4)
		}
	}
	if !a.outlined {
		a.request(outlineTask, 4)
	}
	a.planIndex(first)
	a.refind()
	if a.workerErr == nil {
		a.render.plan(slices.Concat(a.plan[:]...))
	}
}

// columnWidth splits a page w pixels wide into equal columns no wider than pdf.MaxTileWidth.
func columnWidth(w int) int {
	n := max(1, (w+pdf.MaxTileWidth-1)/pdf.MaxTileWidth)
	return (w + n - 1) / n
}
func (a *App) tileAt(l *layout, page, x, y int) task {
	_, _, w, h := l.frame(page)
	t := pdf.Tile{Page: int32(page), Scale: float32(l.scale), Rotation: int32(l.rotation), X: int32(x), Y: int32(y), W: int32(min(columnWidth(w), w-x)), H: int32(min(pdf.TileHeight, h-y))}
	if a.dark {
		t.Dark, t.Ink, t.Paper = 1, a.cfg.DarkInk, a.cfg.DarkPaper
	}
	return task{tile: t}
}

// paper is the color of a page not drawn yet.
func (a *App) paper() uint32 {
	if a.dark {
		return 0xff000000 | a.cfg.DarkPaper
	}
	return 0xffffffff
}

// paintFallback draws a page from tiles cached at another zoom, or in the
// other colors, while the page renders. It uses the rendering that covers
// most of the visible page, in the current colors if two cover as much.
func (a *App) paintFallback(c canvas, l *layout, page int) {
	ox, oy, w, h := l.frame(page)
	clip := [4]int{max(0, ox), max(0, oy), min(c.w, ox+w), min(c.h, oy+h)}
	type look struct {
		scale      float32
		dark       int32
		ink, paper uint32
	}
	now := a.tileAt(l, page, 0, 0).tile
	current := look{now.Scale, now.Dark, now.Ink, now.Paper}
	lookOf := func(t pdf.Tile) look { return look{t.Scale, t.Dark, t.Ink, t.Paper} }
	usable := func(k task, e *list.Element) bool {
		t := k.tile
		return !k.text && !k.index && int(t.Page) == page && int(t.Rotation) == l.rotation && lookOf(t) != current && e.Value.(cached).result.err == nil
	}
	cover := make(map[look]int)
	for k, e := range a.cache.items {
		if usable(k, e) {
			x0, y0, x1, y1 := scaledBounds(k.tile, l.scale, ox, oy, clip)
			cover[lookOf(k.tile)] += max(0, x1-x0) * max(0, y1-y0)
		}
	}
	colors := func(k look) bool { k.scale = current.scale; return k == current }
	var best look
	most := 0
	for k, n := range cover {
		if n > most || n == most && (colors(k) && !colors(best) || colors(k) == colors(best) && k.scale > best.scale) {
			best, most = k, n
		}
	}
	if most == 0 {
		return
	}
	for k, e := range a.cache.items {
		if usable(k, e) && lookOf(k.tile) == best {
			c.scaled(k.tile, e.Value.(cached).result.pixels, l.scale, ox, oy, clip)
		}
	}
}

// tilesIn lists a page's tiles that overlap its pixels [x0, x1) × [y0, y1).
func (a *App) tilesIn(l *layout, page, x0, y0, x1, y1 int) []task {
	_, _, w, h := l.frame(page)
	cw := columnWidth(w)
	var keys []task
	for y := max(0, y0) / pdf.TileHeight * pdf.TileHeight; y < min(h, y1); y += pdf.TileHeight {
		for x := max(0, x0) / cw * cw; x < min(w, x1); x += cw {
			keys = append(keys, a.tileAt(l, page, x, y))
		}
	}
	return keys
}

// tiles lists a page's tiles that overlap view rows [top, bottom) and columns [0, width).
func (a *App) tiles(l *layout, page, top, bottom, width int) []task {
	ox, oy, _, _ := l.frame(page)
	return a.tilesIn(l, page, -ox, top-oy, width-ox, bottom-oy)
}
func (a *App) paintPages(c canvas, l *layout, pane int) {
	c.rect(0, 0, c.w, c.h, 0xff000000|a.cfg.Background)
	// Lines on the pages are in whole screen pixels.
	px, u := max(1, int(math.Round(l.dpi))), a.uiAt(l.dpi)
	for i := l.pageAt(0); i < len(l.sizes); i++ {
		ox, oy, w, h := l.frame(i)
		if oy >= c.h {
			break
		}
		keys := a.tiles(l, i, 0, c.h, c.w)
		complete := true
		for _, k := range keys {
			if !a.cache.has(k) {
				complete = false
				a.request(k, 0)
			}
		}
		// A page appears only once its visible tiles are all rendered. Until then
		// it shows an earlier rendering at another zoom, rescaled. A page already
		// on screen keeps drawing as scrolling reveals new tiles.
		if !complete {
			c.rect(ox, oy, w, h, a.paper()) // blank paper until the page is drawn
			a.paintFallback(c, l, i)
			if pane == 0 && a.wasShown[view{pane, i}] {
				a.partial++
			} else if pane == 0 {
				a.waiting++
			}
		}
		if v := (view{pane, i}); complete || a.wasShown[v] {
			a.shown[v] = true
			for _, k := range keys {
				r, ok := a.cache.get(k)
				x, y := ox+int(k.tile.X), oy+int(k.tile.Y)
				switch {
				case !ok:
				case r.err == nil:
					c.tile(k.tile, r.pixels, x, y)
				default:
					c.rect(x, y, int(k.tile.W), int(k.tile.H), 0xff645454)
					c.text(u, "Render error", x+2*u.pad, y+2*u.pad, 0xfff1f1ef)
				}
			}
		}
		if _, ok := a.text(i); !ok {
			a.request(textTask(i), 1)
		}
		for _, m := range a.record.Highlights {
			if m.Page == i && !m.Moved {
				for _, q := range m.Quads {
					c.overlay(l, i, q, a.highlightColor(m), a.dark)
				}
			}
		}
		a.paintHits(c, l, i)
		for _, m := range a.selection {
			if m.Page == i {
				for _, q := range m.Quads {
					c.overlay(l, i, q, a.cfg.Selection, a.dark)
				}
			}
		}
		a.paintNoteMarks(c, l, i, px)
		a.paintBookmarks(c, l, i, px, u)
	}
}

// status is what the status line says after the page: what is typed or
// what happened last, or "".
func (a *App) status() string {
	more := ""
	switch {
	case a.editingNote:
		more = "note: " + withCursor(a.note, a.at)
	case a.editing:
		if a.reverseQuery {
			more = "?" + withCursor(a.query, a.at)
		} else {
			more = "/" + withCursor(a.query, a.at)
		}
	case a.prefix != "":
		more = a.digits + a.prefix
	case a.hover != nil && a.hover.Page < 0 && !a.dragging:
		more = a.hover.URI
	case a.msg != "":
		more = a.msg
	case a.follows():
		more = "j k move, Return jumps, d removes, Esc goes back"
	case a.panel.kind == outlinePanel:
		more = "j k move, Return jumps, Esc closes"
	case a.found.query != "":
		more = a.found.status(a.index.left > 0) + a.index.unread()
	case a.digits != "":
		more = "go to " + a.digits
	}
	return more
}
