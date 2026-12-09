#define _GNU_SOURCE
#include "window.h"
#include "xdg-shell.h"
#include <errno.h>
#include <linux/input-event-codes.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <wayland-client.h>
#include <xkbcommon/xkbcommon.h>

typedef struct {
  struct wl_buffer *wl;
  uint32_t *pixels;
  int w, h, busy;
} buffer;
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
  char *copy;
  uint32_t serial;
  int width, height, scale, configured, closed, fullscreen;
  double mx, my;
  buffer buffers[2], arrow, *back;
};
static char error[180];
const char *window_error(void) { return error; }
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
  input(1, 0, 0, 0, 0);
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
static const struct xdg_toplevel_listener top_events = {.configure = sized,
                                                        .close = closed};
static void ping(void *d, struct xdg_wm_base *s, uint32_t n) {
  xdg_wm_base_pong(s, n);
}
static const struct xdg_wm_base_listener wm_events = {.ping = ping};
static void enter_surface(void *d, struct wl_surface *s, struct wl_output *o) {}
static void preferred_scale(void *d, struct wl_surface *s, int32_t scale) {
  window *w = d;
  if (scale >= 1 && scale <= 8) {
    w->scale = scale;
    input(1, 0, 0, 0, 0);
  }
}
static void transform(void *d, struct wl_surface *s, uint32_t t) {}
static const struct wl_surface_listener surface_events = {
    .enter = enter_surface,
    .leave = enter_surface,
    .preferred_buffer_scale = preferred_scale,
    .preferred_buffer_transform = transform};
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
static void enter(void *d, struct wl_pointer *p, uint32_t serial,
                  struct wl_surface *s, wl_fixed_t x, wl_fixed_t y) {
  window *w = d;
  w->mx = wl_fixed_to_double(x);
  w->my = wl_fixed_to_double(y);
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
                  struct wl_surface *s) {}
static void motion(void *d, struct wl_pointer *p, uint32_t time, wl_fixed_t x,
                   wl_fixed_t y) {
  window *w = d;
  w->mx = wl_fixed_to_double(x);
  w->my = wl_fixed_to_double(y);
  input(2, 0, w->mx * w->scale, w->my * w->scale, mods(w));
}
static void button(void *d, struct wl_pointer *p, uint32_t serial,
                   uint32_t time, uint32_t key, uint32_t state) {
  window *w = d;
  w->serial = serial;
  input(state ? 3 : 4, key, w->mx * w->scale, w->my * w->scale, mods(w));
}
static void axis(void *d, struct wl_pointer *p, uint32_t time, uint32_t dir,
                 wl_fixed_t value) {
  window *w = d;
  input(5, dir, wl_fixed_to_double(value) * w->scale, 0, mods(w));
}
static const struct wl_pointer_listener pointer_events = {.enter = enter,
                                                          .leave = leave,
                                                          .motion = motion,
                                                          .button = button,
                                                          .axis = axis};
static void keymap(void *d, struct wl_keyboard *k, uint32_t format, int fd,
                   uint32_t n) {
  window *w = d;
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
                      struct wl_surface *s) {}
static void key(void *d, struct wl_keyboard *k, uint32_t serial, uint32_t time,
                uint32_t code, uint32_t state) {
  window *w = d;
  w->serial = serial;
  if (state && w->keys)
    input(6, xkb_state_key_get_one_sym(w->keys, code + 8), w->mx * w->scale,
          w->my * w->scale, mods(w));
}
static void modifiers(void *d, struct wl_keyboard *k, uint32_t s, uint32_t dep,
                      uint32_t lat, uint32_t lock, uint32_t group) {
  window *w = d;
  if (w->keys)
    xkb_state_update_mask(w->keys, dep, lat, lock, 0, 0, group);
}
static const struct wl_keyboard_listener keyboard_events = {.keymap = keymap,
                                                            .enter = key_enter,
                                                            .leave = key_leave,
                                                            .key = key,
                                                            .modifiers =
                                                                modifiers};
static void caps(void *d, struct wl_seat *s, uint32_t cap) {
  window *w = d;
  if ((cap & WL_SEAT_CAPABILITY_POINTER) && !w->pointer) {
    w->pointer = wl_seat_get_pointer(s);
    wl_pointer_add_listener(w->pointer, &pointer_events, w);
  }
  if (!(cap & WL_SEAT_CAPABILITY_POINTER) && w->pointer) {
    wl_pointer_destroy(w->pointer);
    w->pointer = NULL;
  }
  if ((cap & WL_SEAT_CAPABILITY_KEYBOARD) && !w->keyboard) {
    w->keyboard = wl_seat_get_keyboard(s);
    wl_keyboard_add_listener(w->keyboard, &keyboard_events, w);
  }
  if (!(cap & WL_SEAT_CAPABILITY_KEYBOARD) && w->keyboard) {
    wl_keyboard_destroy(w->keyboard);
    w->keyboard = NULL;
  }
}
static const struct wl_seat_listener seat_events = {.capabilities = caps};
static void registry(void *d, struct wl_registry *r, uint32_t name,
                     const char *iface, uint32_t v) {
  window *w = d;
#define BIND(member, interface, maxver)                                        \
  if (!w->member && !strcmp(iface, interface.name))                            \
  w->member = wl_registry_bind(r, name, &interface, v < maxver ? v : maxver)
  BIND(compositor, wl_compositor_interface, 6);
  BIND(shm, wl_shm_interface, 1);
  BIND(shell, xdg_wm_base_interface, 1);
  BIND(manager, wl_data_device_manager_interface, 1);
  if (!w->seat && !strcmp(iface, "wl_seat")) {
    w->seat = wl_registry_bind(r, name, &wl_seat_interface, 1);
    wl_seat_add_listener(w->seat, &seat_events, w);
  }
}
static void removed(void *d, struct wl_registry *r, uint32_t n) {}
static const struct wl_registry_listener registry_events = {
    .global = registry, .global_remove = removed};
static void target(void *d, struct wl_data_source *s, const char *mime) {}
static void send_copy(void *d, struct wl_data_source *s, const char *mime,
                      int fd) {
  window *w = d;
  if (w->copy && (!strcmp(mime, "text/plain;charset=utf-8") ||
                  !strcmp(mime, "text/plain"))) {
    // Transfer through Go on a background goroutine so a stalled receiver
    // cannot freeze input.
    extern void clipboard_send(int fd, char *text);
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
static const struct wl_data_source_listener source_events = {
    .target = target, .send = send_copy, .cancelled = cancel_copy};
int window_copy(window *w, const char *text) {
  if (!w->manager || !w->device || !w->serial)
    return -1;
  if (w->source)
    wl_data_source_destroy(w->source);
  free(w->copy);
  w->copy = strdup(text);
  if (!w->copy)
    return -1;
  w->source = wl_data_device_manager_create_data_source(w->manager);
  wl_data_source_add_listener(w->source, &source_events, w);
  wl_data_source_offer(w->source, "text/plain;charset=utf-8");
  wl_data_source_offer(w->source, "text/plain");
  wl_data_device_set_selection(w->device, w->source, w->serial);
  return 0;
}
static void offer_mime(void *d, struct wl_data_offer *o, const char *m) {}
static const struct wl_data_offer_listener offer_events = {.offer = offer_mime};
static void offer(void *d, struct wl_data_device *dev,
                  struct wl_data_offer *o) {
  wl_data_offer_add_listener(o, &offer_events, NULL);
}
static void selection(void *d, struct wl_data_device *dev,
                      struct wl_data_offer *o) {
  if (o)
    wl_data_offer_destroy(o);
}
static void drag_enter(void *d, struct wl_data_device *dev, uint32_t s,
                       struct wl_surface *sf, wl_fixed_t x, wl_fixed_t y,
                       struct wl_data_offer *o) {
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
window *window_open(char *title) {
  window *w = calloc(1, sizeof(*w));
  if (!w)
    return NULL;
  w->width = 900;
  w->height = 760;
  w->scale = 1;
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
  w->surface = wl_compositor_create_surface(w->compositor);
  wl_surface_add_listener(w->surface, &surface_events, w);
  w->xdg = xdg_wm_base_get_xdg_surface(w->shell, w->surface);
  xdg_surface_add_listener(w->xdg, &xdg_events, w);
  w->top = xdg_surface_get_toplevel(w->xdg);
  xdg_toplevel_add_listener(w->top, &top_events, w);
  xdg_toplevel_set_title(w->top, title);
  xdg_toplevel_set_app_id(w->top, "okur");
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
  int rc = poll(fds, 2, -1);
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
  return w->closed ? 0 : 1;
}
uint32_t *window_pixels(window *w, int *width, int *height, int *scale) {
  if (w->frame || !w->configured)
    return NULL;
  int64_t x = (int64_t)w->width * w->scale, y = (int64_t)w->height * w->scale;
  if (x > 16384 || y > 16384 || x * y > 32 * 1024 * 1024) {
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
void window_toggle_fullscreen(window *w) {
  if (w->fullscreen)
    xdg_toplevel_unset_fullscreen(w->top);
  else
    xdg_toplevel_set_fullscreen(w->top, NULL);
}
void window_present(window *w) {
  buffer *b = w->back;
  b->busy = 1;
  if (wl_surface_get_version(w->surface) >= 3)
    wl_surface_set_buffer_scale(w->surface, w->scale);
  wl_surface_attach(w->surface, b->wl, 0, 0);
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
  if (w->source)
    wl_data_source_destroy(w->source);
  free(w->copy);
  if (w->device)
    wl_data_device_destroy(w->device);
  if (w->manager)
    wl_data_device_manager_destroy(w->manager);
  if (w->pointer)
    wl_pointer_destroy(w->pointer);
  if (w->keyboard)
    wl_keyboard_destroy(w->keyboard);
  if (w->seat)
    wl_seat_destroy(w->seat);
  if (w->cursor)
    wl_surface_destroy(w->cursor);
  if (w->top)
    xdg_toplevel_destroy(w->top);
  if (w->xdg)
    xdg_surface_destroy(w->xdg);
  if (w->surface)
    wl_surface_destroy(w->surface);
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
