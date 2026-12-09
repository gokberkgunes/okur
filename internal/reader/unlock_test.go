package reader

import (
	"testing"

	"okur/internal/config"
	"okur/internal/display"
)

func TestPasswordPrompt(t *testing.T) {
	var p prompt
	for _, r := range "şifre" {
		if p.key(display.Event{Key: 0x1000000 + int(r), Text: r}) != typing {
			t.Fatal("typing ended the prompt")
		}
	}
	p.key(display.Event{Key: 0xff08})
	p.key(display.Event{Key: 0xffe1}) // Shift alone types nothing
	if string(p.typed) != "şifr" {
		t.Fatalf("typed %q", string(p.typed))
	}
	if p.key(display.Event{Key: 0xff0d}) != submit || p.key(display.Event{Key: 0xff1b}) != quit {
		t.Fatal("Return submits, Escape quits")
	}
	c := canvas{make([]uint32, 600*400), 600, 400}
	p.wrong = true
	p.paint(c, 1, config.Default())
	if c.pix[200*600+300] != 0xff000000 {
		t.Fatal("no black box in the middle")
	}
}
