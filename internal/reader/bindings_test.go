package reader

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/pdf"
)

func TestDefaultReadingBindings(t *testing.T) {
	a := App{zoom: 1}
	a.useConfig(config.Default())
	a.l.sizes = []pdf.Size{{W: 1000, H: 1000}, {W: 1000, H: 700}, {W: 1000, H: 900}, {W: 1000, H: 700}}
	a.l.rebuild(500, 400, 1, 1, 0)
	key := func(k, mods int) { a.key(typed(k, mods)) }
	key(' ', 0)
	if a.l.scroll != 200 {
		t.Fatal("Space should move half a screen", a.l.scroll)
	}
	key(' ', 2)
	if a.l.scroll != 0 {
		t.Fatal("Shift+Space should reverse Space")
	}
	key('d', 0)
	if a.l.scroll != 360 {
		t.Fatal("screen overlap", a.l.scroll)
	}
	key('3', 0)
	key('g', 0)
	if a.l.scroll != 360 {
		t.Fatal("first g consumed the jump")
	}
	key('g', 0)
	if a.l.scroll != a.l.tops[2] {
		t.Fatal("3gg did not reach page 3")
	}
	key('o', 1)
	if a.l.scroll != 360 {
		t.Fatal("lost jump origin")
	}
	key(0xff08, 2)
	if a.l.scroll != a.l.tops[2] {
		t.Fatal("forward history")
	}
	key(0xff52, 0)
	if a.l.scroll != a.l.tops[1] {
		t.Fatal("up should turn to previous page")
	}
	key('q', 1)
	key('q', 4)
	if a.quit {
		t.Fatal("unbound modifier quit the reader")
	}
	key('R', 2)
	if a.rotation != 1 {
		t.Fatal("R should rotate")
	}
	key('s', 0)
	if a.zoom != 0 {
		t.Fatal("s should fit width")
	}
	key('?', 2)
	key('q', 0)
	key(0xff0d, 0)
	if a.quit || a.found.query != "q" || a.found.dir != -1 || !a.found.waiting {
		t.Fatal("backward search prompt")
	}
}

func TestSelectedHighlightDeleteSequence(t *testing.T) {
	a := App{ready: true, selectedID: "one"}
	a.useConfig(config.Default())
	a.l.sizes = []pdf.Size{{W: 600, H: 1000}}
	a.l.rebuild(500, 400, 1, 1, 0)
	a.store = Store{file: t.TempDir() + "/state.json"}
	_, err := a.store.Save(Place{}, func(r *Record) { r.Highlights = []Mark{{ID: "one"}, {ID: "two"}} })
	if err != nil {
		t.Fatal(err)
	}
	a.key(display.Event{Key: 'd'})
	if a.prefix != "d" || a.l.scroll != 0 {
		t.Fatal("d should wait when a highlight is selected")
	}
	a.key(display.Event{Key: 'h'})
	if len(a.record.Highlights) != 1 || a.record.Highlights[0].ID != "two" {
		t.Fatal("dh should delete only the selected highlight")
	}
}

// Every action the config can bind does something; an unknown one panics.
func TestEveryActionIsHandled(t *testing.T) {
	for _, action := range config.Actions {
		if action == "toggle_fullscreen" {
			continue // needs a window
		}
		c := config.Default()
		c.Keys = map[string][]string{action: {"x"}}
		// m saves at once: the record goes to a temporary directory.
		store := Store{file: filepath.Join(t.TempDir(), "record.json")}
		a := newApp([]pdf.Size{{W: 600, H: 800}, {W: 600, H: 800}}, store, Record{}, c)
		a.ready = true
		a.l.rebuild(500, 400, 1, 1, 0)
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: %v", action, r)
				}
			}()
			a.key(display.Event{Key: 'x'})
		}()
	}
}

func TestConfigSettings(t *testing.T) {
	c := config.Default()
	c.ScrollStep, c.ZoomStep, c.StatusBar = 50, 50, false
	a := newApp([]pdf.Size{{W: 600, H: 2000}}, Store{}, Record{}, c)
	a.l.rebuild(500, 400, 1, 1, 0)
	a.key(display.Event{Key: 'j'})
	if a.l.scroll != 50 {
		t.Fatal("scroll_step", a.l.scroll)
	}
	a.key(display.Event{Key: '+'})
	if a.zoom != 1.5 {
		t.Fatal("zoom_step", a.zoom)
	}
	if !a.hideStatus {
		t.Fatal("statusbar = false shows the status line")
	}
}

// An edit counts at the next key. A bad one keeps the last good config.
func TestConfigReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "okur.conf")
	a := newApp([]pdf.Size{{W: 600, H: 2000}}, Store{}, Record{}, config.Default())
	a.ready = true
	a.cfgPath = path
	a.l.rebuild(500, 400, 1, 1, 0)
	edit := func(s string, age time.Duration) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(age) // a new time even within the clock's step
		os.Chtimes(path, when, when)
	}
	edit("[keys]\nscroll_down = o\n", -time.Hour)
	a.handle(display.Event{Kind: display.Key, Key: 'o'})
	if a.l.scroll == 0 {
		t.Fatal("the edited key did not scroll")
	}
	edit("[keys]\nscroll_down = Ctl+o\n", 0)
	a.handle(display.Event{Kind: display.Key, Key: 'o'})
	if a.msg != "bad config line 2: Ctl+o" || a.keys.actions["o"] != "scroll_down" {
		t.Fatalf("bad edit: message %q, o does %q", a.msg, a.keys.actions["o"])
	}
}

// typed is the event for a key as the window sends it: a printable key
// carries its character.
func typed(k, mods int) display.Event {
	e := display.Event{Kind: display.Key, Key: k, Mods: mods}
	if k >= ' ' && k < 0x7f && mods&1 == 0 {
		e.Text = rune(k)
	}
	return e
}
