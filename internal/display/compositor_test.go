package display

import (
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// compositor is the server's end of a Wayland connection: as much of the
// protocol as okur's window speaks, and nothing on a screen. It takes the
// client's requests only when told to (pump), so a test decides what comes
// before what. What a real compositor would answer with an error fails the
// test.
type compositor struct {
	t       *testing.T
	fd      int
	in      []byte
	globals []global
	objects map[uint32]object
	serial  uint32

	registry, surface, xdg, top, pointer, fraction uint32
	outputs                                        map[uint32]uint32 // object by global name

	acked    bool
	attached uint32 // attached and not committed
	scale    int32
	dest     [2]int32
	frames   []uint32
	buffers  map[uint32]*sheet
	shown    []commit
}

type global struct {
	name    uint32
	iface   string
	version uint32
	scale   int32 // of a wl_output
}

type object struct {
	iface   string
	version uint32
}

type sheet struct {
	w, h int32
	held bool // committed and not released
}

// commit is a frame as the client gave it. dest is the viewport's size, or
// zero without one.
type commit struct {
	buffer, w, h, scale int32
	dest                [2]int32
}

const seatName, outputName = 100, 200

// connect opens a window on a compositor with these globals, next to wl_shm,
// xdg_wm_base and a seat with a pointer.
func connect(t *testing.T, globals ...global) (*compositor, *Window) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Skip("no socket pair: ", err)
	}
	c := &compositor{t: t, fd: fds[0], scale: 1,
		objects: map[uint32]object{1: {"wl_display", 1}},
		outputs: map[uint32]uint32{}, buffers: map[uint32]*sheet{}}
	c.globals = append([]global{{name: 1, iface: "wl_shm", version: 1}, {name: 2, iface: "xdg_wm_base", version: 6},
		{name: seatName, iface: "wl_seat", version: 5}}, globals...)
	t.Cleanup(func() { syscall.Close(c.fd) })
	// Opening waits for the compositor's answers, so they come from aside.
	t.Setenv("WAYLAND_SOCKET", strconv.Itoa(fds[1])) // libwayland closes it
	stop, stopped := make(chan bool), make(chan bool)
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				c.pump()
			}
		}
	}()
	w, err := Open("test")
	close(stop)
	<-stopped
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	c.turn(w)
	if c.top == 0 || c.pointer == 0 {
		t.Fatal("no window or no pointer")
	}
	return c, w
}

// turn lets both ends take what the other has sent, and returns the window's
// events.
func (c *compositor) turn(w *Window) []Event {
	c.t.Helper()
	var all []Event
	for range 3 {
		w.Wake() // Poll must not wait
		events, open, err := w.Poll()
		if err != nil || !open {
			c.t.Fatalf("poll: open %v, %v", open, err)
		}
		all = append(all, events...)
		c.pump()
	}
	return all
}

func (c *compositor) pump() {
	buf, oob := make([]byte, 1<<16), make([]byte, 1024)
	for {
		n, on, _, _, err := syscall.Recvmsg(c.fd, buf, oob, syscall.MSG_DONTWAIT|syscall.MSG_CMSG_CLOEXEC)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n == 0 {
			break
		}
		c.in = append(c.in, buf[:n]...)
		// Pools come with a file; the fixture needs only their numbers.
		messages, _ := syscall.ParseSocketControlMessage(oob[:on])
		for _, m := range messages {
			files, _ := syscall.ParseUnixRights(&m)
			for _, fd := range files {
				syscall.Close(fd)
			}
		}
	}
	for len(c.in) >= 8 {
		id, head := binary.NativeEndian.Uint32(c.in), binary.NativeEndian.Uint32(c.in[4:])
		size := int(head >> 16)
		if size < 8 || len(c.in) < size {
			break
		}
		args := args(c.in[8:size])
		c.in = c.in[size:]
		c.request(id, head&0xffff, &args)
	}
}

type args []byte

func (a *args) uint() uint32 {
	v := binary.NativeEndian.Uint32(*a)
	*a = (*a)[4:]
	return v
}
func (a *args) int() int32 { return int32(a.uint()) }
func (a *args) string() string {
	n := int(a.uint())
	s := string((*a)[:n-1])
	*a = (*a)[(n+3)&^3:]
	return s
}

// send sends an event: uint32, int32 and string arguments, float64 for a
// fixed-point number and []uint32 for an array.
func (c *compositor) send(id, opcode uint32, values ...any) {
	b := make([]byte, 8)
	put := func(v uint32) { b = binary.NativeEndian.AppendUint32(b, v) }
	for _, v := range values {
		switch v := v.(type) {
		case uint32:
			put(v)
		case int32:
			put(uint32(v))
		case float64:
			put(uint32(int32(v * 256)))
		case string:
			put(uint32(len(v) + 1))
			b = append(append(b, v...), 0)
			for len(b)%4 != 0 {
				b = append(b, 0)
			}
		case []uint32:
			put(uint32(4 * len(v)))
			for _, x := range v {
				put(x)
			}
		default:
			panic(fmt.Sprintf("argument %T", v))
		}
	}
	binary.NativeEndian.PutUint32(b, id)
	binary.NativeEndian.PutUint32(b[4:], uint32(len(b))<<16|opcode)
	if _, err := syscall.Write(c.fd, b); err != nil {
		c.t.Error("send: ", os.NewSyscallError("write", err))
	}
}

func (c *compositor) next() uint32 { c.serial++; return c.serial }

func (c *compositor) drop(id uint32) {
	delete(c.objects, id)
	c.send(1, 1, id) // delete_id
}

func (c *compositor) request(id, opcode uint32, a *args) {
	o, ok := c.objects[id]
	if !ok {
		c.t.Errorf("request %d to unknown object %d", opcode, id)
		return
	}
	add := func(iface string) uint32 {
		n := a.uint()
		c.objects[n] = object{iface, o.version}
		return n
	}
	since := func(version uint32, request string) {
		if o.version < version {
			c.t.Errorf("%s needs %s version %d, bound at %d", request, o.iface, version, o.version)
		}
	}
	switch name := o.iface + " " + strconv.Itoa(int(opcode)); name {
	case "wl_display 0": // sync
		n := add("wl_callback")
		c.send(n, 0, c.next())
		c.drop(n)
	case "wl_display 1": // get_registry
		c.registry = add("wl_registry")
		for _, g := range c.globals {
			c.send(c.registry, 0, g.name, g.iface, g.version)
		}
	case "wl_registry 0": // bind
		c.bind(a.uint(), a.string(), a.uint(), a.uint())
	case "wl_compositor 0":
		n := add("wl_surface")
		if c.surface == 0 {
			c.surface = n // the next is the cursor's
		}
	case "wl_shm 0":
		add("wl_shm_pool")
	case "wl_shm_pool 0": // create_buffer
		n := add("wl_buffer")
		a.int()
		c.buffers[n] = &sheet{w: a.int(), h: a.int()}
	case "wl_buffer 0": // destroy
		if c.buffers[id].held {
			c.t.Errorf("buffer %d destroyed while the compositor holds it", id)
		}
		delete(c.buffers, id)
		c.drop(id)
	case "wl_seat 0":
		c.pointer = add("wl_pointer")
	case "wl_output 0": // release
		since(3, "release")
		for global, output := range c.outputs {
			if output == id {
				delete(c.outputs, global)
			}
		}
		c.drop(id)
	case "xdg_wm_base 2":
		c.xdg = add("xdg_surface")
	case "xdg_surface 1":
		c.top = add("xdg_toplevel")
	case "xdg_surface 4":
		c.acked = true
	case "wp_viewporter 1":
		add("wp_viewport")
	case "wp_viewport 2":
		c.dest = [2]int32{a.int(), a.int()}
	case "wp_fractional_scale_manager_v1 1":
		c.fraction = add("wp_fractional_scale_v1")
	case "wl_shm_pool 1", "wl_surface 0", "wl_pointer 1", "wl_seat 3", "xdg_surface 0", "xdg_toplevel 0",
		"wp_viewport 0", "wp_viewporter 0", "wp_fractional_scale_v1 0", "wp_fractional_scale_manager_v1 0":
		c.drop(id)
	case "wl_surface 1": // attach
		if b := a.uint(); id == c.surface {
			c.attached = b
		}
	case "wl_surface 3": // frame
		c.frames = append(c.frames, add("wl_callback"))
	case "wl_surface 6":
		if id == c.surface {
			c.commit()
		}
	case "wl_surface 8":
		since(3, "set_buffer_scale")
		c.scale = a.int()
	case "wl_surface 9":
		since(4, "damage_buffer")
	case "wl_surface 2", "wl_pointer 0", "xdg_wm_base 3", "xdg_toplevel 2", "xdg_toplevel 3":
	default:
		c.t.Errorf("unexpected request %s", name)
	}
}

func (c *compositor) bind(name uint32, iface string, version, id uint32) {
	c.objects[id] = object{iface, version}
	for _, g := range c.globals {
		if g.name != name {
			continue
		}
		if g.iface != iface || version > g.version {
			c.t.Errorf("bind %s version %d, offered %s version %d", iface, version, g.iface, g.version)
		}
		switch iface {
		case "wl_seat":
			c.send(id, 0, uint32(1)) // a pointer
		case "wl_output":
			c.outputs[name] = id
			c.send(id, 0, int32(0), int32(0), int32(300), int32(200), int32(0), "make", "model", int32(0))
			c.send(id, 1, uint32(1), int32(3840), int32(2160), int32(60000))
			if version >= 2 {
				c.send(id, 3, g.scale)
				c.send(id, 2)
			}
		}
		return
	}
	c.t.Errorf("bind %s: no global %d", iface, name)
}

func (c *compositor) commit() {
	if c.attached == 0 {
		return
	}
	b := c.buffers[c.attached]
	switch {
	case b == nil:
		c.t.Errorf("commit of unknown buffer %d", c.attached)
		return
	case !c.acked:
		c.t.Error("buffer committed before the first configure")
	case b.held:
		c.t.Errorf("buffer %d committed again before its release", c.attached)
	case b.w%c.scale != 0 || b.h%c.scale != 0:
		c.t.Errorf("buffer of %dx%d at scale %d", b.w, b.h, c.scale)
	}
	b.held = true
	c.shown = append(c.shown, commit{int32(c.attached), b.w, b.h, c.scale, c.dest})
	c.attached = 0
}

// What the compositor does, for tests.

func (c *compositor) configure(w, h int32) {
	c.send(c.top, 0, w, h, []uint32{})
	c.send(c.xdg, 0, c.next())
}
func (c *compositor) release(buffer int32) {
	c.buffers[uint32(buffer)].held = false
	c.send(uint32(buffer), 0)
}
func (c *compositor) frameDone() {
	for _, f := range c.frames {
		c.send(f, 0, uint32(0))
		c.drop(f)
	}
	c.frames = nil
}
func (c *compositor) enter(output uint32) { c.on(0, output) }
func (c *compositor) leave(output uint32) { c.on(1, output) }

// on tells of an output only to a client that bound it, as compositors do.
func (c *compositor) on(opcode, output uint32) {
	if id := c.outputs[output]; id != 0 {
		c.send(c.surface, opcode, id)
	}
}
func (c *compositor) rescale(output uint32, scale int32) {
	if id := c.outputs[output]; id != 0 {
		c.send(id, 3, scale)
		c.send(id, 2)
	}
}
func (c *compositor) unplug(output uint32) { c.send(c.registry, 1, output) }
func (c *compositor) plug(g global) {
	c.globals = append(c.globals, g)
	c.send(c.registry, 0, g.name, g.iface, g.version)
}
func (c *compositor) prefer(scale int32)             { c.send(c.surface, 2, scale) }
func (c *compositor) preferFraction(in120ths uint32) { c.send(c.fraction, 0, in120ths) }
func (c *compositor) pointAt(x, y float64)           { c.send(c.pointer, 0, c.next(), c.surface, x, y) }
