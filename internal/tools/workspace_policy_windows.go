//go:build windows

package tools

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// platformWorkspaceCommands is the Windows workspace-mode allowlist. Windows
// has no /usr/bin; commands are resolved with exec.LookPath instead.
var platformWorkspaceCommands = map[string]bool{
	"attrib": true, "dir": true, "echo": true, "find": true, "findstr": true,
	"gh": true, "git": true, "hostname": true, "more": true, "systeminfo": true,
	"tasklist": true, "type": true, "ver": true, "where": true, "whoami": true,
}

// platformExecutable resolves an allowlisted command through PATH lookup.
func platformExecutable(name string) (string, error) {
	return exec.LookPath(name)
}

// platformCommandEnvironment builds the restricted environment for
// workspace-mode commands on Windows, preserving the variables Windows
// executables need to run at all (SYSTEMROOT, COMSPEC, PATHEXT, ...).
func platformCommandEnvironment(restricted bool) []string {
	if !restricted {
		return append([]string(nil), os.Environ()...)
	}
	allowed := map[string]bool{
		"SYSTEMROOT": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true,
		"TEMP": true, "TMP": true, "USERPROFILE": true, "HOMEDRIVE": true,
		"HOMEPATH": true, "APPDATA": true, "LOCALAPPDATA": true, "USERNAME": true,
		"PATH": true, "GH_TOKEN": true, "GITHUB_TOKEN": true, "GH_HOST": true,
		"GH_ENTERPRISE_TOKEN": true, "GH_ENTERPRISE_HOST": true,
		"GH_CONFIG_DIR": true, "XDG_CONFIG_HOME": true,
		"LANG": true, "LC_ALL": true, "SYSTEMDRIVE": true, "PROGRAMDATA": true,
		"PUBLIC": true, "ALLUSERSPROFILE": true, "OS": true,
	}
	values := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && allowed[strings.ToUpper(key)] {
			values[key] = value
		}
	}
	values["GIT_CONFIG_NOSYSTEM"] = "1"
	values["GIT_TERMINAL_PROMPT"] = "0"
	values["GIT_PAGER"] = "cat"
	values["GIT_EDITOR"] = "false"
	values["GIT_SEQUENCE_EDITOR"] = "false"
	values["PAGER"] = "cat"
	values["GH_PAGER"] = "cat"
	values["GH_PROMPT_DISABLED"] = "1"

	env := make([]string, 0, len(values))
	for k, v := range values {
		env = append(env, k+"="+v)
	}
	return env
}

// pathWithinRoot reports whether resolved stays inside root. Windows paths
// are case-insensitive; filepath.Rel on Go/Windows compares case-sensitively,
// so compare normalized lowercase forms.
func pathWithinRoot(root, resolved string) bool {
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(root)), strings.ToLower(filepath.Clean(resolved)))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// normalizeCommandBase returns the lowercase command name without a .exe
// suffix so "GIT.EXE", "git.exe" and "git" classify identically.
func normalizeCommandBase(raw string) string {
	name := strings.ToLower(filepath.Base(raw))
	return strings.TrimSuffix(name, ".exe")
}

// isPlatformBlockedProcess rejects executable paths in workspace mode.
func isPlatformBlockedProcess(name string) error {
	if strings.Contains(name, "/") || strings.Contains(name, `\`) {
		return fmt.Errorf("executable paths are not allowed in workspace mode")
	}
	return nil
}

// platformNullDevice returns the Windows null device for git config values
// that must point at "nothing". Native Win32 git rejects /dev/null.
func platformNullDevice() string {
	return "NUL"
}

// PlatformNullDevice is the exported form for callers outside package tools.
func PlatformNullDevice() string { return platformNullDevice() }

// PathWithinRoot reports whether resolved stays inside root (case-insensitively on Windows).
func PathWithinRoot(root, resolved string) bool { return pathWithinRoot(root, resolved) }

