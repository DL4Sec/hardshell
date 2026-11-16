package session

import (
	"os"
	"testing"
)

func TestStartRawSessionNonTTYFallback(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if IsTerminal(int(r.Fd())) {
		t.Fatal("expected pipe fd to not be a terminal")
	}

	cleanup, cols, rows, err := StartRawSession(int(r.Fd()), func(c, r uint16) error {
		return nil
	})
	if err != nil {
		t.Fatalf("StartRawSession on non-TTY failed: %v", err)
	}
	defer cleanup()

	if cols != DefaultCols || rows != DefaultRows {
		t.Fatalf("expected default %dx%d on pipe, got %dx%d", DefaultCols, DefaultRows, cols, rows)
	}
}
