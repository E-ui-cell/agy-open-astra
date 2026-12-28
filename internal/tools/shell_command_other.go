//go:build !windows

package tools

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// ResolveShellBackend maps the configured backend to an effective one on
// Unix platforms. Only "auto"/"sh" and "bash" are meaningful here; selecting
// a Windows-only backend fails at command time with a clear error.
func ResolveShellBackend(configured string) string {
	configured = strings.ToLower(strings.TrimSpace(configured))
	switch configured {
	case "", "auto", "sh":
		return "sh"
	case "bash":
		return "bash"
	case "cmd", "powershell", "pwsh":
		return configured
	default:
		return "sh"
	}
}

// ShellBackendExecutable resolves the executable path for a backend.
func ShellBackendExecutable(backend string) (string, error) {
	resolved := ResolveShellBackend(backend)
	switch resolved {
	case "sh":
		return exec.LookPath("sh")
	case "bash":
		return exec.LookPath("bash")
	case "cmd", "powershell", "pwsh":
		return "", fmt.Errorf("shell backend %q is only available on Windows", resolved)
	default:
		return "", fmt.Errorf("unknown shell backend %q", resolved)
	}
}

func newShellCommand(ctx context.Context, backend, command, dir string) (*exec.Cmd, error) {
	resolved := ResolveShellBackend(backend)
	switch resolved {
	case "sh":
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Dir = dir
		return cmd, nil
	case "bash":
		exe, err := exec.LookPath("bash")
		if err != nil {
			return nil, fmt.Errorf("resolve bash: %w", err)
		}
		cmd := exec.CommandContext(ctx, exe, "-c", command)
		cmd.Dir = dir
		return cmd, nil
	case "cmd", "powershell", "pwsh":
		return nil, fmt.Errorf("shell backend %q is only available on Windows", resolved)
	default:
		return nil, fmt.Errorf("unknown shell backend %q", resolved)
	}
}
