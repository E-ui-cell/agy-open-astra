//go:build windows

package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	th32csSnapProcess = 0x00000002
	maxPath           = 260
)

type processEntry32W struct {
	Size            uint32
	CntUsage        uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	CntThreads      uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [maxPath]uint16
}

var (
	winCreateToolhelp32Snapshot = winToolsKernel32.NewProc("CreateToolhelp32Snapshot")
	winProcess32FirstW          = winToolsKernel32.NewProc("Process32FirstW")
	winProcess32NextW           = winToolsKernel32.NewProc("Process32NextW")
)

type winProcInfo struct {
	parent uint32
	name   string
}

// DetectWindowsShellBackend inspects the process ancestry of AGY to pick the
// shell the user launched it from:
//   - launched from CMD (or from Explorer/desktop) -> "cmd"
//   - launched from Windows PowerShell             -> "powershell"
//   - launched from PowerShell 7                   -> "pwsh"
//   - launched from Git Bash                       -> "bash"
//
// conhost.exe is a console host, not a command interpreter, and is skipped
// together with wrapper agents. Falls back to "cmd" when ancestry is not
// available (matching the pre-selection behavior).
func DetectWindowsShellBackend() string {
	procs, err := snapshotWindowsProcesses()
	if err != nil {
		return "cmd"
	}
	current := uint32(os.Getpid())
	visited := make(map[uint32]bool)
	for depth := 0; depth < 16; depth++ {
		if visited[current] {
			break
		}
		visited[current] = true
		info, ok := procs[current]
		if !ok || info.parent == 0 || info.parent == current {
			break
		}
		parent, ok := procs[info.parent]
		if !ok {
			break
		}
		switch strings.ToLower(parent.name) {
		case "conhost.exe", "openconsole.exe", "winpty-agent.exe", "agy.exe", "agy-open.exe":
			// Console hosts and wrapper agents are not the user's shell.
		case "pwsh.exe":
			return "pwsh"
		case "powershell.exe":
			return "powershell"
		case "bash.exe", "sh.exe":
			return "bash"
		case "cmd.exe", "explorer.exe":
			// Explorer is a GUI launch; classic ConHost defaults to CMD.
			return "cmd"
		}
		current = info.parent
	}
	return "cmd"
}

func snapshotWindowsProcesses() (map[uint32]winProcInfo, error) {
	snap, _, err := winCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == uintptr(syscall.InvalidHandle) {
		return nil, err
	}
	defer syscall.CloseHandle(syscall.Handle(snap))

	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))
	ok, _, err := winProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	if ok == 0 {
		return nil, err
	}
	out := make(map[uint32]winProcInfo, 128)
	for {
		out[entry.ProcessID] = winProcInfo{
			parent: entry.ParentProcessID,
			name:   syscall.UTF16ToString(entry.ExeFile[:]),
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		ok, _, _ = winProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
		if ok == 0 {
			break
		}
	}
	return out, nil
}

// resolveWindowsShellExecutable resolves a backend name to its executable
// path. "auto" resolves through ancestry detection.
func resolveWindowsShellExecutable(backend string) (string, string, error) {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "", "auto":
		return resolveWindowsShellExecutable(DetectWindowsShellBackend())
	case "cmd":
		comspec := os.Getenv("COMSPEC")
		if comspec == "" && os.Getenv("SystemRoot") != "" {
			comspec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		}
		if comspec == "" {
			comspec = "cmd.exe"
		}
		return "cmd", comspec, nil
	case "powershell":
		if p, err := exec.LookPath("powershell.exe"); err == nil {
			return "powershell", p, nil
		}
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot != "" {
			candidate := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
			if _, err := os.Stat(candidate); err == nil {
				return "powershell", candidate, nil
			}
		}
		return "", "", os.ErrNotExist
	case "pwsh":
		p, err := exec.LookPath("pwsh.exe")
		return "pwsh", p, err
	case "bash":
		// Prefer Git Bash over unrelated shims such as the WSL bash.exe
		// placed in System32 on Windows 10+.
		// An unset ProgramFiles must never fall back to a relative path:
		// filepath.Join("", "Git", "bin", "bash.exe") is "Git\\bin\\bash.exe",
		// which resolves inside the untrusted workspace.
		for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
			base = strings.TrimSpace(base)
			if base == "" {
				continue
			}
			candidate := filepath.Join(base, "Git", "bin", "bash.exe")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return "bash", candidate, nil
			}
		}
		p, err := exec.LookPath("bash.exe")
		if err != nil {
			return "", "", err
		}
		if strings.Contains(strings.ToLower(p), `\system32\bash.exe`) {
			return "", "", os.ErrNotExist
		}
		return "bash", p, nil
	default:
		return "", "", os.ErrInvalid
	}
}

// detectParentShellBackend walks AGY's ancestry for the user's shell and
// returns "" when none is found (callers then apply platform defaults).
// Unlike DetectWindowsShellBackend it never falls back to "cmd" itself.
// (Adapted from issue-1's shell_detect_windows.go onto the snapshot helper above.)
func detectParentShellBackend() string {
	procs, err := snapshotWindowsProcesses()
	if err != nil {
		return ""
	}
	current := uint32(os.Getpid())
	visited := make(map[uint32]bool)
	for depth := 0; depth < 16; depth++ {
		if visited[current] {
			break
		}
		visited[current] = true
		info, ok := procs[current]
		if !ok || info.parent == 0 || info.parent == current {
			break
		}
		parent, ok := procs[info.parent]
		if !ok {
			break
		}
		switch strings.ToLower(parent.name) {
		case "conhost.exe", "openconsole.exe", "winpty-agent.exe", "agy.exe", "agy-open.exe":
			// Console hosts and wrapper agents are not the user's shell.
		case "pwsh.exe":
			return "pwsh"
		case "powershell.exe":
			return "powershell"
		case "bash.exe", "sh.exe":
			return "bash"
		case "cmd.exe":
			return "cmd"
		}
		current = info.parent
	}
	return ""
}
