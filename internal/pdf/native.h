#ifndef OKUR_PDF_H
#define OKUR_PDF_H
#include <stddef.h>
#include <stdint.h>
typedef struct {
  float x, y;
} point;
typedef struct {
  point ul, ur, ll, lr;
} quad;
typedef struct {
  quad q;
  int32_t code, line;
} glyph;
// A link to another page has its page and the point there. A link out of the
// document has page -1 and the length of its URI, which follows the links.
typedef struct {
  float x0, y0, x1, y1;
  int32_t page;
  float x, y;
  int32_t uri;
} link_info;
typedef struct {
  glyph *chars;
  int n;
  link_info *links;
  int links_n;
  char *uris;
  int uris_n;
} text_info;
// An outline entry: its depth, page (-1 if none), the point there, and the
// length of its title, which follows the entries.
typedef struct {
  int32_t level, page;
  float x, y;
  int32_t title;
} entry_info;
typedef struct {
  entry_info *entries;
  int n;
  char *titles;
  int titles_n;
} outline_info;
int confine(void);
int mark_close_on_exec(void);
int shared_memory(size_t size);
int pdf_start(int fd);
int pdf_unlock(const char *password);
int pdf_size(int page, float *w, float *h);
int pdf_tile(int page, float scale, int rotation, int x, int y, int w, int h,
             int dark, unsigned ink, unsigned paper, unsigned char *pixels);
int pdf_text(int page, int search, text_info *info);
int pdf_outline(outline_info *info);
const char *pdf_error(void);
#endif
