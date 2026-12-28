package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadGraphicsRejectsUnsupportedFormats(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("plain"), 0644); err != nil {
		t.Fatal(err)
	}
	result := w.ReadGraphics("note.txt")
	if result.OK || !strings.Contains(result.Output, "unsupported image format") {
		t.Fatalf("text file accepted as graphics: %+v", result)
	}
}

func TestReadGraphicsLoadsPNG(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	// Minimal valid PNG header with IHDR width/height 1x1.
	png := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13, 'I', 'H', 'D', 'R',
		0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0)
	if err := os.WriteFile(filepath.Join(root, "dot.png"), png, 0644); err != nil {
		t.Fatal(err)
	}
	result := w.ReadGraphics("dot.png")
	if !result.OK {
		t.Fatalf("PNG rejected: %+v", result)
	}
	if result.ImageMime != "image/png" || len(result.ImageData) == 0 {
		t.Fatalf("image payload missing: %+v", result)
	}
	if !strings.Contains(result.Output, "PNG") || !strings.Contains(result.Output, "1x1") {
		t.Fatalf("summary missing format or dimensions: %q", result.Output)
	}
}

func TestReadGraphicsRejectsOversizedFile(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	big := make([]byte, 8<<20+1)
	copy(big, "\x89PNG\r\n\x1a\n")
	if err := os.WriteFile(filepath.Join(root, "big.png"), big, 0644); err != nil {
		t.Fatal(err)
	}
	result := w.ReadGraphics("big.png")
	if result.OK || !strings.Contains(result.Output, "exceeds") {
		t.Fatalf("oversized image accepted: %+v", result)
	}
}
