//go:build windows

package tui

import (
	"errors"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	winCFUnicodeText = 13
	winGMEMMoveable = 0x0002
	maxClipboardBytes = 4 << 20
)

var (
	winClipboardUser32 = syscall.NewLazyDLL("user32.dll")
	winClipboardKernel32 = syscall.NewLazyDLL("kernel32.dll")
	winOpenClipboard = winClipboardUser32.NewProc("OpenClipboard")
	winCloseClipboard = winClipboardUser32.NewProc("CloseClipboard")
	winEmptyClipboard = winClipboardUser32.NewProc("EmptyClipboard")
	winGetClipboardData = winClipboardUser32.NewProc("GetClipboardData")
	winSetClipboardData = winClipboardUser32.NewProc("SetClipboardData")
	winIsClipboardFormatAvailable = winClipboardUser32.NewProc("IsClipboardFormatAvailable")
	winGlobalAlloc = winClipboardKernel32.NewProc("GlobalAlloc")
	winGlobalFree = winClipboardKernel32.NewProc("GlobalFree")
	winGlobalLock = winClipboardKernel32.NewProc("GlobalLock")
	winGlobalUnlock = winClipboardKernel32.NewProc("GlobalUnlock")
	winGlobalSize = winClipboardKernel32.NewProc("GlobalSize")
)

func openWindowsClipboard() error {
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		ok, _, callErr := winOpenClipboard.Call(0)
		if ok != 0 {
			return nil
		}
		lastErr = callErr
		time.Sleep(10 * time.Millisecond)
	}
	if lastErr == nil || lastErr == syscall.Errno(0) {
		lastErr = errors.New("Windows clipboard is busy")
	}
	return lastErr
}

func readClipboard() (string, error) {
	if err := openWindowsClipboard(); err != nil {
		return "", err
	}
	defer winCloseClipboard.Call()

	available, _, _ := winIsClipboardFormatAvailable.Call(winCFUnicodeText)
	if available == 0 {
		return "", errors.New("clipboard does not contain Unicode text")
	}
	handle, _, callErr := winGetClipboardData.Call(winCFUnicodeText)
	if handle == 0 {
		return "", callErr
	}
	size, _, _ := winGlobalSize.Call(handle)
	if size == 0 {
		return "", nil
	}
	if size > uintptr(maxClipboardBytes+2) || size < 2 {
		return "", errors.New("clipboard text exceeds the 4 MiB safety limit")
	}
	ptr, _, lockErr := winGlobalLock.Call(handle)
	if ptr == 0 {
		return "", lockErr
	}
	defer winGlobalUnlock.Call(handle)

	units := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), int(size/2))
	end := len(units)
	for i, unit := range units {
		if unit == 0 {
			end = i
			break
		}
	}
	return string(utf16.Decode(units[:end])), nil
}

func writeClipboard(text string) error {
	encoded := utf16.Encode([]rune(text))
	if len(encoded)*2 > maxClipboardBytes {
		return errors.New("clipboard text exceeds the 4 MiB safety limit")
	}
	encoded = append(encoded, 0)

	handle, _, allocErr := winGlobalAlloc.Call(winGMEMMoveable, uintptr(len(encoded)*2))
	if handle == 0 {
		return allocErr
	}
	owned := true
	defer func() {
		if owned {
			winGlobalFree.Call(handle)
		}
	}()
	ptr, _, lockErr := winGlobalLock.Call(handle)
	if ptr == 0 {
		return lockErr
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(encoded))
	copy(dst, encoded)
	winGlobalUnlock.Call(handle)

	if err := openWindowsClipboard(); err != nil {
		return err
	}
	defer winCloseClipboard.Call()
	if ok, _, callErr := winEmptyClipboard.Call(); ok == 0 {
		return callErr
	}
	if ok, _, callErr := winSetClipboardData.Call(winCFUnicodeText, handle); ok == 0 {
		return callErr
	}
	owned = false // The system owns the HGLOBAL after SetClipboardData succeeds.
	return nil
}
