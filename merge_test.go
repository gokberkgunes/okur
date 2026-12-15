package main

import (
	"os"
	"path/filepath"
	"testing"
)

// An okur started later hands its path to the one listening, which takes
// it; once that one closes, nobody takes it. A socket left by an okur that
// died is taken over.
func TestHandOver(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "okur.sock")
	l, paths := listen(sock)
	if l == nil {
		t.Skip("no unix sockets here")
	}
	if !handOver(sock, "/a b\nc.pdf") || <-paths != "/a b\nc.pdf" {
		t.Fatal("path not handed over")
	}
	if l2, _ := listen(sock); l2 != nil {
		t.Fatal("a second okur listens too")
	}
	l.Close()
	if handOver(sock, "/x.pdf") {
		t.Fatal("handed over to a closed okur")
	}
	os.WriteFile(sock, nil, 0600) // stale
	l, _ = listen(sock)
	if l == nil {
		t.Fatal("stale socket not taken over")
	}
	l.Close()
}
