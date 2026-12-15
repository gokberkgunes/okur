#ifndef OKUR_WINDOW_H
#define OKUR_WINDOW_H
#include <stdint.h>
typedef struct window window;
window *window_open(char *title);
const char *window_error(void);
int window_poll(window *w, int wake);
uint32_t *window_pixels(window *w, int *width, int *height, int *scale);
void window_cursor(window *w, int shape);
int window_select(window *w, const char *text);
void window_toggle_fullscreen(window *w);
void window_title(window *w, const char *title);
void window_present(window *w);
void window_close(window *w);
int window_copy(window *w, const char *text);
const char *window_own_copy(window *w);
int window_paste(window *w, int fd);
extern void input(int kind, int key, double x, double y, int mods,
                  uint32_t text);
#endif
