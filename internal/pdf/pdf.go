// Package pdf transports bounded requests to the confined MuPDF process.
package pdf

/*
#cgo pkg-config: mupdf
#include <stdlib.h>
#include "native.h"
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

type Point struct{ X, Y float32 }
type Size struct{ W, H float32 }
type Quad struct{ UL, UR, LL, LR Point }
type Glyph struct {
	Quad       Quad
	Code, Line int32
}

// Link is a link on a page: to Page at (X, Y), or, with Page -1, out of the
// document to URI.
type Link struct {
	X0, Y0, X1, Y1 float32
	Page           int32
	X, Y           float32
	URI            string
}

// wireLink is a Link as the worker sends it: URI is its URI's length.
type wireLink struct {
	X0, Y0, X1, Y1 float32
	Page           int32
	X, Y           float32
	URI            int32
}

// Text is a page's glyphs and links, its text as search sees it, and
// where each line of that starts, in bytes.
type Text struct {
	Glyphs []Glyph
	Links  []Link
	Search string
	Lines  []int32
}

// Entry is an outline entry: a section at Level (0 for the top) that starts
// on Page at (X, Y). Page is -1 for an entry that leads nowhere in the
// document.
type Entry struct {
	Level, Page int
	X, Y        float32
	Title       string
}

// wireEntry is an Entry as the worker sends it: Title is its length.
type wireEntry struct {
	Level, Page int32
	X, Y        float32
	Title       int32
}

// Tiles are full-width strips. Each tile replays the page's whole drawing, so
// a few wide strips cost far less than many squares. A page wider than
// MaxTileWidth is split into equal columns.
const (
	TileHeight   = 384
	MaxTileWidth = 2048
)
const maxPages = 100000

// tileBytes is the size of the largest tile, and of the memory a worker
// shares with the window's process to hand its tiles over.
const tileBytes = 4 * MaxTileWidth * TileHeight

// Tile is a region of a page at a scale. Dark tiles have their lightness
// turned around and run from Paper (black) to Ink (white), both 0xRRGGBB.
type Tile struct {
	Page                 int32
	Scale                float32
	Rotation, X, Y, W, H int32
	Dark                 int32
	Ink, Paper           uint32
}
type request struct {
	Op int32
	Tile
}

var le = binary.LittleEndian

func finite(v float32) bool { return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) }
func (t Tile) valid() bool {
	colors := t.Dark == 1 && t.Ink <= 0xffffff && t.Paper <= 0xffffff || t.Dark == 0 && t.Ink == 0 && t.Paper == 0
	return finite(t.Scale) && t.Scale > 0 && t.Scale <= 32 && t.Rotation >= 0 && t.Rotation < 4 && t.W > 0 && t.W <= MaxTileWidth && t.H > 0 && t.H <= TileHeight && t.X >= 0 && t.X <= 1<<27 && t.Y >= 0 && t.Y <= 1<<27 && colors
}
func (c Size) valid() bool {
	return finite(c.W) && finite(c.H) && c.W > 0 && c.H > 0 && c.W <= 1e6 && c.H <= 1e6
}
func readCount(r io.Reader, limit int) (int, error) {
	var n int32
	if err := binary.Read(r, le, &n); err != nil {
		return 0, err
	}
	if n < 0 || int(n) > limit {
		return 0, errors.New("invalid worker response size")
	}
	return int(n), nil
}
func nativeError() error { return errors.New(C.GoString(C.pdf_error())) }
func status(w io.Writer, err error) error {
	msg := ""
	if err != nil {
		msg = err.Error()
		if len(msg) > 1024 {
			msg = msg[:1024]
		}
	}
	if e := binary.Write(w, le, int32(len(msg))); e != nil {
		return e
	}
	_, e := io.WriteString(w, msg)
	return e
}

// PageError is a renderer-reported failure. The worker can still serve other pages.
type PageError string

func (e PageError) Error() string { return string(e) }

func readStatus(r io.Reader) error {
	n, e := readCount(r, 1024)
	if e != nil || n == 0 {
		return e
	}
	b := make([]byte, n)
	if _, e = io.ReadFull(r, b); e != nil {
		return e
	}
	return PageError(string(b))
}
func confineWorker() error {
	// The Go runtime creates its epoll instance the first time a timer is armed.
	// In the worker that is usually the background scavenger after heap churn,
	// long after the filter would deny epoll_create1. Arm one before confining.
	time.Sleep(time.Microsecond)
	if rc := C.confine(); rc != 0 {
		return fmt.Errorf("worker sandbox (Landlock TSYNC and seccomp required): %w", syscall.Errno(rc))
	}
	return nil
}
func Worker() error {
	runtime.LockOSThread()
	out := bufio.NewWriter(os.Stdout)
	if err := confineWorker(); err != nil {
		status(out, err)
		out.Flush()
		return err
	}
	pixels, err := syscall.Mmap(4, 0, tileBytes, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		err = fmt.Errorf("map the tile memory: %w", err)
		status(out, err)
		out.Flush()
		return err
	}
	syscall.Close(4)
	n := int(C.pdf_start(3))
	// A document with a password waits for it. Each try gets the same
	// answer as the start: still locked, or the pages.
	for n == -2 {
		if err := status(out, nil); err != nil {
			return err
		}
		if err := binary.Write(out, le, int32(-1)); err != nil {
			return err
		}
		if err := out.Flush(); err != nil {
			return err
		}
		var q request
		if err := binary.Read(os.Stdin, le, &q); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if q.Op != 4 || q.Page < 0 || q.Page > maxPassword {
			return errors.New("invalid unlock request")
		}
		password := make([]byte, q.Page+1) // NUL-terminated for C
		if _, err := io.ReadFull(os.Stdin, password[:q.Page]); err != nil {
			return err
		}
		n = int(C.pdf_unlock((*C.char)(unsafe.Pointer(&password[0]))))
		clear(password)
	}
	if n < 0 {
		err = nativeError()
	} else if n == 0 || n > maxPages {
		err = errors.New("invalid page count")
	}
	var sizes []Size
	if err == nil {
		sizes = make([]Size, n)
		for i := range sizes {
			var w, h C.float
			if C.pdf_size(C.int(i), &w, &h) < 0 {
				err = nativeError()
				break
			}
			sizes[i] = Size{float32(w), float32(h)}
			if !sizes[i].valid() {
				err = errors.New("invalid page dimensions")
				break
			}
		}
	}
	if e := status(out, err); e != nil {
		return e
	}
	if err != nil {
		out.Flush()
		return err
	}
	if err = binary.Write(out, le, int32(n)); err != nil {
		return err
	}
	if err = binary.Write(out, le, sizes); err != nil {
		return err
	}
	// Every tile is drawn into the same bytes, which the window's process sees
	// too: pdf_tile clears them first, and the client has copied them before it
	// sends the next request.
	for {
		if err = out.Flush(); err != nil {
			return err
		}
		var q request
		if err = binary.Read(os.Stdin, le, &q); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if q.Page < 0 || int(q.Page) >= n {
			return errors.New("invalid page request")
		}
		switch q.Op {
		case 1:
			if !q.Tile.valid() {
				return errors.New("invalid tile request")
			}
			data := pixels[:4*q.W*q.H]
			rc := C.pdf_tile(C.int(q.Page), C.float(q.Scale), C.int(q.Rotation), C.int(q.X), C.int(q.Y), C.int(q.W), C.int(q.H), C.int(q.Dark), C.uint(q.Ink), C.uint(q.Paper), (*C.uchar)(unsafe.Pointer(&data[0])))
			if rc < 0 {
				err = status(out, nativeError())
			} else {
				err = status(out, nil)
			}
		case 2, 3:
			err = writeText(out, int(q.Page), q.Op == 3)
		case 5:
			err = writeOutline(out)
		default:
			return errors.New("unknown worker request")
		}
		if err != nil {
			return err
		}
	}
}
func writeText(out io.Writer, page int, search bool) error {
	var t C.text_info
	flag := 0
	if search {
		flag = 1
	}
	rc := C.pdf_text(C.int(page), C.int(flag), &t)
	defer C.free(unsafe.Pointer(t.chars))
	defer C.free(unsafe.Pointer(t.links))
	defer C.free(unsafe.Pointer(t.uris))
	if rc < 0 {
		return status(out, nativeError())
	}
	if err := status(out, nil); err != nil {
		return err
	}
	// The search text is built here, in the worker. The search index takes
	// only it, not the glyphs, 40 bytes each.
	var searched string
	var lines []int32
	if t.n > 0 {
		searched, lines = SearchLines(unsafe.Slice((*Glyph)(unsafe.Pointer(t.chars)), int(t.n)))
	}
	if search {
		t.n = 0
	}
	for _, section := range []struct {
		n    int
		ptr  unsafe.Pointer
		size int
	}{{int(t.n), unsafe.Pointer(t.chars), int(C.sizeof_glyph)}, {int(t.links_n), unsafe.Pointer(t.links), int(C.sizeof_link_info)}, {int(t.uris_n), unsafe.Pointer(t.uris), 1}, {len(searched), unsafe.Pointer(unsafe.StringData(searched)), 1}, {len(lines), unsafe.Pointer(unsafe.SliceData(lines)), 4}} {
		if err := binary.Write(out, le, int32(section.n)); err != nil {
			return err
		}
		if section.n != 0 {
			if _, err := out.Write(unsafe.Slice((*byte)(section.ptr), section.size*section.n)); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeOutline(out io.Writer) error {
	var o C.outline_info
	rc := C.pdf_outline(&o)
	defer C.free(unsafe.Pointer(o.entries))
	defer C.free(unsafe.Pointer(o.titles))
	if rc < 0 {
		return status(out, nativeError())
	}
	if err := status(out, nil); err != nil {
		return err
	}
	for _, section := range []struct {
		n    int
		ptr  unsafe.Pointer
		size int
	}{{int(o.n), unsafe.Pointer(o.entries), int(C.sizeof_entry_info)}, {int(o.titles_n), unsafe.Pointer(o.titles), 1}} {
		if err := binary.Write(out, le, int32(section.n)); err != nil {
			return err
		}
		if section.n != 0 {
			if _, err := out.Write(unsafe.Slice((*byte)(section.ptr), section.size*section.n)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Client is one worker. A Locked client waits for Unlock; it has no Pages
// until then.
type Client struct {
	Pages  []Size
	Locked bool
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	pixels []byte // shared with the worker, which may write to it at any time
}

// sharedMemory is where one worker leaves its tiles. Its size is fixed.
func sharedMemory() (*os.File, error) {
	fd, err := C.shared_memory(tileBytes)
	if fd < 0 {
		return nil, fmt.Errorf("share memory with the PDF worker: %w", err)
	}
	return os.NewFile(uintptr(fd), "okur-tile"), nil
}

// Open starts a worker on f. The end of ctx kills the worker, during Open or
// after it, so a call waiting on it fails; Close is still due.
func Open(ctx context.Context, f *os.File) (*Client, error) {
	if rc := C.mark_close_on_exec(); rc != 0 {
		return nil, fmt.Errorf("isolate worker descriptors: %w", syscall.Errno(rc))
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// Each worker reads through its own open file: MuPDF seeks, and workers
	// sharing one file offset would mix up each other's reads.
	own, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	if err != nil {
		return nil, err
	}
	defer own.Close()
	shared, err := sharedMemory()
	if err != nil {
		return nil, err
	}
	defer shared.Close()
	cmd := exec.CommandContext(ctx, exe, "--worker")
	cmd.ExtraFiles = []*os.File{own, shared}
	cmd.Env = []string{"GOMAXPROCS=1", "GODEBUG=asyncpreemptoff=1", "LC_ALL=C"}
	// os/exec supplies /dev/null for stderr, so only the bounded protocol reaches the UI.
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	pixels, err := syscall.Mmap(int(shared.Fd()), 0, tileBytes, syscall.PROT_READ, syscall.MAP_SHARED)
	if err == nil {
		if err = cmd.Start(); err != nil {
			syscall.Munmap(pixels)
		}
	}
	if err != nil {
		in.Close()
		output.Close()
		return nil, err
	}
	c := &Client{cmd: cmd, in: in, out: bufio.NewReader(output), pixels: pixels}
	if err = c.within(answerLimit, c.header); err != nil {
		c.Close()
		return nil, fmt.Errorf("open PDF: %w", err)
	}
	return c, nil
}

// answerLimit is how long a worker may take over one request, or its start,
// before it counts as hung. It is far above the slowest pages measured
// (design.md): a page that takes long is still a page.
var answerLimit = 2 * time.Minute

// within runs one exchange with the worker, a request and its reply. A worker
// that has not answered by limit is killed, which fails the exchange. If the
// timer fired, this exchange fails even if its reply came just then: the
// worker is gone, and the next request must not be the one to find out.
func (c *Client) within(limit time.Duration, exchange func() error) error {
	timer := time.AfterFunc(limit, c.Kill)
	err := exchange()
	if !timer.Stop() {
		return fmt.Errorf("the PDF worker gave no answer in %v", limit)
	}
	return err
}
func (c *Client) header() error {
	if e := readStatus(c.out); e != nil {
		return e
	}
	var n int32
	if e := binary.Read(c.out, le, &n); e != nil {
		return e
	}
	c.Locked = n == -1
	if c.Locked {
		return nil
	}
	if n <= 0 || n > maxPages {
		return errors.New("invalid page count")
	}
	c.Pages = make([]Size, n)
	if e := binary.Read(c.out, le, c.Pages); e != nil {
		return e
	}
	for _, s := range c.Pages {
		if !s.valid() {
			return errors.New("invalid page bounds")
		}
	}
	return nil
}

// ErrPassword is a wrong password for a locked document.
var ErrPassword = errors.New("wrong password")

const maxPassword = 1024

// Unlock gives a locked document its password: ErrPassword if it is wrong.
func (c *Client) Unlock(password string) error {
	if !c.Locked {
		return nil
	}
	if len(password) > maxPassword || strings.IndexByte(password, 0) >= 0 {
		return ErrPassword
	}
	if e := c.within(answerLimit, func() error {
		if e := binary.Write(c.in, le, request{4, Tile{Page: int32(len(password))}}); e != nil {
			return e
		}
		if _, e := io.WriteString(c.in, password); e != nil {
			return e
		}
		return c.header()
	}); e != nil {
		return e
	}
	if c.Locked {
		return ErrPassword
	}
	return nil
}

// Kill ends the worker without waiting: a call under way fails. It may come
// from any goroutine, unlike Close.
func (c *Client) Kill() { c.cmd.Process.Kill() }

// Close kills the worker and waits for its end. No call may be under way.
func (c *Client) Close() {
	c.cmd.Process.Kill()
	c.in.Close()
	c.cmd.Wait()
	if c.pixels != nil {
		syscall.Munmap(c.pixels)
		c.pixels = nil
	}
}
func (c *Client) send(q request) error {
	if e := binary.Write(c.in, le, q); e != nil {
		return e
	}
	return readStatus(c.out)
}

// Render returns a tile's pixels row by row, each 0xffRRGGBB: Wayland's
// XRGB8888, so the window copies them as they are. The worker renders B, G,
// R, A bytes with A at 255, which read as these words on the little-endian
// machines the sandbox supports. They come through memory shared with the
// worker, and are copied out of it: what is returned is the caller's own.
func (c *Client) Render(t Tile) ([]uint32, error) {
	if !t.valid() {
		return nil, errors.New("invalid tile")
	}
	var px []uint32
	e := c.within(answerLimit, func() error {
		if e := c.send(request{1, t}); e != nil {
			return e
		}
		px = append(px, unsafe.Slice((*uint32)(unsafe.Pointer(&c.pixels[0])), t.W*t.H)...)
		return nil
	})
	if e != nil {
		return nil, e
	}
	return px, nil
}

// Outline returns the document's outline, flattened depth first: an empty
// list if it has none.
func (c *Client) Outline() (entries []Entry, err error) {
	err = c.within(answerLimit, func() (e error) { entries, e = c.outline(); return })
	if err != nil {
		return nil, err
	}
	return entries, nil
}
func (c *Client) outline() ([]Entry, error) {
	if e := c.send(request{5, Tile{}}); e != nil {
		return nil, e
	}
	n, e := readCount(c.out, 65536)
	if e != nil {
		return nil, e
	}
	wire := make([]wireEntry, n)
	if e = binary.Read(c.out, le, wire); e != nil {
		return nil, e
	}
	n, e = readCount(c.out, 4<<20)
	if e != nil {
		return nil, e
	}
	titles := make([]byte, n)
	if _, e = io.ReadFull(c.out, titles); e != nil {
		return nil, e
	}
	entries := make([]Entry, 0, len(wire))
	for _, w := range wire {
		if w.Level < 0 || w.Level >= 32 || w.Page < -1 || int(w.Page) >= len(c.Pages) || w.Title < 0 || int(w.Title) > len(titles) ||
			!finite(w.X) || !finite(w.Y) || math.Abs(float64(w.X)) > 1e7 || math.Abs(float64(w.Y)) > 1e7 {
			return nil, errors.New("invalid outline")
		}
		entries = append(entries, Entry{int(w.Level), int(w.Page), w.X, w.Y, plain(string(titles[:w.Title]))})
		titles = titles[w.Title:]
	}
	if len(titles) != 0 {
		return nil, errors.New("invalid outline")
	}
	return entries, nil
}

// plain makes a title one line of valid text: control characters and runs
// of white space become one space.
func plain(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "?"), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// Text returns a page's glyphs and links.
func (c *Client) Text(page int) (Text, error) { return c.text(2, page) }

// Search returns a page's search text and its lines for the index, without
// glyphs. The worker does not keep the page loaded for it.
func (c *Client) Search(page int) (Text, error) { return c.text(3, page) }
func (c *Client) text(op int32, page int) (t Text, err error) {
	err = c.within(answerLimit, func() (e error) { t, e = c.readText(op, page); return })
	if err != nil {
		return Text{}, err
	}
	return t, nil
}
func (c *Client) readText(op int32, page int) (Text, error) {
	var t Text
	if e := c.send(request{op, Tile{Page: int32(page)}}); e != nil {
		return t, e
	}
	n, e := readCount(c.out, 131072)
	if e != nil {
		return t, e
	}
	// Glyphs arrive in their in-memory layout, as tiles do.
	t.Glyphs = make([]Glyph, n)
	if n > 0 {
		if _, e = io.ReadFull(c.out, unsafe.Slice((*byte)(unsafe.Pointer(&t.Glyphs[0])), n*int(unsafe.Sizeof(Glyph{})))); e != nil {
			return t, e
		}
	}
	for _, g := range t.Glyphs {
		for _, p := range []Point{g.Quad.UL, g.Quad.UR, g.Quad.LL, g.Quad.LR} {
			if !finite(p.X) || !finite(p.Y) || math.Abs(float64(p.X)) > 1e7 || math.Abs(float64(p.Y)) > 1e7 {
				return Text{}, errors.New("invalid glyph geometry")
			}
		}
	}
	n, e = readCount(c.out, 16384)
	if e != nil {
		return t, e
	}
	links := make([]wireLink, n)
	if e = binary.Read(c.out, le, links); e != nil {
		return t, e
	}
	n, e = readCount(c.out, 1<<20)
	if e != nil {
		return t, e
	}
	uris := make([]byte, n)
	if _, e = io.ReadFull(c.out, uris); e != nil {
		return t, e
	}
	for _, l := range links {
		external := l.Page == -1 && l.URI > 0 && int(l.URI) <= len(uris)
		if !external && (l.Page < 0 || int(l.Page) >= len(c.Pages) || l.URI != 0) {
			return Text{}, errors.New("invalid link")
		}
		for _, v := range []float32{l.X0, l.Y0, l.X1, l.Y1, l.X, l.Y} {
			if !finite(v) || math.Abs(float64(v)) > 1e7 {
				return Text{}, errors.New("invalid link geometry")
			}
		}
		link := Link{l.X0, l.Y0, l.X1, l.Y1, l.Page, l.X, l.Y, ""}
		if external {
			link.URI = string(uris[:l.URI])
			uris = uris[l.URI:]
			if !printable(link.URI) {
				continue // a URI okur would neither show nor open
			}
		}
		t.Links = append(t.Links, link)
	}
	if len(uris) != 0 {
		return Text{}, errors.New("invalid link")
	}
	// Each glyph gives at most 4 bytes, and a line a space more.
	n, e = readCount(c.out, 5*131072)
	if e != nil {
		return t, e
	}
	search := make([]byte, n)
	if _, e = io.ReadFull(c.out, search); e != nil {
		return t, e
	}
	if !utf8.Valid(search) {
		return Text{}, errors.New("invalid search text")
	}
	t.Search = string(search)
	// A line a glyph at most, each after the last, in the text.
	n, e = readCount(c.out, 131072)
	if e != nil {
		return t, e
	}
	t.Lines = make([]int32, n)
	if e = binary.Read(c.out, le, t.Lines); e != nil {
		return t, e
	}
	for i, l := range t.Lines {
		if l < 0 || int(l) >= len(search) || i > 0 && l <= t.Lines[i-1] {
			return Text{}, errors.New("invalid search lines")
		}
	}
	return t, nil
}

// printable reports whether s is UTF-8 without control characters.
func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 {
			return false
		}
	}
	return true
}
