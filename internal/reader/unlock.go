package reader

import (
	"errors"
	"strings"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
	"okur/internal/pdf"
)

// asking is a locked document whose password the window asks for. It takes
// all input; the tabs go on working behind it.
type asking struct {
	prompt
	d      *Doc
	answer chan error // to the password tried, nil when none is
	dirty  bool
}

// ask shows the black box for d's password, in place of the tab shown.
func (s *session) ask(d *Doc) {
	s.asking = &asking{d: d, dirty: true}
	s.moved() // the release of a name held goes to the box
}

// askKey gives an event to the box. While a password is tried only Escape
// counts.
func (s *session) askKey(e display.Event) {
	q := s.asking
	q.dirty = true
	if e.Kind != display.Key || q.answer != nil && e.Key != escape {
		return
	}
	if pasteKey(e) {
		if s.win != nil {
			q.typed, q.at = paste(q.typed, q.at, s.win.Paste(), 256)
			q.wrong = false
		}
		return
	}
	switch q.key(e) {
	case quit:
		s.drop()
	case submit:
		// The worker reads the whole page list for its answer, and the
		// record needs the hash: neither may hold up the loop.
		answer, password := make(chan error, 1), q.typed
		q.answer = answer
		s.background(func() {
			answer <- q.d.unlock(password)
			s.wake()
		})
	}
}

// answered takes the answer to the password tried, if it is there: the
// document opens in a tab, the box asks again, or it goes with an error.
func (s *session) answered() {
	q := s.asking
	if q == nil {
		return
	}
	select {
	case err := <-q.answer:
		q.answer = nil
		switch {
		case err == nil:
			s.asking = nil
			s.add(q.d)
		case errors.Is(err, pdf.ErrPassword):
			q.wrong, q.typed, q.at, q.dirty = true, "", 0, true
		default:
			s.drop()
			s.fail(err)
		}
	default:
	}
}

// drop gives up the document asked about and shows the tab again. The rest
// happens in the background: a read under way may take long to end.
func (s *session) drop() {
	q := s.asking
	s.asking = nil
	q.d.cancel()
	s.background(func() {
		if q.answer != nil {
			<-q.answer // its goroutine uses the worker until then
		}
		q.d.Close()
	})
	if len(s.tabs) > 0 {
		s.tabs[s.at].dirty = true
	}
}

type prompt struct {
	typed string
	at    int // the cursor
	wrong bool
}

const escape = 0xff1b

const (
	typing = iota
	submit // Return
	quit   // Escape
)

// key types into the prompt.
func (p *prompt) key(e display.Event) int {
	switch e.Key {
	case escape:
		return quit
	case 0xff0d:
		return submit
	default:
		if e.Mods&^3 == 0 {
			typed := p.typed
			p.typed, p.at = edit(p.typed, p.at, e, 256)
			p.wrong = p.wrong && p.typed == typed
		}
	}
	return typing
}

// paint draws the black box in the middle of the window: the dots typed, and
// whether the last password was wrong.
func (p *prompt) paint(c canvas, dpi float64, cfg config.Config, f *font.Font) {
	f.Scale(max(1, dpi))
	u := measures(f)
	c.rect(0, 0, c.w, c.h, 0xff000000|cfg.Background)
	// A dot for each letter, at most 32, and the cursor among them.
	n := len([]rune(p.typed))
	shown := min(n, 32)
	lines := []string{"Password", withCursor(strings.Repeat("•", shown), max(0, p.at-(n-shown)))}
	if p.wrong {
		lines = append(lines, "Wrong password. Esc quits.")
	}
	pad := 2 * u.pad
	w := f.Width(strings.Repeat("•", 32) + "_")
	for _, line := range lines {
		w = max(w, f.Width(line))
	}
	w, h := w+2*pad, len(lines)*u.step-(u.step-u.line)+2*pad
	x, y := max(0, (c.w-w)/2), max(0, (c.h-h)/2)
	c.rect(x, y, w, h, 0xff000000)
	for i, line := range lines {
		c.text(u, line, x+pad, y+pad+i*u.step, 0xff000000|cfg.Text)
	}
}
