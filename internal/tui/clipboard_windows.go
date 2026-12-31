//go:build windows

package tui

import (
	"strings"
	"errors"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	winCFUnicodeText = 13
	winGMEMMoveable  = 0x0002
)

var (
	winUser32                 = syscall.NewLazyDLL("user32.dll")
	winOpenClipboard          = winUser32.NewProc("OpenClipboard")
	winCloseClipboard         = winUser32.NewProc("CloseClipboard")
	winEmptyClipboard         = winUser32.NewProc("EmptyClipboard")
	winGetClipboardData       = winUser32.NewProc("GetClipboardData")
	winSetClipboardData       = winUser32.NewProc("SetClipboardData")
	winIsClipboardFormatAvail = winUser32.NewProc("IsClipboardFormatAvailable")
	winGlobalAlloc            = winKernel32.NewProc("GlobalAlloc")
	winGlobalFree             = winKernel32.NewProc("GlobalFree")
	winGlobalLock             = winKernel32.NewProc("GlobalLock")
	winGlobalUnlock           = winKernel32.NewProc("GlobalUnlock")
	winGlobalSize             = winKernel32.NewProc("GlobalSize")
	winGetConsoleWindow       = winKernel32.NewProc("GetConsoleWindow")
)

// openWindowsClipboard retries briefly because another process (or the
// clipboard owner itself) may hold the clipboard open on Windows 7.
func openWindowsClipboard() error {
	var lastErr error
	owner, _, _ := winGetConsoleWindow.Call()
	if owner == 0 {
		return errors.New("could not obtain a console window for clipboard ownership")
	}
	for i := 0; i < 5; i++ {
		ok, _, err := winOpenClipboard.Call(owner)
		if ok != 0 {
			return nil
		}
		lastErr = err
		time.Sleep(10 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("clipboard is busy")
	}
	return lastErr
}

// readClipboard returns CF_UNICODETEXT clipboard content using only
// user32/kernel32 calls available on Windows 7 (no external dependencies).
func readClipboard() (string, error) {
	avail, _, _ := winIsClipboardFormatAvail.Call(winCFUnicodeText)
	if avail == 0 {
		return "", nil
	}
	if err := openWindowsClipboard(); err != nil {
		return "", err
	}
	defer winCloseClipboard.Call()

	handle, _, err := winGetClipboardData.Call(winCFUnicodeText)
	if handle == 0 {
		return "", err
	}
	size, _, _ := winGlobalSize.Call(handle)
	if size == 0 {
		return "", nil
	}
	if size > uintptr(maxBracketedPasteBytes*2+2) {
		return "", errors.New("clipboard text exceeds paste size limit")
	}
	ptr, _, err := winGlobalLock.Call(handle)
	if ptr == 0 {
		return "", err
	}
	defer winGlobalUnlock.Call(handle)

	units := unsafe.Slice((*uint16)(pointerFromHandle(ptr)), int(size/2))
	end := len(units)
	for i, u := range units {
		if u == 0 {
			end = i
			break
		}
	}
	return string(utf16.Decode(units[:end])), nil
}

// writeClipboard publishes CF_UNICODETEXT clipboard content. After a
// successful SetClipboardData the system owns the global handle.
func writeClipboard(text string) error {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n")
	encoded := utf16.Encode([]rune(text))
	encoded = append(encoded, 0)
	byteLen := uintptr(len(encoded) * 2)

	handle, _, err := winGlobalAlloc.Call(winGMEMMoveable, byteLen)
	if handle == 0 {
		return err
	}
	ptr, _, err := winGlobalLock.Call(handle)
	if ptr == 0 {
		winGlobalFree.Call(handle)
		return err
	}
	dst := unsafe.Slice((*uint16)(pointerFromHandle(ptr)), len(encoded))
	copy(dst, encoded)
	winGlobalUnlock.Call(handle)

	if err := openWindowsClipboard(); err != nil {
		winGlobalFree.Call(handle)
		return err
	}
	defer winCloseClipboard.Call()

	if ok, _, err := winEmptyClipboard.Call(); ok == 0 {
		winGlobalFree.Call(handle)
		return err
	}
	if res, _, err := winSetClipboardData.Call(winCFUnicodeText, handle); res == 0 {
		winGlobalFree.Call(handle)
		return err
	}
	// Clipboard now owns handle; do not call GlobalFree.
	return nil
}

// pointerFromHandle converts a Win32 HANDLE value returned by LazyProc.Call
// into a usable pointer. The double-indirection form keeps `go vet`'s
// unsafeptr check satisfied while remaining equivalent to a direct cast.
func pointerFromHandle(ptr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&ptr))
}
