package main

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// socketPath is where the okur that takes new documents listens: one for
// each Wayland display, in the user's own runtime directory. "" without one.
func socketPath() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(dir) {
		return ""
	}
	display := os.Getenv("WAYLAND_DISPLAY")
	if display == "" {
		display = "wayland-0"
	}
	return filepath.Join(dir, "okur-"+filepath.Base(display)+".sock")
}

// handOver gives an absolute path to the okur already open, which opens it
// in a tab. It reports whether that okur took the path, not whether the
// document opened: that okur's status line tells.
func handOver(sock, path string) bool {
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return false
	}
	return give(c, path)
}

// give sends the path and waits for the ok.
func give(c net.Conn, path string) bool {
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.WriteString(c, path+"\x00"); err != nil {
		return false
	}
	reply, err := bufio.NewReader(c).ReadString('\n')
	return err == nil && reply == "ok\n"
}

// listen makes the socket, unless another okur listens already. Okurs started
// later wait on it until serve answers, or open their own window if this one
// ends before that. The listener's Close removes the socket.
func listen(sock string) net.Listener {
	l, err := net.Listen("unix", sock)
	if err != nil {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close() // another okur listens
			return nil
		}
		os.Remove(sock) // left by an okur that died
		if l, err = net.Listen("unix", sock); err != nil {
			return nil
		}
	}
	return l
}

// serve takes the paths okurs started later hand over.
func serve(l net.Listener) <-chan string {
	paths := make(chan string, 16)
	var mu sync.Mutex // the only sender: a free place stays free until used
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return // closed
			}
			// Aside: one that sends nothing does not hold up the others.
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(2 * time.Second))
				path, err := bufio.NewReader(io.LimitReader(c, 4097)).ReadString(0)
				path = strings.TrimSuffix(path, "\x00")
				if err != nil || !filepath.IsAbs(path) {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				if len(paths) == cap(paths) {
					return // the window is still opening the others
				}
				// The ok comes first: it fails if the other okur gave up
				// waiting, and has its own window by now.
				if _, err := io.WriteString(c, "ok\n"); err == nil {
					paths <- path
				}
			}()
		}
	}()
	return paths
}
