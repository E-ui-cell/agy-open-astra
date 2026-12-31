package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListFilesContextDoesNotReportLimitForSkippedDirectories(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := New(root, "auto")
	result := w.ListFilesContext(context.Background(), "")
	if !result.OK {
		t.Fatalf("list failed: %+v", result)
	}
	if strings.Contains(result.Output, "listing limited") {
		t.Fatalf("two-file directory reported a truncated listing: %q", result.Output)
	}
	if !strings.Contains(result.Output, "a.txt") || !strings.Contains(result.Output, "b.txt") {
		t.Fatalf("listing missing files: %q", result.Output)
	}
}
