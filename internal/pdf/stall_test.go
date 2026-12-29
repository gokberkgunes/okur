package pdf

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// slowness is how long a slow worker holds a request.
const slowness = 300 * time.Millisecond

// holdRequests makes a worker started on a document named hang-N.pdf never
// answer requests of op N, and on slow-N.pdf answer them late. The real worker
// runs behind it, sandboxed as ever.
func holdRequests() {
	name, _ := os.Readlink("/proc/self/fd/3")
	var how string
	var op int32
	name = strings.NewReplacer("-", " ", ".", " ").Replace(filepath.Base(name))
	if n, _ := fmt.Sscanf(name, "%s %d pdf", &how, &op); n != 2 || how != "hang" && how != "slow" {
		return
	}
	in := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		os.Exit(2)
	}
	os.Stdin = r
	go func() {
		defer w.Close()
		for {
			var q request
			if binary.Read(in, le, &q) != nil {
				return
			}
			if q.Op == op && how == "hang" {
				io.Copy(io.Discard, in) // the worker gets nothing more
				return
			}
			if q.Op == op {
				time.Sleep(slowness)
			}
			binary.Write(w, le, q)
			if q.Op == 4 {
				io.CopyN(w, in, int64(q.Page))
			}
		}
	}()
}

// limits sets how long workers may take, for this test.
func limits(t *testing.T, d time.Duration) {
	was := answerLimit
	answerLimit = d
	t.Cleanup(func() { answerLimit = was })
}

// named links f's document under a name that holdRequests knows.
func named(t *testing.T, f *os.File, name string) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.Link(f.Name(), path); err != nil {
		t.Fatal(err)
	}
	g, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	return g
}

// start opens a worker on f with time to spare: only what comes after it is
// held to the test's limits.
func start(t *testing.T, f *os.File) *Client {
	t.Helper()
	c, err := Open(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// stalled checks a call failed as a hung worker's: not as its page's error,
// and with the worker gone and reaped by the one Close.
func stalled(t *testing.T, c *Client, err error) {
	t.Helper()
	var pageErr PageError
	if err == nil || errors.As(err, &pageErr) || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("a hung worker: %v", err)
	}
	c.Close()
	if ws, ok := c.cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("the worker ended with %v", c.cmd.ProcessState)
	}
}

var requests = []struct {
	name string
	op   int
	call func(*Client) error
}{
	{"tile", 1, func(c *Client) error { _, err := c.Render(Tile{Scale: 1, W: 160, H: 120}); return err }},
	{"text", 2, func(c *Client) error { _, err := c.Text(0); return err }},
	{"search", 3, func(c *Client) error { _, err := c.Search(0); return err }},
	{"outline", 5, func(c *Client) error { _, err := c.Outline(); return err }},
}

// A worker that hangs on a request is killed. Others are answered before it,
// and by the worker opened next.
func TestHungRequests(t *testing.T) {
	doc := testPDF(t)
	for i, q := range requests {
		t.Run(q.name, func(t *testing.T) {
			f := named(t, doc, fmt.Sprintf("hang-%d.pdf", q.op))
			c := start(t, f)
			other := requests[(i+1)%len(requests)]
			if err := other.call(c); err != nil {
				t.Fatalf("%s before it: %v", other.name, err)
			}
			limits(t, 100*time.Millisecond)
			done := make(chan error, 1)
			go func() { done <- q.call(c) }()
			select {
			case err := <-done:
				stalled(t, c, err)
			case <-time.After(10 * time.Second):
				t.Fatal("still waits for the worker")
			}
			limits(t, time.Minute)
			if err := other.call(start(t, f)); err != nil {
				t.Fatalf("%s from the next worker: %v", other.name, err)
			}
		})
	}
}

// A worker that never gives its first answer fails Open.
func TestHungOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	limits(t, 100*time.Millisecond)
	done := make(chan error, 1)
	go func() { _, err := Open(context.Background(), f); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "no answer") {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Open still waits for the worker")
	}
}

// Nothing hurries the user at the password box: only the password's answer
// has a limit.
func TestHungUnlock(t *testing.T) {
	doc := lockedPDF(t)
	limits(t, time.Second)
	c := start(t, doc)
	time.Sleep(answerLimit + 200*time.Millisecond)
	if err := c.Unlock("wrong"); err != ErrPassword {
		t.Fatal(err)
	}
	time.Sleep(answerLimit + 200*time.Millisecond)
	if err := c.Unlock("sesame"); err != nil {
		t.Fatal(err)
	}
	c = start(t, named(t, doc, "hang-4.pdf"))
	stalled(t, c, c.Unlock("sesame"))
}

// A slow answer within the limit is good, and its timer never hits what comes
// after it.
func TestSlowRequests(t *testing.T) {
	doc := testPDF(t)
	for _, q := range requests {
		t.Run(q.name, func(t *testing.T) {
			t.Parallel()
			c := start(t, named(t, doc, fmt.Sprintf("slow-%d.pdf", q.op)))
			const limit = 5 * slowness
			for range 2 {
				began := time.Now()
				if err := c.within(limit, func() error { return q.call(c) }); err != nil {
					t.Fatal(err)
				}
				if took := time.Since(began); took < slowness {
					t.Fatalf("not slow: %v", took)
				}
				time.Sleep(limit)
			}
		})
	}
}

// A timer that fires just as the answer comes fails that request, not a later
// one: a request that worked leaves a worker that works.
func TestLimitRace(t *testing.T) {
	doc := testPDF(t)
	c := start(t, doc)
	call := requests[1].call
	call(c) // loads the page
	began := time.Now()
	for range 20 {
		if err := call(c); err != nil {
			t.Fatal(err)
		}
	}
	usual := time.Since(began) / 20
	hung := 0
	for i := range 60 {
		if err := c.within(usual*time.Duration(i%20+1)/10, func() error { return call(c) }); err != nil {
			hung++
			stalled(t, c, err)
			c = start(t, doc)
			call(c)
			continue
		}
		time.Sleep(time.Millisecond)
		if err := call(c); err != nil {
			t.Fatalf("after an answer in time: %v", err)
		}
	}
	t.Logf("%d of 60 over the limit, a request takes %v", hung, usual)
}

// Closing a document around the moment its hung worker's time is up: the
// request returns, and the worker is reaped.
func TestCloseAtLimit(t *testing.T) {
	f := named(t, testPDF(t), "hang-1.pdf")
	for i := range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		c, err := Open(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		const limit = 20 * time.Millisecond
		done := make(chan error, 1)
		go func() { done <- c.within(limit, func() error { return requests[0].call(c) }) }()
		time.Sleep(limit + time.Duration(i-10)*200*time.Microsecond)
		if i%2 == 0 {
			cancel()
		} else {
			c.Kill()
		}
		fails(t, "Render", done)
		c.Close()
		cancel()
		if c.cmd.ProcessState == nil {
			t.Fatal("the worker was not reaped")
		}
	}
}
