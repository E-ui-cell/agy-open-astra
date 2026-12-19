//go:build windows

package tools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

var winProcessKernel32 = syscall.NewLazyDLL("kernel32.dll")
var winGenerateConsoleCtrlEvent = winProcessKernel32.NewProc("GenerateConsoleCtrlEvent")

const winCtrlBreakEvent = 1

func isolatePersistentShellCommand(cmd *exec.Cmd) {
	if cmd != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	}
}

func isolateNonInteractiveCommand(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	cmd.Cancel = func() error {
		return killNonInteractiveCommand(cmd)
	}
}

// killNonInteractiveCommand first sends CTRL+BREAK to the command's process
// group, then uses Windows taskkill /T to terminate descendants. The direct
// process kill is the final fallback. This works on Windows 7 without relying
// on nested Job Objects, which Windows 7 does not support.
func killNonInteractiveCommand(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	_, _, _ = winGenerateConsoleCtrlEvent.Call(winCtrlBreakEvent, uintptr(cmd.Process.Pid))
	time.Sleep(75 * time.Millisecond)

	taskkill := "taskkill.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		candidate := filepath.Join(root, "System32", taskkill)
		if _, err := os.Stat(candidate); err == nil {
			taskkill = candidate
		}
	}
	if err := exec.Command(taskkill, "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run(); err == nil {
		return nil
	}
	err := cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return os.ErrProcessDone
	}
	return err
}
