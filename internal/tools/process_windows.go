//go:build windows

package tools

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winToolsKernel32       = syscall.NewLazyDLL("kernel32.dll")
	winGenerateConsoleCtrl = winToolsKernel32.NewProc("GenerateConsoleCtrlEvent")
	winResumeThread        = winToolsKernel32.NewProc("ResumeThread")
)

const winCtrlBreakEvent = 1

// isolateNonInteractiveCommand gives each Windows command its own process
// group so cancellation can interrupt or terminate descendants cleanly,
// and routes cancellation through killNonInteractiveCommand.
func isolateNonInteractiveCommand(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
	if cmd.Cancel != nil {
		cmd.Cancel = func() error { return killNonInteractiveCommand(cmd) }
	}
}

// killNonInteractiveCommand first tries a CTRL_BREAK_EVENT to the child's
// process group (letting well-behaved children clean up) and then falls
// back to terminating the direct child. Descendants that ignore the
// console event are collected by the per-command Job Object when one is
// attached via trackCommandProcess.
func killNonInteractiveCommand(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	_, _, _ = winGenerateConsoleCtrl.Call(winCtrlBreakEvent, uintptr(cmd.Process.Pid))
	err := cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return os.ErrProcessDone
	}
	return err
}

// jobProcess wraps a Windows Job Object configured with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so every descendant exits when the
// handle closes, even if the direct child was killed first.
//
// Windows 7 does not support nested Job Objects: assigning a process that
// already belongs to a non-breakaway job fails with ERROR_ACCESS_DENIED.
// Callers must treat that case as advisory (the command still runs; only
// orphan cleanup degrades), never as a fatal error.
type jobProcess struct {
	handle windows.Handle
}

func newKillOnCloseJob() (*jobProcess, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &jobProcess{handle: job}, nil
}

func (j *jobProcess) assign(pid int) error {
	if j == nil || j.handle == 0 || pid <= 0 {
		return nil
	}
	proc, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(pid),
	)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(proc)
	return windows.AssignProcessToJobObject(j.handle, proc)
}

func (j *jobProcess) terminate(exitCode uint32) error {
	if j == nil || j.handle == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.handle, exitCode)
}

func (j *jobProcess) close() error {
	if j == nil || j.handle == 0 {
		return nil
	}
	h := j.handle
	j.handle = 0
	return windows.CloseHandle(h)
}

// startTrackedCommand starts cmd inside a KILL_ON_JOB_CLOSE job object so
// cancellation and timeouts clean up the whole descendant tree, not just the
// direct child. KillTree terminates the job immediately; Close releases the
// handle (which also kills stragglers when KILL_ON_JOB_CLOSE is set).
type trackedProcess struct {
	job *jobProcess
}

func startTrackedCommand(cmd *exec.Cmd) (*trackedProcess, error) {
	job, err := startCommandInJob(cmd)
	if err != nil {
		return nil, err
	}
	return &trackedProcess{job: job}, nil
}

// KillTree terminates every process in the job. Safe to call multiple times.
func (t *trackedProcess) KillTree() {
	if t == nil || t.job == nil {
		return
	}
	_ = t.job.terminate(1)
}

// Close releases the job handle; remaining descendants are killed by
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
func (t *trackedProcess) Close() {
	if t == nil || t.job == nil {
		return
	}
	_ = t.job.close()
}

// startCommandInJob starts cmd inside a KILL_ON_JOB_CLOSE job and returns
// the job for later cleanup. Windows 7 compatibility: when AGY itself runs
// inside a non-breakaway job, CREATE_BREAKAWAY_FROM_JOB fails with
// ERROR_ACCESS_DENIED; in that case the command is started without
// breakaway and assigned to the new job only if the assignment succeeds.
func startCommandInJob(cmd *exec.Cmd) (*jobProcess, error) {
	if cmd == nil {
		return nil, fmt.Errorf("no command to start")
	}
	job, err := newKillOnCloseJob()
	if err != nil {
		return nil, err
	}
	original := cmd.SysProcAttr
	breakaway := cloneSysProcAttr(original)
	if breakaway == nil {
		breakaway = &syscall.SysProcAttr{}
	}
	breakaway.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	cmd.SysProcAttr = breakaway
	if err := cmd.Start(); err != nil {
		// Retry without breakaway for Windows 7 non-nested jobs.
		plain := cloneSysProcAttr(original)
		if plain == nil {
			plain = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr = plain
		if retryErr := cmd.Start(); retryErr != nil {
			_ = job.close()
			cmd.SysProcAttr = original
			return nil, retryErr
		}
	} else {
		cmd.SysProcAttr = original
	}
	if cmd.Process != nil {
		// Assigning to the job may fail on Windows 7 when the process is
		// already part of a non-breakaway job; orphan cleanup simply degrades.
		_ = job.assign(cmd.Process.Pid)
	}
	return job, nil
}

func cloneSysProcAttr(src *syscall.SysProcAttr) *syscall.SysProcAttr {
	if src == nil {
		return nil
	}
	copied := *src
	return &copied
}

// hideCommandLine prevents a console window from flashing when ffmpeg or
// ffprobe is launched from a GUI or classic-console parent.
func hideCommandLine(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

// isolatePersistentShellCommand puts the persistent shell in its own process
// group so console control events do not tear it down mid-session.
// (From issue-1 shell_session.)
func isolatePersistentShellCommand(cmd *exec.Cmd) {
	if cmd != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	}
}
