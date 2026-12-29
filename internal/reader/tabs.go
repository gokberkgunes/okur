package reader

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"syscall"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
	"okur/internal/pdf"
)

// Doc is a document opened for a tab: its file, its first worker, and its
// record once the file is hashed.
type Doc struct {
	Path     string // absolute
	file     *os.File
	client   *pdf.Client
	loaded   chan stored
	password string // unlocks the workers started later
}
type stored struct {
	store  Store
	record Record
	err    error
}

// OpenDoc opens a PDF and starts its first worker. The file is hashed for
// its record meanwhile.
func OpenDoc(path string) (*Doc, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := OpenFile(path)
	if err != nil {
		return nil, err
	}
	d := &Doc{Path: path, file: f, loaded: make(chan stored, 1)}
	go func() {
		s, r, err := OpenStore(f, path)
		d.loaded <- stored{s, r, err}
	}()
	if d.client, err = pdf.Open(context.Background(), f); err != nil {
		<-d.loaded // the hash reads f
		f.Close()
		return nil, err
	}
	return d, nil
}

// OpenFile opens a regular file to read. O_NONBLOCK: opening a FIFO would
// wait for a writer. A regular file ignores it.
func OpenFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = fmt.Errorf("%s is not a regular file", path)
		}
		return nil, err
	}
	return f, nil
}

// Close stops the worker and closes the file of a document not given to Run.
func (d *Doc) Close() {
	d.client.Close()
	<-d.loaded
	d.file.Close()
}

// open starts another worker, unlocked with the password the first took. The
// end of ctx kills it, also while it opens.
func (d *Doc) open(ctx context.Context) (*pdf.Client, error) {
	c, err := pdf.Open(ctx, d.file)
	if err == nil && c.Locked {
		if err = c.Unlock(d.password); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, err
}

// session is the window and the documents shown in it, one a tab. Each tab is
// an App with its own workers; the window shows one. The tab bar, a line of
// names at the top, shows once there are two.
type session struct {
	win     *display.Window
	tabs    []*App
	at      int           // the tab shown
	cfg     config.Config // as last read, but for Workers, which stays as okur started
	cfgPath string
	cfgSeen time.Time
	font    *font.Font
	bars    bars  // where the last frame put the pages and the tab names
	w       int   // the window's width, last frame
	press   int   // the tab the left button went down on, or -1
	onBar   bool  // the pointer is on a bar
	done    bool  // Q: close every tab and the window
	err     error // from saving the last tab's place: no tab is left to show it
}

// Run shows d, then each document that comes from paths in a tab of its
// own. paths is nil when tabs are off. cfg was read from cfgPath, which Run
// reads again when it changes; f is its font.
func Run(win *display.Window, d *Doc, paths <-chan string, cfg config.Config, cfgPath string, f *font.Font) error {
	s := &session{win: win, cfg: cfg, cfgPath: cfgPath, font: f, press: -1}
	defer func() { s.font.Close() }() // a new config may change it
	if info, err := os.Stat(cfgPath); err == nil {
		s.cfgSeen = info.ModTime()
	}
	if ok, err := s.add(d); !ok {
		return err
	}
	type opened struct {
		d   *Doc
		err error
	}
	docs := make(chan opened, 8)
	if paths != nil {
		go func() {
			for p := range paths {
				d, err := OpenDoc(p)
				docs <- opened{d, err}
				win.Wake()
			}
		}()
	}
	for len(s.tabs) > 0 {
		events, open, err := win.Poll()
		if err != nil {
			return errors.Join(err, s.closeAll())
		}
		if !open {
			break
		}
		for _, t := range s.tabs {
			t.collect() // the tabs not shown render what they planned
			t.saveFound(time.Now(), win.Wake)
		}
	arrived:
		for {
			select {
			case o := <-docs:
				if o.err == nil {
					_, o.err = s.add(o.d)
				}
				if o.err != nil && len(s.tabs) > 0 {
					s.tabs[s.at].msg = o.err.Error()
					s.tabs[s.at].dirty = true
				}
			default:
				break arrived
			}
		}
		for _, e := range events {
			if len(s.tabs) > 0 && !s.done {
				s.handle(e)
			}
		}
		if len(s.tabs) == 0 || s.done {
			break
		}
		if a := s.tabs[s.at]; a.dirty {
			pixels, w, h, dpi := win.Pixels()
			if pixels != nil {
				s.draw(canvas{pixels, w, h}, dpi)
				win.Present()
				a.dirty = a.refresh
				a.refresh = false
			}
		}
		for _, t := range s.tabs {
			t.savePlace(time.Now(), win.Wake)
		}
	}
	return s.closeAll()
}

// add opens d in a new tab, after its password if it has one, and shows it.
// A document already in a tab shows that tab. ok is false when d did not
// open.
func (s *session) add(d *Doc) (ok bool, err error) {
	if d.client.Locked {
		pw, ok, err := Unlock(s.win, d.client, s.cfg, s.font)
		// It took the wakes of the other tabs' workers, which wake once until
		// their results are collected.
		s.win.Wake()
		if err != nil || !ok {
			d.Close()
			return false, err
		}
		d.password = pw
	}
	st := <-d.loaded
	d.loaded <- st // for close
	if st.err != nil {
		d.Close()
		return false, st.err
	}
	for i, t := range s.tabs {
		if t.store.file == st.store.file {
			d.Close()
			s.show(i)
			return true, nil
		}
	}
	a := newApp(d.client.Pages, st.store, st.record, s.cfg)
	a.win, a.cfgPath, a.cfgSeen, a.font = s.win, s.cfgPath, s.cfgSeen, s.font
	a.path, a.file = d.Path, d.file
	a.stop = a.render.start(d.client, func(ctx context.Context) (worker, error) { return d.open(ctx) }, s.cfg.Workers, s.win.Wake)
	s.tabs = append(s.tabs, a)
	s.moved()
	s.show(len(s.tabs) - 1)
	return true, nil
}

// moved forgets where the names were and the one held, once a tab is added
// or gone: several events can come before the next frame, and an old index
// may be another tab's. The pages' rows stay until that frame.
func (s *session) moved() {
	s.bars.tabs = nil
	s.press = -1
}

// show shows tab i. The one shown before keeps only what coming back to it
// shows first.
func (s *session) show(i int) {
	s.at = i
	a := s.tabs[i]
	for _, t := range s.tabs {
		if t != a && !t.hidden {
			t.hide()
			// Go would keep what it dropped for minutes. In the background,
			// the frame does not wait.
			go debug.FreeOSMemory()
		}
	}
	a.hidden = false
	a.dirty = true
	if s.win != nil {
		s.win.Title(filepath.Base(a.path) + " — okur")
	}
}

// close saves the tab's place, stops its workers and closes its file.
func (a *App) close() error {
	if a.saveTimer != nil {
		a.saveTimer.Stop() // no wake after the tab is gone
	}
	a.stop()
	defer a.file.Close()
	if a.ready {
		_, err := a.store.Save(a.l.place(a.zoom), nil)
		return placeError(err)
	}
	return nil
}

// closeTab closes tab i and shows the one that takes its place. An error
// from saving goes to that one's status line, or to Run after the last tab.
func (s *session) closeTab(i int) {
	err := s.tabs[i].close()
	s.tabs = slices.Delete(s.tabs, i, i+1) // clears the slot: the App can be freed
	s.moved()
	if len(s.tabs) == 0 {
		s.err = err
		return
	}
	go debug.FreeOSMemory() // the tab's cache
	if s.at > i || s.at == len(s.tabs) {
		s.at--
	}
	s.show(s.at)
	if err != nil {
		s.tabs[s.at].msg = err.Error()
	}
}

// closeAll closes the tabs left. Its error is every place not saved, the last
// tab's to close before it too.
func (s *session) closeAll() error {
	errs := []error{s.err}
	for _, t := range s.tabs {
		errs = append(errs, t.close())
	}
	s.tabs = nil
	return errors.Join(errs...)
}

// detach moves tab i to a window of its own: another okur, which opens the
// document at the place saved here.
func (s *session) detach(i int) {
	a := s.tabs[i]
	if len(s.tabs) < 2 {
		a.msg = "One tab: nothing to detach"
		return
	}
	if a.ready {
		if _, err := a.store.Save(a.l.place(a.zoom), nil); !published(err) {
			a.msg = "Not detached: " + err.Error()
			return
		}
	}
	exe, err := os.Executable()
	if err == nil {
		cmd := exec.Command(exe, "--new", a.path)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err = cmd.Start(); err == nil {
			go cmd.Wait()
		}
	}
	if err != nil {
		a.msg = "Not detached: " + err.Error()
		return
	}
	s.closeTab(i)
}

// handle takes clicks on the bars and gives the rest to the tab shown, its
// positions from the top of its pages.
func (s *session) handle(e display.Event) {
	a := s.tabs[s.at]
	f := s.bars
	onPages := e.Y >= float64(f.top) && e.Y < float64(f.bottom)
	switch e.Kind {
	case display.Press:
		if !onPages && !a.dragging {
			switch i := f.tabAt(e.X, e.Y); {
			case i < 0:
			case e.Key == display.LeftButton:
				s.press = i
				s.show(i)
			case e.Key == display.MiddleButton:
				s.closeTab(i)
			}
			return
		}
	case display.Release:
		if s.press >= 0 && e.Key == display.LeftButton {
			// A tab dragged out of its bar, over a bar's height away or out
			// of the window, goes to a window of its own.
			mid := float64(f.tabY) + float64(f.bar)/2
			if math.Abs(e.Y-mid) > 1.5*float64(f.bar) || e.X < 0 || e.X >= float64(s.w) {
				s.detach(s.press)
			}
			s.press = -1
			return
		}
	case display.Motion:
		if s.press >= 0 {
			return
		}
		if !onPages && !a.dragging {
			if !s.onBar {
				s.onBar = true
				was := a.status()
				a.hover = nil
				if s.win != nil {
					s.win.Cursor(display.Arrow)
				}
				a.dirty = a.dirty || a.status() != was // it named a link
			}
			return
		}
		s.onBar = false
	case display.Leave:
		s.onBar = false
	}
	switch e.Kind {
	case display.Motion, display.Press, display.Release, display.Key:
		e.Y -= float64(f.top)
	}
	s.list(a)
	a.handle(e)
	if a.font != s.font || a.cfgSeen != s.cfgSeen {
		// The config was read again: every tab takes it, and the font, as
		// do the tabs opened later.
		workers := s.cfg.Workers
		s.cfg, s.font, s.cfgSeen = a.cfg, a.font, a.cfgSeen
		s.cfg.Workers = workers
		for _, t := range s.tabs {
			t.font, t.cfgSeen = a.font, a.cfgSeen
			t.useConfig(a.cfg)
		}
	}
	switch {
	case a.quitAll:
		s.done = true // Run closes every tab, each saving its place
	case a.quit:
		s.closeTab(s.at)
	case a.detach:
		a.detach = false
		s.detach(s.at)
	case a.closing > 0:
		// d in the tabs list: closing the tab shown takes the list to the
		// tab shown next.
		i, at, query := a.closing-1, a.panel.at, a.panel.query
		a.closing = 0
		if i >= len(s.tabs) {
			break
		}
		shown := i == s.at
		s.closeTab(i)
		if shown && len(s.tabs) > 0 {
			b := s.tabs[s.at]
			s.list(b)
			b.openPanel(tabsPanel)
			b.panel.query = query
			b.panel.at = max(0, min(at, b.entries()-1))
		}
	case a.tab > 0:
		if a.tab <= len(s.tabs) {
			s.show(a.tab - 1)
		}
		a.tab = 0
	}
}

// list gives a the tabs, for its tabs list.
func (s *session) list(a *App) {
	a.tabList, a.tabAt = a.tabList[:0], s.at
	for _, t := range s.tabs {
		page := 1
		if t.ready {
			page = t.l.pageAt(0) + 1
		}
		a.tabList = append(a.tabList, tabInfo{t.path, page, len(t.l.sizes)})
	}
}

// draw paints the tab shown, its status line and the tabs' names.
func (s *session) draw(c canvas, dpi float64) {
	s.list(s.tabs[s.at])
	var names []string
	most := 0 // pages of the longest document, which sets the page's width
	for _, t := range s.tabs {
		names = append(names, t.path)
		most = max(most, len(t.l.sizes))
	}
	s.bars, s.w = drawFrame(c, dpi, s.tabs[s.at], names, s.at, most), c.w
}
