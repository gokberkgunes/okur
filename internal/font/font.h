#include <ft2build.h>
#include FT_FREETYPE_H

typedef struct {
	int w, h, left, top, advance;
} glyph_info;

double font_match(const char *name, unsigned c, char *file, int len, int *index);
int font_size(FT_Face face, double px);
void font_metrics(FT_Face face, int *ascent, int *descent);
int font_render(FT_Face face, unsigned c, int notdef, glyph_info *g);
void font_copy(FT_Face face, unsigned char *dst);
