//go:build !windows

package fsutil

import (
	"os"
)

func AtomicReplaceFile(src, dst string) error {
	return os.Rename(src, dst)
}
