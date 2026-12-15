// Package config reads okur's config file: key = value lines, then a [keys]
// section that binds each action to its keys.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Config holds all settings. Colors are 0xRRGGBB.
type Config struct {
	StatusBar   bool                // the status line shows when okur starts
	StatusTop   bool                // the status line is at the top, not the bottom
	TabBar      string              // where the tab names go: status (its right end), top or bottom
	ScrollStep  int                 // screen pixels h, j, k and l move
	ZoomStep    int                 // percent + and - zoom
	Workers     int                 // processes rendering pages at once, 1 to 4
	Font        string              // the status line's font, for fontconfig: monospace:size=11
	DarkMode    bool                // pages start dark
	Tabs        bool                // documents opened later join the open window as tabs
	Highlights  []uint32            // highlight colors, which c cycles through
	Selection   uint32              // the selection's color
	Search      uint32              // search matches' color
	MarkColor   uint32              // a marked line's underline and sign
	Background  uint32              // around the pages
	Bar, Text   uint32              // the status line and notes, and their text
	TabSelected uint32              // the tab shown, among the tabs' names
	DarkPaper   uint32              // a dark page's paper
	DarkInk     uint32              // a dark page's text
	Keys        map[string][]string // each action's keys
	TabKeys     map[string][]string // each tabs list action's keys, [keys:tabs]
}

// Actions are the actions [keys] can bind, in doc/okur.conf's order.
var Actions = []string{
	"pan_left", "pan_right", "scroll_up", "scroll_down", "screen_up", "screen_down", "half_up", "half_down",
	"previous_page", "next_page", "first_page", "last_page", "numbered_page", "back", "forward",
	"zoom_in", "zoom_out", "zoom_percent", "fit_width", "fit_page", "rotate", "toggle_statusbar", "toggle_fullscreen", "toggle_dark_mode", "toggle_outline",
	"mark_save", "mark_load", "next_mark", "previous_mark", "toggle_bookmarks", "toggle_highlights",
	"find_forward", "find_backward", "next_match", "previous_match", "highlight", "copy", "quit", "quit_all",
	"delete_highlight", "undo", "edit_note", "cycle_color",
	"tab_1", "tab_2", "tab_3", "tab_4", "tab_5", "toggle_tabs", "detach_tab",
}

// TabActions are the actions [keys:tabs] binds in the tabs list. A key
// bound there is not typed into the list's search.
var TabActions = []string{"down", "up", "show", "close", "hide"}

// Default settings. doc/okur.conf must say the same. On a 4-core laptop, 2
// workers gave most of the gain of 4 at two thirds of the CPU per tile
// (make speed).
func Default() Config {
	return Config{StatusBar: true, ScrollStep: 128, ZoomStep: 20, Workers: 2, Font: "monospace:size=11", Tabs: true, TabBar: "status",
		Highlights: []uint32{0xffe555, 0xaaffbf, 0xffaacc}, Selection: 0x8ec6ff, Search: 0xffcc80, MarkColor: 0xe8664f,
		Background: 0x303536, Bar: 0x000000, Text: 0xf1f1ef, TabSelected: 0x4a5253, DarkPaper: 0x1e1f21, DarkInk: 0xdcdad5, Keys: map[string][]string{
			"pan_left": {"h", "Left"}, "pan_right": {"l", "Right"}, "scroll_up": {"k"}, "scroll_down": {"j"},
			"screen_up": {"Ctrl+u", "PageUp"}, "screen_down": {"d", "Ctrl+d", "PageDown"},
			"half_up": {"Shift+Space"}, "half_down": {"Space"},
			"previous_page": {"K", "U", "Up"}, "next_page": {"J", "D", "Down"},
			"first_page": {"g,g", "Home"}, "last_page": {"G", "End"}, "numbered_page": {"Return"},
			"back": {"Ctrl+o", "Ctrl+Left", "BackSpace"}, "forward": {"Ctrl+i", "Ctrl+Right", "Shift+BackSpace"},
			"zoom_in": {"=", "+"}, "zoom_out": {"-"}, "zoom_percent": {},
			"fit_width": {"s"}, "fit_page": {"a"}, "rotate": {"R"},
			"toggle_statusbar": {"B", "Ctrl+b", "Ctrl+n"}, "toggle_fullscreen": {"F11"}, "toggle_dark_mode": {"Ctrl+r"}, "toggle_outline": {"t"},
			"mark_save": {"m"}, "mark_load": {"`", "'"},
			"next_mark": {"]"}, "previous_mark": {"["}, "toggle_bookmarks": {"b"}, "toggle_highlights": {"g,h"},
			"find_forward": {"/"}, "find_backward": {"?"}, "next_match": {"n"}, "previous_match": {"N"},
			"highlight": {"H"}, "copy": {"Ctrl+c"}, "quit": {"q"}, "quit_all": {"Q"},
			"delete_highlight": {"d,h", "Delete"}, "undo": {"u", "Ctrl+z"}, "edit_note": {"e"}, "cycle_color": {"c"},
			"tab_1": {"Ctrl+1"}, "tab_2": {"Ctrl+2"}, "tab_3": {"Ctrl+3"}, "tab_4": {"Ctrl+4"}, "tab_5": {"Ctrl+5"}, "toggle_tabs": {"Tab"}, "detach_tab": {"Ctrl+D"},
		}, TabKeys: map[string][]string{
			"down": {"J", "Down", "Ctrl+n", "Ctrl+j"}, "up": {"K", "Up", "Ctrl+p", "Ctrl+k"},
			"show": {"Return"}, "close": {"Delete"}, "hide": {"Tab"},
		}}
}

// Path is $XDG_CONFIG_HOME/okur/okur.conf, or ~/.config/okur/okur.conf.
func Path() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "okur", "okur.conf"), nil
}

// Load reads the config file. A missing file means defaults.
func Load(path string) (Config, error) {
	c := Default()
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n, section := 0, ""          // "", [keys] or [keys:tabs]
	lines := map[string]int{}    // the line that set each action's keys
	tabLines := map[string]int{} // the same in [keys:tabs]
	bad := func(what string) error { return fmt.Errorf("bad config line %d: %s", n, what) }
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case line == "[keys]" || line == "[keys:tabs]":
			section = line
			continue
		case strings.HasPrefix(line, "["):
			return c, bad(line)
		}
		// The first = splits the line, so zoom_in = = + binds = and +.
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return c, bad(line)
		}
		k = strings.TrimSpace(k)
		v, ok = value(v)
		if !ok {
			return c, bad(k)
		}
		if section != "" {
			actions, binds, set := Actions, c.Keys, lines
			if section == "[keys:tabs]" {
				actions, binds, set = TabActions, c.TabKeys, tabLines
			}
			if !slices.Contains(actions, k) || set[k] != 0 {
				return c, bad(k)
			}
			keys := strings.Fields(v)
			for _, key := range keys {
				// The tabs list takes single keys: no sequences.
				if !validKey(key) || section == "[keys:tabs]" && strings.Contains(key, ",") {
					return c, bad(key)
				}
			}
			binds[k], set[k] = keys, n
			continue
		}
		switch k {
		case "statusbar", "dark_mode", "tabs":
			if v != "true" && v != "false" {
				return c, bad(k)
			}
			*map[string]*bool{"statusbar": &c.StatusBar, "dark_mode": &c.DarkMode, "tabs": &c.Tabs}[k] = v == "true"
		case "statusbar_position":
			if v != "top" && v != "bottom" {
				return c, bad(k)
			}
			c.StatusTop = v == "top"
		case "tabbar":
			if v != "status" && v != "top" && v != "bottom" {
				return c, bad(k)
			}
			c.TabBar = v
		case "highlight_colors":
			c.Highlights = nil
			for _, f := range strings.Fields(v) {
				color, ok := hex(f)
				if !ok || len(c.Highlights) == 16 {
					return c, bad(k)
				}
				c.Highlights = append(c.Highlights, color)
			}
			if len(c.Highlights) == 0 {
				return c, bad(k)
			}
		case "selection_color", "search_color", "mark_color", "background", "statusbar_background", "statusbar_text", "selected_tab", "dark_background", "dark_text":
			color, ok := hex(v)
			if !ok {
				return c, bad(k)
			}
			*map[string]*uint32{"selection_color": &c.Selection, "search_color": &c.Search, "mark_color": &c.MarkColor, "background": &c.Background,
				"statusbar_background": &c.Bar, "statusbar_text": &c.Text, "selected_tab": &c.TabSelected, "dark_background": &c.DarkPaper, "dark_text": &c.DarkInk}[k] = color
		case "font":
			if v == "" {
				return c, bad(k)
			}
			c.Font = v
		case "scroll_step", "zoom_step", "workers":
			limit := map[string]int{"scroll_step": 10000, "zoom_step": 400, "workers": 4}[k]
			i, err := strconv.Atoi(v)
			if err != nil || i < 1 || i > limit {
				return c, bad(k)
			}
			*map[string]*int{"scroll_step": &c.ScrollStep, "zoom_step": &c.ZoomStep, "workers": &c.Workers}[k] = i
		default:
			return c, bad(k)
		}
	}
	if err := sc.Err(); err != nil {
		return c, err
	}
	if err := clash(Actions, c.Keys, lines); err != nil {
		return c, err
	}
	return c, clash(TabActions, c.TabKeys, tabLines)
}

// hex reads a color as #rrggbb.
func hex(s string) (uint32, bool) {
	if len(s) != 7 || s[0] != '#' {
		return 0, false
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	return uint32(v), err == nil
}

// value reads one value: "quoted", 'quoted' or bare.
func value(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || (s[0] != '"' && s[0] != '\'') {
		return s, true
	}
	if len(s) < 2 || s[len(s)-1] != s[0] {
		return "", false
	}
	return s[1 : len(s)-1], true
}

var special = []string{"Tab", "Space", "Return", "BackSpace", "Delete", "Home", "End", "Left", "Right", "Up", "Down", "PageUp", "PageDown", "F11"}

// validKey reports whether okur can tell a key by this name: one character
// as typed, or a special name, either with Ctrl+ in front; a special name
// may also have Shift+. A comma joins two keys into a sequence. A digit
// cannot start a key: digits are counts, as in 12G.
func validKey(key string) bool {
	parts := strings.Split(key, ",")
	if len(parts) > 2 || (len(parts[0]) == 1 && parts[0][0] >= '0' && parts[0][0] <= '9') {
		return false
	}
	for _, p := range parts {
		p = strings.TrimPrefix(p, "Ctrl+")
		shifted := strings.HasPrefix(p, "Shift+")
		p = strings.TrimPrefix(p, "Shift+")
		char := len(p) == 1 && p[0] > ' ' && p[0] <= '~'
		if !slices.Contains(special, p) && (!char || shifted) {
			return false
		}
	}
	return true
}

// clash finds a key bound to two actions, or bound alone while it starts a
// sequence: the first key would always wait for the second. Only
// delete_highlight's sequences may share one, as they wait only while a
// highlight is selected. It blames the file line that made the clash.
func clash(actions []string, keys map[string][]string, lines map[string]int) error {
	type owner struct {
		action string
		line   int
	}
	order := slices.Clone(actions) // defaults the file leaves alone, then its lines
	slices.SortStableFunc(order, func(a, b string) int { return lines[a] - lines[b] })
	bound := map[string]owner{}
	for _, action := range order {
		for _, k := range keys[action] {
			if _, taken := bound[k]; taken {
				return fmt.Errorf("bad config line %d: %s", lines[action], k)
			}
			bound[k] = owner{action, lines[action]}
		}
	}
	for _, action := range order {
		for _, k := range keys[action] {
			first, _, sequence := strings.Cut(k, ",")
			alone, taken := bound[first]
			if !sequence || !taken || action == "delete_highlight" {
				continue
			}
			if alone.line > lines[action] {
				return fmt.Errorf("bad config line %d: %s", alone.line, first)
			}
			return fmt.Errorf("bad config line %d: %s", lines[action], k)
		}
	}
	return nil
}
