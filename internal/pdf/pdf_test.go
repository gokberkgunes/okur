package pdf

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--test-worker-permissions":
			path := os.Getenv("OKUR_TEST_FILE")
			if _, err := os.Stat(path); err != nil {
				os.Exit(2)
			}
			runtime.LockOSThread()
			// A second runtime thread already exists before restriction. Both threads
			// must be denied the file and even the first step of a display connection.
			start := make(chan struct{})
			ready := make(chan struct{})
			result := make(chan bool)
			go func() { runtime.LockOSThread(); close(ready); <-start; result <- accessDenied(path) }()
			<-ready
			if confineWorker() != nil {
				os.Exit(3)
			}
			close(start)
			if !accessDenied(path) || !<-result {
				os.Exit(4)
			}
			os.Exit(0)
		case "--test-runtime-after-confine":
			path := os.Getenv("OKUR_TEST_FILE")
			runtime.LockOSThread()
			if confineWorker() != nil {
				os.Exit(3)
			}
			// Rendering makes the runtime arm timers and start threads long after
			// restriction. Do both on purpose: the sleep needs the poller, and each
			// locked goroutine needs its own OS thread, which must stay confined.
			time.Sleep(time.Millisecond)
			const threads = 8
			denied := make(chan bool)
			release := make(chan struct{})
			for range threads {
				go func() { runtime.LockOSThread(); denied <- accessDenied(path); <-release }()
			}
			ok := true
			for range threads {
				ok = <-denied && ok
			}
			close(release)
			if !ok {
				os.Exit(4)
			}
			os.Exit(0)
		case "--worker":
			// A FIFO for a document: a worker that starts and never answers.
			var st syscall.Stat_t
			if syscall.Fstat(3, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFIFO {
				w, err := os.OpenFile("/proc/self/fd/3", os.O_WRONLY, 0)
				if err != nil {
					os.Exit(2)
				}
				w.Write([]byte{1}) // started
				time.Sleep(time.Hour)
			}
			holdRequests()
			if Worker() != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "--test-unavailable-landlock":
			runtime.LockOSThread()
			// Make Landlock unavailable to this test subprocess, even on a fully
			// capable host. Both supported architectures use syscall number 444.
			filter := []syscall.SockFilter{{Code: 0x20, K: 0}, {Code: 0x15, Jf: 1, K: 444}, {Code: 0x06, K: 0x00050000 | uint32(syscall.ENOSYS)}, {Code: 0x06, K: 0x7fff0000}}
			prog := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
			if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, 38, 1, 0, 0, 0, 0); e != 0 {
				os.Exit(2)
			}
			if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, 22, 2, uintptr(unsafe.Pointer(&prog)), 0, 0, 0); e != 0 {
				os.Exit(2)
			}
			if Worker() != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func TestUnavailableSandboxStopsBeforeParsing(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// An invalid PDF would produce a different error if the worker went on to parse it.
	cmd := exec.Command(exe, "--test-unavailable-landlock")
	data, err := cmd.Output()
	if err == nil {
		t.Fatal("worker started without Landlock")
	}
	if err := readStatus(bytes.NewReader(data)); err == nil || !strings.Contains(err.Error(), "worker sandbox") {
		t.Fatalf("unexpected startup result: %v", err)
	}
}

// testPDF writes a one-page PDF saying "okur test", with annots as the
// page's annotations, objects 6 on.
func testPDF(t *testing.T, annots ...string) *os.File {
	t.Helper()
	content := "BT /F 14 Tf 12 80 Td (okur test) Tj ET\n"
	refs := ""
	for i := range annots {
		refs += fmt.Sprintf(" %d 0 R", 6+i)
	}
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 160 120] /Resources << /Font << /F 4 0 R >> >> /Contents 5 0 R /Annots [" + refs + " ] >>", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>", fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content)}
	objs = append(objs, annots...)
	return writePDF(t, objs)
}

// writePDF writes objs as objects 1 on, object 1 the catalog, and opens the
// file.
func writePDF(t testing.TB, objs []string) *os.File {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, obj := range objs {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, n := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	path := filepath.Join(t.TempDir(), "page.pdf")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
func TestWorkerRendersAndExtractsText(t *testing.T) {
	c, err := Open(context.Background(), testPDF(t))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(c.Pages) != 1 || c.Pages[0] != (Size{160, 120}) {
		t.Fatalf("dimensions %v", c.Pages)
	}
	text, err := c.Text(0)
	if err != nil {
		t.Fatal(err)
	}
	var line strings.Builder
	for _, g := range text.Glyphs {
		line.WriteRune(rune(g.Code))
	}
	if line.String() != "okur test" {
		t.Fatalf("text %q", line.String())
	}
	// The search index reads a page in one pass when it is not loaded, and
	// from its drawing when it is. Both must see the same text, the one
	// the page's glyphs give.
	fresh, err := Open(context.Background(), testPDF(t))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	for _, w := range []*Client{fresh, c} {
		st, err := w.Search(0)
		s := st.Search
		if _, lines := SearchLines(text.Glyphs); len(lines) == 0 || !slices.Equal(st.Lines, lines) || !slices.Equal(text.Lines, lines) {
			t.Fatalf("lines %v, want %v", st.Lines, lines)
		}
		if err != nil || s == "" || s != text.Search || s != SearchText(text.Glyphs) {
			t.Fatalf("index text %q %v", s, err)
		}
	}
	tile := Tile{Scale: 1, W: 160, H: 120}
	full, err := c.Render(tile)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(full, func(p uint32) bool { return p != 0xffffffff }) {
		t.Fatal("blank page")
	}
	tile.X, tile.Y, tile.W, tile.H = 10, 20, 120, 40
	part, err := c.Render(tile)
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 40; y++ {
		offset := (y+20)*160 + 10
		if !slices.Equal(part[y*120:(y+1)*120], full[offset:offset+120]) {
			t.Fatalf("tile disagrees with page at row %d", y)
		}
	}
}
func TestLinks(t *testing.T) {
	link := func(x0, x1 int, action string) string {
		return fmt.Sprintf("<< /Type /Annot /Subtype /Link /Rect [%d 10 %d 30] /Border [0 0 0] %s >>", x0, x1, action)
	}
	c, err := Open(context.Background(), testPDF(t,
		link(10, 30, "/A << /S /URI /URI (https://example.org/paper?id=1) >>"),
		link(40, 60, "/Dest [3 0 R /XYZ 0 120 0]"),
		link(70, 90, "/A << /S /URI /URI (file:///etc/passwd) >>"),
		link(100, 120, "/A << /S /URI /URI (https://example.org/\\r\\nevil) >>"),
	))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	text, err := c.Text(0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range text.Links {
		got = append(got, fmt.Sprintf("%v %d %q", l.X0, l.Page, l.URI))
	}
	// The worker passes every link on; the UI decides which it opens. A URI
	// with control characters is dropped.
	want := []string{`10 -1 "https://example.org/paper?id=1"`, `40 0 ""`, `70 -1 "file:///etc/passwd"`}
	if !slices.Equal(got, want) {
		t.Fatalf("links %q", got)
	}
}
func TestOutline(t *testing.T) {
	c, err := Open(context.Background(), writePDF(t, []string{
		"<< /Type /Catalog /Pages 2 0 R /Outlines 5 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 160 120] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 160 120] >>",
		"<< /Type /Outlines /First 6 0 R /Last 8 0 R /Count 3 >>",
		"<< /Title (Introduction) /Parent 5 0 R /Next 8 0 R /First 7 0 R /Last 7 0 R /Count 1 /Dest [3 0 R /XYZ 0 100 0] >>",
		"<< /Title (Flow\\r  over\\tbeds) /Parent 6 0 R /Dest [4 0 R /XYZ 10 60 0] >>",
		"<< /Title (Web) /Parent 5 0 R /Prev 6 0 R /A << /S /URI /URI (https://example.org) >> >>",
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, err := c.Outline()
	want := []Entry{{0, 0, 0, 20, "Introduction"}, {1, 1, 10, 60, "Flow over beds"}, {0, -1, 0, 0, "Web"}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("outline %+v, %v", got, err)
	}
	plain, err := Open(context.Background(), testPDF(t))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if entries, err := plain.Outline(); err != nil || len(entries) != 0 {
		t.Fatalf("no outline: %+v, %v", entries, err)
	}
}
func TestDarkTiles(t *testing.T) {
	c, err := Open(context.Background(), testPDF(t))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	light, err := c.Render(Tile{Scale: 1, W: 160, H: 120})
	if err != nil {
		t.Fatal(err)
	}
	dark, err := c.Render(Tile{Scale: 1, W: 160, H: 120, Dark: 1, Ink: 0xd0c8c0, Paper: 0x102030})
	if err != nil {
		t.Fatal(err)
	}
	ink := false
	for i, p := range light {
		switch {
		case p == 0xffffffff && dark[i] != 0xff102030:
			t.Fatalf("white paper became %x", dark[i])
		case p == 0xff000000 && dark[i] != 0xffd0c8c0:
			t.Fatalf("black ink became %x", dark[i])
		}
		ink = ink || p == 0xff000000
	}
	if !ink {
		t.Fatal("no black ink on the test page")
	}
	if _, err := c.Render(Tile{Scale: 1, W: 160, H: 120, Dark: 0, Ink: 1}); err == nil {
		t.Fatal("light tile with colors accepted")
	}
}

// lockedPDF is the test PDF locked with the password "sesame".
func lockedPDF(t *testing.T) *os.File {
	t.Helper()
	qpdf, err := exec.LookPath("qpdf")
	if err != nil {
		t.Skip("qpdf makes the locked test PDF")
	}
	plain := testPDF(t)
	locked := filepath.Join(t.TempDir(), "locked.pdf")
	if out, err := exec.Command(qpdf, "--encrypt", "sesame", "owner", "256", "--", plain.Name(), locked).CombinedOutput(); err != nil {
		t.Fatalf("qpdf: %v %s", err, out)
	}
	f, err := os.Open(locked)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// lockedWorker opens lockedPDF.
func lockedWorker(t *testing.T, ctx context.Context) *Client {
	t.Helper()
	c, err := Open(ctx, lockedPDF(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func TestLockedWorkerWaits(t *testing.T) {
	c := lockedWorker(t, context.Background())
	if !c.Locked || c.Pages != nil {
		t.Fatalf("locked %v, pages %v", c.Locked, c.Pages)
	}
	if _, err := c.Text(0); err == nil {
		t.Fatal("locked worker served text")
	}
}
func TestUnlock(t *testing.T) {
	c := lockedWorker(t, context.Background())
	for _, wrong := range []string{"", "open", "sesame\x00"} {
		if err := c.Unlock(wrong); err != ErrPassword || !c.Locked {
			t.Fatalf("%q: %v, locked %v", wrong, err, c.Locked)
		}
	}
	if err := c.Unlock("sesame"); err != nil || c.Locked || len(c.Pages) != 1 {
		t.Fatalf("unlock: %v, locked %v, pages %v", err, c.Locked, c.Pages)
	}
	text, err := c.Text(0)
	if err != nil || len(text.Glyphs) != len("okur test") {
		t.Fatalf("text after unlock: %v %v", text.Glyphs, err)
	}
}

// fails waits for a call that ctx's end must fail.
func fails(t *testing.T, what string, done chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal(what + " succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal(what + " still waits for the worker")
	}
}

// The end of ctx fails an Open whose worker started and never answers.
func TestCancelOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	started, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer started.Close()
	started.SetReadDeadline(time.Now().Add(10 * time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		c, err := Open(ctx, f)
		if err == nil {
			c.Close()
		}
		done <- err
	}()
	if _, err := started.Read(make([]byte, 1)); err != nil {
		t.Fatal("the worker did not start: ", err)
	}
	cancel()
	fails(t, "Open", done)
}

// The end of ctx, or Kill, fails an Unlock the worker does not answer.
func TestCancelUnlock(t *testing.T) {
	for _, kill := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := lockedWorker(t, ctx)
		if err := c.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- c.Unlock("secret") }()
		if kill {
			c.Kill()
		} else {
			cancel()
		}
		fails(t, "Unlock", done)
	}
}

func TestRejectOversizedReply(t *testing.T) {
	var b bytes.Buffer
	binary.Write(&b, le, int32(131073))
	if _, err := readCount(&b, 131072); err == nil {
		t.Fatal("accepted oversized text reply")
	}
}

func accessDenied(path string) bool {
	f, err := os.Open(path)
	if err == nil {
		f.Close()
		return false
	}
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.Close(fd)
		return false
	}
	// The policy lets the runtime start threads, but never a new process.
	if pid, _, errno := syscall.RawSyscall(syscall.SYS_CLONE, uintptr(syscall.SIGCHLD), 0, 0); errno == 0 {
		if pid == 0 {
			syscall.RawSyscall(syscall.SYS_EXIT_GROUP, 0, 0, 0)
		}
		return false
	}
	return true
}
func runConfined(t *testing.T, mode string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, mode)
	cmd.Env = append(os.Environ(), "OKUR_TEST_FILE="+path, "GOMAXPROCS=1", "GODEBUG=asyncpreemptoff=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", mode, err, out)
	}
}
func TestWorkerPermissionsOnExistingThreads(t *testing.T) {
	runConfined(t, "--test-worker-permissions")
}
func TestWorkerRuntimeAfterConfinement(t *testing.T) {
	runConfined(t, "--test-runtime-after-confine")
}
