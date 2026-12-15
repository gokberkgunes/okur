package main

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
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

// handOver gives an absolute path to the okur already open, which shows it
// in a tab. It reports whether that okur took it.
func handOver(sock, path string) bool {
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.WriteString(c, path+"\x00"); err != nil {
		return false
	}
	reply, err := bufio.NewReader(c).ReadString('\n')
	return err == nil && reply == "ok\n"
}

// listen takes the paths okurs started later hand over, unless another
// okur takes them already. The listener's Close removes the socket.
func listen(sock string) (net.Listener, <-chan string) {
	l, err := net.Listen("unix", sock)
	if err != nil {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close() // another okur listens
			return nil, nil
		}
		os.Remove(sock) // left by an okur that died
		if l, err = net.Listen("unix", sock); err != nil {
			return nil, nil
		}
	}
	paths := make(chan string, 16)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return // closed
			}
			c.SetDeadline(time.Now().Add(2 * time.Second))
			path, err := bufio.NewReader(io.LimitReader(c, 4097)).ReadString(0)
			path = strings.TrimSuffix(path, "\x00")
			if err == nil && filepath.IsAbs(path) {
				select {
				case paths <- path:
					io.WriteString(c, "ok\n")
				default: // the window is still opening the others
				}
			}
			c.Close()
		}
	}()
	return l, paths
}
