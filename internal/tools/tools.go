package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	maxDirectoryEntries  = 200
	maxReadFileBytes     = 256 << 10
	maxReadFileLines     = 1000
	maxSearchFiles       = 2000
	maxSearchFileBytes   = 256 << 10
	maxSearchTotalBytes  = 16 << 20
	maxSearchMatches     = 100
	maxShellOutputBytes  = 64 << 10
	shellCommandTimeout  = 30 * time.Minute
)

var blockedTeamWorkerCommands = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo|su|doas|pkexec|ssh|scp|sftp|curl|wget|nc|ncat|telnet|socat|kill|pkill|killall)\b`),
	regexp.MustCompile(`(?i)\bgit\s+(push|fetch|pull|remote|worktree|branch|switch|reset|clean)\b`),
	regexp.MustCompile(`(?i)\bgh\s+(auth|pr|repo|release|secret|workflow)\b`),
}

var blockedRunnerProcessCommands = []*regexp.Regexp{
	regexp.MustCompile("(?i)(^|[;&|]\\s*)(sudo\\s+)?(\\S*/)?(kill|pkill|killall)\\b[^;&|]*(agy|agy-open|(^|\\s)1($|\\s))"),
	regexp.MustCompile(`(?i)(^|[;&|]\\s*)(taskkill|stop-process|tskill)\\b[^;&|]*(agy|agy-open)`),
}

var confirmedSystemLifecycleCommands = []*regexp.Regexp{
	regexp.MustCompile("(?i)(^|[;&|]\\s*)(sudo\\s+)?((\\S*/)?(systemctl|loginctl)\\s+)?(\\S*/)?(poweroff|reboot|shutdown|halt|suspend|hibernate)(\\s|$)"),
	regexp.MustCompile("(?i)(^|[;&|]\\s*)(sudo\\s+)?(init\\s+[06]|telinit\\s+[06])(\\s|$)"),
	regexp.MustCompile(`(?i)(^|[;&|]\\s*)(shutdown(?:\\.exe)?\\s+/[srh]|stop-computer|restart-computer)\\b`),
}

var explicitApprovalCommands = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo|su)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(rm|rmdir|unlink|truncate|shred|wipefs|mkfs(?:\.[\w-]+)?|dd)\b`),
	regexp.MustCompile(`(?i)\bfind\b[^;&|]*\s-delete\b`),
	regexp.MustCompile(`(?i)\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f|restore\b|checkout\s+--)`),
	regexp.MustCompile(`(?i)\b(curl|wget)\b[^;&|]*(\s-o\s|\s--output\b|\s-O\b|\s--remote-name\b|\s--output-document\b|\|\s*(sh|bash)\b)`),
	regexp.MustCompile(`(?i)\btar\b[^;&|]*\s-[a-z]*x|\bunzip\b|\b7z\s+x\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(go\s+build|make(\s|$)|ninja(\s|$)|cmake\s+--build|cargo\s+build|emerge\b|dpkg-buildpackage|debuild\b)`),
	regexp.MustCompile(`(?i)\b(apt|apt-get)\s+(install|remove|purge|upgrade|full-upgrade|autoremove)\b`),
	regexp.MustCompile(`(?i)\bsystemctl\s+(start|stop|restart|enable|disable|daemon-reload)\b`),
	regexp.MustCompile(`(?i)\b(chmod|chown)\s+-R\b`),
	regexp.MustCompile(`(?i)\brsync\b[^;&|]*--delete\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(del|erase|rd|rmdir|format(?:\.com)?|diskpart|remove-item|clear-content)\b`),
	regexp.MustCompile(`(?i)\breg(?:\.exe)?\s+(add|delete)\b`),
}

// RequiresShellMutationApproval returns true unless the command is a known,
// simple read-only inspection command. Unknown commands and shell syntax are
// treated as mutating so saved prefix rules cannot authorize them implicitly.
func RequiresShellMutationApproval(command string) bool {
	if RequiresLifecycleApproval(command) || RequiresExplicitShellApproval(command) {
		return true
	}
	args, err := splitCommand(command)
	if err != nil || len(args) == 0 {
		return true
	}
	name := normalizeCommandBase(args[0])
	switch name {
	case "date":
		for _, arg := range args[1:] {
			if arg == "-s" || strings.HasPrefix(arg, "-s") ||
				arg == "--set" || strings.HasPrefix(arg, "--set=") ||
				arg == "-f" || arg == "--file" || strings.HasPrefix(arg, "--file=") {
				return true
			}
		}
		return false
	case "cat", "cut", "df", "du", "file", "free", "grep",
		"head", "id", "ls", "nproc", "ps", "printf", "pwd", "readlink",
		"realpath", "stat", "tail", "tr", "uname", "uptime", "wc", "whoami":
		return false
	case "git":
		if len(args) < 2 {
			return true
		}
		switch args[1] {
		case "status", "log", "diff", "show", "rev-parse", "ls-files",
			"cat-file", "check-ignore", "describe", "grep":
			return false
		case "branch":
			for _, arg := range args[2:] {
				if strings.HasPrefix(arg, "-") && strings.ContainsAny(arg, "dDmcC") {
					return true
				}
			}
			return true
		case "remote":
			if len(args) >= 3 && (args[2] == "-v" || args[2] == "--verbose" || args[2] == "show") {
				return false
			}
			return true
		default:
			return true
		}
	case "gh":
		if len(args) < 2 {
			return true
		}
		switch args[1] {
		case "status", "search":
			return false
		case "repo", "pr", "issue", "run", "release", "workflow":
			if len(args) >= 3 {
				switch args[2] {
				case "view", "list", "status":
					return false
				}
			}
			return true
		default:
			return true
		}
	default:
		return true
	}
}

// RequiresExplicitShellApproval classifies higher-impact commands for
// additional confirmation in permission modes other than unrestricted.
func RequiresExplicitShellApproval(command string) bool {
	for _, pattern := range explicitApprovalCommands {
		if pattern.MatchString(command) {
			return true
		}
	}
	return false
}

// RequiresLifecycleApproval marks machine power/lifecycle actions for one-time
// confirmation even when unrestricted mode is enabled.
func RequiresLifecycleApproval(command string) bool {
	for _, pattern := range confirmedSystemLifecycleCommands {
		if pattern.MatchString(command) {
			return true
		}
	}
	return false
}

type boundedOutput struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		b.limit = maxShellOutputBytes
	}
	remaining := b.limit - b.buffer.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buffer.Write(p[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buffer.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *boundedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := b.buffer.String()
	if b.truncated {
		text += fmt.Sprintf("\n[output truncated at %d bytes]", b.limit)
	}
	return text
}

const (
	ModeDisabled  = "disabled"
	ModeReadOnly  = "read-only"
	ModeWorkspace = "workspace-write"
	ModeAsk       = "ask"
	ModeAuto      = "unrestricted"
)

// NormalizeApprovalMode accepts current names and legacy settings aliases.
func NormalizeApprovalMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "disabled", "disable":
		return ModeDisabled
	case "read-only", "readonly", "strict", "deny":
		return ModeReadOnly
	case "workspace", "enable", "enabled", "workspace-write":
		return ModeWorkspace
	case "ask", "ask-for-approve", "request-review", "default", "auto-edit", "":
		return ModeAsk
	case "auto", "autopilot", "unrestricted", "always-proceed", "yolo":
		return ModeAuto
	default:
		return ""
	}
}


type Result struct {
	Output      string
	OK          bool
	ExitCode    int
	HasExitCode bool
	OutputRef   string
	OutputBytes int64
	OutputSHA256 string
}

type ApprovalDecision int

const (
	ApprovalDeny ApprovalDecision = iota
	ApprovalOnce
	ApprovalForSession
	ApprovalPersistent
)

type CommandApprovalRule struct {
	Action string
	Prefix string
}

type Workspace struct {
	Root                   string
	BoundaryRoot           string
	ApprovalMode           string
	AllowNonWorkspaceAccess bool
	EnableTerminalSandbox  bool
	EnforceWorkspaceBoundary bool
	ReadOnlyWorkspace        bool
	TeamWorkerMode         bool
	PersistentAllowRules   []CommandApprovalRule
	SessionAllowRules      []CommandApprovalRule
	Confirm                func(action, target string) ApprovalDecision
	ConfirmContext         func(context.Context, string, string) ApprovalDecision

	shellMu                sync.Mutex
	shellSession           *persistentShellSession
	shellBackend           string

	responseApproved       atomic.Bool
	responseDenied         atomic.Bool
}

func New(root, approvalMode string) *Workspace {
	abs, err := filepath.Abs(root)
	if err == nil {
		if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
			abs = resolved
		}
	}
	mode := NormalizeApprovalMode(approvalMode)
	if strings.TrimSpace(approvalMode) == "" {
		mode = ModeAsk
	} else if mode == "" {
		mode = ModeDisabled
	}
	return &Workspace{Root: abs, ApprovalMode: mode}
}

func (w *Workspace) BeginResponse() {
	w.responseApproved.Store(false)
	w.responseDenied.Store(false)
}

func (w *Workspace) EndResponse() {
	w.responseApproved.Store(false)
	w.responseDenied.Store(false)
}

func (w *Workspace) AllowResponse() {
	w.responseApproved.Store(true)
	w.responseDenied.Store(false)
}

func (w *Workspace) DenyResponse() {
	w.responseDenied.Store(true)
	w.responseApproved.Store(false)
}

// ResponseApproval reports whether the current response was explicitly
// allowed or denied as a whole. It is used only for recording audit history.
func (w *Workspace) ResponseApproval() string {
	if w.responseDenied.Load() {
		return "denied_response"
	}
	if w.responseApproved.Load() {
		return "allowed_response"
	}
	return ""
}


// Authorize checks a structured tool operation. Read-only mode permits non-mutating
// operations; ask mode requires approval for every operation unless response-scoped.
func (w *Workspace) Authorize(action, target string, mutating bool) bool {
	return w.AuthorizeContext(context.Background(), action, target, mutating)
}

func (w *Workspace) confirmApproval(ctx context.Context, action, target string) ApprovalDecision {
	if ctx == nil { ctx = context.Background() }
	if ctx.Err() != nil { return ApprovalDeny }
	var decision ApprovalDecision
	if w.ConfirmContext != nil {
		decision = w.ConfirmContext(ctx, action, target)
	} else if w.Confirm != nil {
		decision = w.Confirm(action, target)
	} else {
		return ApprovalDeny
	}
	if ctx.Err() != nil { return ApprovalDeny }
	return decision
}

// AuthorizeContext observes request cancellation while an approval is pending.
// A late approval cannot authorize a tool operation after its request was cleared.
func (w *Workspace) AuthorizeContext(ctx context.Context, action, target string, mutating bool) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	switch NormalizeApprovalMode(w.ApprovalMode) {
	case ModeDisabled:
		return false
	case ModeReadOnly:
		return !mutating && ctx.Err() == nil
	case ModeWorkspace, ModeAuto:
		return ctx.Err() == nil
	case ModeAsk:
		if w.responseDenied.Load() {
			return false
		}
		if w.responseApproved.Load() {
			return ctx.Err() == nil
		}
		return ctx.Err() == nil && w.confirmApproval(ctx, action, target) == ApprovalOnce
	default:
		return false
	}
}

func (w *Workspace) unrestricted() bool {
	return NormalizeApprovalMode(w.ApprovalMode) == ModeAuto
}

func (w *Workspace) workspaceRoot() string {
	if strings.TrimSpace(w.BoundaryRoot) != "" {
		return w.BoundaryRoot
	}
	return w.Root
}

// WorkspaceRoot returns the effective root, including an enforced worker boundary.
func (w *Workspace) WorkspaceRoot() string {
	return w.workspaceRoot()
}

func (w *Workspace) safe(path string) (string, error) {
	root := w.workspaceRoot()
	if path == "" {
		path = "."
	}
	var candidate string
	if filepath.IsAbs(path) {
		candidate = filepath.Clean(path)
	} else {
		candidate = filepath.Join(root, path)
	}
	candidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}

	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
		probe := candidate
		var missing []string
		for {
			if _, statErr := os.Lstat(probe); statErr == nil {
				resolved, err = filepath.EvalSymlinks(probe)
				if err != nil {
					return "", err
				}
				break
			} else if !os.IsNotExist(statErr) {
				return "", statErr
			}
			parent := filepath.Dir(probe)
			if parent == probe {
				return "", err
			}
			missing = append(missing, filepath.Base(probe))
			probe = parent
		}
		for i := len(missing) - 1; i >= 0; i-- {
			resolved = filepath.Join(resolved, missing[i])
		}
	}

	if w.EnforceWorkspaceBoundary || (NormalizeApprovalMode(w.ApprovalMode) != ModeAuto && !w.AllowNonWorkspaceAccess) {
		if !pathWithinRoot(root, resolved) {
			return "", fmt.Errorf("path escapes workspace")
		}
	}
	return resolved, nil
}


func (w *Workspace) ListFiles(path string) Result {
	return w.ListFilesContext(context.Background(), path)
}

func (w *Workspace) ListFilesContext(ctx context.Context, path string) Result {
	if ctx == nil { ctx = context.Background() }
	if !w.AuthorizeContext(ctx, "list_files", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: list_files", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if err := ctx.Err(); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	var out []string
	visible := 0
	for _, e := range entries {
		if e.Name() == ".git" || e.Name() == ".agy" || e.Name() == ".venv" || e.Name() == "node_modules" {
			continue
		}
		if visible >= maxDirectoryEntries {
			break
		}
		visible++
		info, err := e.Info()
		if err != nil {
			out = append(out, "???????? ? "+e.Name()+" [metadata unavailable: "+err.Error()+"]")
			continue
		}
		kind := "f"
		if e.IsDir() {
			kind = "d"
		}
		line := info.ModTime().Format("2006-01-02 15:04")+" "+kind+" "+e.Name()
		if !e.IsDir() {
			line += fmt.Sprintf(" (%s)", humanSize(info.Size()))
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return Result{Output: "(empty)"}
	}
	if visible < len(entries) {
		out = append(out, fmt.Sprintf("[listing limited to %d entries; request a narrower subdirectory for more]", maxDirectoryEntries))
	}
	return Result{Output: strings.Join(out, "\n"), OK: true}
}

var skippedFindDirectories = map[string]bool{
	".git": true, ".agy": true, ".venv": true, "venv": true,
	"node_modules": true, "vendor": true, "target": true, "dist": true,
	"build": true, ".cache": true, "__pycache__": true, ".tox": true,
}

// globPathMatch matches slash-separated repository paths. A ** segment matches
// zero or more path segments; a single * or ? never crosses a directory edge.
func globPathMatch(pattern, name string) (bool, error) {
	pattern = strings.Trim(filepath.ToSlash(strings.TrimSpace(pattern)), "/")
	name = strings.Trim(filepath.ToSlash(name), "/")
	if pattern == "" || pattern == "**" {
		return true, nil
	}
	parts := strings.Split(pattern, "/")
	for _, part := range parts {
		if part == "**" {
			continue
		}
		if _, err := path.Match(part, ""); err != nil {
			return false, err
		}
	}
	if len(parts) == 1 {
		return path.Match(parts[0], path.Base(name))
	}
	type pair struct{ p, n int }
	memo := make(map[pair]bool)
	seen := make(map[pair]bool)
	var match func(int, int) (bool, error)
	match = func(pi, ni int) (bool, error) {
		key := pair{pi, ni}
		if seen[key] {
			return memo[key], nil
		}
		seen[key] = true
		var ok bool
		if pi == len(parts) {
			ok = ni == len(strings.Split(name, "/"))
		} else if parts[pi] == "**" {
			var err error
			ok, err = match(pi+1, ni)
			if err == nil && !ok {
				nameParts := strings.Split(name, "/")
				if ni < len(nameParts) {
					ok, err = match(pi, ni+1)
				}
			}
			if err != nil {
				return false, err
			}
		} else {
			nameParts := strings.Split(name, "/")
			if ni < len(nameParts) {
				segmentMatch, err := path.Match(parts[pi], nameParts[ni])
				if err != nil {
					return false, err
				}
				if segmentMatch {
					ok, err = match(pi+1, ni+1)
					if err != nil {
						return false, err
					}
				}
			}
		}
		memo[key] = ok
		return ok, nil
	}
	return match(0, 0)
}

// FindFilesContext recursively discovers workspace files using a bounded glob
// query. offset/maxResults provide stable continuation without returning a
// repository-sized tree in one model context window.
func (w *Workspace) FindFilesContext(ctx context.Context, root, pattern string, maxDepth, maxResults, offset int, includeHidden bool) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if !w.AuthorizeContext(ctx, "find_files", root, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: find_files", OK: false}
	}
	if pattern == "" {
		pattern = "**"
	}
	if maxDepth <= 0 {
		maxDepth = 12
	}
	if maxDepth > 32 {
		maxDepth = 32
	}
	if maxResults <= 0 {
		maxResults = 100
	}
	if maxResults > 500 {
		maxResults = 500
	}
	if offset < 0 {
		return Result{Output: "offset must be zero or greater", OK: false}
	}
	base, err := w.safe(root)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	// Validate the glob before walking, including on an empty directory.
	if _, err := globPathMatch(pattern, "validation.txt"); err != nil {
		return Result{Output: "invalid file glob: " + err.Error(), OK: false}
	}
	var out []string
	matched := 0
	truncated := false
	walkErr := filepath.WalkDir(base, func(name string, entry os.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return nil
		}
		if name != base && entry.IsDir() {
			if skippedFindDirectories[entry.Name()] || (!includeHidden && strings.HasPrefix(entry.Name(), ".")) {
				return filepath.SkipDir
			}
			relPath, err := filepath.Rel(base, name)
			if err != nil {
				return err
			}
			depth := len(strings.Split(filepath.ToSlash(relPath), "/"))
			if depth >= maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !includeHidden && strings.HasPrefix(entry.Name(), ".") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		relSearch, err := filepath.Rel(base, name)
		if err != nil {
			return err
		}
		matchedGlob, err := globPathMatch(pattern, relSearch)
		if err != nil {
			return err
		}
		if !matchedGlob {
			return nil
		}
		if _, err := w.safe(name); err != nil {
			return nil
		}
		matched++
		if matched <= offset {
			return nil
		}
		if len(out) >= maxResults {
			truncated = true
			return filepath.SkipAll
		}
		out = append(out, fmt.Sprintf("%s (%s, %s)", rel(w.workspaceRoot(), name), humanSize(info.Size()), info.ModTime().Format("2006-01-02 15:04")))
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, filepath.SkipAll) && !errors.Is(walkErr, context.Canceled) {
		return Result{Output: "file discovery stopped: " + walkErr.Error(), OK: false}
	}
	if err := ctx.Err(); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if len(out) == 0 {
		return Result{Output: "(no files matched)", OK: true}
	}
	if truncated || matched > offset+len(out) {
		out = append(out, fmt.Sprintf("[more matches; continue with offset=%d]", offset+len(out)))
	}
	return Result{Output: strings.Join(out, "\n"), OK: true}
}

func humanSize(size int64) string {
	switch {
	case size < 1024:
		return fmt.Sprintf("%d B", size)
	case size < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(size)/1024)
	case size < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(size)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GiB", float64(size)/(1024*1024*1024))
	}
}

func (w *Workspace) ReadFile(path string) Result {
	return w.ReadFileLines(path, 1, 0)
}

// ReadFileLines reads a bounded line range without loading an arbitrarily large file.
func (w *Workspace) ReadFileLines(path string, startLine, maxLines int) Result {
	return w.ReadFileLinesWithCapture(path, startLine, maxLines, nil)
}

// ReadFileLinesWithCapture streams every selected text line to capture while
// retaining a bounded inline copy for the tool result. The line-range limit
// remains explicit; the total selected bytes are not silently discarded.
func (w *Workspace) ReadFileLinesWithCapture(path string, startLine, maxLines int, capture io.Writer) Result {
	return w.ReadFileLinesWithCaptureContext(context.Background(), path, startLine, maxLines, capture)
}

func (w *Workspace) ReadFileLinesWithCaptureContext(ctx context.Context, path string, startLine, maxLines int, capture io.Writer) Result {
	if ctx == nil { ctx = context.Background() }
	if !w.AuthorizeContext(ctx, "read_file", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: read_file", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	f, err := os.Open(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	defer f.Close()

	if startLine < 1 {
		startLine = 1
	}
	showLimitNotice := (startLine <= 1 && maxLines <= 0) || maxLines > maxReadFileLines
	if maxLines <= 0 || maxLines > maxReadFileLines {
		maxLines = maxReadFileLines
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), maxReadFileBytes)

	var inline boundedOutput
	inline.limit = maxShellOutputBytes
	var destination io.Writer = &inline
	if capture != nil {
		destination = io.MultiWriter(&inline, capture)
	}
	var legacyLines []string
	var bytesRead int
	lineNo := 0
	selectedLines := 0
	truncated := false
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return Result{Output: err.Error(), OK: false}
		}
		lineNo++
		line := scanner.Bytes()
		bytesRead += len(line) + 1
		if bytesRead > maxReadFileBytes {
			truncated = true
			break
		}
		if bytes.IndexByte(line, 0) >= 0 {
			return Result{Output: "refusing to read binary file (NUL byte detected)", OK: false}
		}
		if lineNo < startLine {
			continue
		}
		if selectedLines >= maxLines {
			truncated = showLimitNotice
			break
		}
		if capture == nil {
			legacyLines = append(legacyLines, string(line))
		} else {
			if selectedLines > 0 {
				if _, err := destination.Write([]byte{'\n'}); err != nil {
					return Result{Output: "cannot capture file output: " + err.Error(), OK: false}
				}
			}
			if _, err := destination.Write(line); err != nil {
				return Result{Output: "cannot capture file output: " + err.Error(), OK: false}
			}
		}
		selectedLines++
	}
	if err := scanner.Err(); err != nil {
		return Result{Output: "cannot read file safely: " + err.Error(), OK: false}
	}
	if selectedLines == 0 && lineNo < startLine {
		return Result{Output: fmt.Sprintf("line %d is beyond end of file", startLine), OK: false}
	}

	if capture == nil {
		output := strings.Join(legacyLines, "\n")
		if truncated {
			output += fmt.Sprintf("\n[read limited to %d lines / %d bytes; use start_line and max_lines for a specific range]", maxLines, maxReadFileBytes)
		}
		return Result{Output: output, OK: true}
	}
	if truncated {
		notice := fmt.Sprintf("[read limited to %d lines / %d bytes; use start_line and max_lines for another range]", maxLines, maxReadFileBytes)
		if selectedLines > 0 {
			notice = "\n" + notice
		}
		if _, err := destination.Write([]byte(notice)); err != nil {
			return Result{Output: "cannot capture file limit notice: " + err.Error(), OK: false}
		}
	}
	return Result{Output: inline.String(), OK: true}
}
func (w *Workspace) Search(pattern, path string) Result {
	return w.SearchContext(context.Background(), pattern, path)
}

type SearchOptions struct {
	FileGlob     string
	ContextLines int
}

func (w *Workspace) SearchContext(ctx context.Context, pattern, path string) Result {
	return w.SearchContextWithOptions(ctx, pattern, path, SearchOptions{})
}

func (w *Workspace) SearchContextWithOptions(ctx context.Context, pattern, path string, options SearchOptions) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	literal := strings.HasPrefix(pattern, "literal:")
	if literal {
		pattern = strings.TrimPrefix(pattern, "literal:")
		pattern = regexp.QuoteMeta(pattern)
	}
	fileGlob := strings.TrimSpace(options.FileGlob)
	if fileGlob == "" {
		fileGlob = "**"
	}
	if _, err := globPathMatch(fileGlob, "validation.txt"); err != nil {
		return Result{Output: "invalid file glob: " + err.Error(), OK: false}
	}
	contextLines := options.ContextLines
	if contextLines < 0 {
		contextLines = 0
	}
	if contextLines > 3 {
		contextLines = 3
	}
	if !w.AuthorizeContext(ctx, "search", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: search", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	rx, err := regexp.Compile(pattern)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	var hits []string
	var scannedFiles, skippedFiles, matchedLines int
	var scannedBytes int64
	truncated := false
	stop := fmt.Errorf("search budget reached")
	walkErr := filepath.WalkDir(p, func(name string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			skippedFiles++
			return nil
		}
		if d.IsDir() {
			if name != p {
				switch d.Name() {
				case ".git", ".agy", ".venv", "venv", "node_modules", "vendor", "target", "dist", "build", ".cache", "__pycache__", ".tox":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if scannedFiles >= maxSearchFiles || scannedBytes >= maxSearchTotalBytes || matchedLines >= maxSearchMatches {
			truncated = true
			return stop
		}
		relSearchPath, relErr := filepath.Rel(p, name)
		if relErr != nil {
			skippedFiles++
			return nil
		}
		matchesGlob, globErr := globPathMatch(fileGlob, relSearchPath)
		if globErr != nil {
			return globErr
		}
		if !matchesGlob {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSearchFileBytes {
			skippedFiles++
			return nil
		}
		safeName, safeErr := w.safe(name)
		if safeErr != nil {
			skippedFiles++
			return nil
		}
		f, err := os.Open(safeName)
		if err != nil {
			skippedFiles++
			return nil
		}
		limit := int64(maxSearchFileBytes)
		remaining := int64(maxSearchTotalBytes) - scannedBytes
		if remaining < limit {
			limit = remaining
		}
		b, readErr := io.ReadAll(io.LimitReader(f, limit+1))
		_ = f.Close()
		if readErr != nil {
			skippedFiles++
			return nil
		}
		if int64(len(b)) > limit {
			truncated = true
			return stop
		}
		scannedFiles++
		scannedBytes += int64(len(b))
		if bytes.IndexByte(b, 0) >= 0 {
			skippedFiles++
			return nil
		}
		fileLines := strings.Split(string(b), "\n")
		emitted := make(map[int]bool)
		for i, line := range fileLines {
			if !rx.MatchString(line) {
				continue
			}
			matchedLines++
			start := i - contextLines
			if start < 0 {
				start = 0
			}
			end := i + contextLines
			if end >= len(fileLines) {
				end = len(fileLines) - 1
			}
			for lineIndex := start; lineIndex <= end; lineIndex++ {
				if emitted[lineIndex] {
					continue
				}
				emitted[lineIndex] = true
				marker := "-"
				if rx.MatchString(fileLines[lineIndex]) {
					marker = ":"
				}
				hits = append(hits, fmt.Sprintf("%s:%d%s%s", rel(w.workspaceRoot(), name), lineIndex+1, marker, trim(fileLines[lineIndex])))
			}
			if matchedLines >= maxSearchMatches {
				truncated = true
				return stop
			}
		}
		return nil
	})
	if walkErr != nil && !strings.Contains(walkErr.Error(), stop.Error()) {
		return Result{Output: fmt.Sprintf("search stopped: %v", walkErr), OK: false}
	}
	if truncated {
		hits = append(hits, fmt.Sprintf("[search budget reached: %d files, %s scanned, %d skipped; narrow the path or query to continue]", scannedFiles, humanSize(scannedBytes), skippedFiles))
	} else if skippedFiles > 0 {
		hits = append(hits, fmt.Sprintf("[search scanned %d files, %s total; skipped %d oversized, binary, or unreadable files]", scannedFiles, humanSize(scannedBytes), skippedFiles))
	}
	if len(hits) == 0 {
		return Result{Output: fmt.Sprintf("no matches (%d files scanned, %d skipped)", scannedFiles, skippedFiles)}
	}
	return Result{Output: strings.Join(hits, "\n"), OK: true}
}

func (w *Workspace) EditFile(path, oldText, newText string, replaceAll bool) Result {
	return w.EditFileWithHashContext(context.Background(), path, oldText, newText, replaceAll, "")
}

func (w *Workspace) EditFileContext(ctx context.Context, path, oldText, newText string, replaceAll bool) Result {
	return w.EditFileWithHashContext(ctx, path, oldText, newText, replaceAll, "")
}

// EditFileWithHashContext performs a unique exact-text edit and atomically
// replaces the file. expectedSHA256, when supplied, prevents stale model edits.
func (w *Workspace) EditFileWithHashContext(ctx context.Context, path, oldText, newText string, replaceAll bool, expectedSHA256 string) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if !w.AuthorizeContext(ctx, "edit_file", path, true) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: edit_file", OK: false}
	}
	if oldText == "" {
		return Result{Output: "old_text must not be empty", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	info, err := os.Stat(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if !info.Mode().IsRegular() {
		return Result{Output: "edit_file only supports regular files", OK: false}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return Result{Output: "refusing to edit a binary or non-UTF-8 file", OK: false}
	}
	originalHash := sha256.Sum256(data)
	originalHashHex := hex.EncodeToString(originalHash[:])
	if expectedSHA256 != "" && !strings.EqualFold(strings.TrimSpace(expectedSHA256), originalHashHex) {
		return Result{Output: fmt.Sprintf("file changed since it was read (expected SHA-256 %s, current %s)", expectedSHA256, originalHashHex), OK: false}
	}
	text := string(data)
	count := strings.Count(text, oldText)
	if count == 0 {
		return Result{Output: "old text was not found", OK: false}
	}
	if !replaceAll && count != 1 {
		return Result{Output: fmt.Sprintf("old text matched %d times; use replace_all=true to replace all", count), OK: false}
	}
	if replaceAll {
		text = strings.ReplaceAll(text, oldText, newText)
	} else {
		text = strings.Replace(text, oldText, newText, 1)
	}
	if err := ctx.Err(); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if err := writeFileAtomicIfUnchanged(ctx, p, []byte(text), info.Mode().Perm(), originalHash); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	newHash := sha256.Sum256([]byte(text))
	replaced := count
	if !replaceAll {
		replaced = 1
	}
	suffix := ""
	if replaced != 1 {
		suffix = "s"
	}
	return Result{Output: fmt.Sprintf("edited %s (%d replacement%s; SHA-256 %s)", rel(w.workspaceRoot(), p), replaced, suffix, hex.EncodeToString(newHash[:])), OK: true}
}

type unifiedPatchLine struct {
	kind byte
	text string
}

type unifiedPatchHunk struct {
	oldStart int
	oldCount int
	newCount int
	lines []unifiedPatchLine
}

var unifiedHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(?: .*)?package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	maxDirectoryEntries  = 200
	maxReadFileBytes     = 256 << 10
	maxReadFileLines     = 1000
	maxSearchFiles       = 2000
	maxSearchFileBytes   = 256 << 10
	maxSearchTotalBytes  = 16 << 20
	maxSearchMatches     = 100
	maxShellOutputBytes  = 64 << 10
	shellCommandTimeout  = 30 * time.Minute
)

var blockedTeamWorkerCommands = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo|su|doas|pkexec|ssh|scp|sftp|curl|wget|nc|ncat|telnet|socat|kill|pkill|killall)\b`),
	regexp.MustCompile(`(?i)\bgit\s+(push|fetch|pull|remote|worktree|branch|switch|reset|clean)\b`),
	regexp.MustCompile(`(?i)\bgh\s+(auth|pr|repo|release|secret|workflow)\b`),
}

var blockedRunnerProcessCommands = []*regexp.Regexp{
	regexp.MustCompile("(?i)(^|[;&|]\\s*)(sudo\\s+)?(\\S*/)?(kill|pkill|killall)\\b[^;&|]*(agy|agy-open|(^|\\s)1($|\\s))"),
	regexp.MustCompile(`(?i)(^|[;&|]\\s*)(taskkill|stop-process|tskill)\\b[^;&|]*(agy|agy-open)`),
}

var confirmedSystemLifecycleCommands = []*regexp.Regexp{
	regexp.MustCompile("(?i)(^|[;&|]\\s*)(sudo\\s+)?((\\S*/)?(systemctl|loginctl)\\s+)?(\\S*/)?(poweroff|reboot|shutdown|halt|suspend|hibernate)(\\s|$)"),
	regexp.MustCompile("(?i)(^|[;&|]\\s*)(sudo\\s+)?(init\\s+[06]|telinit\\s+[06])(\\s|$)"),
	regexp.MustCompile(`(?i)(^|[;&|]\\s*)(shutdown(?:\\.exe)?\\s+/[srh]|stop-computer|restart-computer)\\b`),
}

var explicitApprovalCommands = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo|su)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(rm|rmdir|unlink|truncate|shred|wipefs|mkfs(?:\.[\w-]+)?|dd)\b`),
	regexp.MustCompile(`(?i)\bfind\b[^;&|]*\s-delete\b`),
	regexp.MustCompile(`(?i)\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f|restore\b|checkout\s+--)`),
	regexp.MustCompile(`(?i)\b(curl|wget)\b[^;&|]*(\s-o\s|\s--output\b|\s-O\b|\s--remote-name\b|\s--output-document\b|\|\s*(sh|bash)\b)`),
	regexp.MustCompile(`(?i)\btar\b[^;&|]*\s-[a-z]*x|\bunzip\b|\b7z\s+x\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(go\s+build|make(\s|$)|ninja(\s|$)|cmake\s+--build|cargo\s+build|emerge\b|dpkg-buildpackage|debuild\b)`),
	regexp.MustCompile(`(?i)\b(apt|apt-get)\s+(install|remove|purge|upgrade|full-upgrade|autoremove)\b`),
	regexp.MustCompile(`(?i)\bsystemctl\s+(start|stop|restart|enable|disable|daemon-reload)\b`),
	regexp.MustCompile(`(?i)\b(chmod|chown)\s+-R\b`),
	regexp.MustCompile(`(?i)\brsync\b[^;&|]*--delete\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(del|erase|rd|rmdir|format(?:\.com)?|diskpart|remove-item|clear-content)\b`),
	regexp.MustCompile(`(?i)\breg(?:\.exe)?\s+(add|delete)\b`),
}

// RequiresShellMutationApproval returns true unless the command is a known,
// simple read-only inspection command. Unknown commands and shell syntax are
// treated as mutating so saved prefix rules cannot authorize them implicitly.
func RequiresShellMutationApproval(command string) bool {
	if RequiresLifecycleApproval(command) || RequiresExplicitShellApproval(command) {
		return true
	}
	args, err := splitCommand(command)
	if err != nil || len(args) == 0 {
		return true
	}
	name := normalizeCommandBase(args[0])
	switch name {
	case "date":
		for _, arg := range args[1:] {
			if arg == "-s" || strings.HasPrefix(arg, "-s") ||
				arg == "--set" || strings.HasPrefix(arg, "--set=") ||
				arg == "-f" || arg == "--file" || strings.HasPrefix(arg, "--file=") {
				return true
			}
		}
		return false
	case "cat", "cut", "df", "du", "file", "free", "grep",
		"head", "id", "ls", "nproc", "ps", "printf", "pwd", "readlink",
		"realpath", "stat", "tail", "tr", "uname", "uptime", "wc", "whoami":
		return false
	case "git":
		if len(args) < 2 {
			return true
		}
		switch args[1] {
		case "status", "log", "diff", "show", "rev-parse", "ls-files",
			"cat-file", "check-ignore", "describe", "grep":
			return false
		case "branch":
			for _, arg := range args[2:] {
				if strings.HasPrefix(arg, "-") && strings.ContainsAny(arg, "dDmcC") {
					return true
				}
			}
			return true
		case "remote":
			if len(args) >= 3 && (args[2] == "-v" || args[2] == "--verbose" || args[2] == "show") {
				return false
			}
			return true
		default:
			return true
		}
	case "gh":
		if len(args) < 2 {
			return true
		}
		switch args[1] {
		case "status", "search":
			return false
		case "repo", "pr", "issue", "run", "release", "workflow":
			if len(args) >= 3 {
				switch args[2] {
				case "view", "list", "status":
					return false
				}
			}
			return true
		default:
			return true
		}
	default:
		return true
	}
}

// RequiresExplicitShellApproval classifies higher-impact commands for
// additional confirmation in permission modes other than unrestricted.
func RequiresExplicitShellApproval(command string) bool {
	for _, pattern := range explicitApprovalCommands {
		if pattern.MatchString(command) {
			return true
		}
	}
	return false
}

// RequiresLifecycleApproval marks machine power/lifecycle actions for one-time
// confirmation even when unrestricted mode is enabled.
func RequiresLifecycleApproval(command string) bool {
	for _, pattern := range confirmedSystemLifecycleCommands {
		if pattern.MatchString(command) {
			return true
		}
	}
	return false
}

type boundedOutput struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		b.limit = maxShellOutputBytes
	}
	remaining := b.limit - b.buffer.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buffer.Write(p[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buffer.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *boundedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := b.buffer.String()
	if b.truncated {
		text += fmt.Sprintf("\n[output truncated at %d bytes]", b.limit)
	}
	return text
}

const (
	ModeDisabled  = "disabled"
	ModeReadOnly  = "read-only"
	ModeWorkspace = "workspace-write"
	ModeAsk       = "ask"
	ModeAuto      = "unrestricted"
)

// NormalizeApprovalMode accepts current names and legacy settings aliases.
func NormalizeApprovalMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "disabled", "disable":
		return ModeDisabled
	case "read-only", "readonly", "strict", "deny":
		return ModeReadOnly
	case "workspace", "enable", "enabled", "workspace-write":
		return ModeWorkspace
	case "ask", "ask-for-approve", "request-review", "default", "auto-edit", "":
		return ModeAsk
	case "auto", "autopilot", "unrestricted", "always-proceed", "yolo":
		return ModeAuto
	default:
		return ""
	}
}


type Result struct {
	Output      string
	OK          bool
	ExitCode    int
	HasExitCode bool
	OutputRef   string
	OutputBytes int64
	OutputSHA256 string
}

type ApprovalDecision int

const (
	ApprovalDeny ApprovalDecision = iota
	ApprovalOnce
	ApprovalForSession
	ApprovalPersistent
)

type CommandApprovalRule struct {
	Action string
	Prefix string
}

type Workspace struct {
	Root                   string
	BoundaryRoot           string
	ApprovalMode           string
	AllowNonWorkspaceAccess bool
	EnableTerminalSandbox  bool
	EnforceWorkspaceBoundary bool
	ReadOnlyWorkspace        bool
	TeamWorkerMode         bool
	PersistentAllowRules   []CommandApprovalRule
	SessionAllowRules      []CommandApprovalRule
	Confirm                func(action, target string) ApprovalDecision
	ConfirmContext         func(context.Context, string, string) ApprovalDecision

	shellMu                sync.Mutex
	shellSession           *persistentShellSession
	shellBackend           string

	responseApproved       atomic.Bool
	responseDenied         atomic.Bool
}

func New(root, approvalMode string) *Workspace {
	abs, err := filepath.Abs(root)
	if err == nil {
		if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
			abs = resolved
		}
	}
	mode := NormalizeApprovalMode(approvalMode)
	if strings.TrimSpace(approvalMode) == "" {
		mode = ModeAsk
	} else if mode == "" {
		mode = ModeDisabled
	}
	return &Workspace{Root: abs, ApprovalMode: mode}
}

func (w *Workspace) BeginResponse() {
	w.responseApproved.Store(false)
	w.responseDenied.Store(false)
}

func (w *Workspace) EndResponse() {
	w.responseApproved.Store(false)
	w.responseDenied.Store(false)
}

func (w *Workspace) AllowResponse() {
	w.responseApproved.Store(true)
	w.responseDenied.Store(false)
}

func (w *Workspace) DenyResponse() {
	w.responseDenied.Store(true)
	w.responseApproved.Store(false)
}

// ResponseApproval reports whether the current response was explicitly
// allowed or denied as a whole. It is used only for recording audit history.
func (w *Workspace) ResponseApproval() string {
	if w.responseDenied.Load() {
		return "denied_response"
	}
	if w.responseApproved.Load() {
		return "allowed_response"
	}
	return ""
}


// Authorize checks a structured tool operation. Read-only mode permits non-mutating
// operations; ask mode requires approval for every operation unless response-scoped.
func (w *Workspace) Authorize(action, target string, mutating bool) bool {
	return w.AuthorizeContext(context.Background(), action, target, mutating)
}

func (w *Workspace) confirmApproval(ctx context.Context, action, target string) ApprovalDecision {
	if ctx == nil { ctx = context.Background() }
	if ctx.Err() != nil { return ApprovalDeny }
	var decision ApprovalDecision
	if w.ConfirmContext != nil {
		decision = w.ConfirmContext(ctx, action, target)
	} else if w.Confirm != nil {
		decision = w.Confirm(action, target)
	} else {
		return ApprovalDeny
	}
	if ctx.Err() != nil { return ApprovalDeny }
	return decision
}

// AuthorizeContext observes request cancellation while an approval is pending.
// A late approval cannot authorize a tool operation after its request was cleared.
func (w *Workspace) AuthorizeContext(ctx context.Context, action, target string, mutating bool) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	switch NormalizeApprovalMode(w.ApprovalMode) {
	case ModeDisabled:
		return false
	case ModeReadOnly:
		return !mutating && ctx.Err() == nil
	case ModeWorkspace, ModeAuto:
		return ctx.Err() == nil
	case ModeAsk:
		if w.responseDenied.Load() {
			return false
		}
		if w.responseApproved.Load() {
			return ctx.Err() == nil
		}
		return ctx.Err() == nil && w.confirmApproval(ctx, action, target) == ApprovalOnce
	default:
		return false
	}
}

func (w *Workspace) unrestricted() bool {
	return NormalizeApprovalMode(w.ApprovalMode) == ModeAuto
}

func (w *Workspace) workspaceRoot() string {
	if strings.TrimSpace(w.BoundaryRoot) != "" {
		return w.BoundaryRoot
	}
	return w.Root
}

// WorkspaceRoot returns the effective root, including an enforced worker boundary.
func (w *Workspace) WorkspaceRoot() string {
	return w.workspaceRoot()
}

func (w *Workspace) safe(path string) (string, error) {
	root := w.workspaceRoot()
	if path == "" {
		path = "."
	}
	var candidate string
	if filepath.IsAbs(path) {
		candidate = filepath.Clean(path)
	} else {
		candidate = filepath.Join(root, path)
	}
	candidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}

	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
		probe := candidate
		var missing []string
		for {
			if _, statErr := os.Lstat(probe); statErr == nil {
				resolved, err = filepath.EvalSymlinks(probe)
				if err != nil {
					return "", err
				}
				break
			} else if !os.IsNotExist(statErr) {
				return "", statErr
			}
			parent := filepath.Dir(probe)
			if parent == probe {
				return "", err
			}
			missing = append(missing, filepath.Base(probe))
			probe = parent
		}
		for i := len(missing) - 1; i >= 0; i-- {
			resolved = filepath.Join(resolved, missing[i])
		}
	}

	if w.EnforceWorkspaceBoundary || (NormalizeApprovalMode(w.ApprovalMode) != ModeAuto && !w.AllowNonWorkspaceAccess) {
		if !pathWithinRoot(root, resolved) {
			return "", fmt.Errorf("path escapes workspace")
		}
	}
	return resolved, nil
}


func (w *Workspace) ListFiles(path string) Result {
	return w.ListFilesContext(context.Background(), path)
}

func (w *Workspace) ListFilesContext(ctx context.Context, path string) Result {
	if ctx == nil { ctx = context.Background() }
	if !w.AuthorizeContext(ctx, "list_files", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: list_files", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if err := ctx.Err(); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	var out []string
	visible := 0
	for _, e := range entries {
		if e.Name() == ".git" || e.Name() == ".agy" || e.Name() == ".venv" || e.Name() == "node_modules" {
			continue
		}
		if visible >= maxDirectoryEntries {
			break
		}
		visible++
		info, err := e.Info()
		if err != nil {
			out = append(out, "???????? ? "+e.Name()+" [metadata unavailable: "+err.Error()+"]")
			continue
		}
		kind := "f"
		if e.IsDir() {
			kind = "d"
		}
		line := info.ModTime().Format("2006-01-02 15:04")+" "+kind+" "+e.Name()
		if !e.IsDir() {
			line += fmt.Sprintf(" (%s)", humanSize(info.Size()))
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return Result{Output: "(empty)"}
	}
	if visible < len(entries) {
		out = append(out, fmt.Sprintf("[listing limited to %d entries; request a narrower subdirectory for more]", maxDirectoryEntries))
	}
	return Result{Output: strings.Join(out, "\n"), OK: true}
}

var skippedFindDirectories = map[string]bool{
	".git": true, ".agy": true, ".venv": true, "venv": true,
	"node_modules": true, "vendor": true, "target": true, "dist": true,
	"build": true, ".cache": true, "__pycache__": true, ".tox": true,
}

// globPathMatch matches slash-separated repository paths. A ** segment matches
// zero or more path segments; a single * or ? never crosses a directory edge.
func globPathMatch(pattern, name string) (bool, error) {
	pattern = strings.Trim(filepath.ToSlash(strings.TrimSpace(pattern)), "/")
	name = strings.Trim(filepath.ToSlash(name), "/")
	if pattern == "" || pattern == "**" {
		return true, nil
	}
	parts := strings.Split(pattern, "/")
	for _, part := range parts {
		if part == "**" {
			continue
		}
		if _, err := path.Match(part, ""); err != nil {
			return false, err
		}
	}
	if len(parts) == 1 {
		return path.Match(parts[0], path.Base(name))
	}
	type pair struct{ p, n int }
	memo := make(map[pair]bool)
	seen := make(map[pair]bool)
	var match func(int, int) (bool, error)
	match = func(pi, ni int) (bool, error) {
		key := pair{pi, ni}
		if seen[key] {
			return memo[key], nil
		}
		seen[key] = true
		var ok bool
		if pi == len(parts) {
			ok = ni == len(strings.Split(name, "/"))
		} else if parts[pi] == "**" {
			var err error
			ok, err = match(pi+1, ni)
			if err == nil && !ok {
				nameParts := strings.Split(name, "/")
				if ni < len(nameParts) {
					ok, err = match(pi, ni+1)
				}
			}
			if err != nil {
				return false, err
			}
		} else {
			nameParts := strings.Split(name, "/")
			if ni < len(nameParts) {
				segmentMatch, err := path.Match(parts[pi], nameParts[ni])
				if err != nil {
					return false, err
				}
				if segmentMatch {
					ok, err = match(pi+1, ni+1)
					if err != nil {
						return false, err
					}
				}
			}
		}
		memo[key] = ok
		return ok, nil
	}
	return match(0, 0)
}

// FindFilesContext recursively discovers workspace files using a bounded glob
// query. offset/maxResults provide stable continuation without returning a
// repository-sized tree in one model context window.
func (w *Workspace) FindFilesContext(ctx context.Context, root, pattern string, maxDepth, maxResults, offset int, includeHidden bool) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if !w.AuthorizeContext(ctx, "find_files", root, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: find_files", OK: false}
	}
	if pattern == "" {
		pattern = "**"
	}
	if maxDepth <= 0 {
		maxDepth = 12
	}
	if maxDepth > 32 {
		maxDepth = 32
	}
	if maxResults <= 0 {
		maxResults = 100
	}
	if maxResults > 500 {
		maxResults = 500
	}
	if offset < 0 {
		return Result{Output: "offset must be zero or greater", OK: false}
	}
	base, err := w.safe(root)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	// Validate the glob before walking, including on an empty directory.
	if _, err := globPathMatch(pattern, "validation.txt"); err != nil {
		return Result{Output: "invalid file glob: " + err.Error(), OK: false}
	}
	var out []string
	matched := 0
	truncated := false
	walkErr := filepath.WalkDir(base, func(name string, entry os.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return nil
		}
		if name != base && entry.IsDir() {
			if skippedFindDirectories[entry.Name()] || (!includeHidden && strings.HasPrefix(entry.Name(), ".")) {
				return filepath.SkipDir
			}
			relPath, err := filepath.Rel(base, name)
			if err != nil {
				return err
			}
			depth := len(strings.Split(filepath.ToSlash(relPath), "/"))
			if depth >= maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !includeHidden && strings.HasPrefix(entry.Name(), ".") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		relSearch, err := filepath.Rel(base, name)
		if err != nil {
			return err
		}
		matchedGlob, err := globPathMatch(pattern, relSearch)
		if err != nil {
			return err
		}
		if !matchedGlob {
			return nil
		}
		if _, err := w.safe(name); err != nil {
			return nil
		}
		matched++
		if matched <= offset {
			return nil
		}
		if len(out) >= maxResults {
			truncated = true
			return filepath.SkipAll
		}
		out = append(out, fmt.Sprintf("%s (%s, %s)", rel(w.workspaceRoot(), name), humanSize(info.Size()), info.ModTime().Format("2006-01-02 15:04")))
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, filepath.SkipAll) && !errors.Is(walkErr, context.Canceled) {
		return Result{Output: "file discovery stopped: " + walkErr.Error(), OK: false}
	}
	if err := ctx.Err(); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if len(out) == 0 {
		return Result{Output: "(no files matched)", OK: true}
	}
	if truncated || matched > offset+len(out) {
		out = append(out, fmt.Sprintf("[more matches; continue with offset=%d]", offset+len(out)))
	}
	return Result{Output: strings.Join(out, "\n"), OK: true}
}

func humanSize(size int64) string {
	switch {
	case size < 1024:
		return fmt.Sprintf("%d B", size)
	case size < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(size)/1024)
	case size < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(size)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GiB", float64(size)/(1024*1024*1024))
	}
}

func (w *Workspace) ReadFile(path string) Result {
	return w.ReadFileLines(path, 1, 0)
}

// ReadFileLines reads a bounded line range without loading an arbitrarily large file.
func (w *Workspace) ReadFileLines(path string, startLine, maxLines int) Result {
	return w.ReadFileLinesWithCapture(path, startLine, maxLines, nil)
}

// ReadFileLinesWithCapture streams every selected text line to capture while
// retaining a bounded inline copy for the tool result. The line-range limit
// remains explicit; the total selected bytes are not silently discarded.
func (w *Workspace) ReadFileLinesWithCapture(path string, startLine, maxLines int, capture io.Writer) Result {
	return w.ReadFileLinesWithCaptureContext(context.Background(), path, startLine, maxLines, capture)
}

func (w *Workspace) ReadFileLinesWithCaptureContext(ctx context.Context, path string, startLine, maxLines int, capture io.Writer) Result {
	if ctx == nil { ctx = context.Background() }
	if !w.AuthorizeContext(ctx, "read_file", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: read_file", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	f, err := os.Open(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	defer f.Close()

	if startLine < 1 {
		startLine = 1
	}
	showLimitNotice := (startLine <= 1 && maxLines <= 0) || maxLines > maxReadFileLines
	if maxLines <= 0 || maxLines > maxReadFileLines {
		maxLines = maxReadFileLines
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), maxReadFileBytes)

	var inline boundedOutput
	inline.limit = maxShellOutputBytes
	var destination io.Writer = &inline
	if capture != nil {
		destination = io.MultiWriter(&inline, capture)
	}
	var legacyLines []string
	var bytesRead int
	lineNo := 0
	selectedLines := 0
	truncated := false
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return Result{Output: err.Error(), OK: false}
		}
		lineNo++
		line := scanner.Bytes()
		bytesRead += len(line) + 1
		if bytesRead > maxReadFileBytes {
			truncated = true
			break
		}
		if bytes.IndexByte(line, 0) >= 0 {
			return Result{Output: "refusing to read binary file (NUL byte detected)", OK: false}
		}
		if lineNo < startLine {
			continue
		}
		if selectedLines >= maxLines {
			truncated = showLimitNotice
			break
		}
		if capture == nil {
			legacyLines = append(legacyLines, string(line))
		} else {
			if selectedLines > 0 {
				if _, err := destination.Write([]byte{'\n'}); err != nil {
					return Result{Output: "cannot capture file output: " + err.Error(), OK: false}
				}
			}
			if _, err := destination.Write(line); err != nil {
				return Result{Output: "cannot capture file output: " + err.Error(), OK: false}
			}
		}
		selectedLines++
	}
	if err := scanner.Err(); err != nil {
		return Result{Output: "cannot read file safely: " + err.Error(), OK: false}
	}
	if selectedLines == 0 && lineNo < startLine {
		return Result{Output: fmt.Sprintf("line %d is beyond end of file", startLine), OK: false}
	}

	if capture == nil {
		output := strings.Join(legacyLines, "\n")
		if truncated {
			output += fmt.Sprintf("\n[read limited to %d lines / %d bytes; use start_line and max_lines for a specific range]", maxLines, maxReadFileBytes)
		}
		return Result{Output: output, OK: true}
	}
	if truncated {
		notice := fmt.Sprintf("[read limited to %d lines / %d bytes; use start_line and max_lines for another range]", maxLines, maxReadFileBytes)
		if selectedLines > 0 {
			notice = "\n" + notice
		}
		if _, err := destination.Write([]byte(notice)); err != nil {
			return Result{Output: "cannot capture file limit notice: " + err.Error(), OK: false}
		}
	}
	return Result{Output: inline.String(), OK: true}
}
func (w *Workspace) Search(pattern, path string) Result {
	return w.SearchContext(context.Background(), pattern, path)
}

type SearchOptions struct {
	FileGlob     string
	ContextLines int
}

func (w *Workspace) SearchContext(ctx context.Context, pattern, path string) Result {
	return w.SearchContextWithOptions(ctx, pattern, path, SearchOptions{})
}

func (w *Workspace) SearchContextWithOptions(ctx context.Context, pattern, path string, options SearchOptions) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	literal := strings.HasPrefix(pattern, "literal:")
	if literal {
		pattern = strings.TrimPrefix(pattern, "literal:")
		pattern = regexp.QuoteMeta(pattern)
	}
	fileGlob := strings.TrimSpace(options.FileGlob)
	if fileGlob == "" {
		fileGlob = "**"
	}
	if _, err := globPathMatch(fileGlob, "validation.txt"); err != nil {
		return Result{Output: "invalid file glob: " + err.Error(), OK: false}
	}
	contextLines := options.ContextLines
	if contextLines < 0 {
		contextLines = 0
	}
	if contextLines > 3 {
		contextLines = 3
	}
	if !w.AuthorizeContext(ctx, "search", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: search", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	rx, err := regexp.Compile(pattern)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	var hits []string
	var scannedFiles, skippedFiles, matchedLines int
	var scannedBytes int64
	truncated := false
	stop := fmt.Errorf("search budget reached")
	walkErr := filepath.WalkDir(p, func(name string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			skippedFiles++
			return nil
		}
		if d.IsDir() {
			if name != p {
				switch d.Name() {
				case ".git", ".agy", ".venv", "venv", "node_modules", "vendor", "target", "dist", "build", ".cache", "__pycache__", ".tox":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if scannedFiles >= maxSearchFiles || scannedBytes >= maxSearchTotalBytes || matchedLines >= maxSearchMatches {
			truncated = true
			return stop
		}
		relSearchPath, relErr := filepath.Rel(p, name)
		if relErr != nil {
			skippedFiles++
			return nil
		}
		matchesGlob, globErr := globPathMatch(fileGlob, relSearchPath)
		if globErr != nil {
			return globErr
		}
		if !matchesGlob {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSearchFileBytes {
			skippedFiles++
			return nil
		}
		safeName, safeErr := w.safe(name)
		if safeErr != nil {
			skippedFiles++
			return nil
		}
		f, err := os.Open(safeName)
		if err != nil {
			skippedFiles++
			return nil
		}
		limit := int64(maxSearchFileBytes)
		remaining := int64(maxSearchTotalBytes) - scannedBytes
		if remaining < limit {
			limit = remaining
		}
		b, readErr := io.ReadAll(io.LimitReader(f, limit+1))
		_ = f.Close()
		if readErr != nil {
			skippedFiles++
			return nil
		}
		if int64(len(b)) > limit {
			truncated = true
			return stop
		}
		scannedFiles++
		scannedBytes += int64(len(b))
		if bytes.IndexByte(b, 0) >= 0 {
			skippedFiles++
			return nil
		}
		fileLines := strings.Split(string(b), "\n")
		emitted := make(map[int]bool)
		for i, line := range fileLines {
			if !rx.MatchString(line) {
				continue
			}
			matchedLines++
			start := i - contextLines
			if start < 0 {
				start = 0
			}
			end := i + contextLines
			if end >= len(fileLines) {
				end = len(fileLines) - 1
			}
			for lineIndex := start; lineIndex <= end; lineIndex++ {
				if emitted[lineIndex] {
					continue
				}
				emitted[lineIndex] = true
				marker := "-"
				if rx.MatchString(fileLines[lineIndex]) {
					marker = ":"
				}
				hits = append(hits, fmt.Sprintf("%s:%d%s%s", rel(w.workspaceRoot(), name), lineIndex+1, marker, trim(fileLines[lineIndex])))
			}
			if matchedLines >= maxSearchMatches {
				truncated = true
				return stop
			}
		}
		return nil
	})
	if walkErr != nil && !strings.Contains(walkErr.Error(), stop.Error()) {
		return Result{Output: fmt.Sprintf("search stopped: %v", walkErr), OK: false}
	}
	if truncated {
		hits = append(hits, fmt.Sprintf("[search budget reached: %d files, %s scanned, %d skipped; narrow the path or query to continue]", scannedFiles, humanSize(scannedBytes), skippedFiles))
	} else if skippedFiles > 0 {
		hits = append(hits, fmt.Sprintf("[search scanned %d files, %s total; skipped %d oversized, binary, or unreadable files]", scannedFiles, humanSize(scannedBytes), skippedFiles))
	}
	if len(hits) == 0 {
		return Result{Output: fmt.Sprintf("no matches (%d files scanned, %d skipped)", scannedFiles, skippedFiles)}
	}
	return Result{Output: strings.Join(hits, "\n"), OK: true}
}

func (w *Workspace) EditFile(path, oldText, newText string, replaceAll bool) Result {
	return w.EditFileWithHashContext(context.Background(), path, oldText, newText, replaceAll, "")
}

func (w *Workspace) EditFileContext(ctx context.Context, path, oldText, newText string, replaceAll bool) Result {
	return w.EditFileWithHashContext(ctx, path, oldText, newText, replaceAll, "")
}

// EditFileWithHashContext performs a unique exact-text edit and atomically
// replaces the file. expectedSHA256, when supplied, prevents stale model edits.
func (w *Workspace) EditFileWithHashContext(ctx context.Context, path, oldText, newText string, replaceAll bool, expectedSHA256 string) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if !w.AuthorizeContext(ctx, "edit_file", path, true) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: edit_file", OK: false}
	}
	if oldText == "" {
		return Result{Output: "old_text must not be empty", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	info, err := os.Stat(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if !info.Mode().IsRegular() {
		return Result{Output: "edit_file only supports regular files", OK: false}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return Result{Output: "refusing to edit a binary or non-UTF-8 file", OK: false}
	}
	originalHash := sha256.Sum256(data)
	originalHashHex := hex.EncodeToString(originalHash[:])
	if expectedSHA256 != "" && !strings.EqualFold(strings.TrimSpace(expectedSHA256), originalHashHex) {
		return Result{Output: fmt.Sprintf("file changed since it was read (expected SHA-256 %s, current %s)", expectedSHA256, originalHashHex), OK: false}
	}
	text := string(data)
	count := strings.Count(text, oldText)
	if count == 0 {
		return Result{Output: "old text was not found", OK: false}
	}
	if !replaceAll && count != 1 {
		return Result{Output: fmt.Sprintf("old text matched %d times; use replace_all=true to replace all", count), OK: false}
	}
	if replaceAll {
		text = strings.ReplaceAll(text, oldText, newText)
	} else {
		text = strings.Replace(text, oldText, newText, 1)
	}
	if err := ctx.Err(); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if err := writeFileAtomicIfUnchanged(ctx, p, []byte(text), info.Mode().Perm(), originalHash); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	newHash := sha256.Sum256([]byte(text))
	replaced := count
	if !replaceAll {
		replaced = 1
	}
	suffix := ""
	if replaced != 1 {
		suffix = "s"
	}
	return Result{Output: fmt.Sprintf("edited %s (%d replacement%s; SHA-256 %s)", rel(w.workspaceRoot(), p), replaced, suffix, hex.EncodeToString(newHash[:])), OK: true}
}

)

func parseUnifiedPatch(patch string) ([]unifiedPatchHunk, error) {
	patch = strings.ReplaceAll(patch, "\r\n", "\n")
	lines := strings.Split(patch, "\n")
	var hunks []unifiedPatchHunk
	for i := 0; i < len(lines); {
		line := lines[i]
		if !strings.HasPrefix(line, "@@ ") {
			i++
			continue
		}
		match := unifiedHunkHeader.FindStringSubmatch(line)
		if match == nil {
			return nil, fmt.Errorf("invalid unified diff hunk header on patch line %d", i+1)
		}
		oldStart, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, fmt.Errorf("invalid old line number on patch line %d", i+1)
		}
		oldCount := 1
		if match[2] != "" {
			oldCount, err = strconv.Atoi(match[2])
			if err != nil {
				return nil, fmt.Errorf("invalid old line count on patch line %d", i+1)
			}
		}
		newCount := 1
		if match[4] != "" {
			newCount, err = strconv.Atoi(match[4])
			if err != nil {
				return nil, fmt.Errorf("invalid new line count on patch line %d", i+1)
			}
		}
		if oldStart < 0 || oldCount < 0 || newCount < 0 {
			return nil, fmt.Errorf("negative line range on patch line %d", i+1)
		}
		hunk := unifiedPatchHunk{oldStart: oldStart, oldCount: oldCount, newCount: newCount}
		i++
		seenOld, seenNew := 0, 0
		for i < len(lines) && !strings.HasPrefix(lines[i], "@@ ") {
			current := lines[i]
			if strings.HasPrefix(current, "\\ No newline at end of file") {
				i++
				continue
			}
			if current == "" && i == len(lines)-1 {
				i++
				break
			}
			if len(current) == 0 {
				return nil, fmt.Errorf("invalid empty patch line inside hunk at line %d", i+1)
			}
			kind := current[0]
			if kind != ' ' && kind != '+' && kind != '-' {
				// A new file header or diff trailer is only valid outside a hunk.
				return nil, fmt.Errorf("invalid hunk line prefix %q at patch line %d", kind, i+1)
			}
			hunk.lines = append(hunk.lines, unifiedPatchLine{kind: kind, text: current[1:]})
			if kind == ' ' || kind == '-' {
				seenOld++
			}
			if kind == ' ' || kind == '+' {
				seenNew++
			}
			i++
		}
		if seenOld != oldCount || seenNew != newCount {
			return nil, fmt.Errorf("hunk at old line %d declares -%d/+%d lines but contains -%d/+%d", oldStart, oldCount, newCount, seenOld, seenNew)
		}
		hunks = append(hunks, thunk)
	}
	if len(hunks) == 0 {
		return nil, errors.New("patch contains no unified diff hunks")
	}
	return hunks, nil
}

func applyUnifiedPatch(original []byte, patch string) ([]byte, error) {
	if bytes.IndexByte(original, 0) >= 0 || !utf8.Valid(original) {
		return nil, errors.New("refusing to patch a binary or non-UTF-8 file")
	}
	hunks, err := parseUnifiedPatch(patch)
	if err != nil {
		return nil, err
	}
	bom := []byte(nil)
	data := original
	if bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}) {
		bom = []byte{0xef, 0xbb, 0xbf}
		data = data[len(bom):]
	}
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	finalNewline := strings.HasSuffix(normalized, "\n")
	var source []string
	if normalized != "" {
		source = strings.Split(normalized, "\n")
		if finalNewline {
			source = source[:len(source)-1]
		}
	}

	output := make([]string, 0, len(source)+32)
	cursor := 0
	for _, hunk := range hunks {
		start := hunk.oldStart - 1
		if hunk.oldCount == 0 {
			start = hunk.oldStart
		}
		if start < cursor || start > len(source) {
			return nil, fmt.Errorf("hunk at old line %d overlaps a previous hunk or lies past end of file", hunk.oldStart)
		}
		output = append(output, source[cursor:start]...)
		cursor = start
		for _, line := range hunk.lines {
			switch line.kind {
			case ' ':
				if cursor >= len(source) || source[cursor] != line.text {
					actual := "<end of file>"
					if cursor < len(source) {
						actual = source[cursor]
					}
					return nil, fmt.Errorf("patch context mismatch at file line %d: expected %q, found %q", cursor+1, line.text, actual)
				}
				output = append(output, line.text)
				cursor++
			case '-':
				if cursor >= len(source) || source[cursor] != line.text {
					actual := "<end of file>"
					if cursor < len(source) {
						actual = source[cursor]
					}
					return nil, fmt.Errorf("patch deletion mismatch at file line %d: expected %q, found %q", cursor+1, line.text, actual)
				}
				cursor++
			case '+':
				output = append(output, line.text)
			}
		}
	}
	output = append(output, source[cursor:]...)
	text := strings.Join(output, "\n")
	if finalNewline && len(output) > 0 {
		text += "\n"
	}
	if !finalNewline && len(output) == 0 {
		text = ""
	}
	text = strings.ReplaceAll(text, "\n", newline)
	result := make([]byte, 0, len(bom)+len(text))
	result = append(result, bom...)
	result = append(result, []byte(text)...)
	return result, nil
}

// ApplyPatchContext applies a single-file unified diff with strict context
// matching. The path argument, not diff header paths, selects the workspace file.
func (w *Workspace) ApplyPatchContext(ctx context.Context, filePath, patch string) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if !w.AuthorizeContext(ctx, "apply_patch", filePath, true) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: apply_patch", OK: false}
	}
	p, err := w.safe(filePath)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	info, err := os.Stat(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if !info.Mode().IsRegular() {
		return Result{Output: "apply_patch only supports regular files", OK: false}
	}
	original, err := os.ReadFile(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	originalHash := sha256.Sum256(original)
	updated, err := applyUnifiedPatch(original, patch)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if bytes.Equal(original, updated) {
		return Result{Output: "patch made no changes", OK: false}
	}
	if err := writeFileAtomicIfUnchanged(ctx, p, updated, info.Mode().Perm(), originalHash); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	hash := sha256.Sum256(updated)
	return Result{Output: fmt.Sprintf("patched %s (SHA-256 %s)", rel(w.workspaceRoot(), p), hex.EncodeToString(hash[:])), OK: true}
}

func writeFileAtomicIfUnchanged(ctx context.Context, path string, data []byte, mode os.FileMode, originalHash [32]byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".agy-edit-*")
	if err != nil {
		return fmt.Errorf("create temporary edit file: %w", err)
	}
	tempPath := tmp.Name()
	defer os.Remove(tempPath)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("preserve file permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary edit file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("flush temporary edit file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary edit file: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("recheck original file before replacement: %w", err)
	}
	if sha256.Sum256(current) != originalHash {
		return errors.New("file changed while edit was being prepared; refusing to overwrite concurrent changes")
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("atomically replace edited file: %w", err)
	}
	return nil
}

func (w *Workspace) WriteFile(path, content string) Result {
	return w.WriteFileContext(context.Background(), path, content)
}

func (w *Workspace) WriteFileContext(ctx context.Context, path, content string) Result {
	if ctx == nil { ctx = context.Background() }
	if !w.AuthorizeContext(ctx, "write_file", path, true) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: write_file", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if err := ctx.Err(); err != nil { return Result{Output: err.Error(), OK: false} }
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if err := ctx.Err(); err != nil { return Result{Output: err.Error(), OK: false} }
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	return Result{Output: "wrote " + rel(w.workspaceRoot(), p), OK: true}
}

func (w *Workspace) Shell(command string) Result {
	return w.ShellContext(context.Background(), command)
}

func (w *Workspace) ShellContext(parent context.Context, command string) Result {
	return w.ShellContextWithCapture(parent, command, nil)
}

// ShellContextWithCapture streams the complete combined stdout/stderr stream
// to capture while keeping only a bounded inline preview in Result.Output.
func (w *Workspace) ShellContextWithCapture(parent context.Context, command string, capture io.Writer) Result {
	if w.TeamWorkerMode {
		if RequiresLifecycleApproval(command) {
			return Result{Output: "PERMISSION_DENIED: worker tasks cannot perform machine lifecycle actions", OK: false}
		}
		for _, pattern := range blockedTeamWorkerCommands {
			if pattern.MatchString(command) {
				return Result{Output: "PERMISSION_DENIED: worker shell cannot perform remote, privileged, or machine-level operations", OK: false}
			}
		}
	}
	for _, pattern := range blockedRunnerProcessCommands {
		if pattern.MatchString(command) {
			return Result{Output: "PERMISSION_DENIED: commands that terminate the active Agy process are blocked", OK: false}
		}
	}
	mode := NormalizeApprovalMode(w.ApprovalMode)
	if mode == "" {
		return Result{Output: "PERMISSION_DENIED: invalid permission mode", OK: false}
	}
	if mode == ModeAsk && w.responseDenied.Load() {
		return Result{Output: "PERMISSION_DENIED: shell", OK: false}
	}
	if mode == ModeDisabled || mode == ModeReadOnly {
		return Result{Output: "PERMISSION_DENIED: shell is unavailable in " + mode + " mode", OK: false}
	}
	if mode == ModeWorkspace {
		ctx, cancel := context.WithTimeout(parent, shellCommandTimeout)
		defer cancel()
		return w.restrictedShell(ctx, command)
	}

	lifecycleApproval := RequiresLifecycleApproval(command)
	if lifecycleApproval {
		if w.confirmApproval(parent, "shell", command) != ApprovalOnce {
			return Result{Output: "PERMISSION_DENIED: this operation can only be approved once", OK: false}
		}
	} else if mode == ModeAsk {
		readOnly := !RequiresShellMutationApproval(command)
		allowedByPrefix := readOnly && w.commandAllowed("shell", command)
		if !w.responseApproved.Load() && !allowedByPrefix {
			if w.Confirm == nil && w.ConfirmContext == nil {
				return Result{Output: "PERMISSION_DENIED: explicit shell approval is unavailable", OK: false}
			}
			decision := w.confirmApproval(parent, "shell", command)
			if parent.Err() != nil {
				return Result{Output: "PERMISSION_DENIED: shell approval canceled", OK: false}
			}
			if !readOnly && decision != ApprovalOnce {
				return Result{Output: "PERMISSION_DENIED: this shell mutation can only be approved once", OK: false}
			}
			switch decision {
			case ApprovalOnce:
			case ApprovalForSession:
				if !readOnly {
					return Result{Output: "PERMISSION_DENIED: mutations require one-time approval", OK: false}
				}
				w.SessionAllowRules = appendApprovalRule(w.SessionAllowRules, "shell", CommandPrefix(command))
			case ApprovalPersistent:
				if !readOnly {
					return Result{Output: "PERMISSION_DENIED: mutations require one-time approval", OK: false}
				}
				w.PersistentAllowRules = appendApprovalRule(w.PersistentAllowRules, "shell", CommandPrefix(command))
			default:
				return Result{Output: "PERMISSION_DENIED: shell", OK: false}
			}
		}
	}

	ctx, cancel := context.WithTimeout(parent, shellCommandTimeout)
	defer cancel()
	if !w.EnableTerminalSandbox {
		return w.runPersistentShell(ctx, command, capture)
	}
	var cmd *exec.Cmd
	if w.EnableTerminalSandbox {
		if runtime.GOOS == "windows" {
			return Result{Output: "terminal sandbox via bubblewrap is not supported on Windows; disable the terminal sandbox or use a Linux environment", OK: false}
		}
		bwrap, err := exec.LookPath("bwrap")
		if err != nil {
			return Result{Output: "terminal sandbox is enabled but bubblewrap (bwrap) is not installed", OK: false}
		}
		args := w.bubblewrapArgs("/bin/sh", "-c", command)
		cmd = exec.CommandContext(ctx, bwrap, args...)
		if w.ReadOnlyWorkspace {
			cmd.Env = terminalSandboxEnvironment("/tmp")
		} else {
			cmd.Env = terminalSandboxEnvironment()
		}
	} else {
		cmd = newShellCommand(ctx, command, w.workspaceRoot())
	}
	isolateNonInteractiveCommand(cmd)
	return w.collectBoundedCommand(cmd, ctx, capture)
}

func (w *Workspace) bubblewrapArgs(program string, args ...string) []string {
	bwrapArgs := []string{"--die-with-parent", "--new-session", "--unshare-all"}
	for _, dir := range []string{"/usr", "/etc"} {
		if _, err := os.Stat(dir); err == nil {
			bwrapArgs = append(bwrapArgs, "--ro-bind", dir, dir)
		}
	}
	for _, dir := range []string{"/bin", "/sbin", "/lib", "/lib64"} {
		info, err := os.Lstat(dir)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if target, err := os.Readlink(dir); err == nil {
				bwrapArgs = append(bwrapArgs, "--symlink", target, dir)
			}
		} else {
			bwrapArgs = append(bwrapArgs, "--ro-bind", dir, dir)
		}
	}
	scopePath := "/workspace"
	if rel, err := filepath.Rel(w.Root, w.workspaceRoot()); err == nil && rel != "." && rel != "" {
		scopePath = filepath.Join("/workspace", rel)
	}
	workspaceMount := "--bind"
	home := "/workspace"
	if w.ReadOnlyWorkspace {
		workspaceMount = "--ro-bind"
		home = "/tmp"
	}
	bwrapArgs = append(bwrapArgs,
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
		workspaceMount, w.Root, "/workspace",
		"--chdir", scopePath,
		"--setenv", "HOME", home,
		"--setenv", "TMPDIR", "/tmp",
		"--setenv", "PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"--", program,
	)
	return append(bwrapArgs, args...)
}

func (w *Workspace) collectBoundedCommand(cmd *exec.Cmd, ctx context.Context, capture io.Writer) Result {
	var output boundedOutput
	output.limit = maxShellOutputBytes
	var combined io.Writer = &output
	if capture != nil {
		combined = io.MultiWriter(&output, capture)
	}
	cmd.Stdout = combined
	cmd.Stderr = combined
	if err := cmd.Start(); err != nil {
		return Result{Output: err.Error(), OK: false}
	}

	// CommandContext stops watching when the direct process exits. Keep a
	// request-scoped watcher alive through Wait so inherited pipes held by a
	// background descendant can still be cancelled as one process group.
	watchStop := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = killNonInteractiveCommand(cmd)
		case <-watchStop:
		}
	}()
	err := cmd.Wait()
	close(watchStop)
	<-watchDone
	out := strings.TrimSpace(output.String())
	if ctx.Err() != nil {
		if out != "" {
			out += "\n"
		}
		if ctx.Err() == context.Canceled {
			return Result{Output: out + "command interrupted", OK: false}
		}
		return Result{Output: out + "command timed out after 30 minutes", OK: false}
	}
	if err != nil {
		if out == "" {
			out = err.Error()
		} else if !strings.Contains(out, err.Error()) {
			out += "\n" + err.Error()
		}
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		return Result{Output: out, OK: false, ExitCode: code, HasExitCode: code >= 0}
	}
	if out == "" {
		out = fmt.Sprintf("exit code %d", cmd.ProcessState.ExitCode())
	}
	return Result{Output: out, OK: true, ExitCode: cmd.ProcessState.ExitCode(), HasExitCode: true}
}

func (w *Workspace) restrictedShell(ctx context.Context, command string) Result {
	args, err := splitCommand(command)
	if err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}
	if len(args) == 0 {
		return Result{Output: "empty command", OK: false}
	}
	if err := isPlatformBlockedProcess(args[0]); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}
	name := normalizeCommandBase(args[0])
	if !platformWorkspaceCommands[name] {
		return Result{Output: "PERMISSION_DENIED: workspace mode allows only the platform's read-command allowlist, git and gh; arbitrary shell commands are disabled", OK: false}
	}
	// Platform-native built-ins (for example Windows dir) must run through
	// their own path validation rather than POSIX command argument rules.
	if result, handled := platformBuiltIn(w, name, args[1:]); handled {
		return result
	}
	if err := validateWorkspaceCommand(name, args[1:]); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}
	if err := w.validateCommandPaths(name, args[1:]); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}

	// Workspace mode allows a narrow executable set, but Git/GitHub state
	// changes still require an explicit one-time approval.
	if RequiresShellMutationApproval(command) {
		if w.confirmApproval(ctx, "shell", command) != ApprovalOnce {
			return Result{Output: "PERMISSION_DENIED: workspace Git/GitHub mutations require one-time approval", OK: false}
		}
	}

	executable, err := platformExecutable(name)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	commandArgs := args[1:]
	if name == "git" {
		commandArgs = platformGitArguments(name, commandArgs)
	}
	var cmd *exec.Cmd
	if w.EnableTerminalSandbox {
		if runtime.GOOS == "windows" {
			return Result{Output: "terminal sandbox via bubblewrap is not supported on Windows; disable the terminal sandbox or use a Linux environment", OK: false}
		}
		bwrap, err := exec.LookPath("bwrap")
		if err != nil {
			return Result{Output: "terminal sandbox is enabled but bubblewrap (bwrap) is not installed", OK: false}
		}
		cmd = exec.CommandContext(ctx, bwrap, w.bubblewrapArgs(executable, commandArgs...)...)
		if w.ReadOnlyWorkspace {
			cmd.Env = terminalSandboxEnvironment("/tmp")
		} else {
			cmd.Env = terminalSandboxEnvironment()
		}
	} else {
		cmd = exec.CommandContext(ctx, executable, commandArgs...)
		cmd.Dir = w.workspaceRoot()
		cmd.Env = platformCommandEnvironment(true)
	}
	isolateNonInteractiveCommand(cmd)
	return w.collectBoundedCommand(cmd, ctx, nil)
}

var workspaceCommands = map[string]bool{
	"cat": true, "cut": true, "date": true, "df": true, "du": true,
	"file": true, "free": true, "gh": true, "git": true, "grep": true,
	"head": true, "id": true, "ls": true, "nproc": true, "ps": true,
	"pwd": true, "readlink": true, "realpath": true, "stat": true,
	"tail": true, "tr": true, "uname": true, "uptime": true, "wc": true,
	"whoami": true,
}

var workspaceGitCommands = map[string]bool{
	"add": true, "branch": true, "cat-file": true, "check-ignore": true,
	"checkout": true, "cherry-pick": true, "commit": true, "describe": true,
	"diff": true, "fetch": true, "grep": true, "init": true, "log": true,
	"ls-files": true, "merge": true, "mv": true, "pull": true, "push": true,
	"rebase": true, "remote": true, "reflog": true, "reset": true, "revert": true,
	"rev-parse": true, "rm": true, "show": true, "stash": true, "status": true,
	"switch": true, "tag": true,
}

var workspaceGHCommands = map[string]bool{
	"api": true, "cache": true, "gist": true, "gpg-key": true, "issue": true,
	"org": true, "pr": true, "project": true, "release": true, "repo": true,
	"run": true, "search": true, "secret": true, "ssh-key": true,
	"status": true, "workflow": true,
}

func validateWorkspaceCommand(name string, args []string) error {
	switch name {
	case "date":
		for _, arg := range args {
			if arg == "-s" || strings.HasPrefix(arg, "-s") ||
				strings.HasPrefix(arg, "--set") || arg == "-f" ||
				arg == "--file" || strings.HasPrefix(arg, "--file=") {
				return fmt.Errorf("date cannot set the system clock or read command files")
			}
		}
	case "git":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") || !workspaceGitCommands[args[0]] {
			return fmt.Errorf("git subcommand is not allowed in workspace mode")
		}
		for _, arg := range args {
			if arg == "-c" || strings.HasPrefix(arg, "-c") ||
				arg == "--config-env" || strings.HasPrefix(arg, "--config-env=") ||
				arg == "--git-dir" || strings.HasPrefix(arg, "--git-dir=") ||
				arg == "--work-tree" || strings.HasPrefix(arg, "--work-tree=") ||
				arg == "--exec-path" || strings.HasPrefix(arg, "--exec-path=") {
				return fmt.Errorf("git configuration and alternate repository paths are not allowed")
			}
		}
		sub := args[0]
		switch sub {
		case "clean":
			return fmt.Errorf("git clean is not allowed in workspace mode")
		case "reset":
			for _, arg := range args[1:] {
				if arg == "--hard" || arg == "--merge" || arg == "--keep" {
					return fmt.Errorf("destructive git reset modes require ask mode")
				}
			}
		case "push":
			for _, arg := range args[1:] {
				if arg == "-f" || arg == "--force" || arg == "--force-with-lease" || arg == "--delete" || arg == "-d" {
					return fmt.Errorf("force push and remote branch deletion require ask mode")
				}
			}
		case "checkout":
			for _, arg := range args[1:] {
				if arg == "--" {
					return fmt.Errorf("checkout paths that discard local changes require ask mode")
				}
			}
		}
	case "gh":
		if len(args) == 0 || !workspaceGHCommands[args[0]] {
			return fmt.Errorf("gh subcommand is not allowed in workspace mode")
		}
		if args[0] == "api" {
			for i, arg := range args[1:] {
				method := ""
				switch {
				case arg == "-X" || arg == "--method":
					if i+2 < len(args) {
						method = args[i+2]
					}
				case strings.HasPrefix(arg, "--method="):
					method = strings.TrimPrefix(arg, "--method=")
				case strings.HasPrefix(arg, "-X") && len(arg) > 2:
					method = strings.TrimPrefix(arg, "-X")
					method = strings.TrimPrefix(method, "=")
				}
				if strings.EqualFold(method, "DELETE") {
					return fmt.Errorf("DELETE requests require ask mode")
				}
			}
		}
	}
	return nil
}

func (w *Workspace) validateCommandPaths(command string, args []string) error {
	checkPath := func(path string) error {
		if path == "" || path == "-" {
			return nil
		}
		if _, err := w.safe(path); err != nil {
			return err
		}
		return nil
	}

	for i, arg := range args {
		if command == "gh" {
			for _, flag := range []string{"--body-file", "--notes-file", "--input", "--dir"} {
				if arg == flag && i+1 < len(args) {
					if err := checkPath(args[i+1]); err != nil {
						return err
					}
					continue
				}
				if strings.HasPrefix(arg, flag+"=") {
					if err := checkPath(strings.TrimPrefix(arg, flag+"=")); err != nil {
						return err
					}
				}
			}
			// gh api -F/--field accepts values such as body=@file. The @
			// prefix asks gh to read the file locally before making the request.
			if args[0] == "api" {
				if strings.Contains(arg, "=@") {
					file := arg[strings.Index(arg, "=@")+2:]
					if err := checkPath(file); err != nil {
						return err
					}
				}
			}
		}

		pathOptions := map[string][]string{
			"date": {"-r", "--reference"},
			"du":   {"--exclude-from", "--files0-from"},
			"file": {"-f", "--files-from"},
			"grep": {"-f", "--file", "--exclude-from"},
		}
		for _, option := range pathOptions[command] {
			if arg == option && i+1 < len(args) {
				if err := checkPath(args[i+1]); err != nil {
					return err
				}
				continue
			}
			if strings.HasPrefix(arg, option+"=") {
				if err := checkPath(strings.TrimPrefix(arg, option+"=")); err != nil {
					return err
				}
			}
			// GNU short options may attach the path without an equals sign.
			if len(option) == 2 && strings.HasPrefix(option, "-") &&
				!strings.HasPrefix(option, "--") && strings.HasPrefix(arg, option) && len(arg) > len(option) {
				if err := checkPath(strings.TrimPrefix(arg, option)); err != nil {
					return err
				}
			}
		}

		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		if command == "gh" && args[0] == "api" && strings.HasPrefix(arg, "/") {
			// GitHub API paths commonly begin with /; they are not filesystem paths.
			continue
		}
		path := arg
		if command == "gh" && strings.HasPrefix(path, "@") {
			path = strings.TrimPrefix(path, "@")
		}
		if path == "" {
			continue
		}
		if hasParentTraversal(path) || filepath.IsAbs(path) || strings.HasPrefix(path, "~/") ||
			strings.HasPrefix(path, "./") {
			if _, err := w.safe(path); err != nil {
				return err
			}
			continue
		}
		// Validate existing relative path operands, including symlinks, while
		// leaving ordinary arguments such as owner/repo and branch names alone.
		if _, err := os.Lstat(filepath.Join(w.workspaceRoot(), path)); err == nil {
			if _, safeErr := w.safe(path); safeErr != nil {
				return safeErr
			}
		}
	}
	return nil
}

func hasParentTraversal(path string) bool {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return true
		}
	}
	return false
}

// splitCommand performs quoting only. It never invokes a shell, expands
// variables, expands globs, executes substitutions or interprets operators.
func splitCommand(command string) ([]string, error) {
	var args []string
	var token strings.Builder
	var quote rune
	escaped := false
	started := false
	flush := func() {
		if started {
			args = append(args, token.String())
			token.Reset()
			started = false
		}
	}
	for _, r := range command {
		if r == 0 || r == '\n' || r == '\r' {
			return nil, fmt.Errorf("workspace commands must be a single line")
		}
		if escaped {
			token.WriteRune(r)
			started = true
			escaped = false
			continue
		}
		if quote == '\'' {
			if r == '\'' {
				quote = 0
			} else {
				token.WriteRune(r)
			}
			started = true
			continue
		}
		if quote == '"' {
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				token.WriteRune(r)
			}
			started = true
			continue
		}
		switch r {
		case ';', '|', '&', '<', '>':
			return nil, fmt.Errorf("shell operators are not allowed in workspace mode")
		case '\'', '"':
			quote = r
			started = true
		case '\\':
			escaped = true
			started = true
		case ' ', '\t':
			flush()
		default:
			token.WriteRune(r)
			started = true
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("unterminated quote or escape in workspace command")
	}
	flush()
	return args, nil
}

func commandEnvironment(restricted bool) []string {
	if !restricted {
		return append([]string(nil), os.Environ()...)
	}

	// Keep only environment needed for locale, GitHub CLI authentication,
	// SSH-agent access and the user's normal Git/SSH configuration. In
	// particular, do not inherit GIT_CONFIG_*, GIT_DIR, GIT_WORK_TREE,
	// GIT_EXEC_PATH, GIT_SSH_COMMAND, loader variables or shell startup hooks.
	allowed := map[string]bool{
		"HOME": true, "USER": true, "LOGNAME": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TERM": true,
		"NO_COLOR": true, "COLUMNS": true, "LINES": true, "TMPDIR": true,
		"SSH_AUTH_SOCK": true, "SSH_AGENT_PID": true,
		"GH_TOKEN": true, "GITHUB_TOKEN": true, "GH_HOST": true,
		"GH_ENTERPRISE_TOKEN": true, "GH_ENTERPRISE_HOST": true,
		"GITHUB_ENTERPRISE_TOKEN": true, "GITHUB_ENTERPRISE_HOST": true,
		"GH_CONFIG_DIR": true, "XDG_CONFIG_HOME": true,
	}
	values := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && allowed[key] {
			values[key] = value
		}
	}

	values["PATH"] = "/usr/bin:/bin"
	values["GIT_CONFIG_NOSYSTEM"] = "1"
	values["GIT_CONFIG_GLOBAL"] = "/dev/null"
	values["GIT_TERMINAL_PROMPT"] = "0"
	values["GIT_PAGER"] = "cat"
	values["GIT_EDITOR"] = "/bin/false"
	values["GIT_SEQUENCE_EDITOR"] = "/bin/false"
	values["GIT_SSH_COMMAND"] = "/usr/bin/ssh"
	values["PAGER"] = "cat"
	values["GH_PAGER"] = "cat"
	values["GH_PROMPT_DISABLED"] = "1"
	values["GH_BROWSER"] = "/bin/false"
	values["BROWSER"] = "/bin/false"
	values["EDITOR"] = "/bin/false"
	values["VISUAL"] = "/bin/false"

	env := make([]string, 0, len(values))
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}

func restrictedExecutable(name string) (string, error) {
	for _, dir := range []string{"/usr/bin", "/bin"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path, nil
		}
	}
	return "", fmt.Errorf("approved executable %q not found in /usr/bin or /bin", name)
}

func terminalSandboxEnvironment(home ...string) []string {
	homeDir := "/workspace"
	if len(home) > 0 && strings.TrimSpace(home[0]) != "" {
		homeDir = home[0]
	}
	env := []string{
		"HOME=" + homeDir,
		"TMPDIR=/tmp",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	for _, key := range []string{"TERM", "COLORTERM", "LANG", "LC_ALL", "LC_CTYPE", "TZ"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func CommandPrefix(command string) string {
	fields := strings.Fields(strings.TrimSpace(command))
	for _, field := range fields {
		field = strings.Trim(field, "`'\"")
		if field == "" {
			continue
		}
		if strings.Contains(field, "=") && !strings.ContainsAny(field, "/\\") {
			continue
		}
		return filepath.Base(field)
	}
	return ""
}

func appendApprovalRule(rules []CommandApprovalRule, action, prefix string) []CommandApprovalRule {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return rules
	}
	for _, rule := range rules {
		if rule.Action == action && rule.Prefix == prefix {
			return rules
		}
	}
	return append(rules, CommandApprovalRule{Action: action, Prefix: prefix})
}

func (w *Workspace) commandAllowed(action, command string) bool {
	command = strings.TrimSpace(command)
	if !isSimpleShellCommand(command) {
		return false
	}
	executable := CommandPrefix(command)
	for _, rule := range append(append([]CommandApprovalRule(nil), w.PersistentAllowRules...), w.SessionAllowRules...) {
		prefix := strings.TrimSpace(rule.Prefix)
		if rule.Action != action || prefix == "" {
			continue
		}
		if executable == prefix {
			return true
		}
		if strings.HasPrefix(command, prefix) && (len(command) == len(prefix) || strings.ContainsRune(" \t\r\n", rune(command[len(prefix)]))) {
			return true
		}
	}
	return false
}

func isSimpleShellCommand(command string) bool {
	var quote rune
	escaped := false
	for _, char := range command {
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			}
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
		case ';', '|', '&', '<', '>', '\n', '\r':
			return false
		case '`':
			return false
		}
	}
	return quote == 0 && !escaped && !strings.Contains(command, "$(")
}

func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return r
}

func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 240 {
		return s[:240]
	}
	return s
}
