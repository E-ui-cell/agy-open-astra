//go:build windows

package fsutil

import (
	"time"

	"golang.org/x/sys/windows"
)

// AtomicReplaceFile renames src over dst with MoveFileEx(REPLACE_EXISTING |
// WRITE_THROUGH). Transient ACCESS_DENIED / SHARING_VIOLATION errors —
// antivirus scanners and indexers briefly holding the destination open are
// common on Windows — are retried with linear backoff instead of failing
// the write outright. (From heli's fsutil.)
func AtomicReplaceFile(src, dst string) error {
	fromPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	toPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}

	var lastErr error
	for attempt := 0; attempt < 12; attempt++ {
		err = windows.MoveFileEx(fromPtr, toPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
		if err == nil {
			return nil
		}
		if errno, ok := err.(windows.Errno); ok {
			if errno == windows.ERROR_ACCESS_DENIED || errno == windows.ERROR_SHARING_VIOLATION {
				lastErr = err
				time.Sleep(time.Duration(15*(attempt+1)) * time.Millisecond)
				continue
			}
		}
		return err
	}
	return lastErr
}
