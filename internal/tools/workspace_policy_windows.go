//go:build windows

package tools

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"regexp"
)


var platformExplicitApprovalCommands = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(del|erase|rd|rmdir|format|diskpart)\b`),
	regexp.MustCompile(`(?i)\b(remove-item|clear-content|set-content|add-content|out-file)\b`),
	regexp.MustCompile(`(?i)\b(taskkill(?:\.exe)?|tskill(?:\.exe)?|stop-process)\b`),
	regexp.MustCompile(`(?i)\breg(?:\.exe)?\s+(add|delete|import|restore|unload)\b`),
}

var platformLifecycleCommands = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(shutdown(?:\.exe)?|stop-computer|restart-computer|poweroff|halt)\b`),
}

func platformRequiresExplicitShellApproval(command string) bool {
	for _, pattern := range platformExplicitApprovalCommands {
		if pattern.MatchString(command) {
			return true
		}
	}
	return false
}

func platformRequiresLifecycleApproval(command string) bool {
	for _, pattern := range platformLifecycleCommands {
		if pattern.MatchString(command) {
			return true
		}
	}
	return false
}

var platformWorkspaceCommands = map[string]bool{
	"dir": true, "find": true, "findstr": true, "gh": true, "git": true,
	"hostname": true, "more": true, "tasklist": true, "where": true, "whoami": true,
}

func platformExecutable(name string) (string, error) {
	return exec.LookPath(name)
}

func platformCommandEnvironment(restricted bool) []string {
	if !restricted {
		return append([]string(nil), os.Environ()...)
	}
	allowed := map[string]bool{
		"SYSTEMROOT": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true,
		"TEMP": true, "TMP": true, "USERPROFILE": true, "HOMEDRIVE": true,
		"HOMEPATH": true, "APPDATA": true, "LOCALAPPDATA": true, "USERNAME": true,
		"USERDOMAIN": true, "PATH": true, "HOME": true, "GH_TOKEN": true,
		"GITHUB_TOKEN": true, "GH_HOST": true, "GH_ENTERPRISE_TOKEN": true,
		"GH_ENTERPRISE_HOST": true, "GITHUB_ENTERPRISE_TOKEN": true,
		"GITHUB_ENTERPRISE_HOST": true, "GH_CONFIG_DIR": true, "XDG_CONFIG_HOME": true,
		"LANG": true, "TERM": true,
	}
	values := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && allowed[strings.ToUpper(key)] {
			// Windows environment variable names are case-insensitive. Normalize
			// them so PATH/Path cannot create duplicate entries in the restricted env.
			values[strings.ToUpper(key)] = value
		}
	}
	if values["PATH"] == "" {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		values["PATH"] = filepath.Join(root, "System32") + string(os.PathListSeparator) +
			filepath.Join(root, "System32", "WindowsPowerShell", "v1.0")
	}
	values["GIT_CONFIG_NOSYSTEM"] = "1"
	values["GIT_CONFIG_GLOBAL"] = "NUL"
	values["GIT_TERMINAL_PROMPT"] = "0"
	values["GIT_PAGER"] = "cat"
	values["GIT_EDITOR"] = "NUL"
	values["GIT_SEQUENCE_EDITOR"] = "NUL"
	values["PAGER"] = "cat"
	values["GH_PAGER"] = "cat"
	values["GH_PROMPT_DISABLED"] = "1"
	values["GH_BROWSER"] = "NUL"
	values["BROWSER"] = "NUL"
	values["EDITOR"] = "NUL"
	values["VISUAL"] = "NUL"

	env := make([]string, 0, len(values))
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}

func pathWithinRoot(root, resolved string) bool {
	root = strings.ToLower(filepath.Clean(root))
	resolved = strings.ToLower(filepath.Clean(resolved))
	rel, err := filepath.Rel(root, resolved)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func normalizeCommandBase(raw string) string {
	name := strings.ToLower(filepath.Base(raw))
	return strings.TrimSuffix(name, ".exe")
}

func isPlatformBlockedProcess(name string) error {
	if filepath.IsAbs(name) || filepath.VolumeName(name) != "" ||
		filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("executable paths are not allowed in workspace mode")
	}
	return nil
}

func platformGitArguments(name string, args []string) []string {
	if name != "git" {
		return args
	}
	flags := []string{
		"-c", "core.hooksPath=NUL",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "core.editor=NUL",
		"-c", "commit.gpgsign=false",
		"-c", "credential.helper=",
		"-c", "diff.external=",
	}
	return append(flags, args...)
}

// dir is a cmd.exe builtin. Implement a limited read-only version in Go so
// workspace-write never needs to pass user-controlled text through cmd.exe.
func platformBuiltIn(w *Workspace, name string, args []string) (Result, bool) {
	if name != "dir" {
		return Result{}, false
	}
	if len(args) > 1 {
		return Result{Output: "dir accepts one workspace-relative path in workspace-write mode", OK: false}, true
	}
	target := "."
	if len(args) == 1 {
		target = args[0]
	}
	path, err := w.safe(target)
	if err != nil {
		return Result{Output: err.Error(), OK: false}, true
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}, true
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() == ".git" || entry.Name() == ".agy" ||
			entry.Name() == ".venv" || entry.Name() == "node_modules" {
			continue
		}
		kind := "file"
		if entry.IsDir() {
			kind = "dir "
		}
		out = append(out, kind+" "+entry.Name())
		if len(out) >= maxDirectoryEntries {
			out = append(out, fmt.Sprintf("[listing limited to %d entries]", maxDirectoryEntries))
			break
		}
	}
	if len(out) == 0 {
		return Result{Output: "(empty)", OK: true}, true
	}
	return Result{Output: strings.Join(out, "\n"), OK: true}, true
}
