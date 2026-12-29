package reader

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"okur/internal/config"
	"okur/internal/display"
)

// owner is the program that copied the text: the test writes for it.
type owner struct {
	t     *testing.T
	pipes []*os.File // one for each paste asked
}

func (o *owner) clip() (string, *os.File) {
	r, w, err := os.Pipe()
	if err != nil {
		o.t.Fatal(err)
	}
	o.t.Cleanup(func() { w.Close() })
	o.pipes = append(o.pipes, w)
	return "", r
}

// answer writes the text for paste i and ends it.
func (o *owner) answer(i int, text string) {
	o.pipes[i].WriteString(text)
	o.pipes[i].Close()
}

// ended checks nobody holds the reading end of paste i.
func (o *owner) ended(i int) {
	o.t.Helper()
	if _, err := o.pipes[i].WriteString("late"); !errors.Is(err, syscall.EPIPE) {
		o.t.Errorf("paste %d is still read: %v", i, err)
	}
}

// pasteTabs is a session of two tabs whose clipboard is another program's.
func pasteTabs(t *testing.T) (*session, *owner) {
	s, o := newTabs(t, config.Default(), "a.pdf", "b.pdf"), &owner{t: t}
	s.wake, s.clip = func() {}, o.clip
	return s, o
}

func types(s *session, keys ...rune) {
	for _, k := range keys {
		e := typed(int(k), 0)
		if k == 'V' {
			e = typed('v', 1)
		}
		e.Y = 100
		s.event(e)
	}
}

// takePaste takes the paste once its read has ended.
func takePaste(s *session) {
	s.work.Wait()
	s.pasted()
}

// The keys typed after Ctrl+v follow the text, however late it comes, and
// one of them may paste again.
func TestPasteHoldsKeys(t *testing.T) {
	s, o := pasteTabs(t)
	a := s.tabs[0]
	types(s, '/', 'a', 'b', keyLeft, 'V', 'x', 'V', 'y', 0xff0d)
	s.pasted()
	if a.query != "ab" || !a.editing || len(o.pipes) != 1 {
		t.Fatalf("while waiting: %q, %d pastes", a.query, len(o.pipes))
	}
	a.dirty = false
	o.answer(0, "one\ntwo")
	takePaste(s)
	if a.query != "aone twoxb" || !a.editing || !a.dirty || len(o.pipes) != 2 {
		t.Fatalf("after the first: %q, %d pastes", a.query, len(o.pipes))
	}
	o.answer(1, "3")
	takePaste(s)
	if a.query != "aone twox3yb" || a.editing || s.pasting != nil {
		t.Fatalf("after both: %q, editing %v", a.query, a.editing)
	}
}

// okur's own text goes in at once.
func TestPasteOwn(t *testing.T) {
	s, _ := pasteTabs(t)
	s.clip = func() (string, *os.File) { return "own", nil }
	types(s, '/', 'V', 'x')
	if a := s.tabs[0]; a.query != "ownx" || s.pasting != nil {
		t.Fatalf("%q", a.query)
	}
}

// An owner that never answers costs half a second, not the window: what came
// until then is kept, and so are the keys.
func TestPasteNeverEnds(t *testing.T) {
	s, o := pasteTabs(t)
	types(s, '/', 'V', 'x')
	o.pipes[0].WriteString("part")
	start := time.Now()
	takePaste(s)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("waited %v", d)
	}
	if a := s.tabs[0]; a.query != "partx" {
		t.Fatalf("%q", a.query)
	}
	o.ended(0)
}

// No more than 64 KiB is read, and no more goes in than the line takes.
func TestPasteOversized(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	wrote := make(chan error, 1)
	go func() {
		_, err := w.WriteString(strings.Repeat("x", 1<<20))
		wrote <- err
	}()
	if n := len(readPaste(r)); n != pasteLimit {
		t.Errorf("read %d bytes", n)
	}
	if err := <-wrote; !errors.Is(err, syscall.EPIPE) {
		t.Error("the writer was not stopped: ", err)
	}
	s, o := pasteTabs(t)
	types(s, '/', 'V')
	o.answer(0, strings.Repeat("x", 5000))
	takePaste(s)
	if n := len(s.tabs[0].query); n != 1024 {
		t.Errorf("the query has %d letters", n)
	}
}

// A paste ends with the typing it was for, and its text and the keys held
// go nowhere else.
func TestPasteGivenUp(t *testing.T) {
	click := func(s *session, x, y float64) {
		s.event(display.Event{Kind: display.Press, Key: display.LeftButton, X: x, Y: y})
		s.event(display.Event{Kind: display.Release, Key: display.LeftButton, X: x, Y: y})
	}
	search := func(s *session) { types(s, '/') }
	for _, c := range []struct {
		name      string
		open, end func(s *session)
	}{
		{"escape", search, func(s *session) { types(s, escape, '/') }},
		{"another tab", search, func(s *session) {
			s.tabs[1].editing = true
			x, y := nameAt(s, 1)
			click(s, x, y)
		}},
		{"the tab closed", search, func(s *session) {
			s.tabs[1].editing = true
			s.closeTab(0)
		}},
		{"a click off the note", func(s *session) {
			s.tabs[0].editingNote = true
		}, func(s *session) { click(s, 100, 100) }},
		{"the tabs list left", func(s *session) { types(s, 0xff09) }, func(s *session) { types(s, escape) }},
		{"the window closed", search, func(s *session) { s.closeAll() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, o := pasteTabs(t)
			tabs := []*App{s.tabs[0], s.tabs[1]}
			c.open(s)
			types(s, 'V', 'q')
			if s.pasting == nil {
				t.Fatal("no paste")
			}
			c.end(s)
			s.pasted()
			if s.pasting != nil {
				t.Fatal("the paste still waits")
			}
			o.ended(0)
			takePaste(s)
			for i, a := range tabs {
				if a.query+a.note+a.panel.query != "" || a.quit {
					t.Errorf("tab %d: query %q, note %q, list %q, quit %v", i, a.query, a.note, a.panel.query, a.quit)
				}
			}
			if s.typing() != nil {
				types(s, 'z')
				if *s.typing() != "z" {
					t.Errorf("then typed %q", *s.typing())
				}
			}
		})
	}
}

// The password box pastes too. The loop goes on meanwhile, and Escape there
// leaves nothing to the search typed in the tab behind it.
func TestPastePassword(t *testing.T) {
	dir := writePapers(t, "a.pdf", "locked.pdf")
	lock(t, filepath.Join(dir, "locked.pdf"))
	r, o := runTabs(t, dir, "a.pdf", hashFile), &owner{t: t}
	r.until("the first tab", r.tabs(1))
	r.turn(true, func() { r.s.clip = o.clip })
	r.key('/')
	paste := typed('v', 1)
	for i := range 2 {
		r.paths <- filepath.Join(dir, "locked.pdf")
		r.until("the box", r.asks)
		r.turn(true, nil, paste, typed(0xff0d, 0))
		r.until("the paste", func() bool { return r.s.pasting != nil })
		if i == 0 {
			r.works(0)
			r.key(escape)
			r.until("the tab", r.tabs(1))
			o.ended(0)
			r.turn(true, func() {
				if a := r.s.tabs[0]; a.query != "" || !a.editing || r.s.pasting != nil {
					t.Errorf("the search has %q", a.query)
				}
			})
		}
	}
	o.answer(1, "sesame")
	r.until("the document unlocked", r.tabs(2))
	r.close()
}
