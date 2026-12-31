package tools

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxPersistentShellEvents = 128
const maxPersistentShellLineBytes = 1 << 20

type shellOutputLine struct {
	text string
	err  error
}

type persistentShellSession struct {
	backend   string
	command   *exec.Cmd
	stdin     *os.File
	stdout    *os.File
	lines     chan shellOutputLine
	done      chan error
	closed    chan struct{}
	mu        sync.Mutex
	closeOnce sync.Once
}

func randomShellMarker() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return "__AGY_END_" + hex.EncodeToString(value[:]), nil
}

func shellEnvironment(backend string) []string {
	env := os.Environ()
	if backend != "cmd" {
		return env
	}
	filtered := make([]string, 0, len(env)+1)
	for _, item := range env {
		key, _, ok := strings.Cut(item, "=")
		if ok && strings.EqualFold(key, "PROMPT") {
			continue
		}
		filtered = append(filtered, item)
	}
	return append(filtered, "PROMPT=")
}

func persistentShellCommand(backend string) (*exec.Cmd, error) {
	var name string
	var args []string
	switch backend {
	case "cmd":
		name = os.Getenv("COMSPEC")
		if name == "" {
			root := os.Getenv("SystemRoot")
			if root != "" {
				name = filepath.Join(root, "System32", "cmd.exe")
			} else {
				name = "cmd.exe"
			}
		}
		args = []string{"/D", "/Q"}
	case "powershell":
		name = "powershell.exe"
		args = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-NoExit", "-Command", "-"}
	case "pwsh":
		name = "pwsh"
		args = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-NoExit", "-Command", "-"}
	case "bash":
		name = "bash"
		args = []string{"--noprofile", "--norc"}
	case "sh":
		name = "sh"
	default:
		return nil, fmt.Errorf("unsupported persistent shell backend %q", backend)
	}
	resolved, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("shell backend %q is not available: %w", backend, err)
	}
	return exec.Command(resolved, args...), nil
}

func startPersistentShell(backend, dir string) (*persistentShellSession, error) {
	cmd, err := persistentShellCommand(backend)
	if err != nil {
		return nil, err
	}
	cmd.Dir = dir
	cmd.Env = shellEnvironment(backend)
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create shell stdin: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, fmt.Errorf("create shell output pipe: %w", err)
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stdoutW
	isolatePersistentShellCommand(cmd)
	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("start %s: %w", backend, err)
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()

	session := &persistentShellSession{
		backend: backend,
		command: cmd,
		stdin:   stdinW,
		stdout:  stdoutR,
		lines:   make(chan shellOutputLine, maxPersistentShellEvents),
		done:    make(chan error, 1),
		closed:  make(chan struct{}),
	}
	go session.readOutput()
	go func() {
		err := cmd.Wait()
		session.done <- err
		close(session.done)
	}()
	if backend == "cmd" {
		marker, markerErr := randomShellMarker()
		if markerErr != nil {
			session.terminate()
			return nil, markerErr
		}
		bootCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, bootErr := session.runFramed(bootCtx, "chcp 65001 >nul 2>&1\r\nprompt $S\r\nver >nul 2>&1\r\necho "+marker+":0\r\n", marker, nil)
		cancel()
		if bootErr != nil {
			session.terminate()
			return nil, fmt.Errorf("initialize cmd.exe session: %w", bootErr)
		}
	}
	if backend == "powershell" || backend == "pwsh" {
		// This bootstrap is ASCII-only so the host can decode it before the
		// redirected input/output encodings are switched to UTF-8.
		bootstrap := "[Console]::InputEncoding = New-Object System.Text.UTF8Encoding $false\r\n" +
			"[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false\r\n" +
			"$OutputEncoding = New-Object System.Text.UTF8Encoding $false\r\n"
		if _, err := io.WriteString(session.stdin, bootstrap); err != nil {
			session.terminate()
			return nil, fmt.Errorf("initialize PowerShell encoding: %w", err)
		}
	}
	return session, nil
}

func (s *persistentShellSession) readOutput() {
	// Bound individual lines as well as the retained tool preview. A command
	// which emits a single unbounded line must not force an unbounded allocation.
	scanner := bufio.NewScanner(s.stdout)
	scanner.Buffer(make([]byte, 32<<10), maxPersistentShellLineBytes)
	for scanner.Scan() {
		line := scanner.Text() + "\n"
		select {
		case s.lines <- shellOutputLine{text: line}:
		case <-s.closed:
			return
		}
	}
	if err := scanner.Err(); err != nil {
		select {
		case s.lines <- shellOutputLine{err: fmt.Errorf("shell output line exceeded the 1 MiB reader limit: %w", err)}:
		case <-s.closed:
		}
		return
	}
	select {
	case s.lines <- shellOutputLine{err: io.EOF}:
	case <-s.closed:
	}
}

func shellCommandEnvelope(backend, command, marker string) (string, error) {
	switch backend {
	case "cmd":
		return "ver >nul 2>&1\r\n" + command + "\r\nset \"__AGY_EXIT=%ERRORLEVEL%\"\r\n<nul set /p=" + marker + ":%__AGY_EXIT% & echo.\r\n", nil
	case "powershell", "pwsh":
		return "$global:LASTEXITCODE = $null\r\n" + command +
			"\r\n$__agy_success = $?\r\n$__agy_status = 0\r\n" +
			"if (-not $__agy_success) { $__agy_status = 1 }\r\n" +
			"if ($null -ne $global:LASTEXITCODE) { $__agy_status = $global:LASTEXITCODE }\r\n" +
			"[Console]::Out.Write('" + marker + ":' + [string]$__agy_status); [Console]::Out.WriteLine()\r\n", nil
	case "bash", "sh":
		return command + "\n__agy_status=$?\nprintf '%s:%s\\n' '" + marker + "' \"$__agy_status\"\n", nil
	default:
		return "", fmt.Errorf("unsupported persistent shell backend %q", backend)
	}
}

// parseShellMarker searches for the random protocol marker anywhere in an
// output line, because commands are allowed to finish without writing a newline.
// The bytes before the marker are command output; the marker and its status are
// protocol data and must never leak into tool output.

func parseShellMarker(line, marker string) (string, int, bool) {
	index := strings.Index(line, marker+":")
	if index < 0 {
		return "", 0, false
	}
	statusText := strings.TrimRight(line[index+len(marker)+1:], "\r\n")
	if end := strings.IndexAny(statusText, "\r\n"); end >= 0 {
		statusText = statusText[:end]
	}
	code, err := strconv.Atoi(strings.TrimSpace(statusText))
	if err != nil {
		return line[:index], 1, true
	}
	return line[:index], code, true
}

func (s *persistentShellSession) runFramed(ctx context.Context, input, marker string, capture io.Writer) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if _, err := io.WriteString(s.stdin, input); err != nil {
		return Result{}, fmt.Errorf("write to %s session: %w", s.backend, err)
	}
	var preview boundedOutput
	preview.limit = maxShellOutputBytes
	var output io.Writer = &preview
	if capture != nil {
		output = io.MultiWriter(&preview, capture)
	}
	for {
		select {
		case item := <-s.lines:
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					select {
					case <-s.done:
					case <-time.After(time.Second):
					}
					code := -1
					if s.command.ProcessState != nil {
						code = s.command.ProcessState.ExitCode()
					}
					message := fmt.Sprintf("exit status %d", code)
					if preview.String() != "" {
						message = strings.TrimRight(preview.String(), "\r\n") + "\n" + message
					}
					return Result{Output: message, OK: false, ExitCode: code, HasExitCode: true}, fmt.Errorf("%s session exited", s.backend)
				}
				return Result{Output: strings.TrimSpace(preview.String())}, fmt.Errorf("read %s session output: %w", s.backend, item.err)
			}
			if prefix, code, ok := parseShellMarker(item.text, marker); ok {
				if prefix != "" {
					if _, err := io.WriteString(output, prefix); err != nil {
						return Result{Output: strings.TrimSpace(preview.String())}, fmt.Errorf("capture %s output: %w", s.backend, err)
					}
				}
				resultText := strings.TrimSpace(preview.String())
				if resultText == "" {
					resultText = fmt.Sprintf("exit code %d", code)
				}
				return Result{Output: resultText, OK: code == 0, ExitCode: code, HasExitCode: true}, nil
			}
			if _, err := io.WriteString(output, item.text); err != nil {
				return Result{Output: strings.TrimSpace(preview.String())}, fmt.Errorf("capture %s output: %w", s.backend, err)
			}
		case <-ctx.Done():
			return Result{Output: strings.TrimSpace(preview.String())}, ctx.Err()
		}
	}
}

func (s *persistentShellSession) Execute(ctx context.Context, command string, capture io.Writer) Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	marker, err := randomShellMarker()
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	input, err := shellCommandEnvelope(s.backend, command, marker)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	result, err := s.runFramed(ctx, input, marker, capture)
	if err != nil {
		if result.HasExitCode {
			s.terminate()
			return result
		}
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			s.terminate()
		}
		message := err.Error()
		if result.Output != "" {
			message = result.Output + "\n" + message
		}
		return Result{Output: message, OK: false}
	}
	return result
}

func (s *persistentShellSession) terminate() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.closed)
		_ = s.stdin.Close()
		_ = s.stdout.Close()
		_ = killNonInteractiveCommand(s.command)
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
	})
}

func (s *persistentShellSession) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		// Kill the session's process group/tree while the shell is still alive.
		// Sending "exit" first can orphan a background child that outlives its
		// parent shell and is no longer addressable by taskkill /T.
		_ = s.stdin.Close()
		_ = killNonInteractiveCommand(s.command)
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
		close(s.closed)
		_ = s.stdout.Close()
	})
}

func resolvePersistentShellBackend(preference string) (string, error) {
	preference = strings.ToLower(strings.TrimSpace(preference))
	if preference == "" {
		preference = "auto"
	}
	switch preference {
	case "auto":
		backend := detectParentShellBackend()
		if backend != "" {
			return backend, nil
		}
		if isWindowsPlatform() {
			return "cmd", nil
		}
		if strings.Contains(strings.ToLower(os.Getenv("SHELL")), "bash") {
			return "bash", nil
		}
		return "sh", nil
	case "cmd", "powershell", "pwsh", "bash", "sh":
		return preference, nil
	default:
		return "", fmt.Errorf("invalid shell backend %q", preference)
	}
}

func isWindowsPlatform() bool {
	return os.PathSeparator == '\\'
}

func interactiveShellSpec(backend string) (string, []string, error) {
	switch backend {
	case "cmd":
		name := strings.TrimSpace(os.Getenv("COMSPEC"))
		if name == "" {
			root := strings.TrimSpace(os.Getenv("SystemRoot"))
			if root != "" {
				name = filepath.Join(root, "System32", "cmd.exe")
			} else {
				name = "cmd.exe"
			}
		}
		return name, []string{"/d"}, nil
	case "powershell":
		return "powershell.exe", []string{"-NoLogo", "-NoProfile"}, nil
	case "pwsh":
		return "pwsh", []string{"-NoLogo", "-NoProfile"}, nil
	case "bash":
		return "bash", []string{"-i"}, nil
	case "sh":
		return "sh", []string{"-i"}, nil
	default:
		return "", nil, fmt.Errorf("unsupported interactive shell backend %q", backend)
	}
}

// InteractiveShellCommand resolves the configured backend for terminal handoff.
// It intentionally returns an interactive process, separate from the persistent
// non-interactive session used by agent shell tool calls.
func InteractiveShellCommand(preference string) (string, []string, error) {
	backend, err := resolvePersistentShellBackend(preference)
	if err != nil {
		return "", nil, err
	}
	name, args, err := interactiveShellSpec(backend)
	if err != nil {
		return "", nil, err
	}
	resolved, err := exec.LookPath(name)
	if err != nil {
		return "", nil, fmt.Errorf("interactive shell backend %q is not available: %w", backend, err)
	}
	return resolved, args, nil
}

func (w *Workspace) SetShellBackend(backend string) error {
	backend = strings.ToLower(strings.TrimSpace(backend))
	if backend == "" {
		backend = "auto"
	}
	switch backend {
	case "auto", "cmd", "powershell", "pwsh", "bash", "sh":
	default:
		return fmt.Errorf("invalid shell backend %q", backend)
	}
	w.shellMu.Lock()
	defer w.shellMu.Unlock()
	if w.ShellBackend == backend {
		return nil
	}
	if w.shellSession != nil {
		w.shellSession.Close()
		w.shellSession = nil
	}
	w.ShellBackend = backend
	return nil
}

func (w *Workspace) CloseShellSession() {
	w.shellMu.Lock()
	defer w.shellMu.Unlock()
	if w.shellSession != nil {
		w.shellSession.Close()
		w.shellSession = nil
	}
}

func (w *Workspace) runPersistentShell(ctx context.Context, command string, capture io.Writer) Result {
	w.shellMu.Lock()
	defer w.shellMu.Unlock()
	backend, err := resolvePersistentShellBackend(w.ShellBackend)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if w.shellSession == nil || w.shellSession.backend != backend {
		if w.shellSession != nil {
			w.shellSession.Close()
			w.shellSession = nil
		}
		session, startErr := startPersistentShell(backend, w.workspaceRoot())
		if startErr != nil {
			return Result{Output: startErr.Error(), OK: false}
		}
		w.shellSession = session
	}
	result := w.shellSession.Execute(ctx, command, capture)
	if ctx.Err() != nil {
		w.shellSession.terminate()
		w.shellSession = nil
		interruption := "command interrupted"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			interruption = "command timed out"
		}
		if result.Output != "" {
			result.Output = strings.TrimRight(result.Output, "\r\n") + "\n" + interruption
		} else {
			result.Output = interruption
		}
		result.OK = false
		return result
	}
	if !w.shellSessionAlive() {
		w.shellSession.terminate()
		w.shellSession = nil
	}
	return result
}

func (w *Workspace) shellSessionAlive() bool {
	if w.shellSession == nil {
		return false
	}
	select {
	case <-w.shellSession.done:
		return false
	default:
		return true
	}
}
