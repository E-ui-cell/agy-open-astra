//go:build windows

package tools

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// powershellUTF8Prefix forces UTF-8 console encodings before the user's
// command runs. It uses only PowerShell 2.0-compatible syntax (New-Object,
// not ::new()) so it also works on stock Windows 7 PowerShell.
const powershellUTF8Prefix = "[Console]::InputEncoding = New-Object System.Text.UTF8Encoding $false; " +
	"[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false; "

// ResolveShellBackend maps a configured backend ("auto", "", or an explicit
// name) to the effective backend. "auto" inspects AGY's process ancestry:
// launched from CMD or Explorer -> cmd; PowerShell -> powershell; PowerShell
// 7 -> pwsh; Git Bash -> bash; unknown ancestry falls back to cmd.
func ResolveShellBackend(configured string) string {
	configured = strings.ToLower(strings.TrimSpace(configured))
	switch configured {
	case "", "auto":
		return DetectWindowsShellBackend()
	default:
		return configured
	}
}

// ShellBackendExecutable resolves the executable path for a backend.
func ShellBackendExecutable(backend string) (string, error) {
	_, exe, err := resolveWindowsShellExecutable(backend)
	return exe, err
}

// newShellCommand builds the non-interactive command process for the
// selected backend. Each backend runs one command and exits; persistent
// sessions are deliberately not implemented yet.
func newShellCommand(ctx context.Context, backend, command, dir string) (*exec.Cmd, error) {
	resolved := ResolveShellBackend(backend)
	switch resolved {
	case "cmd":
		_, exe, err := resolveWindowsShellExecutable("cmd")
		if err != nil {
			return nil, fmt.Errorf("resolve cmd.exe: %w", err)
		}
		cmd := exec.CommandContext(ctx, exe, "/d", "/c", command)
		cmd.Dir = dir
		return cmd, nil
	case "powershell", "pwsh":
		_, exe, err := resolveWindowsShellExecutable(resolved)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", resolved, err)
		}
		cmd := exec.CommandContext(ctx, exe,
			"-NoProfile", "-NonInteractive", "-NoLogo",
			"-Command", powershellUTF8Prefix+command)
		cmd.Dir = dir
		return cmd, nil
	case "bash":
		_, exe, err := resolveWindowsShellExecutable("bash")
		if err != nil {
			return nil, fmt.Errorf("resolve Git Bash: %w; install Git for Windows or select another shell backend", err)
		}
		cmd := exec.CommandContext(ctx, exe, "-c", command)
		cmd.Dir = dir
		return cmd, nil
	default:
		return nil, fmt.Errorf("unknown shell backend %q (use auto, cmd, powershell, pwsh, or bash)", resolved)
	}
}
