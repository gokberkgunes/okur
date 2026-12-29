package main

import (
	"context"
	"fmt"
	"net"
	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
	"okur/internal/pdf"
	"okur/internal/reader"
	"os"
	"path/filepath"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("usage: okur [--new] paper.pdf")
		return
	}
	if len(args) == 1 && args[0] == "--worker" {
		if pdf.Worker() != nil {
			os.Exit(1)
		}
		return
	}
	// --new: a window of its own, not a tab in the okur already open.
	own := len(args) == 2 && args[0] == "--new"
	if own {
		args = args[1:]
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: okur [--new] paper.pdf")
		os.Exit(2)
	}
	if err := read(args[0], own); err != nil {
		fmt.Fprintln(os.Stderr, "okur:", err)
		os.Exit(1)
	}
}

func read(path string, own bool) error {
	// A bad config stops okur before the window opens.
	cfgPath, err := config.Path()
	if err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	// With tabs, the okur already open shows the document, and this one
	// ends. Else this one takes the documents opened later.
	var l net.Listener
	if sock := socketPath(); cfg.Tabs && sock != "" {
		if !own {
			f, err := reader.OpenFile(path)
			if err != nil {
				return err
			}
			f.Close()
			if abs, err := filepath.Abs(path); err == nil && handOver(sock, abs) {
				return nil
			}
		}
		if l = listen(sock); l != nil {
			defer l.Close()
		}
	}
	// fontconfig takes some 20 ms to start: find the font while the worker
	// starts and the document is hashed for its reading state. The worker
	// starts before the window: no display descriptor may exist yet to leak
	// into it.
	type found struct {
		font *font.Font
		err  error
	}
	fonts := make(chan found, 1)
	go func() {
		ui, err := font.Open(cfg.Font)
		fonts <- found{ui, err}
	}()
	doc, err := reader.OpenDoc(context.Background(), path)
	if err != nil {
		return err
	}
	win, err := display.Open(filepath.Base(path) + " — okur")
	if err != nil {
		doc.Close()
		return err
	}
	defer win.Close()
	ui := <-fonts
	if ui.err != nil {
		doc.Close()
		return ui.err
	}
	// Only now does it answer: had it failed above, the okurs waiting for the
	// answer would open their own windows.
	var paths <-chan string
	refuse := func() {}
	if l != nil {
		paths, refuse = serve(l), func() { l.Close() }
	}
	return reader.Run(win, doc, paths, refuse, cfg, cfgPath, ui.font)
}
