package pdf

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"syscall"
	"testing"
	"unsafe"
)

// tilePDF writes a page whose tiles differ everywhere: a red ground, and on
// it a half-transparent group, which MuPDF draws in a pixmap of its own.
func tilePDF(t testing.TB) *Client {
	t.Helper()
	stream := func(dict, s string) string {
		return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(s), s)
	}
	c, err := Open(context.Background(), writePDF(t, []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 160 120] /Contents 4 0 R /Resources << /ExtGState << /G << /ca 0.5 >> >> /XObject << /X 5 0 R >> >> >>",
		stream("", "1 0 0 rg 0 0 150 110 re f /G gs /X Do"),
		stream("/Type /XObject /Subtype /Form /BBox [0 0 160 120] /Group << /S /Transparency >>", "0 0 1 rg 0 0 80 60 re f 0 1 0 rg 40 30 m 140 50 l 60 110 l f"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// A worker draws every tile into the same bytes. Each must come out as from a
// worker that drew nothing before it.
func TestTilesShareTheirBytes(t *testing.T) {
	dark := func(tile Tile) Tile {
		tile.Dark, tile.Ink, tile.Paper = 1, 0xd0c8c0, 0x102030
		return tile
	}
	large := Tile{Scale: 12.8, W: MaxTileWidth, H: TileHeight}
	small := Tile{Scale: 1, X: 30, Y: 20, W: 50, H: 40}
	c := tilePDF(t)
	for i, tile := range []Tile{
		large, small, dark(large), dark(small), large,
		{Scale: 1, Rotation: 1, W: 120, H: 160},
		dark(Tile{Scale: 2, Rotation: 3, X: 100, Y: 50, W: 140, H: 270}),
		{Scale: 1, X: 140, Y: 100, W: 100, H: 80},   // past the page's corner
		{Scale: 1, X: 1000, Y: 1000, W: 64, H: 64},  // off the page
		{Scale: 1, Rotation: 2, X: 159, W: 1, H: 1}, // one pixel
		small,
	} {
		got, err := c.Render(tile)
		if err != nil {
			t.Fatal(i, err)
		}
		want, err := tilePDF(t).Render(tile)
		if err != nil {
			t.Fatal(i, err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("tile %d, %+v: not as a new worker draws it", i, tile)
		}
	}
}

// A tile that fails half-way sends its error and no pixels, and leaves nothing
// in the next tile. The worker runs out of memory for the group, after the
// ground is drawn.
func TestTileAfterFailure(t *testing.T) {
	c := tilePDF(t)
	small, large := Tile{Scale: 1, W: 160, H: 120}, Tile{Scale: 12.8, W: MaxTileWidth, H: TileHeight}
	want, err := c.Render(small)
	if err != nil {
		t.Fatal(err)
	}
	limit := func(set, old *syscall.Rlimit) {
		t.Helper()
		if _, _, e := syscall.RawSyscall6(syscall.SYS_PRLIMIT64, uintptr(c.cmd.Process.Pid), syscall.RLIMIT_AS, uintptr(unsafe.Pointer(set)), uintptr(unsafe.Pointer(old)), 0, 0); e != 0 {
			t.Fatal("prlimit: ", e)
		}
	}
	var old syscall.Rlimit
	limit(nil, &old)
	limit(&syscall.Rlimit{Cur: 1 << 20, Max: old.Max}, nil)
	px, err := c.Render(large)
	var pageErr PageError
	if !errors.As(err, &pageErr) || px != nil {
		t.Fatalf("%d pixels, error %v", len(px), err)
	}
	t.Log(err)
	limit(&old, nil)
	got, err := c.Render(small)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("the tile after a failed one differs: %v", err)
	}
	got, err = c.Render(large)
	if err != nil {
		t.Fatal(err)
	}
	if want, err = tilePDF(t).Render(large); err != nil || !slices.Equal(got, want) {
		t.Fatalf("the failed tile drawn again differs: %v", err)
	}
}
