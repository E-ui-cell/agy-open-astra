package tools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/AmrUser-48/agy-open/internal/fsutil"
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

func fileSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// detectLineEnding returns "\r\n" when the file predominantly uses CRLF.
func detectLineEnding(data []byte) string {
	crlf := bytes.Count(data, []byte("\r\n"))
	lf := bytes.Count(data, []byte("\n")) - crlf
	if crlf > 0 && crlf >= lf {
		return "\r\n"
	}
	return "\n"
}

func normalizeTextForMatch(s string, targetEOL string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if targetEOL == "\r\n" {
		return strings.ReplaceAll(s, "\n", "\r\n")
	}
	return s
}

// writeFileAtomically writes to a sibling temp file, fsyncs, preserves mode,
// and renames over the target via internal/fsutil (which also adds a
// directory sync and Windows replace-retry). Works on Linux and Windows 7+
// NTFS, so a failed or partial write never destroys the previous content.
// The target directory must already exist (workspace file); dirPerm is then
// irrelevant because MkdirAll is a no-op.
func writeFileAtomically(target string, data []byte, perm os.FileMode) error {
	// fsutil wraps each step ("create temp file", "sync temp file",
	// "replace <name>", …), preserving the per-step context the previous
	// inline implementation reported.
	return fsutil.WriteFileAtomic(target, data, perm, 0755)
}

// EditFileChecked performs the exact-string edit with an optional
// expectedSHA256 content precondition, UTF-8 BOM and CRLF/LF preservation,
// and atomic replacement. It returns a structured summary including the
// before/after hashes so the model can chain edits safely.
func (w *Workspace) EditFileChecked(path, oldText, newText, expectedSHA256 string, replaceAll bool) Result {
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	info, err := os.Stat(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return Result{Output: "refusing to edit binary file (NUL byte detected)", OK: false}
	}
	actualHash := fileSHA256(raw)
	if expected := strings.ToLower(strings.TrimSpace(expectedSHA256)); expected != "" && actualHash != expected {
		return Result{
			Output: fmt.Sprintf("STALE_FILE: %s changed (expected sha256 %s, actual %s); re-read before editing", rel(w.workspaceRoot(), p), expected, actualHash),
			OK:     false,
		}
	}

	hasBOM := bytes.HasPrefix(raw, utf8BOM)
	body := raw
	if hasBOM {
		body = raw[len(utf8BOM):]
	}
	eol := detectLineEnding(body)
	text := string(body)
	searchOld := normalizeTextForMatch(oldText, eol)
	searchNew := normalizeTextForMatch(newText, eol)
	if searchOld == "" {
		// strings.ReplaceAll(text, "", new) inserts new between every byte.
		return Result{Output: "old text must not be empty", OK: false}
	}

	count := strings.Count(text, searchOld)
	if count == 0 {
		return Result{Output: "old text was not found", OK: false}
	}
	if !replaceAll && count != 1 {
		return Result{Output: fmt.Sprintf("old text matched %d times; use replace_all=true to replace all", count), OK: false}
	}
	if replaceAll {
		text = strings.ReplaceAll(text, searchOld, searchNew)
	} else {
		text = strings.Replace(text, searchOld, searchNew, 1)
	}

	var out bytes.Buffer
	if hasBOM {
		out.Write(utf8BOM)
	}
	out.WriteString(text)
	if err := writeFileAtomically(p, out.Bytes(), info.Mode().Perm()); err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	replaced := 1
	if replaceAll {
		replaced = count
	}
	newHash := fileSHA256(out.Bytes())
	suffix := ""
	if replaced != 1 {
		suffix = "s"
	}
	return Result{
		Output: fmt.Sprintf("edited %s (%d replacement%s, sha256 %s -> %s)", rel(w.workspaceRoot(), p), replaced, suffix, actualHash[:12], newHash[:12]),
		OK:     true,
	}
}
