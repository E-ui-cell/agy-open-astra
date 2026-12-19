//go:build windows

package tools

import (
	"context"
	"strings"
	"testing"
)

func TestWindowsExecutableNormalizationAndReadOnlyCommands(t *testing.T) {
	safe := []string{
		"git.exe status --short",
		"GIT.EXE DIFF",
		"gh.exe pr list",
		"WHOAMI.EXE",
	}
	for _, command := range safe {
		if RequiresShellMutationApproval(command) {
			t.Errorf("read-only Windows command unexpectedly requires mutation approval: %q", command)
		}
	}
	mutating := []string{
		"git.exe reset --hard",
		"git.exe clean -fd",
	}
	for _, command := range mutating {
		if !RequiresShellMutationApproval(command) {
			t.Errorf("mutating Git command was not classified: %q", command)
		}
	}
}

func TestWindowsDestructiveCommandsRequireExplicitApproval(t *testing.T) {
	commands := []string{
		"del file.txt",
		"erase file.txt",
		"rd /s /q build",
		"rmdir /s /q build",
		"Remove-Item -Recurse build",
		"Clear-Content settings.json",
		"Set-Content settings.json",
		"Add-Content settings.json",
		"Out-File settings.json",
		"format D:",
		"diskpart",
		"taskkill.exe /PID 123 /T",
		"tskill notepad",
		"Stop-Process -Name notepad",
		"reg.exe add HKCU\\Software\\Agy",
		"reg delete HKCU\\Software\\Agy",
	}
	for _, command := range commands {
		if !RequiresExplicitShellApproval(command) {
			t.Errorf("Windows destructive command was not classified: %q", command)
		}
		if !RequiresShellMutationApproval(command) {
			t.Errorf("Windows destructive command was not classified as mutating: %q", command)
		}
	}
}

func TestWindowsLifecycleCommandsRequireOneTimeApproval(t *testing.T) {
	commands := []string{
		"shutdown.exe /s /t 0",
		"Stop-Computer -Force",
		"Restart-Computer -Force",
		"poweroff",
		"halt",
	}
	for _, command := range commands {
		if !RequiresLifecycleApproval(command) {
			t.Errorf("Windows lifecycle command was not classified: %q", command)
		}
	}
}

func TestWindowsShellBackendPersistentCMD(t *testing.T) {
	workspace := New(t.TempDir(), ModeAuto)
	if err := workspace.SetShellBackend("cmd"); err != nil {
		t.Fatal(err)
	}
	defer workspace.CloseShellSession()

	first := workspace.ShellContext(context.Background(), "set AGY_PERSISTENT_SESSION_TEST=retained")
	if !first.OK {
		t.Fatalf("set persistent variable: %#v", first)
	}
	second := workspace.ShellContext(nil, "echo %AGY_PERSISTENT_SESSION_TEST%")
	if !second.OK || !strings.Contains(second.Output, "retained") {
		t.Fatalf("persistent CMD state was not retained: %#v", second)
	}
}
