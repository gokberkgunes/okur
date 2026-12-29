package config

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// text is c as a config file, every setting and key in it.
func text(c Config) string {
	var b strings.Builder
	set := func(k string, v any) { fmt.Fprintf(&b, "%s = %v\n", k, v) }
	color := func(v uint32) string { return fmt.Sprintf("#%06x", v) }
	set("statusbar", c.StatusBar)
	set("statusbar_position", map[bool]string{true: "top", false: "bottom"}[c.StatusTop])
	set("tabbar", c.TabBar)
	set("scroll_step", c.ScrollStep)
	set("zoom_step", c.ZoomStep)
	set("workers", c.Workers)
	set("font", "'"+c.Font+"'")
	set("dark_mode", c.DarkMode)
	set("tabs", c.Tabs)
	var highlights []string
	for _, v := range c.Highlights {
		highlights = append(highlights, color(v))
	}
	set("highlight_colors", strings.Join(highlights, " "))
	set("selection_color", color(c.Selection))
	set("search_color", color(c.Search))
	set("mark_color", color(c.MarkColor))
	set("background", color(c.Background))
	set("statusbar_background", color(c.Bar))
	set("statusbar_text", color(c.Text))
	set("selected_tab", color(c.TabSelected))
	set("dark_background", color(c.DarkPaper))
	set("dark_text", color(c.DarkInk))
	b.WriteString("[keys]\n")
	for _, a := range Actions {
		set(a, strings.Join(c.Keys[a], " "))
	}
	b.WriteString("[keys:tabs]\n")
	for _, a := range TabActions {
		set(a, strings.Join(c.TabKeys[a], " "))
	}
	return b.String()
}

// Any file is taken or refused the same way each time. One taken holds only
// settings in range and keys that do one thing, and says the same written
// out in full.
func FuzzLoad(f *testing.F) {
	doc, err := os.ReadFile("../../doc/okur.conf")
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range []string{
		string(doc), "", "just words", "workers = 5", "scroll_step = +64\r\nworkers = 04",
		"font = \"a' b\"", "font = '", "font = ' '", "font = \xff",
		"highlight_colors = #ffffff #00FF00\ndark_text = '#a0b0c0'",
		"[keys]\nzoom_in = = + Ctrl+Up\nrotate =\nscroll_down = j o",
		"[keys]\nquit = j", "[keys]\nrotate = g", "[keys]\nquit = ,", "[keys]\nquit = Ctrl+Shift+Tab,1",
		"[keys]\ndelete_highlight = d,x", "[keys]\nquit = x\n[keys]\nquit = y",
		"[keys:tabs]\ndown = J Ctrl+n\nclose =", "[keys:tabs]\ndown = g,g",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		if len(in) > 16<<10 { // doc/okur.conf is 5 KB
			t.Skip()
		}
		path := write(t, in)
		c, err := Load(path)
		again, err2 := Load(path)
		if fmt.Sprint(err) != fmt.Sprint(err2) || !reflect.DeepEqual(c, again) {
			t.Fatalf("read twice: %+v, %v\nthen %+v, %v", c, err, again, err2)
		}
		if err != nil {
			return
		}
		if c.ScrollStep < 1 || c.ScrollStep > 10000 || c.ZoomStep < 1 || c.ZoomStep > 400 || c.Workers < 1 || c.Workers > 4 ||
			c.Font == "" || !slices.Contains([]string{"status", "top", "bottom"}, c.TabBar) || len(c.Highlights) < 1 || len(c.Highlights) > 16 {
			t.Fatalf("out of range: %+v", c)
		}
		if len(c.Keys) != len(Actions) || len(c.TabKeys) != len(TabActions) {
			t.Fatalf("unknown actions: %v %v", c.Keys, c.TabKeys)
		}
		for _, binds := range []map[string][]string{c.Keys, c.TabKeys} {
			keys := slices.Concat(slices.Collect(maps.Values(binds))...)
			slices.Sort(keys)
			if len(slices.Compact(slices.Clone(keys))) != len(keys) {
				t.Fatalf("a key does two things: %q", keys)
			}
			for action, ks := range binds {
				for _, k := range ks {
					first, _, sequence := strings.Cut(k, ",")
					if sequence && action != "delete_highlight" && slices.Contains(keys, first) {
						t.Fatalf("%s always waits for %s", first, k)
					}
				}
			}
		}
		full := text(c)
		if got, err := Load(write(t, full)); err != nil || !reflect.DeepEqual(got, c) {
			t.Fatalf("written out: %+v, %v\nwant %+v\n%s", got, err, c, full)
		}
	})
}
