// Package fsutil holds the filesystem primitives shared across agy-open:
// crash-safe atomic file replacement and UTF-8-safe truncation.
//
// WriteFileAtomic is the consolidation of the temp-file + fsync + rename
// implementations that previously lived, near-identically, in internal/auth,
// internal/config, internal/scheduler, and internal/tools. The algorithm is
// the strongest variant found across the experiment branches (gml's auth
// writer): temp file in the destination directory, write, fsync, chmod,
// close, atomic rename (with retry/backoff on Windows, see
// replace_windows.go), then a best-effort directory sync so the rename
// itself survives power loss. A failed write never truncates the previous
// good copy.
package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// WriteFileAtomic replaces dst with data atomically: the content is written
// to a sibling temp file, fsynced, chmodded to perm, and renamed over dst.
// The parent directory is created with dirPerm when missing (the mode is
// ignored when the directory already exists). On Windows a chmod failure is
// tolerated because Go's Chmod there only toggles the read-only bit.
func WriteFileAtomic(dst string, data []byte, perm, dirPerm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".agy-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	replaced := false
	defer func() {
		if !replaced {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" {
		return fmt.Errorf("set temp file permissions: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := AtomicReplaceFile(tmpName, dst); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(dst), err)
	}
	replaced = true

	// Best-effort directory sync so the rename itself survives power loss
	// on POSIX systems; Windows does not support opening directories.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
