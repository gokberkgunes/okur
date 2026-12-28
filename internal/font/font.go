// Package font gives okur's status line, lists and boxes a system font:
// fontconfig finds it by a name such as "monospace:size=11", as foot and
// fuzzel take theirs, and FreeType renders its glyphs, anti-aliased, each
// once. A character the font lacks comes from the font fontconfig gives for
// that character. Only the window's process uses fonts; the workers never
// do.
package font

/*
#cgo pkg-config: fontconfig freetype2
#cgo LDFLAGS: -lm
#include <stdlib.h>
#include "font.h"
*/
import "C"

import (
	"fmt"
	"os"
	"unsafe"
)

// Glyph is a rendered character: W × H bytes of coverage, placed Left of
// the pen and Top above the baseline. The pen then moves Advance, in 64ths
// of a pixel.
type Glyph struct {
	Pix             []byte
	W, H, Left, Top int
	Advance         int
}

// Font is a font at a scale.
type Font struct {
	name    string
	px      float64 // the size in pixels at scale 1
	scale   float64
	lib     C.FT_Library
	faces   []C.FT_Face // the font's own face first, then faces for characters it lacks
	opened  map[string]C.FT_Face
	data    []unsafe.Pointer // the font files, which FreeType reads from memory
	glyphs  map[rune]Glyph
	ascent  int
	descent int
}

// Open finds the font fontconfig gives for name, at scale 1.
func Open(name string) (*Font, error) {
	px, file, index, ok := match(name, 0)
	if !ok {
		return nil, fmt.Errorf("font %q: no such font", name)
	}
	f := &Font{name: name, px: px, scale: 1, opened: map[string]C.FT_Face{}, glyphs: map[rune]Glyph{}}
	if C.FT_Init_FreeType(&f.lib) != 0 {
		return nil, fmt.Errorf("font %q: FreeType did not start", name)
	}
	face, err := f.open(file, index)
	if err != nil {
		C.FT_Done_FreeType(f.lib)
		return nil, err
	}
	f.faces = []C.FT_Face{face}
	f.measure()
	return f, nil
}

// match asks fontconfig for name's font, or, with c, for the font it gives
// for name that has c.
func match(name string, c rune) (px float64, file string, index int, ok bool) {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	var buf [4096]C.char
	var i C.int
	px = float64(C.font_match(cname, C.uint(c), &buf[0], C.int(len(buf)), &i))
	if px <= 0 {
		return 0, "", 0, false
	}
	return px, C.GoString(&buf[0]), int(i), true
}

// open opens a face of a font file at the font's size, once. FreeType gets
// the file's bytes, not the file: a descriptor it kept open, without
// close-on-exec, would reach the workers started later.
func (f *Font) open(file string, index int) (C.FT_Face, error) {
	key := fmt.Sprint(file, ":", index)
	if face, ok := f.opened[key]; ok {
		return face, nil
	}
	b, err := os.ReadFile(file)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("font %q: cannot read %s", f.name, file)
	}
	data := C.CBytes(b)
	var face C.FT_Face
	if C.FT_New_Memory_Face(f.lib, (*C.FT_Byte)(data), C.FT_Long(len(b)), C.FT_Long(index), &face) != 0 {
		C.free(data)
		return nil, fmt.Errorf("font %q: cannot read %s", f.name, file)
	}
	if C.font_size(face, C.double(f.px*f.scale)) != 0 {
		C.FT_Done_Face(face) // before the bytes it reads
		C.free(data)
		return nil, fmt.Errorf("font %q: %s has no size %g", f.name, file, f.px*f.scale)
	}
	f.data = append(f.data, data)
	f.opened[key] = face
	return face, nil
}

// tallest are the characters that reach highest and lowest: capitals with
// accents, descenders, brackets.
const tallest = "ÇĞİÖŞÜÁÂÅbdfhklgjpqy|()[]{}_"

// measure finds how far the font's glyphs reach above and below the
// baseline, so that a line holds its text with no room to spare. The face's
// own ascender and descender leave a few pixels empty: 21 pixels a line
// against 18 for Noto Sans Mono at 11 points. A face that has none of these
// characters keeps its ascender and descender.
func (f *Font) measure() {
	var a, d C.int
	C.font_metrics(f.faces[0], &a, &d)
	top, bottom := 0, 0
	for _, r := range tallest {
		if g, ok := render(f.faces[0], r, false); ok && g.H > 0 {
			top, bottom = max(top, g.Top), max(bottom, g.H-g.Top)
		}
	}
	if top == 0 {
		top, bottom = int(a), int(d)
	}
	f.ascent, f.descent = top, bottom
}

// Scale sets the font for a screen of scale pixels to a window unit.
func (f *Font) Scale(scale float64) {
	if scale <= 0 || scale == f.scale {
		return
	}
	f.scale = scale
	for _, face := range f.opened {
		C.font_size(face, C.double(f.px*scale))
	}
	clear(f.glyphs)
	f.measure()
}

// Ascent is how far the font's glyphs reach above its baseline, in pixels;
// Height, a line of them from top to bottom.
func (f *Font) Ascent() int { return f.ascent }
func (f *Font) Height() int { return f.ascent + f.descent }

// Glyph renders r: from the font, else from a face that has it, else as the
// font's box for a missing character.
func (f *Font) Glyph(r rune) Glyph {
	if g, ok := f.glyphs[r]; ok {
		return g
	}
	g, ok := Glyph{}, false
	for _, face := range f.faces {
		if g, ok = render(face, r, false); ok {
			break
		}
	}
	if !ok {
		if _, file, index, found := match(f.name, r); found {
			if face, err := f.open(file, index); err == nil {
				f.faces = append(f.faces, face)
				g, ok = render(face, r, false)
			}
		}
	}
	if !ok {
		g, _ = render(f.faces[0], r, true)
	}
	f.glyphs[r] = g
	return g
}

func render(face C.FT_Face, r rune, notdef bool) (Glyph, bool) {
	var info C.glyph_info
	box := C.int(0)
	if notdef {
		box = 1
	}
	if C.font_render(face, C.uint(r), box, &info) != 0 {
		return Glyph{}, false
	}
	g := Glyph{W: int(info.w), H: int(info.h), Left: int(info.left), Top: int(info.top), Advance: int(info.advance)}
	if g.W > 0 && g.H > 0 {
		g.Pix = make([]byte, g.W*g.H)
		C.font_copy(face, (*C.uchar)(&g.Pix[0]))
	}
	return g, true
}

// Width is how wide s is drawn, in pixels.
func (f *Font) Width(s string) int {
	pen := 0
	for _, r := range s {
		pen += f.Glyph(r).Advance
	}
	return (pen + 32) >> 6
}

// Close frees the font's faces.
func (f *Font) Close() {
	for _, face := range f.opened {
		C.FT_Done_Face(face)
	}
	C.FT_Done_FreeType(f.lib)
	for _, d := range f.data {
		C.free(d)
	}
	f.opened, f.faces, f.data = nil, nil, nil
}
