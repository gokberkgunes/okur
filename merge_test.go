package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// An okur started later hands its path to the one listening, which takes
// it; once that one closes, nobody takes it. A socket left by an okur that
// died is taken over.
func TestHandOver(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "okur.sock")
	l := listen(sock)
	if l == nil {
		t.Skip("no unix sockets here")
	}
	paths := serve(l)
	if !handOver(sock, "/a b\nc.pdf") || <-paths != "/a b\nc.pdf" {
		t.Fatal("path not handed over")
	}
	if l2 := listen(sock); l2 != nil {
		t.Fatal("a second okur listens too")
	}
	l.Close()
	if handOver(sock, "/x.pdf") {
		t.Fatal("handed over to a closed okur")
	}
	os.WriteFile(sock, nil, 0600) // stale
	l = listen(sock)
	if l == nil {
		t.Fatal("stale socket not taken over")
	}
	l.Close()
}

// pairs is a listener whose connections are socket pairs, which work where
// named sockets are blocked.
type pairs chan net.Conn

func (p pairs) Accept() (net.Conn, error) {
	if c, ok := <-p; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}
func (p pairs) Close() error   { close(p); return nil }
func (p pairs) Addr() net.Addr { return nil }

// pair is a connection's two ends.
func pair(t *testing.T) (here, there net.Conn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Skip("no socket pair: ", err)
	}
	var ends [2]net.Conn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "pair")
		ends[i], err = net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ends[i].Close() })
	}
	return ends[0], ends[1]
}

// Sixteen paths wait for a window busy opening; the next is refused, until
// the window takes one.
func TestQueueFull(t *testing.T) {
	l := make(pairs)
	defer l.Close()
	paths := serve(l)
	hand := func(path string) bool {
		here, there := pair(t)
		l <- there
		return give(here, path)
	}
	for i := range 16 {
		if !hand(fmt.Sprintf("/%d.pdf", i)) {
			t.Fatalf("path %d refused", i)
		}
	}
	if hand("/16.pdf") {
		t.Fatal("taken with no place left")
	}
	if p := <-paths; p != "/0.pdf" {
		t.Fatal("first came ", p)
	}
	if !hand("/17.pdf") || hand("relative.pdf") {
		t.Fatal("want the absolute path only")
	}
	for i := range 16 {
		want := fmt.Sprintf("/%d.pdf", i+1)
		if i == 15 {
			want = "/17.pdf"
		}
		if p := <-paths; p != want {
			t.Fatalf("%s came, want %s", p, want)
		}
	}
}

// An okur that answers late still takes the path, once. One that answers
// after the other gave up, and opened its own window, does not open it too.
func TestLateAnswer(t *testing.T) {
	l := make(pairs)
	defer l.Close()
	paths := serve(l)
	here, there := pair(t)
	took := make(chan bool)
	go func() { took <- give(here, "/late.pdf") }()
	time.Sleep(50 * time.Millisecond)
	l <- there
	if !<-took || <-paths != "/late.pdf" {
		t.Fatal("not taken")
	}

	here, there = pair(t)
	here.Write([]byte("/gone.pdf\x00"))
	here.Close()
	l <- there
	here, there = pair(t)
	l <- there
	if !give(here, "/next.pdf") {
		t.Fatal("refused")
	}
	if p := <-paths; p != "/next.pdf" {
		t.Fatal("opened twice: ", p)
	}
	select {
	case p := <-paths:
		t.Fatal("opened twice: ", p)
	case <-time.After(50 * time.Millisecond):
	}
}

// A connection that sends nothing does not hold up the next: it would give
// up after two seconds.
func TestSilentConnection(t *testing.T) {
	l := make(pairs)
	defer l.Close()
	paths := serve(l)
	_, silent := pair(t)
	l <- silent
	here, there := pair(t)
	start := time.Now()
	go func() { l <- there }()
	if !give(here, "/a.pdf") || <-paths != "/a.pdf" {
		t.Fatal("not taken")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatal("held up for ", d)
	}
}

// An okur that ends before it answers took nothing: the other opens its own
// window.
func TestEndsUnanswered(t *testing.T) {
	here, there := pair(t)
	there.Close()
	if give(here, "/a.pdf") {
		t.Fatal("handed over to a closed okur")
	}
}
