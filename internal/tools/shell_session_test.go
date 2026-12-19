package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestShellCommandEnvelopeFramesWithoutAddingOutputNewlines(t *testing.T) {
	for _, backend := range []string{"cmd", "powershell", "pwsh", "bash", "sh"} {
		input, err := shellCommandEnvelope(backend, "printf test", "MARKER")
		if err != nil {
			t.Fatalf("%s envelope: %v", backend, err)
		}
		if strings.Contains(input, "\nMARKER:") || strings.Contains(input, "\r\necho MARKER:") {
			t.Errorf("%s envelope inserts a newline before its output marker: %q", backend, input)
		}
		if backend == "bash" || backend == "sh" {
			if strings.Contains(input, "\nwait\n") {
				t.Errorf("%s envelope waits for unrelated background jobs", backend)
			}
			if !strings.Contains(input, "\n__agy_status=$?\nprintf") {
				t.Errorf("%s envelope does not capture the command status before framing", backend)
			}
		}
	}
}

func TestParseShellMarkerPreservesUnterminatedOutput(t *testing.T) {
	prefix, code, ok := parseShellMarker("output-without-newline__AGY_END_test:7\r\n", "__AGY_END_test")
	if !ok || prefix != "output-without-newline" || code != 7 {
		t.Fatalf("parsed marker = (%q, %d, %v), want output prefix and exit 7", prefix, code, ok)
	}
}

func TestPersistentShRetainsWorkingDirectoryAndEnvironment(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	sub := filepath.Join(root, "subdir")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	session, err := startPersistentShell("sh", root)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first := session.Execute(ctx, "export AGY_SESSION_TEST=retained; cd "+shellQuote(sub)+"; printf first", nil)
	if !first.OK || first.Output != "first" {
		t.Fatalf("first shell command = %#v", first)
	}
	second := session.Execute(ctx, "printf '%s|%s' \"$AGY_SESSION_TEST\" \"$PWD\"", nil)
	if !second.OK {
		t.Fatalf("second shell command failed: %#v", second)
	}
	want := "retained|" + sub
	if second.Output != want {
		t.Fatalf("persistent state = %q, want %q", second.Output, want)
	}
}

func TestPersistentShPreservesOutputWithoutTrailingNewline(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	session, err := startPersistentShell("sh", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := session.Execute(ctx, "printf 'last-byte'", nil)
	if !result.OK || result.Output != "last-byte" {
		t.Fatalf("unterminated command output = %#v, want exactly last-byte", result)
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func TestInteractiveShellSpecSelectsBackendArguments(t *testing.T) {
	tests := []struct {
		backend string
		name    string
		args    []string
	}{
		{backend: "cmd", name: "cmd.exe", args: []string{"/d"}},
		{backend: "powershell", name: "powershell.exe", args: []string{"-NoLogo", "-NoProfile"}},
		{backend: "pwsh", name: "pwsh", args: []string{"-NoLogo", "-NoProfile"}},
		{backend: "bash", name: "bash", args: []string{"-i"}},
		{backend: "sh", name: "sh", args: []string{"-i"}},
	}
	for _, test := range tests {
		name, args, err := interactiveShellSpec(test.backend)
		if err != nil {
			t.Fatalf("%s spec: %v", test.backend, err)
		}
		if !strings.EqualFold(filepath.Base(name), test.name) {
			t.Errorf("%s executable = %q, want %q", test.backend, name, test.name)
		}
		if strings.Join(args, "\x00") != strings.Join(test.args, "\x00") {
			t.Errorf("%s args = %#v, want %#v", test.backend, args, test.args)
		}
	}
	if _, _, err := interactiveShellSpec("unknown"); err == nil {
		t.Fatal("unknown interactive shell backend was accepted")
	}
}


func TestCmdEnvelopeSeedsSuccessfulBuiltinExitStatus(t *testing.T) {
	envelope, err := shellCommandEnvelope("cmd", "echo retained", "AGYMARKER")
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := "ver >nul 2>&1\r\necho retained\r\nset \"__AGY_EXIT=%ERRORLEVEL%\""
	if !strings.HasPrefix(envelope, wantPrefix) {
		t.Fatalf("CMD envelope = %q, want prefix %q", envelope, wantPrefix)
	}
	if !strings.Contains(envelope, "AGYMARKER:%__AGY_EXIT%") {
		t.Fatalf("CMD envelope does not frame the captured exit status: %q", envelope)
	}
}
