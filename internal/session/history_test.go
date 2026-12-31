package session

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecentPrompts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".agy", "history")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	files := []struct {
		name string
		body string
	}{
		{"20260101T000000.000Z.jsonl", `{"role":"user","content":"first"}
{"role":"model","content":"ok"}
`},
		{"20260102T000000.000Z.jsonl", `{"role":"user","content":"second"}
{"role":"user","content":"third"}
`},
	}
	for _, f := range files {
		p := filepath.Join(dir, f.name)
		if err := os.WriteFile(p, []byte(f.body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, time.Now(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := RecentPrompts(10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"first", "second", "third"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestRecentPromptsReadsCompressedSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".agy", "history")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	body := `{"role":"user","content":"compressed prompt"}
{"role":"model","content":"ok"}
`
	gzipPath := filepath.Join(dir, "20260103T000000.000Z.jsonl.gz")
	f, err := os.Create(gzipPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(gzipPath, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}

	got, err := RecentPrompts(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "compressed prompt" {
		t.Fatalf("compressed prompts = %v, want [compressed prompt]", got)
	}
}
