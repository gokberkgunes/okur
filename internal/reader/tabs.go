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
	"strings"
	"sync"
	"syscall"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
	"okur/internal/pdf"
)

// Doc is a document opened for a tab: its file, its first worker, and its
// record once load has run. Its one owner is whoever must Close it, until
// add gives it to a tab.
type Doc struct {
	Path     string // absolute
	file     *os.File
	was      os.FileInfo // the file before the worker and the hash read it
	client   *pdf.Client
	password string // unlocks the workers started later
	ctx      context.Context
	cancel   context.CancelFunc // kills the first worker, ends the hash
	hashed   chan struct{}      // closed once sum and hashErr are set
	sum      string
	hashErr  error
	store    Store // these two from load
	record   Record
}

// hasher hashes the first size bytes of a document, until ctx ends.
type hasher func(ctx context.Context, f *os.File, size int64) (string, error)

// OpenDoc opens a PDF and starts its first worker. The file is hashed for
// its record meanwhile. The end of ctx stops both, also after OpenDoc.
func OpenDoc(ctx context.Context, path string) (*Doc, error) { return openDoc(ctx, path, hashFile) }

func openDoc(ctx context.Context, path string, hash hasher) (*Doc, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := OpenFile(path)
	if err != nil {
		return nil, err
	}
	was, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	d := &Doc{Path: path, file: f, was: was, hashed: make(chan struct{})}
	d.ctx, d.cancel = context.WithCancel(ctx)
	go func() {
		defer close(d.hashed)
		d.sum, d.hashErr = hash(d.ctx, f, was.Size())
	}()
	if d.client, err = pdf.Open(d.ctx, f); err != nil {
		d.cancel()
		<-d.hashed // the hash reads f
		f.Close()
		return nil, err
	}
	return d, nil
}

// errChanged is a file written to while it was opened: the pages the worker
// read and the hash may be of two versions, so no record is safe to take.
var errChanged = errors.New("the file changed while it was opened, open it again")

// load waits for the hash and reads the document's record, or starts it. It
// comes after the worker has read the pages, so after a password: a file
// written to in place until then is refused before it touches any record. A
// change that keeps both size and time goes unseen.
func (d *Doc) load() error {
	<-d.hashed
	if d.hashErr != nil {
		return d.hashErr
	}
	now, err := d.file.Stat()
	if err != nil {
		return err
	}
	if now.Size() != d.was.Size() || !now.ModTime().Equal(d.was.ModTime()) {
		return errChanged
	}
	if err := d.ctx.Err(); err != nil {
		return err // given up: start no record
	}
	d.store, d.record, err = OpenStore(d.sum, d.Path)
	return err
}

// unlock gives the worker a password, and loads the record once it is right.
func (d *Doc) unlock(password string) error {
	if err := d.client.Unlock(password); err != nil {
		return err
	}
	d.password = password
	return d.load()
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

// Close stops the worker and the hash, and closes the file, of a document no
// tab has. No load or unlock may be running.
func (d *Doc) Close() {
	d.cancel()
	d.client.Close()
	<-d.hashed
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
	win     *display.Window           // nil in tests
	wake    func()                    // brings the loop back, from any goroutine
	asking  *asking                   // the locked document whose password is asked, or nil
	pasting *pasting                  // the paste waited for, or nil
	clip    func() (string, *os.File) // Window.Paste, nil in tests that do not paste
	work    sync.WaitGroup            // what opens and closes documents in the background
	open    func(context.Context, string) (*Doc, error)
	tabs    []*App
	at      int           // the tab shown
	cfg     config.Config // as last read, but for Workers, which stays as okur started
	cfgPath string
	cfgSeen time.Time
	font    *font.Font
	bars    bars     // where the last frame put the pages and the tab names
	w       int      // the window's width, last frame
	press   int      // the tab the left button went down on, or -1
	onBar   bool     // the pointer is on a bar
	done    bool     // Q: close every tab and the window
	err     error    // from the last tab's save or the first document: no tab is left to show it
	refuse  func()   // takes no more paths
	failed  []string // the documents failMsg names
	failMsg string   // the message about them
}

// screen is what the loop needs of the window.
type screen interface {
	Poll() ([]display.Event, bool, error)
	Pixels() ([]uint32, int, int, float64)
	Present()
}

// opened is a document from paths, loaded unless it is locked.
type opened struct {
	path string
	d    *Doc
	err  error
}

// Run shows d, then each document that comes from paths in a tab of its
// own. paths is nil when tabs are off; refuse ends them, once the window
// closes. cfg was read from cfgPath, which Run
// reads again when it changes; f is its font.
func Run(win *display.Window, d *Doc, paths <-chan string, refuse func(), cfg config.Config, cfgPath string, f *font.Font) error {
	s := &session{win: win, wake: win.Wake, clip: win.Paste, open: OpenDoc, refuse: refuse, cfg: cfg, cfgPath: cfgPath, font: f, press: -1}
	if info, err := os.Stat(cfgPath); err == nil {
		s.cfgSeen = info.ModTime()
	}
	return s.run(win, d, paths)
}

// run is the window's loop. It waits only for the first document's record,
// when no tab is there to keep waiting: later ones, and every password, are
// worked on in the background.
func (s *session) run(win screen, d *Doc, paths <-chan string) error {
	defer func() { s.font.Close() }() // a new config may change it
	if d.client.Locked {
		s.ask(d)
	} else if err := d.load(); err != nil {
		d.Close()
		return err
	} else {
		s.add(d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	docs := make(chan opened, 8)
	s.background(func() { s.openAll(ctx, paths, docs) })
	err := s.loop(win, docs)
	if s.refuse != nil {
		s.refuse() // before the tabs close: a path taken now would be lost
	}
	err = errors.Join(err, s.closeAll())
	cancel()
	s.finish(docs)
	return err
}

func (s *session) loop(win screen, docs <-chan opened) error {
	for len(s.tabs) > 0 || s.asking != nil {
		events, open, err := win.Poll()
		if err != nil {
			return err
		}
		if !open {
			break
		}
		for _, t := range s.tabs {
			t.collect() // the tabs not shown render what they planned
			t.saveFound(time.Now(), s.wake)
		}
		s.pasted()
		// Events come before arrivals: they were meant for what the last
		// frame showed.
		for _, e := range events {
			s.event(e)
		}
		if s.done {
			break
		}
		s.arrive(docs)
		s.paint(win)
		for _, t := range s.tabs {
			t.savePlace(time.Now(), s.wake)
		}
	}
	return nil
}

// background runs f in a goroutine that finish waits for.
func (s *session) background(f func()) {
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		f()
	}()
}

// openAll opens the documents of paths one by one, in the order they came,
// and sends each when nothing is left to wait for but a password.
func (s *session) openAll(ctx context.Context, paths <-chan string, docs chan<- opened) {
	for {
		select {
		case <-ctx.Done():
			return
		case p, ok := <-paths:
			if !ok {
				return
			}
			d, err := s.open(ctx, p)
			if err == nil && !d.client.Locked {
				if err = d.load(); err != nil {
					d.Close()
				}
			}
			if err != nil {
				d = nil
			}
			select {
			case docs <- opened{p, d, err}:
				s.wake()
			case <-ctx.Done():
				if d != nil {
					d.Close()
				}
				return
			}
		}
	}
}

// finish waits, after the loop, until no worker or file is left of the
// documents still opening. A file system that does not answer cannot be
// interrupted: after a second okur ends without it.
func (s *session) finish(docs chan opened) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.work.Wait()
		for {
			select {
			case o := <-docs:
				if o.d != nil {
					o.d.Close()
				}
			default:
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
}

// arrive takes the answer to a password, then the documents that came,
// until one asks for its password: the others wait for that.
func (s *session) arrive(docs <-chan opened) {
	s.answered()
	for s.asking == nil {
		select {
		case o := <-docs:
			switch {
			case o.err != nil:
				s.fail(o.path, o.err)
			case o.d.client.Locked:
				s.ask(o.d)
			default:
				s.add(o.d)
			}
		default:
			return
		}
	}
}

// fail shows in the tab shown that a document did not open, and why; if
// others failed before and that still shows, the names of all. Without a tab
// the error goes to Run, and to the next tab, if one comes.
func (s *session) fail(path string, err error) {
	if pe := (*os.PathError)(nil); errors.As(err, &pe) {
		err = pe.Err // it names the path again
	}
	name := filepath.Base(path)
	if !s.failShown() {
		s.failed = nil
	}
	s.failed = append(s.failed, name)
	s.failMsg = "Not opened: " + strings.Join(s.failed, ", ")
	if len(s.failed) == 1 {
		s.failMsg += ": " + err.Error()
	}
	if len(s.tabs) == 0 {
		s.err = errors.Join(s.err, fmt.Errorf("%s: %w", name, err))
		return
	}
	s.tabs[s.at].msg = s.failMsg
	s.tabs[s.at].dirty = true
}

// failShown is whether the message about failed documents still shows, or
// waits for a tab to show it.
func (s *session) failShown() bool {
	return s.failMsg != "" && (len(s.tabs) == 0 || s.tabs[s.at].msg == s.failMsg)
}

// paint draws the password box or the tab shown, if it changed and the
// window takes a frame.
func (s *session) paint(win screen) {
	if q := s.asking; q != nil {
		if q.dirty {
			if pixels, w, h, dpi := win.Pixels(); pixels != nil {
				q.paint(canvas{pixels, w, h}, dpi, s.cfg, s.font)
				win.Present()
				q.dirty = false
			}
		}
		return
	}
	if len(s.tabs) == 0 {
		return
	}
	if a := s.tabs[s.at]; a.dirty {
		if pixels, w, h, dpi := win.Pixels(); pixels != nil {
			s.draw(canvas{pixels, w, h}, dpi)
			win.Present()
			a.dirty = a.refresh
			a.refresh = false
		}
	}
}

// add shows d, loaded, in a new tab. A document already in a tab shows that
// tab. A message about documents that failed goes along to the tab shown.
func (s *session) add(d *Doc) {
	if s.failShown() {
		if len(s.tabs) > 0 {
			s.tabs[s.at].msg = ""
		}
		defer func() { s.tabs[s.at].msg = s.failMsg }()
	}
	for i, t := range s.tabs {
		if t.store.file == d.store.file {
			d.Close()
			s.show(i)
			return
		}
	}
	a := newApp(d.client.Pages, d.store, d.record, s.cfg)
	a.win, a.cfgPath, a.cfgSeen, a.font = s.win, s.cfgPath, s.cfgSeen, s.font
	a.path, a.file = d.Path, d.file
	stop := a.render.start(d.client, func(ctx context.Context) (worker, error) { return d.open(ctx) }, s.cfg.Workers, s.wake)
	a.stop = func() { stop(); d.cancel() }
	s.tabs = append(s.tabs, a)
	s.moved()
	s.show(len(s.tabs) - 1)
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

// closeAll closes the tabs left and gives up the paste under way and the
// password asked. Its error is every place not saved, the last tab's to
// close before it too.
func (s *session) closeAll() error {
	s.endPaste()
	errs := []error{s.err}
	for _, t := range s.tabs {
		errs = append(errs, t.close())
	}
	s.tabs = nil
	if s.asking != nil {
		s.drop()
	}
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
	if a.paste {
		a.paste = false
		s.paste()
	}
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
