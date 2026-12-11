package reader

import (
	"okur/internal/display"
	"testing"
)

func TestEdit(t *testing.T) {
	ctrl := func(k int) display.Event { return display.Event{Kind: display.Key, Key: k, Mods: 1} }
	key := func(k int) display.Event { return display.Event{Kind: display.Key, Key: k} }
	text := func(r rune) display.Event { return display.Event{Kind: display.Key, Key: int(r), Text: r} }
	s, at := "", 0
	for _, r := range "deep  learning nets" {
		s, at = edit(s, at, text(r), 1024)
	}
	for _, c := range []struct {
		e    display.Event
		s    string
		at   int
		show string
	}{
		{ctrl('w'), "deep  learning ", 15, "deep  learning _"},
		{ctrl('w'), "deep  ", 6, "deep  _"},
		{ctrl(keyLeft), "deep  ", 0, "|deep  "},
		{ctrl(keyRight), "deep  ", 4, "deep|  "},
		{text('ö'), "deepö  ", 5, "deepö|  "},
		{key(keyBackSpace), "deep  ", 4, "deep|  "},
		{ctrl('k'), "deep", 4, "deep_"},
		{ctrl('a'), "deep", 0, "|deep"},
		{ctrl('d'), "eep", 0, "|eep"},
		{ctrl('f'), "eep", 1, "e|ep"},
		{key(keyDelete), "ep", 1, "e|p"},
		{ctrl('e'), "ep", 2, "ep_"},
		{key(keyLeft), "ep", 1, "e|p"},
		{ctrl('u'), "p", 0, "|p"},
		{ctrl('h'), "p", 0, "|p"},
		{key(keyEnd), "p", 1, "p_"},
		{ctrl('x'), "p", 1, "p_"}, // not an editing key: nothing typed
	} {
		s, at = edit(s, at, c.e, 1024)
		if s != c.s || at != c.at || withCursor(s, at) != c.show {
			t.Fatalf("after %+v: %q at %d, shown %q; want %q at %d", c.e, s, at, withCursor(s, at), c.s, c.at)
		}
	}
	if s, _ := edit("ab", 2, text('c'), 2); s != "ab" {
		t.Fatalf("typed past the limit: %q", s)
	}
	// In the search line, through the window's keys: Ctrl+u there is not
	// screen up.
	a := markApp(t)
	a.press("/old words")
	a.handle(typed('w', 1))
	a.press("new")
	a.handle(typed(keyHome, 0))
	a.handle(typed('k', 1))
	if !a.editing || a.query != "" {
		t.Fatalf("search line %q", a.query)
	}
	a.press("x y")
	a.handle(typed('u', 1))
	if a.query != "" || !a.editing {
		t.Fatalf("Ctrl+u left %q", a.query)
	}
}

func TestPaste(t *testing.T) {
	s, at := paste("ab", 1, "x\ny\tz\x00\xff", 1024)
	if s != "ax y zb" || at != 6 {
		t.Fatalf("%q at %d", s, at)
	}
	if s, at := paste("ab", 2, "cdef", 4); s != "abcd" || at != 4 {
		t.Fatalf("past the limit: %q at %d", s, at)
	}
	for _, e := range []display.Event{{Key: 'v', Mods: 1}, {Key: 0xff63, Mods: 2}} {
		if !pasteKey(e) {
			t.Fatalf("%+v does not paste", e)
		}
	}
	if pasteKey(display.Event{Key: 'v', Text: 'v'}) {
		t.Fatal("v pastes")
	}
}
