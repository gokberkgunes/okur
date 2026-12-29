package reader

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
)

// fakeScreen is a window without a compositor. The loop runs what the test
// sends to turns, so a test reads the session between two of its turns.
type fakeScreen struct {
	turns  chan func() ([]display.Event, bool)
	wakes  chan struct{}
	pixels []uint32
}

func (w *fakeScreen) Poll() ([]display.Event, bool, error) {
	select {
	case f := <-w.turns:
		events, open := f()
		return events, open, nil
	case <-w.wakes:
		return nil, true, nil
	}
}
func (w *fakeScreen) Pixels() ([]uint32, int, int, float64) { return w.pixels, 300, 400, 1 }
func (w *fakeScreen) Present()                              {}
func (w *fakeScreen) wake() {
	select {
	case w.wakes <- struct{}{}:
	default:
	}
}

// running is a session whose loop runs, with documents opened through hash.
type running struct {
	t     *testing.T
	s     *session
	w     *fakeScreen
	paths chan string
	ended chan error
	dir   string // of the papers
	state string // of the records
}

// runTabs runs the loop on first, a paper in dir. Papers from paths are
// hashed by hash.
func runTabs(t *testing.T, dir, first string, hash hasher) *running {
	t.Helper()
	cfg := config.Default()
	cfg.Workers = 1
	f, err := font.Open(cfg.Font)
	if err != nil {
		t.Fatal(err)
	}
	r := &running{
		t:     t,
		w:     &fakeScreen{make(chan func() ([]display.Event, bool)), make(chan struct{}, 1), make([]uint32, 300*400)},
		paths: make(chan string, 16),
		ended: make(chan error, 1),
		dir:   dir,
		state: filepath.Join(os.Getenv("XDG_STATE_HOME"), "okur"),
	}
	r.s = &session{wake: r.w.wake, cfg: cfg, cfgPath: filepath.Join(dir, "okur.conf"), font: f, press: -1}
	r.s.open = func(ctx context.Context, path string) (*Doc, error) { return openDoc(ctx, path, hash) }
	d, err := OpenDoc(context.Background(), filepath.Join(dir, first))
	if err != nil {
		t.Fatal(err)
	}
	go func() { r.ended <- r.s.run(r.w, d, r.paths) }()
	return r
}

// turn runs f in the loop and gives it the events, or closes the window.
func (r *running) turn(open bool, f func(), events ...display.Event) {
	r.t.Helper()
	done := make(chan struct{})
	select {
	case r.w.turns <- func() ([]display.Event, bool) {
		defer close(done)
		if f != nil {
			f()
		}
		return events, open
	}:
		<-done
	case <-time.After(10 * time.Second):
		r.t.Fatal("the loop is stuck")
	}
}

// key types keys, all in one turn.
func (r *running) key(keys ...int) {
	r.t.Helper()
	var events []display.Event
	for _, k := range keys {
		e := typed(k, 0)
		e.Y = 100
		events = append(events, e)
	}
	r.turn(true, nil, events...)
}

func (r *running) password(s string) {
	r.t.Helper()
	var keys []int
	for _, c := range s {
		keys = append(keys, int(c))
	}
	r.key(append(keys, 0xff0d)...)
}

// until waits for ok, asked in the loop.
func (r *running) until(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		var yes bool
		r.turn(true, func() { yes = ok() })
		if yes {
			return
		}
		if time.Now().After(end) {
			r.t.Fatal("not in 10 s: ", what)
		}
	}
}
func (r *running) tabs(n int) func() bool {
	return func() bool { return r.s.asking == nil && len(r.s.tabs) == n && r.s.tabs[r.s.at].ready }
}
func (r *running) asks() bool { return r.s.asking != nil }

// end waits for run to return, and checks nothing of it is left.
func (r *running) end() {
	r.t.Helper()
	select {
	case err := <-r.ended:
		if err != nil {
			r.t.Error(err)
		}
	case <-time.After(10 * time.Second):
		r.t.Fatal("run did not return")
	}
	r.clean()
}
func (r *running) close() {
	r.t.Helper()
	r.turn(false, nil)
	r.end()
}

// clean checks no paper is open and no worker runs.
func (r *running) clean() {
	r.t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		r.t.Fatal(err)
	}
	for _, fd := range fds {
		if to, _ := os.Readlink("/proc/self/fd/" + fd.Name()); strings.HasPrefix(to, r.dir) {
			r.t.Error("still open: ", to)
		}
	}
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, file := range stats {
		b, _ := os.ReadFile(file)
		// pid (name) state parent
		_, rest, _ := strings.Cut(string(b), ") ")
		if f := strings.Fields(rest); len(f) > 1 && f[1] == fmt.Sprint(os.Getpid()) {
			r.t.Error("a worker is left: ", string(b))
		}
	}
}

// works checks the tab shown takes keys and saves its place, all while
// something else is slow.
func (r *running) works(i int) {
	r.t.Helper()
	var a *App
	r.turn(true, func() {
		a = r.s.tabs[i]
		a.l.scroll += 7
	})
	r.until("the new place is seen", func() bool { return a.seen == a.l.place(a.zoom) })
	r.turn(true, func() { a.seenAt = a.seenAt.Add(-saveDelay) })
	r.until("the place is saved", func() bool { return a.saved == a.l.place(a.zoom) })
	if rec, err := a.store.load(); err != nil || rec.Place != a.saved {
		r.t.Fatalf("on disk %+v, want %+v: %v", rec.Place, a.saved, err)
	}
}

// records counts the reading states on disk.
func (r *running) records() int {
	files, _ := filepath.Glob(filepath.Join(r.state, "*.json"))
	return len(files)
}

// writePapers makes a directory of papers, each of another width, and an empty
// one for records.
func writePapers(t *testing.T, names ...string) string {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	for i, n := range names {
		writePaper(t, filepath.Join(dir, n), 500+i)
	}
	return dir
}

// lock puts the password sesame on a paper.
func lock(t *testing.T, path string) {
	t.Helper()
	qpdf, err := exec.LookPath("qpdf")
	if err != nil {
		t.Skip("qpdf makes the locked test PDF")
	}
	out, err := exec.Command(qpdf, "--encrypt", "sesame", "owner", "256", "--", path, "--replace-input").CombinedOutput()
	var code *exec.ExitError
	if err != nil && !(errors.As(err, &code) && code.ExitCode() == 3) { // 3: warnings
		t.Fatalf("qpdf: %v %s", err, out)
	}
	os.Remove(path + ".~qpdf-orig")
}

// barrier holds every hash until it is closed, or the document given up.
func barrier() (chan struct{}, chan struct{}, hasher) {
	started, release := make(chan struct{}, 16), make(chan struct{})
	return started, release, func(ctx context.Context, f *os.File, size int64) (string, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return hashFile(ctx, f, size)
	}
}

// While a document's hash is slow, the tab open takes keys and saves its
// place. Then the documents come in order, one already open to its tab.
func TestSlowHashKeepsTabs(t *testing.T) {
	dir := writePapers(t, "a.pdf", "b.pdf", "c.pdf")
	started, release, hash := barrier()
	r := runTabs(t, dir, "a.pdf", hash)
	r.until("the first tab", r.tabs(1))
	for _, n := range []string{"b.pdf", "a.pdf", "none.pdf", "b.pdf", "c.pdf"} {
		r.paths <- filepath.Join(dir, n)
	}
	<-started
	r.works(0)
	r.key(0xff09)
	r.until("the tabs list", func() bool { return r.s.tabs[0].panel.kind == tabsPanel })
	r.key(0xff1b)
	close(release)
	r.until("three tabs", r.tabs(3))
	r.turn(true, func() {
		for i, n := range []string{"a.pdf", "b.pdf", "c.pdf"} {
			if got := filepath.Base(r.s.tabs[i].path); got != n {
				t.Errorf("tab %d is %s, want %s", i, got, n)
			}
		}
		if r.s.at != 2 {
			t.Errorf("tab %d is shown", r.s.at)
		}
	})
	r.close()
}

// The password box takes all keys while the tabs go on working, and the
// documents that come meanwhile wait. A slow hash after the right password
// holds up nothing either.
func TestPasswordBesideTabs(t *testing.T) {
	dir := writePapers(t, "a.pdf", "locked.pdf", "c.pdf")
	lock(t, filepath.Join(dir, "locked.pdf"))
	started, release, hash := barrier()
	r := runTabs(t, dir, "a.pdf", hash)
	r.until("the first tab", r.tabs(1))
	r.paths <- filepath.Join(dir, "locked.pdf")
	r.until("the box", r.asks)
	<-started
	r.paths <- filepath.Join(dir, "c.pdf")
	r.works(0)
	r.password("q") // not the tab's quit
	r.until("wrong password", func() bool { return r.s.asking.wrong && r.s.asking.typed == "" })
	if n := r.records(); n != 1 {
		t.Errorf("%d records before the password", n)
	}
	r.password("sesame")
	r.until("the hash is waited for", func() bool { return r.s.asking.answer != nil })
	r.works(0)
	close(release)
	r.until("three tabs", r.tabs(3))
	r.turn(true, func() {
		if a := r.s.tabs[1]; filepath.Base(a.path) != "locked.pdf" || len(a.l.sizes) != 1 {
			t.Errorf("tab 1 is %s, %d pages", a.path, len(a.l.sizes))
		}
	})
	// The same again asks again, then shows its tab.
	r.paths <- filepath.Join(dir, "locked.pdf")
	r.until("the box again", r.asks)
	r.password("sesame")
	r.until("its tab", func() bool { return r.tabs(3)() && r.s.at == 1 })
	r.close()
}

// Escape gives the document up, also while its password is tried. It leaves
// no record, and the next document opens.
func TestEscapePassword(t *testing.T) {
	dir := writePapers(t, "a.pdf", "locked.pdf", "c.pdf")
	lock(t, filepath.Join(dir, "locked.pdf"))
	started, release, hash := barrier()
	defer close(release)
	r := runTabs(t, dir, "a.pdf", hash)
	r.until("the first tab", r.tabs(1))
	for _, tried := range []bool{false, true} {
		r.paths <- filepath.Join(dir, "locked.pdf")
		r.until("the box", r.asks)
		<-started
		if tried {
			r.password("sesame")
			r.until("the password is tried", func() bool { return r.s.asking.answer != nil })
			r.key('q', 'q') // dropped
		}
		r.key(0xff1b)
		r.until("the tab again", r.tabs(1))
	}
	if n := r.records(); n > 1 {
		t.Errorf("%d records", n)
	}
	r.works(0)
	r.close()

	// Alone in the window, it closes it.
	r = runTabs(t, dir, "locked.pdf", hash)
	r.until("the box", r.asks)
	r.key(0xff1b)
	r.end()
}

// Closing the window ends whatever is still opening, with its worker and
// file, and saves the tabs' places.
func TestCloseWhileOpening(t *testing.T) {
	for _, c := range []struct {
		what, name string
		password   string
	}{
		{"hashing", "b.pdf", ""},
		{"asking", "locked.pdf", ""},
		{"trying", "locked.pdf", "sesame"},
	} {
		t.Run(c.what, func(t *testing.T) {
			dir := writePapers(t, "a.pdf", "b.pdf", "locked.pdf")
			lock(t, filepath.Join(dir, "locked.pdf"))
			started, _, hash := barrier()
			r := runTabs(t, dir, "a.pdf", hash)
			r.until("the first tab", r.tabs(1))
			var a *App
			r.turn(true, func() { a = r.s.tabs[0]; a.l.scroll += 7 })
			r.paths <- filepath.Join(dir, c.name)
			r.paths <- filepath.Join(dir, "b.pdf") // still queued, or waiting
			<-started
			if c.name == "locked.pdf" {
				r.until("the box", r.asks)
			}
			if c.password != "" {
				r.password(c.password)
				r.until("the password is tried", func() bool { return r.s.asking.answer != nil })
			}
			r.close()
			if n := r.records(); n != 1 {
				t.Errorf("%d records, want the first tab's", n)
			}
			if rec, err := a.store.load(); err != nil || rec.Place != a.l.place(a.zoom) {
				t.Errorf("place on disk %+v: %v", rec.Place, err)
			}
		})
	}

	// The first document, while its password is asked.
	dir := writePapers(t, "locked.pdf")
	lock(t, filepath.Join(dir, "locked.pdf"))
	r := runTabs(t, dir, "locked.pdf", hashFile)
	r.until("the box", r.asks)
	r.close()
	if n := r.records(); n != 0 {
		t.Errorf("%d records of a paper never unlocked", n)
	}
}

// A file written to in place while it opens is refused before it takes any
// record, the old version's too. One replaced by a rename is whole: it opens
// as the version it was.
func TestChangedWhileOpening(t *testing.T) {
	for _, c := range []struct {
		what   string
		change func(path string) error
		opens  bool
	}{
		{"truncated", func(p string) error { return os.Truncate(p, 100) }, false},
		{"grown", func(p string) error {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(p, append(b, '\n'), 0o600)
		}, false},
		{"same size", func(p string) error {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			b[len(b)-1] = ' '
			if err = os.WriteFile(p, b, 0o600); err != nil {
				return err
			}
			later := time.Now().Add(time.Minute) // past the clock's step
			return os.Chtimes(p, later, later)
		}, false},
		{"renamed over", func(p string) error { return os.Rename(filepath.Join(filepath.Dir(p), "new.pdf"), p) }, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			dir := writePapers(t, "a.pdf", "b.pdf", "new.pdf")
			path := filepath.Join(dir, "b.pdf")
			// The version before was read, with a highlight.
			old, err := os.Open(filepath.Join(dir, "new.pdf"))
			if err != nil {
				t.Fatal(err)
			}
			store, _, err := openStore(old, path)
			old.Close()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = store.Save(Place{}, func(r *Record) { r.Highlights = []Mark{{ID: "x", Text: "x"}} }); err != nil {
				t.Fatal(err)
			}
			started, release, hash := barrier()
			r := runTabs(t, dir, "a.pdf", hash)
			r.until("the first tab", r.tabs(1))
			before := r.records()
			r.paths <- path
			<-started
			// The worker may have read it already; the hash has not.
			if err := c.change(path); err != nil {
				t.Fatal(err)
			}
			close(release)
			if c.opens {
				r.until("two tabs", r.tabs(2))
				r.turn(true, func() {
					if a := r.s.tabs[1]; a.l.sizes[0].W != 501 || len(a.record.Highlights) != 1 || !a.record.Highlights[0].Moved {
						t.Errorf("%v wide, record %+v", a.l.sizes[0].W, a.record)
					}
				})
			} else {
				r.until("the error", func() bool { return r.s.tabs[0].msg != "" })
				if n := r.records(); n != before {
					t.Errorf("%d records, %d before", n, before)
				}
			}
			r.close()
		})
	}

	// While its password is asked, with the hash long done.
	dir := writePapers(t, "a.pdf", "locked.pdf")
	path := filepath.Join(dir, "locked.pdf")
	lock(t, path)
	r := runTabs(t, dir, "a.pdf", hashFile)
	r.until("the first tab", r.tabs(1))
	r.paths <- path
	r.until("the box", r.asks)
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	r.password("sesame")
	r.until("the error", func() bool {
		return r.s.asking == nil && r.s.tabs[0].msg == "Not opened: locked.pdf: "+errChanged.Error()
	})
	if n := r.records(); n != 0 { // the first tab saved nothing yet
		t.Errorf("%d records", n)
	}
	r.close()
}

// A hash of fewer bytes than the file had is no hash of either version.
func TestHashCutShort(t *testing.T) {
	path := filepath.Join(writePapers(t, "a.pdf"), "a.pdf")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := hashFile(context.Background(), f, 1<<20); err != errChanged {
		t.Errorf("cut short: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := hashFile(ctx, f, 10); err != context.Canceled {
		t.Errorf("given up: %v", err)
	}
}

// Documents that fail are named together, also when others open between and
// after them. A key that clears the message starts the names anew.
func TestFailuresAreNamed(t *testing.T) {
	dir := writePapers(t, "a.pdf", "b.pdf", "c.pdf")
	if err := os.WriteFile(filepath.Join(dir, "bad.pdf"), []byte("no pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runTabs(t, dir, "a.pdf", hashFile)
	r.until("the first tab", r.tabs(1))
	says := func(want string) func() bool {
		return func() bool { return r.s.tabs[r.s.at].msg == want }
	}
	for _, n := range []string{"none.pdf", "b.pdf", "bad.pdf", "c.pdf"} {
		r.paths <- filepath.Join(dir, n)
	}
	r.until("three tabs", r.tabs(3))
	r.until("both names", says("Not opened: none.pdf, bad.pdf"))
	r.turn(true, func() {
		for _, a := range r.s.tabs[:2] {
			if a.msg != "" {
				t.Errorf("%s still says %q", a.path, a.msg)
			}
		}
	})
	r.key(0xff1b)
	r.paths <- filepath.Join(dir, "none.pdf")
	r.until("one name", says("Not opened: none.pdf: no such file or directory"))
	r.paths <- filepath.Join(dir, "a.pdf") // open already
	r.until("its tab, with the message", func() bool {
		return r.s.at == 0 && says("Not opened: none.pdf: no such file or directory")()
	})
	r.close()
}

// Without a tab, a failure waits for the next document's.
func TestFailureWithoutTab(t *testing.T) {
	s := &session{}
	s.fail("/x/first.pdf", errChanged)
	s.fail("/x/none.pdf", &os.PathError{Op: "open", Path: "/x/none.pdf", Err: os.ErrNotExist})
	if !s.failShown() || s.failMsg != "Not opened: first.pdf, none.pdf" {
		t.Errorf("message %q", s.failMsg)
	}
	if !errors.Is(s.err, errChanged) || !errors.Is(s.err, os.ErrNotExist) {
		t.Errorf("Run gets %v", s.err)
	}
}

// A window that closes takes no more paths, from before its tabs close.
func TestCloseRefusesPaths(t *testing.T) {
	r := runTabs(t, writePapers(t, "a.pdf"), "a.pdf", hashFile)
	r.until("the first tab", r.tabs(1))
	tabs := -1
	r.turn(true, func() { r.s.refuse = func() { tabs = len(r.s.tabs) } })
	r.close()
	if tabs != 1 {
		t.Errorf("refused with %d tabs open", tabs)
	}
}
