//go:build !windows

package fsutil

import (
	"os"
)

// AtomicReplaceFile renames src over dst. POSIX rename(2) replaces the
// destination atomically within the same filesystem (the temp file is a
// sibling of dst, so this always holds).
func AtomicReplaceFile(src, dst string) error {
	return os.Rename(src, dst)
}
