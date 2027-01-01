package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/tools"
)

func TestSetWorkspaceRoot(t *testing.T) {
	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origCwd) }()

	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	resolvedSub := sub
	if resolved, err := filepath.EvalSymlinks(sub); err == nil {
		resolvedSub = resolved
	}
	a := &Agent{tools: tools.New(root, tools.ModeAuto)}

	// Establish a persistent shell session rooted at the old directory.
	if res := a.tools.ShellContext(context.Background(), "pwd"); !res.OK {
		t.Fatalf("initial pwd: %#v", res)
	}

	if err := a.SetWorkspaceRoot(sub); err != nil {
		t.Fatalf("SetWorkspaceRoot: %v", err)
	}
	if got := a.WorkspaceRoot(); got != resolvedSub {
		t.Fatalf("WorkspaceRoot = %q, want %q", got, resolvedSub)
	}
	if cwd, _ := os.Getwd(); cwd != resolvedSub {
		t.Fatalf("process cwd = %q, want %q", cwd, resolvedSub)
	}
	// The persistent shell session restarted in the new directory.
	res := a.tools.ShellContext(context.Background(), "pwd")
	if !res.OK || !strings.Contains(strings.TrimSpace(res.Output), resolvedSub) {
		t.Fatalf("pwd after cd = %#v, want shell restarted in %q", res, resolvedSub)
	}

	// A file is not a directory; a missing path errors too.
	filePath := filepath.Join(root, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.SetWorkspaceRoot(filePath); err == nil {
		t.Fatal("SetWorkspaceRoot accepted a regular file")
	}
	if err := a.SetWorkspaceRoot(filepath.Join(root, "missing")); err == nil {
		t.Fatal("SetWorkspaceRoot accepted a missing directory")
	}

	// An enforced worker boundary cannot be escaped via /cd.
	a.tools.BoundaryRoot = root
	if err := a.SetWorkspaceRoot(sub); err == nil {
		t.Fatal("SetWorkspaceRoot escaped an enforced BoundaryRoot")
	}
}
