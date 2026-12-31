//go:build !linux && !windows

package tools

import (
	"os"
	"os/exec"
)

// trackedProcess is only enhanced on Windows (Job Objects); other platforms
// retain plain child handling.
type trackedProcess struct{}

func startTrackedCommand(cmd *exec.Cmd) (*trackedProcess, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &trackedProcess{}, nil
}

func (t *trackedProcess) KillTree() {}

func (t *trackedProcess) Close() {}

// isolateNonInteractiveCommand is Linux-specific; other platforms retain
// their native subprocess session behavior.
func isolateNonInteractiveCommand(cmd *exec.Cmd) {}

func killNonInteractiveCommand(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	return cmd.Process.Kill()
}

// isolatePersistentShellCommand is a no-op on platforms without setsid.
// (From issue-1 shell_session.)
func isolatePersistentShellCommand(cmd *exec.Cmd) {}
