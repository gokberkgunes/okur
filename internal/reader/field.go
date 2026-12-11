package reader

import (
	"okur/internal/display"
	"strings"
	"unicode"
)

// A line being typed (a search, a note, a password) is edited as in a
// shell: Ctrl+w deletes the word before the cursor, Ctrl+u all before it,
// Ctrl+k all after it; Ctrl+a and Ctrl+e, Home and End go to the start and
// the end; Left and Right, Ctrl+b and Ctrl+f move a letter, Ctrl+Left and
// Ctrl+Right a word; BackSpace or Ctrl+h deletes the letter before the
// cursor, Delete or Ctrl+d the one under it. Ctrl+v or Shift+Insert pastes.

const (
	keyBackSpace = 0xff08
	keyHome      = 0xff50
	keyLeft      = 0xff51
	keyRight     = 0xff53
	keyEnd       = 0xff57
	keyDelete    = 0xffff
)

// edit applies key e to the line s with the cursor at rune at: the line and
// the cursor after. It keeps a line to limit runes.
func edit(s string, at int, e display.Event, limit int) (string, int) {
	r := []rune(s)
	at = max(0, min(at, len(r)))
	ctrl := e.Mods&1 != 0
	// wordStart is where the word before i starts, past the spaces before it.
	wordStart := func(i int) int {
		for i > 0 && unicode.IsSpace(r[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(r[i-1]) {
			i--
		}
		return i
	}
	wordEnd := func(i int) int {
		for i < len(r) && unicode.IsSpace(r[i]) {
			i++
		}
		for i < len(r) && !unicode.IsSpace(r[i]) {
			i++
		}
		return i
	}
	cut := func(from, to int) (string, int) {
		return string(append(r[:from:from], r[to:]...)), from
	}
	switch {
	case e.Key == keyBackSpace && !ctrl, ctrl && e.Key == 'h':
		if at > 0 {
			return cut(at-1, at)
		}
	case e.Key == keyDelete && !ctrl, ctrl && e.Key == 'd':
		if at < len(r) {
			return cut(at, at+1)
		}
	case ctrl && e.Key == 'w':
		return cut(wordStart(at), at)
	case ctrl && e.Key == 'u':
		return cut(0, at)
	case ctrl && e.Key == 'k':
		return cut(at, len(r))
	case e.Key == keyHome, ctrl && e.Key == 'a':
		return s, 0
	case e.Key == keyEnd, ctrl && e.Key == 'e':
		return s, len(r)
	case ctrl && e.Key == keyLeft:
		return s, wordStart(at)
	case ctrl && e.Key == keyRight:
		return s, wordEnd(at)
	case e.Key == keyLeft, ctrl && e.Key == 'b':
		return s, max(0, at-1)
	case e.Key == keyRight, ctrl && e.Key == 'f':
		return s, min(len(r), at+1)
	case !ctrl && e.Text != 0 && unicode.IsPrint(e.Text) && len(r) < limit:
		return string(append(r[:at:at], append([]rune{e.Text}, r[at:]...)...)), at + 1
	}
	return s, at
}

// withCursor is s as shown while typed: "_" after the last letter when the
// cursor is at the end, "|" before the letter it is on otherwise.
func withCursor(s string, at int) string {
	r := []rune(s)
	if at >= len(r) {
		return s + "_"
	}
	return string(r[:at]) + "|" + string(r[at:])
}

// paste puts text into the line s at the cursor at: white space, a line
// break too, as a space, other control characters left out, up to limit
// runes in all.
func paste(s string, at int, text string, limit int) (string, int) {
	r := []rune(s)
	at = max(0, min(at, len(r)))
	var in []rune
	for _, c := range strings.ToValidUTF8(text, "") {
		if len(r)+len(in) >= limit {
			break
		}
		switch {
		case unicode.IsSpace(c):
			in = append(in, ' ')
		case unicode.IsPrint(c):
			in = append(in, c)
		}
	}
	return string(append(r[:at:at], append(in, r[at:]...)...)), at + len(in)
}

// pasteKey reports whether e asks to paste: Ctrl+v, or Shift+Insert.
func pasteKey(e display.Event) bool {
	return e.Mods == 1 && e.Key == 'v' || e.Mods == 2 && e.Key == 0xff63
}
