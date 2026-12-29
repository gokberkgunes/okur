package reader

import (
	"io"
	"os"
	"time"

	"okur/internal/display"
)

// pasteWait is how long a paste waits for the program that copied the text,
// pasteLimit the most bytes it takes.
const (
	pasteWait  = time.Second / 2
	pasteLimit = 64 << 10
)

// pasting is the paste under way, one at most: the clipboard's text comes
// from another program, which may be slow or never answer. Keys typed
// meanwhile are held and follow the text, so it goes in where the cursor
// was, and Return submits it too. All else goes on.
type pasting struct {
	into *string // the line it goes to: see typing
	from *os.File
	text chan string
	held []display.Event
}

// typing is the line keys are typed into, or nil. Its address tells the tab
// and the field, or the password box.
func (s *session) typing() *string {
	switch {
	case s.asking != nil && s.asking.answer != nil:
		return nil
	case s.asking != nil:
		return &s.asking.typed
	case len(s.tabs) == 0:
		return nil
	}
	return s.tabs[s.at].typing()
}

func (a *App) typing() *string {
	switch {
	case a.panel.kind == tabsPanel:
		return &a.panel.query
	case a.editingNote:
		return &a.note
	case a.editing:
		return &a.query
	}
	return nil
}

// put pastes text into the line typed.
func (s *session) put(text string) {
	if q := s.asking; q != nil {
		q.typed, q.at = paste(q.typed, q.at, text, 256)
		q.wrong, q.dirty = false, true
		return
	}
	a := s.tabs[s.at]
	a.dirty = true
	if p := &a.panel; p.kind == tabsPanel {
		p.query, _ = paste(p.query, len([]rune(p.query)), text, 256)
		p.at = 0
	} else if line := a.typing(); line != nil {
		*line, a.at = paste(*line, a.at, text, 1024)
	}
}

// paste asks for the clipboard's text. okur's own goes in at once.
func (s *session) paste() {
	into := s.typing()
	if s.clip == nil || into == nil {
		return
	}
	text, from := s.clip()
	if from == nil {
		s.put(text)
		return
	}
	p := &pasting{into: into, from: from, text: make(chan string, 1)}
	s.pasting = p
	s.background(func() {
		p.text <- readPaste(from)
		s.wake()
	})
}

// readPaste reads the text to paste and closes the pipe. What came in time
// counts. Closing from ends it at once.
func readPaste(from *os.File) string {
	defer from.Close()
	from.SetReadDeadline(time.Now().Add(pasteWait))
	b, _ := io.ReadAll(io.LimitReader(from, pasteLimit))
	return string(b)
}

// endPaste gives up the paste under way, with the keys held for it.
func (s *session) endPaste() {
	if s.pasting != nil {
		s.pasting.from.Close()
		s.pasting = nil
	}
}

// pasted puts in the text that came, then types the keys held. One of them
// may paste again: event then holds the rest.
func (s *session) pasted() {
	p := s.pasting
	if p == nil {
		return
	}
	if p.into != s.typing() {
		s.endPaste()
		return
	}
	select {
	case text := <-p.text:
		s.pasting = nil
		s.put(text)
		for _, e := range p.held {
			s.event(e)
		}
	default:
	}
}

// event gives an event to the password box or the tabs, or holds it for the
// paste under way. Escape gives the paste up, and so does anything that ends
// the typing it was for: another tab shown, a click that closes the note.
func (s *session) event(e display.Event) {
	if p := s.pasting; p != nil {
		switch {
		case p.into != s.typing(), e.Kind == display.Key && e.Key == escape:
			s.endPaste()
		case e.Kind == display.Key:
			p.held = append(p.held, e)
			return
		}
	}
	switch {
	case s.asking != nil:
		s.askKey(e)
	case len(s.tabs) > 0 && !s.done:
		s.handle(e)
	}
}
