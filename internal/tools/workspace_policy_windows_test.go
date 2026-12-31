//go:build windows

package tools

import "testing"

func TestWindowsWorkspacePolicyNormalizesExecutableAliases(t *testing.T) {
	for _, alias := range []string{"git", "git.exe", "GIT.EXE"} {
		if err := validateWorkspaceCommand(alias, []string{"reset", "--hard"}); err == nil {
			t.Errorf("workspace policy allowed destructive command through alias %q", alias)
		}
	}
}
