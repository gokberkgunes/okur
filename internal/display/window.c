#define _GNU_SOURCE
#include "window.h"
#include "cursor-shape-v1.h"
#include "fractional-scale-v1.h"
#include "primary-selection-unstable-v1.h"
#include "viewporter.h"
#include "xdg-decoration-unstable-v1.h"
#include "xdg-shell.h"
#include <errno.h>
#include <linux/input-event-codes.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>
#include <wayland-client.h>
#include <xkbcommon/xkbcommon.h>

// cursor-shape-v1.c names the interface of a drawing tablet's pen, for a
// request that shapes the pen's cursor. okur never sends it: the linker needs
// only the name, not the tablet protocol's generated code.
const struct wl_interface zwp_tablet_tool_v2_interface = {"zwp_tablet_tool_v2", 1, 0, NULL, 0, NULL};

typedef struct {
  struct wl_buffer *wl;
  uint32_t *pixels;
  int w, h, busy;
} buffer;
// A display, and whether the window is on it.
typedef struct output {
  struct wl_output *wl;
  struct output *next;
  window *w;
  uint32_t name;
  int scale, entered;
} output;
struct window {
  struct wl_display *display;
  struct wl_registry *registry;
  struct wl_compositor *compositor;
  struct wl_shm *shm;
  struct xdg_wm_base *shell;
  struct wl_surface *surface, *cursor;
  struct xdg_surface *xdg;
  struct xdg_toplevel *top;
  struct wl_seat *seat;
  struct wl_pointer *pointer;
  struct wl_keyboard *keyboard;
  struct xkb_context *xkb;
  struct xkb_keymap *map;
  struct xkb_state *keys;
  struct wl_callback *frame;
  struct wl_data_device_manager *manager;
  struct wl_data_device *device;
  struct wl_data_source *source;
  struct zwp_primary_selection_device_manager_v1 *primary_manager;
  struct zwp_primary_selection_device_v1 *primary_device;
  struct zwp_primary_selection_source_v1 *primary_source;
  struct wp_viewporter *viewporter;
  struct wp_viewport *viewport;
  struct wp_fractional_scale_manager_v1 *fractions;
  struct wp_fractional_scale_v1 *fraction;
  struct wp_cursor_shape_manager_v1 *shapes;
  struct wp_cursor_shape_device_v1 *shape_device;
  struct zxdg_decoration_manager_v1 *decorations;
  struct zxdg_toplevel_decoration_v1 *decoration;
  char *copy, *primary;
  // The clipboard as another client offers it, when it holds text, and the
  // offer being announced; each with the text type to ask for.
  struct wl_data_offer *clip, *pending;
  const char *clip_mime, *pending_mime;
  uint32_t serial, entered;
  // The window is width × height surface units; buffers have scale/120
  // pixels per unit, fractional where the compositor supports it.
  int width, height, scale, configured, closed, fullscreen, shape;
  // Keys repeat on the client: rate per second after delay ms.
  int rate, delay, repeating;
  uint32_t repeat_code;
  long long repeat_at;
  double mx, my;
  buffer buffers[2], arrow, *back;
  output *outputs;
};
static char error[180];
const char *window_error(void) { return error; }
static long long now_ms(void) {
  struct timespec t;
  clock_gettime(CLOCK_MONOTONIC, &t);
  return t.tv_sec * 1000LL + t.tv_nsec / 1000000;
}
static int pixels(window *w, int units) {
  return (int)(((long long)units * w->scale + 60) / 120);
}
static double px(window *w, double units) { return units * w->scale / 120; }
static void release(void *d, struct wl_buffer *b) { ((buffer *)d)->busy = 0; }
static const struct wl_buffer_listener buffer_events = {.release = release};
static void discard(buffer *b) {
  if (b->wl)
    wl_buffer_destroy(b->wl);
  if (b->pixels)
    munmap(b->pixels, (size_t)b->w * b->h * 4);
  *b = (buffer){0};
}
static int allocate(window *w, buffer *b, int width, int height,
                    uint32_t format) {
  if (b->w == width && b->h == height)
    return 0;
  discard(b);
  size_t bytes = (size_t)width * height * 4;
  int fd = memfd_create("okur-frame", MFD_CLOEXEC);
  if (fd < 0)
    return -1;
  if (ftruncate(fd, bytes) < 0) {
    close(fd);
    return -1;
  }
  void *data = mmap(NULL, bytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
  if (data == MAP_FAILED) {
    close(fd);
    return -1;
  }
  struct wl_shm_pool *pool = wl_shm_create_pool(w->shm, fd, bytes);
  close(fd);
  b->wl = wl_shm_pool_create_buffer(pool, 0, width, height, width * 4, format);
  wl_shm_pool_destroy(pool);
  b->pixels = data;
  b->w = width;
  b->h = height;
  wl_buffer_add_listener(b->wl, &buffer_events, b);
  return 0;
}
static void frame_done(void *d, struct wl_callback *cb, uint32_t t) {
  window *w = d;
  wl_callback_destroy(cb);
  w->frame = NULL;
}
static const struct wl_callback_listener frame_events = {.done = frame_done};
static void configured(void *d, struct xdg_surface *s, uint32_t serial) {
  window *w = d;
  xdg_surface_ack_configure(s, serial);
  w->configured = 1;
  input(1, 0, 0, 0, 0, 0);
}
static const struct xdg_surface_listener xdg_events = {.configure = configured};
static void sized(void *d, struct xdg_toplevel *t, int32_t x, int32_t y,
                  struct wl_array *states) {
  window *w = d;
  uint32_t *state;
  w->fullscreen = 0;
  wl_array_for_each(state, states) {
    if (*state == XDG_TOPLEVEL_STATE_FULLSCREEN)
      w->fullscreen = 1;
  }
  if (x > 0)
    w->width = x;
  if (y > 0)
    w->height = y;
}
static void closed(void *d, struct xdg_toplevel *t) {
  ((window *)d)->closed = 1;
}
static void bounds(void *d, struct xdg_toplevel *t, int32_t x, int32_t y) {}
static void capabilities(void *d, struct xdg_toplevel *t, struct wl_array *a) {}
static const struct xdg_toplevel_listener top_events = {
    .configure = sized,
    .close = closed,
    .configure_bounds = bounds,
    .wm_capabilities = capabilities};
static void ping(void *d, struct xdg_wm_base *s, uint32_t n) {
  xdg_wm_base_pong(s, n);
}
static const struct xdg_wm_base_listener wm_events = {.ping = ping};
static void decorated(void *d, struct zxdg_toplevel_decoration_v1 *t,
                      uint32_t mode) {}
static const struct zxdg_toplevel_decoration_v1_listener decoration_events = {
    .configure = decorated};
// Before version 6 of the surface, and without fractional scaling, no one
// tells the window its scale: it takes the largest of the displays it is on,
// and keeps the last one while it is on none. Below version 3 a surface cannot
// set a scale.
static void output_scale(window *w) {
  int scale = 0;
  for (output *o = w->outputs; o; o = o->next)
    if (o->entered && o->scale > scale)
      scale = o->scale;
  if (!scale || w->fraction || scale * 120 == w->scale)
    return;
  int version = wl_surface_get_version(w->surface);
  if (version < 3 || version >= 6)
    return;
  w->scale = scale * 120;
  input(1, 0, 0, 0, 0, 0);
}
static void on_output(window *w, struct wl_output *wl, int entered) {
  for (output *o = w->outputs; o; o = o->next)
    if (o->wl == wl)
      o->entered = entered;
  output_scale(w);
}
static void enter_surface(void *d, struct wl_surface *s, struct wl_output *o) {
  on_output(d, o, 1);
}
static void leave_surface(void *d, struct wl_surface *s, struct wl_output *o) {
  on_output(d, o, 0);
}
static void geometry(void *d, struct wl_output *wl, int32_t x, int32_t y,
                     int32_t w, int32_t h, int32_t subpixel, const char *make,
                     const char *model, int32_t transform) {}
static void mode(void *d, struct wl_output *wl, uint32_t flags, int32_t w,
                 int32_t h, int32_t refresh) {}
static void output_done(void *d, struct wl_output *wl) {}
static void output_scaled(void *d, struct wl_output *wl, int32_t scale) {
  output *o = d;
  if (scale >= 1 && scale <= 8) {
    o->scale = scale;
    output_scale(o->w);
  }
}
static const struct wl_output_listener output_events = {
    .geometry = geometry,
    .mode = mode,
    .done = output_done,
    .scale = output_scaled};
static void add_output(window *w, uint32_t name, uint32_t version) {
  output *o = calloc(1, sizeof(*o));
  if (!o)
    return;
  // Version 3 has the scale and the release; 4 adds only names.
  o->wl = wl_registry_bind(w->registry, name, &wl_output_interface,
                           version < 3 ? version : 3);
  o->w = w;
  o->name = name;
  o->scale = 1;
  o->next = w->outputs;
  w->outputs = o;
  wl_output_add_listener(o->wl, &output_events, o);
}
// drop_output unlinks and frees the display at p.
static void drop_output(output **p) {
  output *o = *p;
  *p = o->next;
  if (wl_output_get_version(o->wl) >= 3)
    wl_output_release(o->wl);
  else
    wl_output_destroy(o->wl);
  free(o);
}
// From version 6 of the surface, the compositor asks for a whole scale.
static void preferred_scale(void *d, struct wl_surface *s, int32_t scale) {
  window *w = d;
  if (!w->fraction && scale >= 1 && scale <= 8 && scale * 120 != w->scale) {
    w->scale = scale * 120;
    input(1, 0, 0, 0, 0, 0);
  }
}
static void transform(void *d, struct wl_surface *s, uint32_t t) {}
static const struct wl_surface_listener surface_events = {
    .enter = enter_surface,
    .leave = leave_surface,
    .preferred_buffer_scale = preferred_scale,
    .preferred_buffer_transform = transform};
// With it, the scale comes in 120ths: 180 is 1.5.
static void preferred_fraction(void *d, struct wp_fractional_scale_v1 *f,
                               uint32_t scale) {
  window *w = d;
  if (scale >= 120 && scale <= 960 && (int)scale != w->scale) {
    w->scale = scale;
    input(1, 0, 0, 0, 0, 0);
  }
}
static const struct wp_fractional_scale_v1_listener fraction_events = {
    .preferred_scale = preferred_fraction};
static int mods(window *w) {
  if (!w->keys)
    return 0;
  return (xkb_state_mod_name_is_active(w->keys, XKB_MOD_NAME_CTRL,
                                       XKB_STATE_MODS_EFFECTIVE) > 0) |
         ((xkb_state_mod_name_is_active(w->keys, XKB_MOD_NAME_SHIFT,
                                        XKB_STATE_MODS_EFFECTIVE) > 0)
          << 1) |
         ((xkb_state_mod_name_is_active(w->keys, XKB_MOD_NAME_ALT,
                                       XKB_STATE_MODS_EFFECTIVE) > 0) << 2) |
         ((xkb_state_mod_name_is_active(w->keys, XKB_MOD_NAME_LOGO,
                                       XKB_STATE_MODS_EFFECTIVE) > 0) << 3);
}
static const uint32_t shapes[] = {WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_DEFAULT,
                                  WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_POINTER,
                                  WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_TEXT,
                                  WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_CROSSHAIR};
static void enter(void *d, struct wl_pointer *p, uint32_t serial,
                  struct wl_surface *s, wl_fixed_t x, wl_fixed_t y) {
  window *w = d;
  w->entered = serial;
  w->mx = wl_fixed_to_double(x);
  w->my = wl_fixed_to_double(y);
  input(2, 0, px(w, w->mx), px(w, w->my), mods(w), 0);
  // The compositor draws the cursor from the user's theme where it can.
  if (w->shape_device) {
    wp_cursor_shape_device_v1_set_shape(w->shape_device, serial,
                                        shapes[w->shape]);
    return;
  }
  if (!w->cursor) {
    w->cursor = wl_compositor_create_surface(w->compositor);
    if (allocate(w, &w->arrow, 16, 20, WL_SHM_FORMAT_ARGB8888) == 0) {
      for (int row = 0; row < 17; row++)
        for (int col = 0; col <= row / 2; col++)
          w->arrow.pixels[row * 16 + col] =
              (col == 0 || col == row / 2 || row == 16) ? 0xff181818
                                                        : 0xffffffff;
      wl_surface_attach(w->cursor, w->arrow.wl, 0, 0);
      wl_surface_damage(w->cursor, 0, 0, 16, 20);
      wl_surface_commit(w->cursor);
    }
  }
  wl_pointer_set_cursor(p, serial, w->cursor, 0, 0);
}
static void leave(void *d, struct wl_pointer *p, uint32_t serial,
                  struct wl_surface *s) {
  ((window *)d)->entered = 0;
  input(7, 0, 0, 0, 0, 0);
}
static void motion(void *d, struct wl_pointer *p, uint32_t time, wl_fixed_t x,
                   wl_fixed_t y) {
  window *w = d;
  w->mx = wl_fixed_to_double(x);
  w->my = wl_fixed_to_double(y);
  input(2, 0, px(w, w->mx), px(w, w->my), mods(w), 0);
}
static void button(void *d, struct wl_pointer *p, uint32_t serial,
                   uint32_t time, uint32_t key, uint32_t state) {
  window *w = d;
  w->serial = serial;
  input(state ? 3 : 4, key, px(w, w->mx), px(w, w->my), mods(w), 0);
}
static void axis(void *d, struct wl_pointer *p, uint32_t time, uint32_t dir,
                 wl_fixed_t value) {
  window *w = d;
  input(5, dir, px(w, wl_fixed_to_double(value)), 0, mods(w), 0);
}
// Scrolling uses the axis events alone, in surface units, for wheels and
// touchpads alike; the rest of a frame adds nothing okur needs.
static void pointer_frame(void *d, struct wl_pointer *p) {}
static void axis_source(void *d, struct wl_pointer *p, uint32_t source) {}
static void axis_stop(void *d, struct wl_pointer *p, uint32_t time,
                      uint32_t axis) {}
static void axis_steps(void *d, struct wl_pointer *p, uint32_t axis,
                       int32_t steps) {}
static void axis_direction(void *d, struct wl_pointer *p, uint32_t axis,
                           uint32_t direction) {}
static const struct wl_pointer_listener pointer_events = {
    .enter = enter,
    .leave = leave,
    .motion = motion,
    .button = button,
    .axis = axis,
    .frame = pointer_frame,
    .axis_source = axis_source,
    .axis_stop = axis_stop,
    .axis_discrete = axis_steps,
    .axis_value120 = axis_steps,
    .axis_relative_direction = axis_direction};
static void keymap(void *d, struct wl_keyboard *k, uint32_t format, int fd,
                   uint32_t n) {
  window *w = d;
  w->repeating = 0;
  if (format == WL_KEYBOARD_KEYMAP_FORMAT_XKB_V1 && n > 1 && n < 16 << 20) {
    char *data = mmap(NULL, n, PROT_READ, MAP_PRIVATE, fd, 0);
    if (data != MAP_FAILED) {
      struct xkb_keymap *m = xkb_keymap_new_from_buffer(
          w->xkb, data, n - 1, XKB_KEYMAP_FORMAT_TEXT_V1, 0);
      munmap(data, n);
      if (m) {
        xkb_state_unref(w->keys);
        xkb_keymap_unref(w->map);
        w->map = m;
        w->keys = xkb_state_new(m);
      }
    }
  }
  close(fd);
}
static void key_enter(void *d, struct wl_keyboard *k, uint32_t serial,
                      struct wl_surface *s, struct wl_array *a) {}
static void key_leave(void *d, struct wl_keyboard *k, uint32_t serial,
                      struct wl_surface *s) {
  ((window *)d)->repeating = 0;
}
// press reports a key with the character it types, if any: keysyms alone do
// not give Turkish ğ, ı or ş as Unicode.
static void press(window *w, uint32_t code) {
  input(6, xkb_state_key_get_one_sym(w->keys, code + 8), px(w, w->mx),
        px(w, w->my), mods(w), xkb_state_key_get_utf32(w->keys, code + 8));
}
// A held key repeats as the compositor's repeat_info says. From version 10
// the compositor may send the repeats itself, as state 2.
static void key(void *d, struct wl_keyboard *k, uint32_t serial, uint32_t time,
                uint32_t code, uint32_t state) {
  window *w = d;
  w->serial = serial;
  if (!w->keys)
    return;
  if (state == WL_KEYBOARD_KEY_STATE_RELEASED) {
    if (w->repeating && code == w->repeat_code)
      w->repeating = 0;
    return;
  }
  press(w, code);
  if (state == WL_KEYBOARD_KEY_STATE_PRESSED) {
    w->repeating = w->rate > 0 && xkb_keymap_key_repeats(w->map, code + 8);
    w->repeat_code = code;
    w->repeat_at = now_ms() + w->delay;
  }
}
static void modifiers(void *d, struct wl_keyboard *k, uint32_t s, uint32_t dep,
                      uint32_t lat, uint32_t lock, uint32_t group) {
  window *w = d;
  if (w->keys)
    xkb_state_update_mask(w->keys, dep, lat, lock, 0, 0, group);
}
static void repeat_info(void *d, struct wl_keyboard *k, int32_t rate,
                        int32_t delay) {
  window *w = d;
  w->rate = rate > 0 && rate <= 1000 ? rate : 0;
  w->delay = delay >= 0 && delay <= 10000 ? delay : 600;
  if (!w->rate)
    w->repeating = 0;
}
static const struct wl_keyboard_listener keyboard_events = {
    .keymap = keymap,
    .enter = key_enter,
    .leave = key_leave,
    .key = key,
    .modifiers = modifiers,
    .repeat_info = repeat_info};
// Release requests came with version 3 of the seat.
static void drop_pointer(struct wl_pointer *p) {
  if (wl_pointer_get_version(p) >= 3)
    wl_pointer_release(p);
  else
    wl_pointer_destroy(p);
}
static void drop_keyboard(struct wl_keyboard *k) {
  if (wl_keyboard_get_version(k) >= 3)
    wl_keyboard_release(k);
  else
    wl_keyboard_destroy(k);
}
static void caps(void *d, struct wl_seat *s, uint32_t cap) {
  window *w = d;
  if ((cap & WL_SEAT_CAPABILITY_POINTER) && !w->pointer) {
    w->pointer = wl_seat_get_pointer(s);
    wl_pointer_add_listener(w->pointer, &pointer_events, w);
    if (w->shapes)
      w->shape_device =
          wp_cursor_shape_manager_v1_get_pointer(w->shapes, w->pointer);
  }
  if (!(cap & WL_SEAT_CAPABILITY_POINTER) && w->pointer) {
    if (w->shape_device)
      wp_cursor_shape_device_v1_destroy(w->shape_device);
    w->shape_device = NULL;
    drop_pointer(w->pointer);
    w->pointer = NULL;
  }
  if ((cap & WL_SEAT_CAPABILITY_KEYBOARD) && !w->keyboard) {
    w->keyboard = wl_seat_get_keyboard(s);
    wl_keyboard_add_listener(w->keyboard, &keyboard_events, w);
  }
  if (!(cap & WL_SEAT_CAPABILITY_KEYBOARD) && w->keyboard) {
    drop_keyboard(w->keyboard);
    w->keyboard = NULL;
    w->repeating = 0;
  }
}
static void seat_name(void *d, struct wl_seat *s, const char *name) {}
static const struct wl_seat_listener seat_events = {.capabilities = caps,
                                                    .name = seat_name};
static void registry(void *d, struct wl_registry *r, uint32_t name,
                     const char *iface, uint32_t v) {
  window *w = d;
#define BIND(member, interface, maxver)                                        \
  if (!w->member && !strcmp(iface, interface.name))                            \
  w->member = wl_registry_bind(r, name, &interface, v < maxver ? v : maxver)
  BIND(compositor, wl_compositor_interface, 6);
  BIND(shm, wl_shm_interface, 1);
  BIND(shell, xdg_wm_base_interface, 7);
  BIND(manager, wl_data_device_manager_interface, 3);
  BIND(primary_manager, zwp_primary_selection_device_manager_v1_interface, 1);
  BIND(viewporter, wp_viewporter_interface, 1);
  BIND(fractions, wp_fractional_scale_manager_v1_interface, 1);
  BIND(shapes, wp_cursor_shape_manager_v1_interface, 1);
  BIND(decorations, zxdg_decoration_manager_v1_interface, 1);
  // Version 10 adds keys the compositor repeats. Not 11: its pointer warps
  // need newer headers and okur has no use for them.
  if (!w->seat && !strcmp(iface, "wl_seat")) {
    w->seat = wl_registry_bind(r, name, &wl_seat_interface, v < 10 ? v : 10);
    wl_seat_add_listener(w->seat, &seat_events, w);
  }
  if (!strcmp(iface, "wl_output"))
    add_output(w, name, v);
}
static void removed(void *d, struct wl_registry *r, uint32_t n) {
  window *w = d;
  for (output **p = &w->outputs; *p; p = &(*p)->next)
    if ((*p)->name == n) {
      drop_output(p);
      output_scale(w);
      return;
    }
}
static const struct wl_registry_listener registry_events = {
    .global = registry, .global_remove = removed};
static int text_mime(const char *mime) {
  return !strcmp(mime, "text/plain;charset=utf-8") ||
         !strcmp(mime, "text/plain") || !strcmp(mime, "UTF8_STRING");
}
// Transfer through Go on a background goroutine so a stalled receiver cannot
// freeze input.
extern void clipboard_send(int fd, char *text);
static void target(void *d, struct wl_data_source *s, const char *mime) {}
static void send_copy(void *d, struct wl_data_source *s, const char *mime,
                      int fd) {
  window *w = d;
  if (w->copy && text_mime(mime)) {
    clipboard_send(fd, w->copy);
    return;
  }
  close(fd);
}
static void cancel_copy(void *d, struct wl_data_source *s) {
  window *w = d;
  if (w->source == s) {
    w->source = NULL;
    free(w->copy);
    w->copy = NULL;
  }
  wl_data_source_destroy(s);
}
static void source_void(void *d, struct wl_data_source *s) {}
static void source_action(void *d, struct wl_data_source *s, uint32_t a) {}
static const struct wl_data_source_listener source_events = {
    .target = target,
    .send = send_copy,
    .cancelled = cancel_copy,
    .dnd_drop_performed = source_void,
    .dnd_finished = source_void,
    .action = source_action};
static int set_text(char **slot, const char *text) {
  free(*slot);
  *slot = strdup(text);
  return *slot ? 0 : -1;
}
int window_copy(window *w, const char *text) {
  if (!w->manager || !w->device || !w->serial)
    return -1;
  if (w->source)
    wl_data_source_destroy(w->source);
  w->source = NULL;
  if (set_text(&w->copy, text) < 0)
    return -1;
  w->source = wl_data_device_manager_create_data_source(w->manager);
  wl_data_source_add_listener(w->source, &source_events, w);
  wl_data_source_offer(w->source, "text/plain;charset=utf-8");
  wl_data_source_offer(w->source, "text/plain");
  wl_data_source_offer(w->source, "UTF8_STRING");
  wl_data_device_set_selection(w->device, w->source, w->serial);
  return 0;
}
static void send_primary(void *d, struct zwp_primary_selection_source_v1 *s,
                         const char *mime, int32_t fd) {
  window *w = d;
  if (w->primary && text_mime(mime)) {
    clipboard_send(fd, w->primary);
    return;
  }
  close(fd);
}
static void cancel_primary(void *d, struct zwp_primary_selection_source_v1 *s) {
  window *w = d;
  if (w->primary_source == s) {
    w->primary_source = NULL;
    free(w->primary);
    w->primary = NULL;
  }
  zwp_primary_selection_source_v1_destroy(s);
}
static const struct zwp_primary_selection_source_v1_listener primary_events = {
    .send = send_primary, .cancelled = cancel_primary};
// window_own_copy is the text okur put on the clipboard, while it is still
// there: asking the compositor for it would wait on okur itself.
const char *window_own_copy(window *w) { return w->source ? w->copy : NULL; }
// window_paste asks the clipboard's owner to write its text into fd: -1 if
// the clipboard holds no text.
int window_paste(window *w, int fd) {
  if (!w->clip)
    return -1;
  wl_data_offer_receive(w->clip, w->clip_mime, fd);
  wl_display_flush(w->display);
  return 0;
}
// window_select offers text as the primary selection, which a middle click
// pastes elsewhere, as selecting does on X11 and in zathura.
int window_select(window *w, const char *text) {
  if (!w->primary_manager || !w->primary_device || !w->serial)
    return -1;
  if (w->primary_source)
    zwp_primary_selection_source_v1_destroy(w->primary_source);
  w->primary_source = NULL;
  if (set_text(&w->primary, text) < 0)
    return -1;
  w->primary_source =
      zwp_primary_selection_device_manager_v1_create_source(w->primary_manager);
  zwp_primary_selection_source_v1_add_listener(w->primary_source,
                                               &primary_events, w);
  zwp_primary_selection_source_v1_offer(w->primary_source,
                                        "text/plain;charset=utf-8");
  zwp_primary_selection_source_v1_offer(w->primary_source, "text/plain");
  zwp_primary_selection_source_v1_offer(w->primary_source, "UTF8_STRING");
  zwp_primary_selection_device_v1_set_selection(w->primary_device,
                                                w->primary_source, w->serial);
  return 0;
}
// Of the clipboard's offers, okur keeps the last one with text, for
// window_paste. Drag and drop offers are dropped.
static void offer_mime(void *d, struct wl_data_offer *o, const char *m) {
  window *w = d;
  if (o != w->pending)
    return;
  // UTF-8 first, then the X11 name for it, then plain text.
  static const char *ranked[] = {"text/plain;charset=utf-8", "UTF8_STRING",
                                 "text/plain"};
  for (int i = 0; i < 3; i++) {
    if (!strcmp(m, ranked[i])) {
      for (int j = 0; j < i; j++)
        if (w->pending_mime == ranked[j])
          return;
      w->pending_mime = ranked[i];
      return;
    }
  }
}
static void offer_action(void *d, struct wl_data_offer *o, uint32_t a) {}
static const struct wl_data_offer_listener offer_events = {
    .offer = offer_mime, .source_actions = offer_action, .action = offer_action};
static void offer(void *d, struct wl_data_device *dev,
                  struct wl_data_offer *o) {
  window *w = d;
  w->pending = o;
  w->pending_mime = NULL;
  wl_data_offer_add_listener(o, &offer_events, w);
}
static void selection(void *d, struct wl_data_device *dev,
                      struct wl_data_offer *o) {
  window *w = d;
  if (w->clip && w->clip != o)
    wl_data_offer_destroy(w->clip);
  w->clip = NULL;
  if (o && o == w->pending && w->pending_mime) {
    w->clip = o;
    w->clip_mime = w->pending_mime;
  } else if (o) {
    wl_data_offer_destroy(o);
  }
  w->pending = NULL;
}
static void drag_enter(void *d, struct wl_data_device *dev, uint32_t s,
                       struct wl_surface *sf, wl_fixed_t x, wl_fixed_t y,
                       struct wl_data_offer *o) {
  window *w = d;
  if (o == w->pending)
    w->pending = NULL;
  if (o)
    wl_data_offer_destroy(o);
}
static void drag_void(void *d, struct wl_data_device *dev) {}
static void drag_motion(void *d, struct wl_data_device *dev, uint32_t t,
                        wl_fixed_t x, wl_fixed_t y) {}
static const struct wl_data_device_listener device_events = {
    .data_offer = offer,
    .enter = drag_enter,
    .leave = drag_void,
    .motion = drag_motion,
    .drop = drag_void,
    .selection = selection};
static void primary_mime(void *d, struct zwp_primary_selection_offer_v1 *o,
                         const char *m) {}
static const struct zwp_primary_selection_offer_v1_listener
    primary_offer_events = {.offer = primary_mime};
static void primary_offer(void *d, struct zwp_primary_selection_device_v1 *dev,
                          struct zwp_primary_selection_offer_v1 *o) {
  zwp_primary_selection_offer_v1_add_listener(o, &primary_offer_events, NULL);
}
static void primary_selection(void *d,
                              struct zwp_primary_selection_device_v1 *dev,
                              struct zwp_primary_selection_offer_v1 *o) {
  if (o)
    zwp_primary_selection_offer_v1_destroy(o);
}
static const struct zwp_primary_selection_device_v1_listener
    primary_device_events = {.data_offer = primary_offer,
                             .selection = primary_selection};
window *window_open(char *title) {
  window *w = calloc(1, sizeof(*w));
  if (!w)
    return NULL;
  w->width = 900;
  w->height = 760;
  w->scale = 120;
  w->rate = 25;
  w->delay = 600;
  w->display = wl_display_connect(NULL);
  if (!w->display) {
    snprintf(error, sizeof(error), "connect to Wayland: %s", strerror(errno));
    goto fail;
  }
  w->registry = wl_display_get_registry(w->display);
  wl_registry_add_listener(w->registry, &registry_events, w);
  if (wl_display_roundtrip(w->display) < 0 || !w->shell || !w->shm ||
      !w->compositor) {
    snprintf(error, sizeof(error),
             "Wayland requires xdg-shell, wl_shm and wl_compositor");
    goto fail;
  }
  w->xkb = xkb_context_new(XKB_CONTEXT_NO_FLAGS);
  if (!w->xkb)
    goto fail;
  xdg_wm_base_add_listener(w->shell, &wm_events, w);
  if (w->seat && w->manager) {
    w->device = wl_data_device_manager_get_data_device(w->manager, w->seat);
    wl_data_device_add_listener(w->device, &device_events, w);
  }
  if (w->seat && w->primary_manager) {
    w->primary_device = zwp_primary_selection_device_manager_v1_get_device(
        w->primary_manager, w->seat);
    zwp_primary_selection_device_v1_add_listener(w->primary_device,
                                                 &primary_device_events, w);
  }
  w->surface = wl_compositor_create_surface(w->compositor);
  wl_surface_add_listener(w->surface, &surface_events, w);
  // Fractional scaling draws buffers at the exact scale, and the viewport
  // shows them at the window's size.
  if (w->fractions && w->viewporter) {
    w->viewport = wp_viewporter_get_viewport(w->viewporter, w->surface);
    w->fraction = wp_fractional_scale_manager_v1_get_fractional_scale(
        w->fractions, w->surface);
    wp_fractional_scale_v1_add_listener(w->fraction, &fraction_events, w);
  }
  w->xdg = xdg_wm_base_get_xdg_surface(w->shell, w->surface);
  xdg_surface_add_listener(w->xdg, &xdg_events, w);
  w->top = xdg_surface_get_toplevel(w->xdg);
  xdg_toplevel_add_listener(w->top, &top_events, w);
  xdg_toplevel_set_title(w->top, title);
  xdg_toplevel_set_app_id(w->top, "okur");
  // Where the compositor draws window borders, it draws okur's.
  if (w->decorations) {
    w->decoration =
        zxdg_decoration_manager_v1_get_toplevel_decoration(w->decorations,
                                                           w->top);
    zxdg_toplevel_decoration_v1_add_listener(w->decoration, &decoration_events,
                                             w);
    zxdg_toplevel_decoration_v1_set_mode(
        w->decoration, ZXDG_TOPLEVEL_DECORATION_V1_MODE_SERVER_SIDE);
  }
  wl_surface_commit(w->surface);
  return w;
fail:
  window_close(w);
  return NULL;
}
int window_poll(window *w, int wake) {
  if (w->closed)
    return 0;
  int flush = wl_display_flush(w->display);
  if (flush < 0 && errno != EAGAIN)
    return -1;
  struct pollfd fds[2] = {
      {wl_display_get_fd(w->display), POLLIN | (flush < 0 ? POLLOUT : 0), 0},
      {wake, POLLIN, 0}};
  int timeout = -1;
  if (w->repeating) {
    long long left = w->repeat_at - now_ms();
    timeout = left < 0 ? 0 : left > 10000 ? 10000 : (int)left;
  }
  int rc = poll(fds, 2, timeout);
  if (rc < 0)
    return errno == EINTR ? 1 : -1;
  if (fds[1].revents & POLLIN) {
    char bytes[64];
    (void)read(wake, bytes, sizeof(bytes));
  }
  if (fds[0].revents & (POLLERR | POLLHUP | POLLNVAL))
    return -1;
  if ((fds[0].revents & POLLIN) && wl_display_dispatch(w->display) < 0)
    return -1;
  // One repeat per wakeup: a busy frame delays repeats, never piles them up.
  long long now = now_ms();
  if (w->repeating && w->keys && now >= w->repeat_at) {
    press(w, w->repeat_code);
    w->repeat_at += 1000 / w->rate;
    if (w->repeat_at <= now)
      w->repeat_at = now + 1000 / w->rate;
  }
  return w->closed ? 0 : 1;
}
uint32_t *window_pixels(window *w, int *width, int *height, int *scale) {
  if (w->frame || !w->configured)
    return NULL;
  int64_t x = pixels(w, w->width), y = pixels(w, w->height);
  if (x < 1 || y < 1 || x > 16384 || y > 16384 || x * y > 32 * 1024 * 1024) {
    w->closed = 1;
    snprintf(error, sizeof(error), "window exceeds framebuffer limit");
    return NULL;
  }
  for (int i = 0; i < 2; i++)
    if (!w->buffers[i].busy) {
      buffer *b = &w->buffers[i];
      if (allocate(w, b, x, y, WL_SHM_FORMAT_XRGB8888) < 0) {
        w->closed = 1;
        snprintf(error, sizeof(error), "allocate framebuffer: %s",
                 strerror(errno));
        return NULL;
      }
      w->back = b;
      *width = x;
      *height = y;
      *scale = w->scale;
      return b->pixels;
    }
  return NULL;
}
void window_title(window *w, const char *title) {
  xdg_toplevel_set_title(w->top, title);
}
void window_toggle_fullscreen(window *w) {
  if (w->fullscreen)
    xdg_toplevel_unset_fullscreen(w->top);
  else
    xdg_toplevel_set_fullscreen(w->top, NULL);
}
void window_cursor(window *w, int shape) {
  if (shape < 0 || shape >= (int)(sizeof(shapes) / sizeof(shapes[0])) ||
      shape == w->shape)
    return;
  w->shape = shape;
  if (w->shape_device && w->entered)
    wp_cursor_shape_device_v1_set_shape(w->shape_device, w->entered,
                                        shapes[shape]);
}
void window_present(window *w) {
  buffer *b = w->back;
  b->busy = 1;
  if (w->viewport)
    wp_viewport_set_destination(w->viewport, w->width, w->height);
  else if (wl_surface_get_version(w->surface) >= 3)
    wl_surface_set_buffer_scale(w->surface, w->scale / 120);
  wl_surface_attach(w->surface, b->wl, 0, 0);
  if (wl_surface_get_version(w->surface) >= 4)
    wl_surface_damage_buffer(w->surface, 0, 0, b->w, b->h);
  else
    wl_surface_damage(w->surface, 0, 0, w->width, w->height);
  w->frame = wl_surface_frame(w->surface);
  wl_callback_add_listener(w->frame, &frame_events, w);
  wl_surface_commit(w->surface);
}
void window_close(window *w) {
  if (!w)
    return;
  if (w->frame)
    wl_callback_destroy(w->frame);
  discard(&w->buffers[0]);
  discard(&w->buffers[1]);
  discard(&w->arrow);
  if (w->clip)
    wl_data_offer_destroy(w->clip);
  if (w->source)
    wl_data_source_destroy(w->source);
  free(w->copy);
  if (w->device && wl_data_device_get_version(w->device) >= 2)
    wl_data_device_release(w->device);
  else if (w->device)
    wl_data_device_destroy(w->device);
  if (w->manager)
    wl_data_device_manager_destroy(w->manager);
  if (w->primary_source)
    zwp_primary_selection_source_v1_destroy(w->primary_source);
  free(w->primary);
  if (w->primary_device)
    zwp_primary_selection_device_v1_destroy(w->primary_device);
  if (w->primary_manager)
    zwp_primary_selection_device_manager_v1_destroy(w->primary_manager);
  if (w->shape_device)
    wp_cursor_shape_device_v1_destroy(w->shape_device);
  if (w->shapes)
    wp_cursor_shape_manager_v1_destroy(w->shapes);
  if (w->pointer)
    drop_pointer(w->pointer);
  if (w->keyboard)
    drop_keyboard(w->keyboard);
  if (w->seat && wl_seat_get_version(w->seat) >= 5)
    wl_seat_release(w->seat);
  else if (w->seat)
    wl_seat_destroy(w->seat);
  if (w->cursor)
    wl_surface_destroy(w->cursor);
  if (w->decoration)
    zxdg_toplevel_decoration_v1_destroy(w->decoration);
  if (w->decorations)
    zxdg_decoration_manager_v1_destroy(w->decorations);
  if (w->top)
    xdg_toplevel_destroy(w->top);
  if (w->xdg)
    xdg_surface_destroy(w->xdg);
  if (w->fraction)
    wp_fractional_scale_v1_destroy(w->fraction);
  if (w->fractions)
    wp_fractional_scale_manager_v1_destroy(w->fractions);
  if (w->viewport)
    wp_viewport_destroy(w->viewport);
  if (w->viewporter)
    wp_viewporter_destroy(w->viewporter);
  if (w->surface)
    wl_surface_destroy(w->surface);
  while (w->outputs)
    drop_output(&w->outputs);
  if (w->shell)
    xdg_wm_base_destroy(w->shell);
  if (w->shm)
    wl_shm_destroy(w->shm);
  if (w->compositor)
    wl_compositor_destroy(w->compositor);
  if (w->registry)
    wl_registry_destroy(w->registry);
  xkb_state_unref(w->keys);
  xkb_keymap_unref(w->map);
  xkb_context_unref(w->xkb);
  if (w->display)
    wl_display_disconnect(w->display);
  free(w);
}
