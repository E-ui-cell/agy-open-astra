//go:build !windows

package tools

import (
	"errors"
	"path/filepath"
	"strings"
)

// errWorkspaceExecPath blocks executable paths in workspace mode.
var errWorkspaceExecPath = errors.New("executable paths are not allowed in workspace mode")

// platformWorkspaceCommands keeps the POSIX allowlist on Unix platforms.
var platformWorkspaceCommands = workspaceCommands

// platformExecutable keeps the /usr/bin, /bin lookup on Unix platforms.
func platformExecutable(name string) (string, error) {
	return restrictedExecutable(name)
}

// needsCmdWrapper is only meaningful on Windows; POSIX allowlisted commands
// are real executables.
func needsCmdWrapper(string) bool { return false }

// platformCommandEnvironment keeps the POSIX restricted environment.
func platformCommandEnvironment(restricted bool) []string {
	return commandEnvironment(restricted)
}

// pathWithinRoot compares paths case-sensitively on Unix.
func pathWithinRoot(root, resolved string) bool {
	rel, err := filepath.Rel(root, resolved)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// normalizeCommandBase keeps the plain basename on Unix.
func normalizeCommandBase(raw string) string {
	return filepath.Base(raw)
}

// isPlatformBlockedProcess rejects executable paths in workspace mode.
func isPlatformBlockedProcess(name string) error {
	if strings.Contains(name, "/") {
		return errWorkspaceExecPath
	}
	return nil
}

// platformNullDevice returns the POSIX null device for git config values.
func platformNullDevice() string {
	return "/dev/null"
}

// PlatformNullDevice is the exported form for callers outside package tools.
func PlatformNullDevice() string { return platformNullDevice() }
