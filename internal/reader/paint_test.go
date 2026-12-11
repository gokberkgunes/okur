package reader

import (
	"okur/internal/config"
	"okur/internal/font"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWrap(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"a long note  that wraps", []string{"a long", "note that", "wraps"}},
		{"https://example.org/x", []string{"https://ex", "ample.org/", "x"}},
		{"", []string{""}},
	} {
		count := func(s string) int { return len([]rune(s)) }
		if got := wrap(c.in, count, 10); !slices.Equal(got, c.want) {
			t.Errorf("wrap(%q) = %q", c.in, got)
		}
	}
}

// clip keeps the longest start of s that fits with …, measured as drawn.
func TestClip(t *testing.T) {
	f, err := font.Open(config.Default().Font)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u := measures(f)
	long := strings.Repeat("çok uzun bir başlık ", 52)
	for _, s := range []string{"", "a", "short title", "Öğrenme • ğüşı", long} {
		for w := 0; w <= f.Width(s)+2; w += 1 + w/7 {
			got := clip(u, s, w)
			if f.Width(s) <= w {
				if got != s {
					t.Fatalf("%q fits %d, got %q", s, w, got)
				}
				continue
			}
			kept := strings.TrimSuffix(got, "…")
			if !strings.HasPrefix(s, kept) || (kept != "" && f.Width(got) > w) {
				t.Fatalf("%q at %d: %q", s, w, got)
			}
			if next := []rune(s[len(kept):]); len(next) > 0 && f.Width(kept+string(next[0])+"…") <= w {
				t.Fatalf("%q at %d: %q could keep more", s, w, got)
			}
		}
	}
	start := time.Now()
	clip(u, long, 180)
	if d := time.Since(start); d > time.Millisecond {
		t.Fatalf("clipping a long title took %v", d)
	}
}
