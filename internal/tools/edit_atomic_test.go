package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditFileCheckedRejectsStaleSHA256(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha beta"), 0644); err != nil {
		t.Fatal(err)
	}
	stale := strings.Repeat("0", 64)
	result := w.EditFileChecked("a.txt", "beta", "gamma", stale, false)
	if result.OK || !strings.Contains(result.Output, "STALE_FILE") {
		t.Fatalf("stale precondition accepted: %+v", result)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(b) != "alpha beta" {
		t.Fatalf("rejected edit modified the file: %q", string(b))
	}
}

func TestEditFileCheckedAcceptsMatchingSHA256(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	original := []byte("alpha beta")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), original, 0644); err != nil {
		t.Fatal(err)
	}
	sum := fileSHA256(original)
	result := w.EditFileChecked("a.txt", "beta", "gamma", sum, false)
	if !result.OK {
		t.Fatalf("matching precondition rejected: %+v", result)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(b) != "alpha gamma" {
		t.Fatalf("unexpected contents: %q", string(b))
	}
}

func TestEditFileCheckedPreservesBOMAndCRLF(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	body := []byte("\xef\xbb\xbffIRST\r\nsecond\r\n")
	if err := os.WriteFile(filepath.Join(root, "crlf.txt"), body, 0644); err != nil {
		t.Fatal(err)
	}
	// The old_text uses LF; the editor must match against the file's CRLF.
	if result := w.EditFileChecked("crlf.txt", "fIRST\nsecond", "first\nsecond", "", false); !result.OK {
		t.Fatalf("CRLF-normalized edit failed: %+v", result)
	}
	b, err := os.ReadFile(filepath.Join(root, "crlf.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := "\xef\xbb\xbffirst\r\nsecond\r\n"
	if string(b) != want {
		t.Fatalf("BOM/CRLF not preserved:\n got %q\nwant %q", string(b), want)
	}
}

func TestEditFileCheckedRefusesBinaryAndLeavesNoTempFiles(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0x00, 0x01, 0x02}, 0644); err != nil {
		t.Fatal(err)
	}
	if result := w.EditFileChecked("bin.dat", "x", "y", "", false); result.OK {
		t.Fatal("binary edit accepted")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temp files leaked: %d entries", len(entries))
	}
}

func TestEditFileCheckedRejectsEmptyOldText(t *testing.T) {
	root := t.TempDir()
	w := New(root, "auto")
	path := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(path, []byte("alpha beta"), 0600); err != nil {
		t.Fatal(err)
	}
	result := w.EditFileChecked("sample.txt", "", "INSERTED", "", true)
	if result.OK {
		t.Fatalf("empty old_text was accepted: %#v", result)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "alpha beta" {
		t.Fatalf("empty old_text modified the file: %q", data)
	}
}
