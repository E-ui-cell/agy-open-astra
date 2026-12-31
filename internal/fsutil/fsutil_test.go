package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf8"
)

func TestWriteFileAtomicRoundTripAndReplace(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "sub", "settings.json")

	if err := WriteFileAtomic(dst, []byte("first"), 0600, 0700); err != nil {
		t.Fatalf("first write: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "first" {
		t.Fatalf("after first write: %q, err=%v", got, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("perm = %v, err=%v, want 0600", info.Mode().Perm(), err)
		}
	}

	// Replacement over the existing file must succeed and swap content.
	if err := WriteFileAtomic(dst, []byte("second-content"), 0600, 0700); err != nil {
		t.Fatalf("replace write: %v", err)
	}
	got, err = os.ReadFile(dst)
	if err != nil || string(got) != "second-content" {
		t.Fatalf("after replace: %q, err=%v", got, err)
	}

	// No temp litter left behind on success.
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "settings.json" {
			t.Fatalf("unexpected leftover file %q", e.Name())
		}
	}
}

func TestTruncateUTF8NeverSplitsRune(t *testing.T) {
	s := "héllo wörld" // multi-byte runes
	for n := 0; n <= len(s)+2; n++ {
		out := TruncateUTF8(s, n)
		if len(out) > n {
			t.Fatalf("TruncateUTF8(%d) len=%d > max", n, len(out))
		}
		if !utf8.ValidString(out) {
			t.Fatalf("TruncateUTF8(%d) = invalid UTF-8 %q", n, out)
		}
	}
	if got := TruncateUTF8(s, len(s)); got != s {
		t.Fatalf("exact fit changed string: %q", got)
	}
	if got := TruncateUTF8(s, -1); got != "" {
		t.Fatalf("negative max = %q, want empty", got)
	}
}
