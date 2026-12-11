package main

import (
	"fmt"
	"okur/internal/config"
	"okur/internal/display"
	"okur/internal/font"
	"okur/internal/pdf"
	"okur/internal/reader"
	"os"
	"path/filepath"
	"syscall"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println("usage: okur paper.pdf")
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--worker" {
		if pdf.Worker() != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: okur paper.pdf")
		os.Exit(2)
	}
	if err := read(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "okur:", err)
		os.Exit(1)
	}
}

func read(path string) error {
	// A bad config stops okur before the window opens.
	cfgPath, err := config.Path()
	if err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	// O_NONBLOCK: opening a FIFO would wait for a writer. A regular file
	// ignores it.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	// Hash the document for its reading state while the worker starts and
	// the window opens. The worker starts before the window: no display
	// descriptor may exist yet to leak into it.
	type state struct {
		store  reader.Store
		record reader.Record
		err    error
	}
	loaded := make(chan state, 1)
	go func() {
		s, r, err := reader.OpenStore(f, path)
		loaded <- state{s, r, err}
	}()
	// fontconfig takes some 20 ms to start: find the font meanwhile too.
	type found struct {
		font *font.Font
		err  error
	}
	fonts := make(chan found, 1)
	go func() {
		ui, err := font.Open(cfg.Font)
		fonts <- found{ui, err}
	}()
	client, err := pdf.Open(f)
	if err != nil {
		return err
	}
	win, err := display.Open(filepath.Base(path) + " — okur")
	if err != nil {
		client.Close()
		return err
	}
	defer win.Close()
	ui := <-fonts
	if ui.err != nil {
		client.Close()
		return ui.err
	}
	// A locked document asks for its password in the window; each worker
	// started later gets it too.
	password := ""
	if client.Locked {
		pw, ok, err := reader.Unlock(win, client, cfg, ui.font)
		if err != nil || !ok {
			client.Close()
			return err
		}
		password = pw
	}
	open := func() (*pdf.Client, error) {
		c, err := pdf.Open(f)
		if err == nil && c.Locked {
			if err = c.Unlock(password); err != nil {
				c.Close()
				return nil, err
			}
		}
		return c, err
	}
	s := <-loaded
	if s.err != nil {
		client.Close()
		return s.err
	}
	return reader.Run(win, client, open, s.store, s.record, cfg, cfgPath, ui.font)
}
