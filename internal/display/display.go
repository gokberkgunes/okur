package display

// make generates the protocol code from wayland-protocols: see the Makefile.

/*
#cgo pkg-config: wayland-client xkbcommon
#include <stdlib.h>
#include "window.h"
*/
import "C"
import (
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	Configure = iota + 1
	Motion
	Press
	Release
	Scroll
	Key
	Leave // the pointer left the window
)

// Cursor shapes, drawn by the compositor from the user's cursor theme.
const (
	Arrow = iota
	Hand
	Beam
	Cross
)
const (
	LeftButton   = 0x110
	RightButton  = 0x111
	MiddleButton = 0x112
)

// Event is input in the window. Key is a keysym or a mouse button; Text is
// the character a key types, or 0. Mods: 1 Ctrl, 2 Shift, 4 Alt, 8 Logo.
type Event struct {
	Kind, Key int
	X, Y      float64
	Mods      int
	Text      rune
}
type Window struct {
	native *C.window
	pipe   [2]int
	events []Event
	mu     sync.Mutex // Wake may come from another goroutine after Close
	closed bool
}

var active *Window // Wayland dispatch and callbacks run on the UI thread.
//export input
func input(k, key C.int, x, y C.double, m C.int, text C.uint32_t) {
	if active != nil {
		active.events = append(active.events, Event{int(k), int(key), float64(x), float64(y), int(m), rune(text)})
	}
}

//export clipboard_send
func clipboard_send(fd C.int, text *C.char) {
	data := C.GoString(text)
	f := os.NewFile(uintptr(fd), "clipboard")
	go func() { defer f.Close(); f.WriteString(data) }()
}
func Open(title string) (*Window, error) {
	runtime.LockOSThread()
	w := new(Window)
	t := C.CString(title)
	defer C.free(unsafe.Pointer(t))
	w.native = C.window_open(t)
	if w.native == nil {
		runtime.UnlockOSThread()
		return nil, errors.New(C.GoString(C.window_error()))
	}
	if err := syscall.Pipe2(w.pipe[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
		C.window_close(w.native)
		runtime.UnlockOSThread()
		return nil, err
	}
	active = w
	return w, nil
}
func (w *Window) Wake() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		syscall.Write(w.pipe[1], []byte{1})
	}
}
func (w *Window) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	active = nil
	C.window_close(w.native)
	for _, fd := range w.pipe {
		syscall.Close(fd)
	}
	runtime.UnlockOSThread()
}
func (w *Window) Poll() ([]Event, bool, error) {
	rc := C.window_poll(w.native, C.int(w.pipe[0]))
	events := w.events
	w.events = nil
	if rc < 0 {
		return nil, false, errors.New("Wayland connection closed")
	}
	if rc == 0 {
		if msg := C.GoString(C.window_error()); msg != "" {
			return nil, false, errors.New(msg)
		}
	}
	return events, rc != 0, nil
}

// Pixels returns the next frame's buffer, its size in pixels and the scale:
// pixels per window unit, 1.5 on a display scaled by 150%. Events give
// positions in these pixels.
func (w *Window) Pixels() ([]uint32, int, int, float64) {
	var x, y, s C.int
	p := C.window_pixels(w.native, &x, &y, &s)
	if p == nil {
		return nil, 0, 0, 0
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(p)), int(x)*int(y)), int(x), int(y), float64(s) / 120
}
func (w *Window) Present() { C.window_present(w.native) }
func (w *Window) Copy(text string) bool {
	s := C.CString(text)
	defer C.free(unsafe.Pointer(s))
	return C.window_copy(w.native, s) == 0
}

// Paste returns the clipboard's text, at most 64 KiB, or "" if it holds
// none. It waits at most half a second for the program that copied it.
func (w *Window) Paste() string {
	if s := C.window_own_copy(w.native); s != nil {
		return C.GoString(s)
	}
	var p [2]int
	if syscall.Pipe2(p[:], syscall.O_CLOEXEC) != nil {
		return ""
	}
	if C.window_paste(w.native, C.int(p[1])) < 0 {
		syscall.Close(p[0])
		syscall.Close(p[1])
		return ""
	}
	syscall.Close(p[1]) // the compositor passed on its own copy
	syscall.SetNonblock(p[0], true)
	f := os.NewFile(uintptr(p[0]), "paste")
	defer f.Close()
	f.SetReadDeadline(time.Now().Add(time.Second / 2))
	b, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	return string(b)
}

// Select offers text as the primary selection, which a middle click pastes.
func (w *Window) Select(text string) bool {
	s := C.CString(text)
	defer C.free(unsafe.Pointer(s))
	return C.window_select(w.native, s) == 0
}

// Cursor sets the pointer's shape: Arrow, Hand, Beam or Cross.
func (w *Window) Cursor(shape int) { C.window_cursor(w.native, C.int(shape)) }

func (w *Window) ToggleFullscreen() { C.window_toggle_fullscreen(w.native) }

// Title names the window, as the compositor shows it.
func (w *Window) Title(title string) {
	t := C.CString(title)
	defer C.free(unsafe.Pointer(t))
	C.window_title(w.native, t)
}
