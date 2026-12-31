package fsutil

import (
	"os"
	"testing"
)

func TestIsTerminalFileRejectsNonTerminals(t *testing.T) {
	if IsTerminalFile(nil) {
		t.Fatal("nil file reported as terminal")
	}
	// /dev/null is a character device: the ModeCharDevice heuristic used
	// before falsely called it a terminal; the ioctl check must not.
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Skipf("open %s: %v", os.DevNull, err)
	}
	defer null.Close()
	if IsTerminalFile(null) {
		t.Fatal("/dev/null reported as terminal")
	}
	// Pipes are not terminals either.
	r, w, err := os.Pipe()
	if err != nil {
		t.Skipf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminalFile(r) || IsTerminalFile(w) {
		t.Fatal("pipe reported as terminal")
	}
}
