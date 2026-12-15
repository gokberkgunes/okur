package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "okur.conf")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// doc/okur.conf, which make install writes, must match the defaults.
func TestDocConfig(t *testing.T) {
	c, err := Load("../../doc/okur.conf")
	if err != nil || !reflect.DeepEqual(c, Default()) {
		t.Fatalf("doc/okur.conf = %+v, %v\ndefault = %+v", c, err, Default())
	}
	for _, a := range Actions {
		if Default().Keys[a] == nil {
			t.Errorf("no default keys for %s", a)
		}
	}
	if len(Default().Keys) != len(Actions) {
		t.Error("a default binds an action not in Actions")
	}
}

func TestMissingIsDefault(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope"))
	if err != nil || !reflect.DeepEqual(c, Default()) {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestLoad(t *testing.T) {
	c, err := Load(write(t, "# hi\nstatusbar = false\nscroll_step=64\nzoom_step = '10'\nworkers = 4\ndark_mode = true\n"+
		"highlight_colors = #ffffff #00FF00\ndark_text = '#a0b0c0'\n\n[keys]\n"+
		"# mine\nzoom_in = = + Ctrl+Up\nquit = \"x\"\nrotate =\nscroll_down = j o\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.StatusBar, want.ScrollStep, want.ZoomStep, want.Workers = false, 64, 10, 4
	want.DarkMode, want.Highlights, want.DarkInk = true, []uint32{0xffffff, 0x00ff00}, 0xa0b0c0
	want.Keys["zoom_in"] = []string{"=", "+", "Ctrl+Up"}
	want.Keys["quit"] = []string{"x"}
	want.Keys["rotate"] = []string{}
	want.Keys["scroll_down"] = []string{"j", "o"}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}
}

func TestBad(t *testing.T) {
	for in, want := range map[string]string{
		"statusbar = yes":                   "bad config line 1: statusbar",
		"\nnope = 1":                        "bad config line 2: nope",
		"just words":                        "bad config line 1: just words",
		"[found]":                           "bad config line 1: [found]",
		"workers = 5":                       "bad config line 1: workers",
		"zoom_step = 0":                     "bad config line 1: zoom_step",
		"scroll_step = far":                 "bad config line 1: scroll_step",
		"workers = \"2":                     "bad config line 1: workers",
		"dark_mode = 1":                     "bad config line 1: dark_mode",
		"highlight_colors =":                "bad config line 1: highlight_colors",
		"highlight_colors = #ffe555 yellow": "bad config line 1: highlight_colors",
		"background = #fff":                 "bad config line 1: background",
		"statusbar_text = 0xffffff":         "bad config line 1: statusbar_text",
		"dark_background = #12345g":         "bad config line 1: dark_background",
		"[keys]\nfly = x":                   "bad config line 2: fly",
		"[keys]\nquit = Ctl+q":              "bad config line 2: Ctl+q",
		"[keys]\nquit = Shift+q":            "bad config line 2: Shift+q",
		"[keys]\nquit = a,b,c":              "bad config line 2: a,b,c",
		"[keys]\nscroll_down = 1":           "bad config line 2: 1",
		"[keys]\nquit = 5,q":                "bad config line 2: 5,q",
		"[keys]\nquit = x\nquit = y":        "bad config line 3: quit",
		"[keys]\nstatusbar = B":             "bad config line 2: statusbar",
		// j still scrolls down: a key may do one thing.
		"[keys]\nquit = j":             "bad config line 2: j",
		"[keys]\nrotate = x\nquit = x": "bad config line 3: x",
		// g alone would always wait for g,g.
		"[keys]\nrotate = g": "bad config line 2: g",
		"[keys]\nquit = s,s": "bad config line 2: s,s",
		"[keys]\nquit = h,h": "bad config line 2: h,h",
	} {
		_, err := Load(write(t, in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %s", in, err, want)
		}
	}
}

// d scrolls a screen, and waits for h only while a highlight is selected.
func TestHighlightSequenceSharesItsKey(t *testing.T) {
	if _, err := Load(write(t, "[keys]\ndelete_highlight = d,x\n")); err != nil {
		t.Fatal(err)
	}
}

// [keys:tabs] binds the tabs list's keys apart from [keys]: J may turn pages
// there and move here. A key twice in it, an unknown action or a sequence
// is an error on its line.
func TestTabKeys(t *testing.T) {
	c, err := Load(write(t, "[keys]\nnext_page = J\n[keys:tabs]\ndown = J Ctrl+n\nclose =\n"))
	if err != nil {
		t.Fatal(err)
	}
	if fmt := strings.Join(c.TabKeys["down"], " "); fmt != "J Ctrl+n" || len(c.TabKeys["close"]) != 0 || c.TabKeys["up"] == nil || c.Keys["next_page"][0] != "J" {
		t.Fatalf("got %+v %+v", c.TabKeys, c.Keys["next_page"])
	}
	for text, want := range map[string]string{
		"[keys:tabs]\ndown = J\nup = J\n":      "bad config line 3: J",
		"[keys:tabs]\nscroll_down = j\n":       "bad config line 2: scroll_down",
		"[keys:tabs]\ndown = g,g\n":            "bad config line 2: g,g",
		"[keys:tabs]\ndown = J\n[keys:menu]\n": "bad config line 3: [keys:menu]",
	} {
		if _, err := Load(write(t, text)); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %s", text, err, want)
		}
	}
}
