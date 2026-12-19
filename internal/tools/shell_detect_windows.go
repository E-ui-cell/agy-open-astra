//go:build windows

package tools

import (
	"os"
	"strings"
	"syscall"
	"unsafe"
)

const (
	th32csSnapProcess = 0x00000002
	maxShellParentDepth = 32
)

type processEntry32W struct {
	Size              uint32
	Usage             uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	Threads           uint32
	ParentProcessID   uint32
	PriorityClassBase int32
	Flags             uint32
	ExeFile           [260]uint16
}

var (
	toolhelpKernel32 = syscall.NewLazyDLL("kernel32.dll")
	createToolhelp32Snapshot = toolhelpKernel32.NewProc("CreateToolhelp32Snapshot")
	process32FirstW = toolhelpKernel32.NewProc("Process32FirstW")
	process32NextW = toolhelpKernel32.NewProc("Process32NextW")
)

func detectParentShellBackend() string {
	snapshot, _, _ := createToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snapshot == ^uintptr(0) || snapshot == 0 {
		return ""
	}
	defer syscall.CloseHandle(syscall.Handle(snapshot))

	parentByPID := make(map[uint32]uint32)
	nameByPID := make(map[uint32]string)
	entry := processEntry32W{Size: uint32(unsafe.Sizeof(processEntry32W{}))}
	ok, _, _ := process32FirstW.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	for ok != 0 {
		name := strings.ToLower(syscall.UTF16ToString(entry.ExeFile[:]))
		parentByPID[entry.ProcessID] = entry.ParentProcessID
		nameByPID[entry.ProcessID] = name
		ok, _, _ = process32NextW.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}

	pid := uint32(os.Getpid())
	for depth := 0; depth < maxShellParentDepth; depth++ {
		parent := parentByPID[pid]
		if parent == 0 || parent == pid {
			break
		}
		name := nameByPID[parent]
		switch name {
		case "cmd.exe":
			return "cmd"
		case "powershell.exe":
			return "powershell"
		case "pwsh.exe":
			return "pwsh"
		case "bash.exe":
			return "bash"
		}
		pid = parent
	}
	return ""
}
