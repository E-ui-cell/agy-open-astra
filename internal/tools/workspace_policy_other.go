//go:build !windows

package tools

import (
	"fmt"
	"path/filepath"
	"strings"
)

var platformWorkspaceCommands = workspaceCommands

func platformRequiresExplicitShellApproval(command string) bool { return false }

func platformRequiresLifecycleApproval(command string) bool { return false }

func platformExecutable(name string) (string, error) {
	return restrictedExecutable(name)
}

func platformCommandEnvironment(restricted bool) []string {
	return commandEnvironment(restricted)
}

func pathWithinRoot(root, resolved string) bool {
	rel, err := filepath.Rel(root, resolved)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func normalizeCommandBase(raw string) string {
	return filepath.Base(raw)
}

func isPlatformBlockedProcess(name string) error {
	if filepath.Base(name) != name || strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("executable paths are not allowed in workspace mode")
	}
	return nil
}

func platformGitArguments(name string, args []string) []string {
	if name != "git" {
		return args
	}
	flags := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "core.editor=/bin/false",
		"-c", "commit.gpgsign=false",
		"-c", "credential.helper=",
		"-c", "diff.external=",
	}
	return append(flags, args...)
}

func platformBuiltIn(w *Workspace, name string, args []string) (Result, bool) {
	return Result{}, false
}
