#include "native.h"
#include <math.h>
#include <mupdf/fitz.h>
#include <mupdf/pdf.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static fz_context *ctx;
static fz_document *doc;
static char message[256];

// Recently used pages stay loaded with their drawing recorded, so moving
// between nearby pages, or from a page's tiles to its text, does not
// interpret the page again.
#define LOADED 8
typedef struct {
  fz_page *page;
  fz_display_list *list;
  int number;
  unsigned long used;
} loaded_page;
static loaded_page loaded[LOADED];
static unsigned long uses;
const char *pdf_error(void) { return message; }
static int failed(void) {
  snprintf(message, sizeof(message), "%s", fz_caught_message(ctx));
  return -1;
}

// pdf_start opens the document and returns its page count, or -2 if it needs
// a password: pdf_unlock then takes one.
int pdf_start(int fd) {
  FILE *file = fdopen(fd, "rb");
  if (!file) {
    snprintf(message, sizeof(message), "invalid PDF descriptor");
    return -1;
  }
  ctx = fz_new_context(NULL, NULL, 64 << 20);
  if (!ctx) {
    snprintf(message, sizeof(message), "MuPDF initialization failed");
    return -1;
  }
  fz_stream *s = NULL;
  fz_var(s);
  int pages = 0;
  fz_try(ctx) {
    s = fz_open_file_ptr_no_close(ctx, file);
    doc = (fz_document *)pdf_open_document_with_stream(ctx, s);
    pages = fz_needs_password(ctx, doc) ? -2 : fz_count_pages(ctx, doc);
  }
  fz_always(ctx) fz_drop_stream(ctx, s);
  fz_catch(ctx) return failed();
  return pages;
}

// pdf_unlock tries a password: the page count if it opens the document, -2 if
// it does not.
int pdf_unlock(const char *password) {
  int pages = -2;
  fz_try(ctx) {
    if (fz_authenticate_password(ctx, doc, password))
      pages = fz_count_pages(ctx, doc);
  }
  fz_catch(ctx) return failed();
  return pages;
}

// load returns page n with its display list, replacing the least recently
// used page if it is not loaded yet.
static loaded_page *load(int n) {
  loaded_page *slot = &loaded[0];
  for (int i = 0; i < LOADED; i++) {
    if (loaded[i].page && loaded[i].number == n) {
      loaded[i].used = ++uses;
      return &loaded[i];
    }
    if (loaded[i].used < slot->used)
      slot = &loaded[i];
  }
  fz_page *page = fz_load_page(ctx, doc, n);
  fz_display_list *list = NULL;
  fz_try(ctx) list = fz_new_display_list_from_page(ctx, page);
  fz_catch(ctx) {
    fz_drop_page(ctx, page);
    fz_rethrow(ctx);
  }
  fz_drop_display_list(ctx, slot->list);
  fz_drop_page(ctx, slot->page);
  *slot = (loaded_page){page, list, n, ++uses};
  return slot;
}
// loaded_page_n returns page n if it is loaded, without loading it.
static loaded_page *loaded_page_n(int n) {
  for (int i = 0; i < LOADED; i++)
    if (loaded[i].page && loaded[i].number == n)
      return &loaded[i];
  return NULL;
}
int pdf_size(int n, float *w, float *h) {
  fz_try(ctx) {
    // Opening the document only needs its page boxes. Loading every page here
    // would also build link and annotation objects before the first frame.
    pdf_obj *obj = pdf_lookup_page_obj(ctx, pdf_specifics(ctx, doc), n);
    fz_rect box;
    fz_matrix transform;
    pdf_page_obj_transform(ctx, obj, &box, &transform);
    fz_rect r = fz_transform_rect(box, transform);
    *w = r.x1 - r.x0;
    *h = r.y1 - r.y0;
  }
  fz_catch(ctx) return failed();
  return 0;
}
// recolor turns a tile dark, as MuPDF's own viewer does: each pixel's
// lightness is turned around and its hue kept, so a red curve stays red. Then
// black becomes the paper color and white the ink color. Pixels are B, G, R,
// A bytes; colors are 0xRRGGBB. Most of a page is white paper, which takes
// one comparison.
static void recolor(unsigned char *p, size_t n, unsigned ink,
                    unsigned paper) {
  // ramp[c][v + 255] is channel c at value v, clamped to 0..255 first.
  unsigned char ramp[3][766];
  for (int c = 0; c < 3; c++) {
    int from = paper >> (8 * c) & 255, to = ink >> (8 * c) & 255;
    for (int v = -255; v <= 510; v++) {
      int x = v < 0 ? 0 : v > 255 ? 255 : v;
      ramp[c][v + 255] = from + (to - from) * x / 255;
    }
  }
  uint32_t white = 0xffffffff, dark = 0xff000000 | paper;
  for (size_t i = 0; i < n; i++, p += 4) {
    uint32_t px;
    memcpy(&px, p, 4);
    if (px == white) {
      memcpy(p, &dark, 4);
      continue;
    }
    int b = p[0], g = p[1], r = p[2];
    int d = 255 - 2 * ((r * 77 + g * 150 + b * 29 + 128) >> 8) + 255;
    p[0] = ramp[0][b + d];
    p[1] = ramp[1][g + d];
    p[2] = ramp[2][r + d];
  }
}
int pdf_tile(int n, float scale, int rotation, int x, int y, int w, int h,
             int dark, unsigned ink, unsigned paper, unsigned char *pixels) {
  fz_pixmap *pix = NULL;
  fz_device *dev = NULL;
  fz_var(pix);
  fz_var(dev);
  fz_try(ctx) {
    loaded_page *page = load(n);
    fz_matrix m = fz_pre_rotate(fz_scale(scale, scale), rotation * 90);
    fz_rect bounds = fz_transform_rect(fz_bound_page(ctx, page->page), m);
    m.e -= bounds.x0;
    m.f -= bounds.y0;
    fz_irect tile = {x, y, x + w, y + h};
    pix = fz_new_pixmap_with_bbox_and_data(ctx, fz_device_bgr(ctx), tile, NULL,
                                           1, pixels);
    fz_clear_pixmap_with_value(ctx, pix, 255);
    dev = fz_new_draw_device(ctx, fz_identity, pix);
    fz_run_display_list(ctx, page->list, dev, m, fz_rect_from_irect(tile),
                        NULL);
    fz_close_device(ctx, dev);
    if (dark)
      recolor(pixels, (size_t)w * h, ink, paper);
  }
  fz_always(ctx) {
    fz_drop_device(ctx, dev);
    fz_drop_pixmap(ctx, pix);
  }
  fz_catch(ctx) return failed();
  return 0;
}
static point local(fz_point p, fz_rect b) {
  return (point){p.x - b.x0, p.y - b.y0};
}
// pdf_text extracts page n's text and links, internal and external. For the search index it skips
// the links, and reads a page that is not loaded in one pass without keeping
// it: indexing every page must not push out the pages being read.
int pdf_text(int n, int search, text_info *out) {
  fz_stext_page *text = NULL;
  fz_link *links = NULL;
  fz_page *own = NULL;
  fz_var(text);
  fz_var(links);
  fz_var(own);
  fz_try(ctx) {
    loaded_page *loaded_n = search ? loaded_page_n(n) : load(n);
    fz_page *page;
    if (loaded_n) {
      page = loaded_n->page;
      text = fz_new_stext_page_from_display_list(ctx, loaded_n->list, NULL);
    } else {
      page = own = fz_load_page(ctx, doc, n);
      text = fz_new_stext_page_from_page(ctx, page, NULL);
    }
    fz_rect bounds = fz_bound_page(ctx, page);
    int cap = 0, line_id = 0;
    for (fz_stext_block *b = text->first_block; b; b = b->next) {
      if (b->type != FZ_STEXT_BLOCK_TEXT)
        continue;
      for (fz_stext_line *line = b->u.t.first_line; line;
           line = line->next, line_id++) {
        for (fz_stext_char *c = line->first_char; c; c = c->next) {
          if (out->n == cap) {
            if (cap >= 131072)
              fz_throw(ctx, FZ_ERROR_LIMIT, "page text exceeds limit");
            cap = cap ? cap * 2 : 256;
            void *p = realloc(out->chars, cap * sizeof(glyph));
            if (!p)
              fz_throw(ctx, FZ_ERROR_SYSTEM, "out of memory");
            out->chars = p;
          }
          fz_quad q = c->quad;
          out->chars[out->n++] =
              (glyph){{local(q.ul, bounds), local(q.ur, bounds),
                       local(q.ll, bounds), local(q.lr, bounds)},
                      c->c,
                      line_id};
        }
      }
    }
    if (!search)
      links = fz_load_links(ctx, page);
    int count = 0;
    for (fz_link *l = links; l; l = l->next)
      if (++count > 16384)
        fz_throw(ctx, FZ_ERROR_LIMIT, "too many links");
    if (count && !(out->links = calloc(count, sizeof(link_info))))
      fz_throw(ctx, FZ_ERROR_SYSTEM, "out of memory");
    for (fz_link *l = links; l; l = l->next) {
      if (!l->uri)
        continue;
      if (fz_is_external_link(ctx, l->uri)) {
        size_t len = strlen(l->uri);
        if (len == 0 || len > 4096 || out->uris_n + len > 1 << 20)
          continue;
        char *p = realloc(out->uris, out->uris_n + len);
        if (!p)
          fz_throw(ctx, FZ_ERROR_SYSTEM, "out of memory");
        out->uris = p;
        memcpy(out->uris + out->uris_n, l->uri, len);
        out->uris_n += len;
        out->links[out->links_n++] =
            (link_info){l->rect.x0 - bounds.x0, l->rect.y0 - bounds.y0,
                        l->rect.x1 - bounds.x0, l->rect.y1 - bounds.y0,
                        -1, 0, 0, (int32_t)len};
        continue;
      }
      float x = 0, y = 0;
      fz_location loc = fz_resolve_link(ctx, doc, l->uri, &x, &y);
      if (loc.page < 0)
        continue;
      int dest = fz_page_number_from_location(ctx, doc, loc);
      out->links[out->links_n++] = (link_info){l->rect.x0 - bounds.x0,
                                               l->rect.y0 - bounds.y0,
                                               l->rect.x1 - bounds.x0,
                                               l->rect.y1 - bounds.y0,
                                               dest,
                                               isfinite(x) ? x : 0,
                                               isfinite(y) ? y : 0,
                                               0};
    }
  }
  fz_always(ctx) {
    fz_drop_stext_page(ctx, text);
    fz_drop_link(ctx, links);
    fz_drop_page(ctx, own);
  }
  fz_catch(ctx) return failed();
  return 0;
}

// walk flattens outline entries depth first. Entries deeper than 32 levels,
// past 65536 entries or 4 MiB of titles are left out.
static void walk(fz_outline *o, int level, outline_info *out) {
  for (; o && level < 32; o = o->next) {
    if (out->n == 65536)
      return;
    if (out->n % 256 == 0) {
      void *p = realloc(out->entries, (out->n + 256) * sizeof(entry_info));
      if (!p)
        fz_throw(ctx, FZ_ERROR_SYSTEM, "out of memory");
      out->entries = p;
    }
    size_t len = o->title ? strlen(o->title) : 0;
    if (len > 1024)
      len = 1024;
    if (out->titles_n + len > 4 << 20)
      return;
    if (len) {
      char *p = realloc(out->titles, out->titles_n + len);
      if (!p)
        fz_throw(ctx, FZ_ERROR_SYSTEM, "out of memory");
      out->titles = p;
      memcpy(out->titles + out->titles_n, o->title, len);
      out->titles_n += len;
    }
    int page = o->page.page < 0 ? -1 : fz_page_number_from_location(ctx, doc, o->page);
    out->entries[out->n++] = (entry_info){level, page, isfinite(o->x) ? o->x : 0,
                                          isfinite(o->y) ? o->y : 0,
                                          (int32_t)len};
    walk(o->down, level + 1, out);
  }
}
// pdf_outline returns the document's outline, flattened.
int pdf_outline(outline_info *out) {
  fz_outline *root = NULL;
  fz_var(root);
  fz_try(ctx) {
    root = fz_load_outline(ctx, doc);
    walk(root, 0, out);
  }
  fz_always(ctx) fz_drop_outline(ctx, root);
  fz_catch(ctx) return failed();
  return 0;
}
