package display

/*
#cgo pkg-config: wayland-client xkbcommon
#include <stdlib.h>
#include "window.h"
*/
import "C"
import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	Configure = iota + 1
	Motion
	Press
	Release
	Scroll
	Key
)
const (
	LeftButton   = 0x110
	RightButton  = 0x111
	MiddleButton = 0x112
)

type Event struct {
	Kind, Key int
	X, Y      float64
	Mods      int
}
type Window struct {
	native *C.window
	pipe   [2]int
	events []Event
}

var active *Window // Wayland dispatch and callbacks run on the UI thread.
//export input
func input(k, key C.int, x, y C.double, m C.int) {
	if active != nil {
		active.events = append(active.events, Event{int(k), int(key), float64(x), float64(y), int(m)})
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
func (w *Window) Wake() { syscall.Write(w.pipe[1], []byte{1}) }
func (w *Window) Close() {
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
func (w *Window) Pixels() ([]uint32, int, int, int) {
	var x, y, s C.int
	p := C.window_pixels(w.native, &x, &y, &s)
	if p == nil {
		return nil, 0, 0, 0
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(p)), int(x)*int(y)), int(x), int(y), int(s)
}
func (w *Window) Present() { C.window_present(w.native) }
func (w *Window) Copy(text string) bool {
	s := C.CString(text)
	defer C.free(unsafe.Pointer(s))
	return C.window_copy(w.native, s) == 0
}

func (w *Window) ToggleFullscreen() { C.window_toggle_fullscreen(w.native) }
