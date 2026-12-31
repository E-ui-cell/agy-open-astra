//go:build linux

package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsolateNonInteractiveCommandStartsNewSession(t *testing.T) {
	cmd := exec.Command("sh", "-c", "true")
	isolateNonInteractiveCommand(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatal("non-interactive shell command must start in a separate session")
	}
}

func TestShellContextCancellationKillsBackgroundDescendants(t *testing.T) {
	workspace := New(t.TempDir(), ModeAuto)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyFile := filepath.Join(t.TempDir(), "child-started")
	command := "sleep 30 & echo ready > " + readyFile + "; wait"
	resultCh := make(chan Result, 1)
	go func() {
		resultCh <- workspace.ShellContext(ctx, command)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("background child did not start before the test deadline")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case result := <-resultCh:
		if result.OK {
			t.Fatalf("cancelled shell command succeeded: %#v", result)
		}
		if !strings.Contains(result.Output, "command interrupted") {
			t.Fatalf("cancelled shell result = %q, want command interrupted", result.Output)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shell command did not stop promptly; a background descendant may still hold stdout/stderr open")
	}
}

// With persistent shell sessions (grafted from issue-1), cancellation
// semantics changed deliberately: a foreground command is interrupted and
// its session terminated, while background jobs (&) belong to the retained
// session by design. This replaces the one-shot process-group-kill test.
func TestShellContextCancellationInterruptsForegroundAndRestartsSession(t *testing.T) {
	workspace := New(t.TempDir(), ModeAuto)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resultCh := make(chan Result, 1)
	go func() {
		resultCh <- workspace.ShellContext(ctx, "sleep 30")
	}()
	// Let the foreground command start inside the session.
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case result := <-resultCh:
		if result.OK {
			t.Fatalf("cancelled shell command succeeded: %#v", result)
		}
		if !strings.Contains(result.Output, "command interrupted") {
			t.Fatalf("cancelled shell result = %q, want command interrupted", result.Output)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not interrupt the foreground command")
	}

	// The interrupted session was terminated; the next command starts fresh.
	res := workspace.ShellContext(context.Background(), "echo session-ok")
	if !res.OK || !strings.Contains(res.Output, "session-ok") {
		t.Fatalf("shell after cancellation = %#v, want fresh-session echo", res)
	}
}
