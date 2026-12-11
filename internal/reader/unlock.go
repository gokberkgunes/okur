package reader

import (
	"errors"
	"strings"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
	"okur/internal/pdf"
)

// Unlock asks for a locked document's password in a black box until the
// worker opens the document. It returns the password, or ok false when the
// window closes or Escape is pressed.
func Unlock(win *display.Window, c *pdf.Client, cfg config.Config, f *font.Font) (password string, ok bool, err error) {
	var p prompt
	dirty := true
	for {
		events, open, err := win.Poll()
		if err != nil || !open {
			return "", false, err
		}
		for _, e := range events {
			dirty = true
			if e.Kind != display.Key {
				continue
			}
			if pasteKey(e) {
				p.typed, p.at = paste(p.typed, p.at, win.Paste(), 256)
				p.wrong = false
				continue
			}
			switch p.key(e) {
			case quit:
				return "", false, nil
			case typing:
				continue
			}
			switch err := c.Unlock(p.typed); {
			case err == nil:
				return p.typed, true, nil
			case errors.Is(err, pdf.ErrPassword):
				p.wrong, p.typed, p.at = true, "", 0
			default:
				return "", false, err
			}
		}
		if dirty {
			if pixels, w, h, dpi := win.Pixels(); pixels != nil {
				p.paint(canvas{pixels, w, h}, dpi, cfg, f)
				win.Present()
				dirty = false
			}
		}
	}
}

type prompt struct {
	typed string
	at    int // the cursor
	wrong bool
}

const (
	typing = iota
	submit // Return
	quit   // Escape
)

// key types into the prompt.
func (p *prompt) key(e display.Event) int {
	switch e.Key {
	case 0xff1b:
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
