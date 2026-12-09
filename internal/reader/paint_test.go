package reader

import (
	"slices"
	"testing"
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
