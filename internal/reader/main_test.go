package reader

import (
	"okur/internal/pdf"
	"os"
	"testing"
)

// The speed test starts this test binary as the sandboxed PDF worker.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--worker" {
		if pdf.Worker() != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}
