package reader

import (
	"testing"

	"okur/internal/config"
)

func TestHighlightColors(t *testing.T) {
	a := App{}
	a.useConfig(config.Default())
	a.cfg.Highlights = []uint32{1, 2, 3}
	if a.highlightColor(Mark{Color: 4}) != 2 {
		t.Fatal("a color past the list should wrap")
	}
}
