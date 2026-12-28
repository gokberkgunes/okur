package reader

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
)

// keymap finds the action for a key or a two-key sequence. A key that starts
// a sequence waits for the next one; if only delete_highlight's sequences
// start with it, it waits only while a highlight is selected.
type keymap struct {
	actions  map[string]string
	tabs     map[string]string // [keys:tabs]: the tabs list's actions
	prefixes map[string]bool   // first key of a sequence: true if it waits only on a highlight
}

func newKeymap(keys map[string][]string) keymap {
	km := keymap{make(map[string]string), make(map[string]string), make(map[string]bool)}
	for action, list := range keys {
		for _, key := range list {
			km.actions[key] = action
			if first, _, sequence := strings.Cut(key, ","); sequence {
				previous, seen := km.prefixes[first]
				km.prefixes[first] = action == "delete_highlight" && (!seen || previous)
			}
		}
	}
	return km
}

// useConfig takes c. The status line and dark pages, which keys toggle in
// each tab, follow c only where it differs from the config used before.
func (a *App) useConfig(c config.Config) {
	if c.StatusBar != a.cfg.StatusBar {
		a.hideStatus = !c.StatusBar
	}
	if c.DarkMode != a.cfg.DarkMode {
		a.dark = c.DarkMode
	}
	a.cfg, a.keys = c, newKeymap(c.Keys)
	for action, list := range c.TabKeys {
		for _, key := range list {
			a.keys.tabs[key] = action
		}
	}
}

// reload reads the config again when its file changed, so edits count at
// once. A bad file keeps the last good config and shows the error.
func (a *App) reload() {
	if a.cfgPath == "" {
		return
	}
	var changed time.Time
	if info, err := os.Stat(a.cfgPath); err == nil {
		changed = info.ModTime()
	}
	if changed.Equal(a.cfgSeen) {
		return
	}
	a.cfgSeen = changed
	c, err := config.Load(a.cfgPath)
	if err != nil {
		a.msg = err.Error()
		return
	}
	// A new font that cannot be found keeps the old one.
	if c.Font != a.cfg.Font && a.font != nil {
		if f, err := font.Open(c.Font); err != nil {
			a.msg = err.Error()
			c.Font = a.cfg.Font
		} else {
			a.font.Close()
			a.font = f
		}
	}
	a.useConfig(c)
}

var specialKeys = map[int]string{0xff09: "Tab", 0x20: "Space", 0xff08: "BackSpace", 0xff0d: "Return", 0xffff: "Delete", 0xff50: "Home", 0xff51: "Left", 0xff52: "Up", 0xff53: "Right", 0xff54: "Down", 0xff55: "PageUp", 0xff56: "PageDown", 0xff57: "End", 0xffc8: "F11"}

func keyName(e display.Event) string {
	if e.Mods&^3 != 0 {
		return ""
	}
	name, special := specialKeys[e.Key]
	if !special {
		if e.Key < 33 || e.Key > 126 {
			return ""
		}
		name = string(rune(e.Key))
	}
	// XKB already gives us the shifted printable symbol (R, +, ?, etc.).
	if special && e.Mods&2 != 0 {
		name = "Shift+" + name
	}
	if e.Mods&1 != 0 {
		name = "Ctrl+" + name
	}
	return name
}
func (a *App) goPage(page int) {
	page = max(0, min(page, len(a.l.sizes)-1))
	a.history = append(a.history, a.l.place(a.zoom))
	a.future = nil
	a.l.scroll = a.l.tops[page]
	a.l.clamp()
	a.preview, a.smart = nil, nil
}
func (a *App) visit(from, to *[]Place) {
	if len(*from) == 0 {
		return
	}
	*to = append(*to, a.l.place(a.zoom))
	last := len(*from) - 1
	p := (*from)[last]
	*from = (*from)[:last]
	a.zoom, a.rotation = p.Zoom, p.Rotation
	a.l.rebuild(a.l.width, a.l.height, a.l.dpi, a.zoom, a.rotation)
	a.restore(p)
	a.preview, a.smart = nil, nil
}
func (a *App) normalKey(e display.Event) {
	key := keyName(e)
	if key == "" {
		return
	} // modifier key presses also arrive separately
	if a.prefix != "" {
		seq := a.prefix + "," + key
		a.prefix = ""
		if a.keys.actions[seq] != "" {
			key = seq
		} else {
			a.digits = ""
		}
	}
	if len(key) == 1 && key[0] >= '0' && key[0] <= '9' {
		if len(a.digits) < 6 {
			a.digits += key
		}
		return
	}
	// In the marks and highlights lists d alone removes one.
	if key == "d" && a.follows() {
		a.digits = ""
		a.panelAction("delete_highlight", 0, false)
		return
	}
	if needsMark, prefix := a.keys.prefixes[key]; prefix && (!needsMark || a.selectedID != "") {
		a.prefix = key
		return
	}
	count, _ := strconv.Atoi(a.digits)
	numbered := a.digits != ""
	a.digits = ""
	action := a.keys.actions[key]
	// A number, then BackSpace or Ctrl+z, zooms to that percent, as in
	// zathura.
	if (key == "BackSpace" || key == "Ctrl+z") && numbered {
		action = "zoom_percent"
	}
	if action == "quit_all" {
		a.quitAll = true
		return
	}
	if a.panel.kind != noPanel {
		a.panelAction(action, count, numbered)
		return
	}
	step := float64(a.cfg.ScrollStep) * a.l.dpi
	screen := float64(a.l.height)
	page := a.l.pageAt(0)
	switch action {
	case "quit":
		a.quit = true
	case "pan_left":
		a.l.pan -= step
	case "pan_right":
		a.l.pan += step
	case "scroll_up":
		a.l.scroll -= step
	case "scroll_down":
		a.l.scroll += step
	case "screen_up":
		a.l.scroll -= .9 * screen
	case "screen_down":
		a.l.scroll += .9 * screen
	case "half_up":
		a.l.scroll -= screen / 2
	case "half_down":
		a.l.scroll += screen / 2
	case "next_page":
		a.goPage(page + max(1, count))
	case "previous_page":
		a.goPage(page - max(1, count))
	case "first_page", "last_page", "numbered_page":
		if numbered {
			a.goPage(count - 1)
		} else if action == "first_page" {
			a.goPage(0)
		} else if action == "last_page" {
			a.goPage(len(a.l.sizes) - 1)
		}
	case "back":
		a.visit(&a.history, &a.future)
	case "forward":
		a.visit(&a.future, &a.history)
	case "zoom_in", "zoom_out":
		factor := 1 + float64(a.cfg.ZoomStep)/100
		if action == "zoom_out" {
			factor = 1 / factor
		}
		a.setView(a.l.scale/a.l.dpi*factor, a.rotation, e.X, e.Y)
	case "zoom_percent":
		if !numbered {
			count = 100
		}
		a.setView(float64(max(count, 1))/100, a.rotation, e.X, e.Y)
	case "fit_width":
		a.setView(0, a.rotation, float64(a.l.width)/2, 0)
	case "fit_page":
		w, h := a.l.dimensions(page)
		scale := math.Min(max(1, float64(a.l.width)-math.Round(24*a.l.dpi))/w, screen/h)
		a.setView(scale/a.l.dpi, a.rotation, float64(a.l.width)/2, 0)
		a.l.scroll = a.l.tops[page]
		a.l.pan = 0
	case "rotate":
		a.setView(a.zoom, (a.rotation+1)%4, float64(a.l.width)/2, screen/2)
	case "toggle_statusbar":
		a.hideStatus = !a.hideStatus
	case "toggle_fullscreen":
		a.win.ToggleFullscreen()
	case "toggle_dark_mode":
		a.dark = !a.dark
	case "toggle_outline":
		a.openPanel(outlinePanel)
	case "mark_save":
		a.quickMark()
	case "mark_load":
		a.openPanel(bookmarkPanel)
	case "toggle_highlights":
		a.openPanel(highlightPanel)
	case "toggle_tabs":
		a.openPanel(tabsPanel)
	case "toggle_bookmarks":
		a.openPanel(bookmarkPanel)
	case "next_mark":
		a.nextMark(1, count)
	case "previous_mark":
		a.nextMark(-1, count)
	case "find_forward", "find_backward":
		a.query, a.at = "", 0
		a.editing = true
		a.reverseQuery = action == "find_backward"
	case "next_match":
		a.next(1)
	case "previous_match":
		a.next(-1)
	case "highlight":
		a.saveMark()
	case "delete_highlight":
		if a.selectedID != "" {
			a.changeMark('d')
		}
	case "undo":
		a.undoChange()
	case "cycle_color":
		if a.selectedID != "" {
			a.changeMark('c')
		}
	case "edit_note":
		if a.selectedID != "" {
			a.editingNote = true
			a.at = len([]rune(a.note))
		}
	case "copy":
		if text := a.selectedText(); text != "" && a.win.Copy(text) {
			a.msg = "Copied"
		}
	case "tab_1", "tab_2", "tab_3", "tab_4", "tab_5":
		a.tab = int(action[4] - '0')
	case "detach_tab":
		a.detach = true
	case "":
		return
	default:
		panic(fmt.Sprintf("unknown okur action %q", action))
	}
	a.l.clamp()
}
