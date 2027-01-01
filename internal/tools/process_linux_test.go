//go:build linux

package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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
// semantics differ from the old one-shot contract in one respect: a command
// that finishes its foreground work returns immediately even if it left
// background jobs running in the session (previously the pipe stayed open
// until they exited). Cancellation itself keeps the old contract — it
// interrupts the foreground command, terminates the session, and kills the
// session's whole process group, background descendants included (see
// TestShellContextCancellationKillsSessionDescendants).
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

func processAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	// A zombie is dead for our purposes (its reaper may be slow in
	// containers where PID 1 does not reap promptly).
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(data)
	closeParen := strings.LastIndex(s, ")")
	if closeParen < 0 || closeParen+2 >= len(s) {
		return true
	}
	return s[closeParen+2] != 'Z'
}

// Cancellation must not leave orphaned descendants behind: a background job
// started in the persistent session shares the session's process group, so
// terminating the session on cancel kills it too. (Restores the safety
// contract of the pre-persistent-shell process-group-kill test.)
func TestShellContextCancellationKillsSessionDescendants(t *testing.T) {
	workspace := New(t.TempDir(), ModeAuto)
	pidFile := filepath.Join(t.TempDir(), "descendant.pid")
	res := workspace.ShellContext(context.Background(), "sleep 30 & echo $! > "+pidFile)
	if !res.OK {
		t.Fatalf("start background descendant: %#v", res)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read descendant pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("descendant pid = %q (err=%v)", strings.TrimSpace(string(raw)), err)
	}
	if !processAlive(pid) {
		t.Fatal("background descendant already dead before cancellation")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resultCh := make(chan Result, 1)
	go func() {
		resultCh <- workspace.ShellContext(ctx, "sleep 30")
	}()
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

	deadline := time.Now().Add(3 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("background descendant %d survived session cancellation", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
