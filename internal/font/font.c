#include <fontconfig/fontconfig.h>
#include <math.h>
#include <string.h>

#include "font.h"

// font_match finds the font fontconfig gives for name, such as
// "monospace:size=11", or, with c, the one it gives for name that has c. It
// writes the font's file and its face's index in the file, and returns its
// size in pixels at scale 1, sizes in points taken at 96 dpi; or -1.
double font_match(const char *name, unsigned c, char *file, int len, int *index) {
	FcPattern *p = FcNameParse((const FcChar8 *)name);
	if (!p)
		return -1;
	double dpi;
	if (FcPatternGetDouble(p, FC_DPI, 0, &dpi) != FcResultMatch)
		FcPatternAddDouble(p, FC_DPI, 96);
	if (c) {
		FcCharSet *cs = FcCharSetCreate();
		FcCharSetAddChar(cs, c);
		FcPatternAddCharSet(p, FC_CHARSET, cs);
		FcCharSetDestroy(cs);
	}
	FcConfigSubstitute(NULL, p, FcMatchPattern);
	FcDefaultSubstitute(p);
	FcResult result;
	FcPattern *m = FcFontMatch(NULL, p, &result);
	FcPatternDestroy(p);
	if (!m)
		return -1;
	FcChar8 *f;
	FcCharSet *has;
	double px = -1;
	if (FcPatternGetString(m, FC_FILE, 0, &f) == FcResultMatch && strlen((char *)f) < (size_t)len &&
	    (!c || (FcPatternGetCharSet(m, FC_CHARSET, 0, &has) == FcResultMatch && FcCharSetHasChar(has, c)))) {
		strcpy(file, (char *)f);
		if (FcPatternGetInteger(m, FC_INDEX, 0, index) != FcResultMatch)
			*index = 0;
		if (FcPatternGetDouble(m, FC_PIXEL_SIZE, 0, &px) != FcResultMatch || !(px > 0))
			px = 16;
	}
	FcPatternDestroy(m);
	return px;
}

// font_size sets the face to px pixels, or a bitmap font to its nearest
// size.
int font_size(FT_Face face, double px) {
	if (FT_IS_SCALABLE(face))
		return FT_Set_Char_Size(face, 0, (FT_F26Dot6)lround(px * 64), 72, 72);
	if (face->num_fixed_sizes == 0)
		return -1;
	int best = 0;
	for (int i = 1; i < face->num_fixed_sizes; i++)
		if (fabs(face->available_sizes[i].y_ppem / 64.0 - px) < fabs(face->available_sizes[best].y_ppem / 64.0 - px))
			best = i;
	return FT_Select_Size(face, best);
}

// font_metrics gives the face's height above and below the baseline, in
// whole pixels.
void font_metrics(FT_Face face, int *ascent, int *descent) {
	*ascent = (face->size->metrics.ascender + 32) >> 6;
	*descent = (-face->size->metrics.descender + 32) >> 6;
}

// font_render renders c, anti-aliased with light hinting, as FreeType's
// own glyph; with notdef, the face's box for a missing character. It
// returns -1 when the face has no c.
int font_render(FT_Face face, unsigned c, int notdef, glyph_info *g) {
	FT_UInt i = notdef ? 0 : FT_Get_Char_Index(face, c);
	if (!i && !notdef)
		return -1;
	if (FT_Load_Glyph(face, i, FT_LOAD_RENDER | FT_LOAD_TARGET_LIGHT))
		return -1;
	FT_GlyphSlot s = face->glyph;
	g->w = s->bitmap.width;
	g->h = s->bitmap.rows;
	g->left = s->bitmap_left;
	g->top = s->bitmap_top;
	g->advance = s->advance.x;
	if (s->bitmap.pixel_mode != FT_PIXEL_MODE_GRAY && s->bitmap.pixel_mode != FT_PIXEL_MODE_MONO)
		g->w = g->h = 0;
	return 0;
}

// font_copy copies the glyph font_render rendered into dst, w × h bytes of
// coverage.
void font_copy(FT_Face face, unsigned char *dst) {
	FT_Bitmap *b = &face->glyph->bitmap;
	for (unsigned y = 0; y < b->rows; y++) {
		unsigned char *row = b->buffer + (long)y * b->pitch;
		for (unsigned x = 0; x < b->width; x++)
			*dst++ = b->pixel_mode == FT_PIXEL_MODE_MONO ? (row[x >> 3] & (0x80 >> (x & 7)) ? 255 : 0) : row[x];
	}
}
