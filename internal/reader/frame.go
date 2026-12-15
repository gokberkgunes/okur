package reader

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
)

// bars is where the last window drawn put things, in window pixels: the
// pages' rows [top, bottom), and the tab names, each [x0, x1) on the row
// [tabY, tabY+bar).
type bars struct {
	top, bottom int
	bar, tabY   int
	tabs        [][2]int
}

// tabAt is the tab whose name is at x, y, or -1.
func (f bars) tabAt(x, y float64) int {
	if y < float64(f.tabY) || y >= float64(f.tabY+f.bar) {
		return -1
	}
	for i, t := range f.tabs {
		if x >= float64(t[0]) && x < float64(t[1]) {
			return i
		}
	}
	return -1
}

// drawFrame paints a window: the tab shown, a, its status line, and the
// tabs' names when there are two or more, at the status line's right end as
// in dwl's bar, or on a line of their own at the top or bottom edge. A
// line of its own sits at the edge, the status line inside it. B hides the
// status line, and the names on it.
func drawFrame(c canvas, dpi float64, a *App, names []string, at, most int) bars {
	u := a.uiAt(dpi)
	bar := u.bar
	status := !a.hideStatus || a.editing || a.editingNote
	where := a.cfg.TabBar
	tabs := len(names) > 1 && (where != "status" || status)
	statusY, tabY, top, bottom := -1, -1, 0, 0
	if tabs && where == "top" {
		tabY, top = top, top+bar
	}
	if status && a.cfg.StatusTop {
		statusY, top = top, top+bar
	}
	if tabs && where == "bottom" {
		bottom += bar
		tabY = c.h - bottom
	}
	if status && !a.cfg.StatusTop {
		bottom += bar
		statusY = c.h - bottom
	}
	if top+bottom >= c.h { // too small a window for bars
		statusY, tabY, top, bottom, tabs = -1, -1, 0, 0, false
	}
	if tabs && where == "status" {
		tabY = statusY
	}
	a.drawPages(canvas{c.pix[top*c.w : (c.h-bottom)*c.w], c.w, c.h - top - bottom}, dpi)
	f := bars{top: top, bottom: c.h - bottom, bar: bar, tabY: tabY}
	if tabs {
		f.tabs = tabNames(c, u, a, names, at, tabY, dpi, where == "status")
	}
	if statusY >= 0 {
		// The page, a | line, then what is typed or what happened, and the
		// tabs' names at the right end if they are here.
		end := c.w
		if tabs && where == "status" {
			end = f.tabs[0][0]
		} else {
			c.rect(0, statusY, c.w, bar, 0xff000000|a.cfg.Bar)
		}
		room, y := side(u), statusY+barPad
		x := pageField(c, u, a.l.pageAt(0)+1, len(a.l.sizes), most, room, y, 0xff000000|a.cfg.Text) + room
		c.rect(x, y, lineWidth(dpi), u.line, 0xff000000|mix(a.cfg.Bar, a.cfg.Text))
		x += lineWidth(dpi) + room
		if more := a.status(); more != "" {
			barText(c, u, clip(u, more, end-x-room), x, y, 0xff000000|a.cfg.Text)
		}
	}
	return f
}

// pageField writes the page as 12/180 at x, as wide as the longest
// document open, most pages, makes it: the page right against the /, the
// count after it. Switching tabs or pages leaves the / and the | line after
// it where they are. It returns where the field ends.
func pageField(c canvas, u ui, page, pages, most, x, y int, color uint32) int {
	digits := len(fmt.Sprint(max(most, pages)))
	w := u.f.Width(strings.Repeat("0", digits))
	n := fmt.Sprint(page)
	c.text(u, n, x+w-u.f.Width(n), y, color)
	x = c.text(u, "/", x+w, y, color)
	c.text(u, fmt.Sprint(pages), x, y, color)
	return x + w
}

// side is the room left and right of a bar's text and its | lines: half a
// line, as dwl's bar leaves.
func side(u ui) int { return u.line / 2 }

// tabName is how a tab is named: its file's name without .pdf, at most 20
// letters.
func tabName(path string) string {
	name := filepath.Base(path)
	if ext := filepath.Ext(name); strings.EqualFold(ext, ".pdf") && len(name) > len(ext) {
		name = name[:len(name)-len(ext)]
	}
	if r := []rune(name); len(r) > 20 {
		name = string(r[:19]) + "…"
	}
	return name
}

// barText writes s as text does, but a space is half as wide: a monospace
// font's spaces leave wide gaps between a bar's words. It returns where s
// ends.
func barText(c canvas, u ui, s string, x, y int, color uint32) int {
	half := (u.f.Glyph(' ').Advance/2 + 32) >> 6
	for i, word := range strings.Split(s, " ") {
		if i > 0 {
			x += half
		}
		x = c.text(u, word, x, y, color)
	}
	return x
}

// lineWidth is how wide a | line between fields is: a pixel at scale 1.
func lineWidth(dpi float64) int { return max(1, int(math.Round(dpi))) }

// mix is halfway between two colors: the | lines between fields.
func mix(a, b uint32) uint32 { return (a&0xfefefe)>>1 + (b&0xfefefe)>>1 }

// tabNames paints the tabs' names on the bar at row y, the number then the
// name, the one shown on selected_tab, and returns where each went. A |
// line splits two tabs, but not next to the one shown: its color splits it.
// On the status line they sit at its right end, each as wide as its name,
// together at most half the bar, a | line before them; on a line of their
// own they share it equally.
func tabNames(c canvas, u ui, a *App, names []string, at, y int, dpi float64, packed bool) [][2]int {
	n := len(names)
	nums := make([]string, n)
	labels := make([]string, n)
	boxes := make([][2]int, n)
	room, gap, line := side(u), u.pad, lineWidth(dpi)
	// fit cuts the name to leave w pixels for the box: a | line, then the
	// number and the name with room on either side.
	fit := func(i int, name string, w int) {
		nums[i] = fmt.Sprint(i + 1)
		labels[i] = clip(u, tabName(name), w-line-2*room-u.f.Width(nums[i])-gap)
	}
	c.rect(0, y, c.w, u.bar, 0xff000000|a.cfg.Bar)
	if packed {
		most := max(1, c.w/2/n)
		for i, name := range names {
			fit(i, name, most)
			boxes[i][1] = line + room + u.f.Width(nums[i]) + gap + u.f.Width(labels[i]) + room
		}
		x := c.w
		for _, b := range boxes {
			x -= b[1]
		}
		for i := range boxes {
			boxes[i] = [2]int{x, x + boxes[i][1]}
			x = boxes[i][1]
		}
	} else {
		for i, name := range names {
			boxes[i] = [2]int{i * c.w / n, (i + 1) * c.w / n}
			fit(i, name, boxes[i][1]-boxes[i][0])
		}
	}
	for i, b := range boxes {
		x := b[0]
		switch {
		case i == at:
			c.rect(x, y, b[1]-x, u.bar, 0xff000000|a.cfg.TabSelected)
		case x > 0 && i-1 != at:
			c.rect(x, y+barPad, line, u.line, 0xff000000|mix(a.cfg.Bar, a.cfg.Text))
		}
		x = c.text(u, nums[i], x+line+room, y+barPad, 0xff000000|a.cfg.Text) + gap
		barText(c, u, labels[i], x, y+barPad, 0xff000000|a.cfg.Text)
	}
	return boxes
}
