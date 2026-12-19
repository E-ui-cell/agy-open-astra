//go:build windows

package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// pausableTerminalInput waits on the Windows console input handle and
// explicit events. Pausing stops reads before an editor or shell inherits
// the console, so AGY cannot steal the child's keystrokes.
type pausableTerminalInput struct {
	terminal *os.File
	pauseEvent windows.Handle
	resumeEvent windows.Handle
	closeEvent windows.Handle
	pauseAck chan struct{}
	resumeAck chan struct{}
	closeAck chan struct{}
	closeOnce sync.Once
	ackOnce sync.Once
	pending []byte
	highSurrogate uint16
}

type winConsoleKeyEvent struct {
	KeyDown uint32
	RepeatCount uint16
	VirtualKeyCode uint16
	VirtualScanCode uint16
	UnicodeChar uint16
	ControlKeyState uint32
}

type winConsoleInputRecord struct {
	EventType uint16
	_ uint16
	Event [16]byte
}

var (
	winInputKernel32 = syscall.NewLazyDLL("kernel32.dll")
	readConsoleInputW = winInputKernel32.NewProc("ReadConsoleInputW")
	peekConsoleInputW = winInputKernel32.NewProc("PeekConsoleInputW")
	getNumberOfConsoleInputEvents = winInputKernel32.NewProc("GetNumberOfConsoleInputEvents")
)

const (
	winKeyEvent = 0x0001
	winVKBack = 0x08
	winVKTab = 0x09
	winVKReturn = 0x0D
	winVKEscape = 0x1B
	winVKPrior = 0x21
	winVKNext = 0x22
	winVKEnd = 0x23
	winVKHome = 0x24
	winVKLeft = 0x25
	winVKUp = 0x26
	winVKRight = 0x27
	winVKDown = 0x28
	winVKInsert = 0x2D
	winVKDelete = 0x2E
)

func newPausableTerminalInput(terminal *os.File) (*pausableTerminalInput, error) {
	if terminal == nil {
		return nil, errors.New("terminal input is nil")
	}
	create := func() (windows.Handle, error) {
		return windows.CreateEvent(nil, 1, 0, nil)
	}
	pause, err := create()
	if err != nil { return nil, err }
	resume, err := create()
	if err != nil { _ = windows.CloseHandle(pause); return nil, err }
	closed, err := create()
	if err != nil {
		_ = windows.CloseHandle(pause)
		_ = windows.CloseHandle(resume)
		return nil, err
	}
	return &pausableTerminalInput{
		terminal: terminal,
		pauseEvent: pause,
		resumeEvent: resume,
		closeEvent: closed,
		pauseAck: make(chan struct{}, 1),
		resumeAck: make(chan struct{}, 1),
		closeAck: make(chan struct{}),
	}, nil
}

func (r *pausableTerminalInput) Pause() error {
	if err := windows.SetEvent(r.pauseEvent); err != nil { return err }
	select {
	case <-r.pauseAck: return nil
	case <-time.After(3 * time.Second): return errors.New("terminal input reader did not pause")
	}
}

func (r *pausableTerminalInput) Resume() error {
	if err := windows.SetEvent(r.resumeEvent); err != nil { return err }
	select {
	case <-r.resumeAck: return nil
	case <-time.After(3 * time.Second): return errors.New("terminal input reader did not resume")
	}
}

func (r *pausableTerminalInput) Close() error {
	if r == nil { return nil }
	var first error
	r.closeOnce.Do(func() {
		if err := windows.SetEvent(r.closeEvent); err != nil { first = err }
		select {
		case <-r.closeAck:
		case <-time.After(time.Second):
		}
		for _, handle := range []windows.Handle{r.pauseEvent, r.resumeEvent, r.closeEvent} {
			if err := windows.CloseHandle(handle); err != nil && first == nil { first = err }
		}
	})
	return first
}

func (r *pausableTerminalInput) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if len(r.pending) > 0 {
			n := copy(p, r.pending)
			r.pending = r.pending[n:]
			return n, nil
		}
		handles := []windows.Handle{windows.Handle(r.terminal.Fd()), r.pauseEvent, r.closeEvent}
		event, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if err != nil {
			return 0, err
		}
		switch event {
		case windows.WAIT_OBJECT_0:
			data, ok, err := r.readConsoleKey()
			if err != nil {
				return 0, err
			}
			if !ok {
				continue
			}
			r.pending = data
		case windows.WAIT_OBJECT_0 + 1:
			if err := windows.ResetEvent(r.pauseEvent); err != nil {
				return 0, err
			}
			r.pauseAck <- struct{}{}
			resumeEvent, err := windows.WaitForMultipleObjects([]windows.Handle{r.resumeEvent, r.closeEvent}, false, windows.INFINITE)
			if err != nil {
				return 0, err
			}
			if resumeEvent == windows.WAIT_OBJECT_0+1 {
				r.ackOnce.Do(func() { close(r.closeAck) })
				return 0, io.EOF
			}
			if err := windows.ResetEvent(r.resumeEvent); err != nil {
				return 0, err
			}
			r.resumeAck <- struct{}{}
		case windows.WAIT_OBJECT_0 + 2:
			r.ackOnce.Do(func() { close(r.closeAck) })
			return 0, io.EOF
		default:
			return 0, errors.New("unexpected Windows console wait result")
		}
	}
}

// readConsoleKey reads native KEY_EVENT_RECORDs instead of relying on the
// console's ReadFile translation. This preserves Escape and Backspace as
// individual keys and converts navigation keys into sequences understood by
// AGY's platform-independent key decoder.
const (
	winRightAltPressed = 0x0001
	winLeftAltPressed = 0x0002
	winRightCtrlPressed = 0x0004
	winLeftCtrlPressed = 0x0008
	winShiftPressed = 0x0010
	winAltMask = winRightAltPressed | winLeftAltPressed
	winCtrlMask = winRightCtrlPressed | winLeftCtrlPressed
	maxWindowsConsolePasteEvents = 1 << 18
)

func (r *pausableTerminalInput) pendingConsoleEventCount() uint32 {
	var count uint32
	ok, _, _ := getNumberOfConsoleInputEvents.Call(
		r.terminal.Fd(),
		uintptr(unsafe.Pointer(&count)),
	)
	if ok == 0 {
		return 0
	}
	return count
}

// consoleTextFromKey decodes only unmodified text records. A false result
// means this record is a control/navigation key, so it cannot be part of a
// verified ConHost clipboard-paste burst.
func consoleTextFromKey(key winConsoleKeyEvent, highSurrogate *uint16) (rune, bool, bool) {
	if key.KeyDown == 0 {
		return 0, true, true // key-up records do not contribute text
	}
	if key.ControlKeyState&(winAltMask|winCtrlMask) != 0 {
		return 0, false, false
	}
	switch key.VirtualKeyCode {
	case winVKReturn:
		return '\n', true, true
	case winVKTab:
		return '\t', true, true
	}
	ch := key.UnicodeChar
	if ch == 0 {
		return 0, false, false
	}
	if ch >= 0xD800 && ch <= 0xDBFF {
		*highSurrogate = ch
		return 0, true, true
	}
	if ch >= 0xDC00 && ch <= 0xDFFF && *highSurrogate >= 0xD800 && *highSurrogate <= 0xDBFF {
		value := rune(0x10000 + (rune(*highSurrogate)-0xD800)*0x400 + (rune(ch)-0xDC00))
		*highSurrogate = 0
		return value, true, true
	}
	*highSurrogate = 0
	return rune(ch), true, true
}

func (r *pausableTerminalInput) tryReadConsolePaste(first winConsoleKeyEvent) ([]byte, bool) {
	pending := r.pendingConsoleEventCount()
	if pending == 0 || pending > maxWindowsConsolePasteEvents {
		return nil, false
	}
	records := make([]winConsoleInputRecord, int(pending))
	var peeked uint32
	ok, _, _ := peekConsoleInputW.Call(
		r.terminal.Fd(),
		uintptr(unsafe.Pointer(&records[0])),
		uintptr(pending),
		uintptr(unsafe.Pointer(&peeked)),
	)
	if ok == 0 || peeked != pending {
		return nil, false
	}

	var pasted strings.Builder
	var high uint16
	firstRune, textOnly, _ := consoleTextFromKey(first, &high)
	if !textOnly {
		return nil, false
	}
	firstRepeat := int(first.RepeatCount)
	if firstRepeat < 1 {
		firstRepeat = 1
	}
	if firstRepeat > 128 {
		firstRepeat = 128
	}
	for i := 0; i < firstRepeat; i++ {
		if firstRune != 0 {
			pasted.WriteRune(firstRune)
		}
	}

	for i := range records {
		if records[i].EventType != winKeyEvent {
			return nil, false
		}
		key := *(*winConsoleKeyEvent)(unsafe.Pointer(&records[i].Event[0]))
		value, isText, _ := consoleTextFromKey(key, &high)
		if !isText {
			return nil, false
		}
		if key.KeyDown == 0 || value == 0 {
			continue
		}
		repeat := int(key.RepeatCount)
		if repeat < 1 {
			repeat = 1
		}
		if repeat > 128 {
			repeat = 128
		}
		for j := 0; j < repeat; j++ {
			pasted.WriteRune(value)
		}
	}
	if high != 0 {
		return nil, false
	}
	clipboard, err := readClipboard()
	if err != nil || normalizePastedText(pasted.String()) != normalizePastedText(clipboard) {
		return nil, false
	}

	// The peeked records were verified against CF_UNICODETEXT. Consume exactly
	// that snapshot; input arriving after the peek remains queued for the next
	// read. A short drain is treated as failure rather than emitting duplicate
	// clipboard contents.
	var consumed uint32
	for consumed < pending {
		remaining := pending - consumed
		chunk := remaining
		if chunk > 128 {
			chunk = 128
		}
		var batch [128]winConsoleInputRecord
		var got uint32
		readOK, _, _ := readConsoleInputW.Call(
			r.terminal.Fd(),
			uintptr(unsafe.Pointer(&batch[0])),
			uintptr(chunk),
			uintptr(unsafe.Pointer(&got)),
		)
		if readOK == 0 || got == 0 {
			return nil, false
		}
		consumed += got
	}
	text := normalizePastedText(clipboard)
	framed := make([]byte, 0, len(text)+12)
	framed = append(framed, "\x1b[200~"...)
	framed = append(framed, text...)
	framed = append(framed, "\x1b[201~"...)
	r.highSurrogate = 0
	return framed, true
}

func (r *pausableTerminalInput) decodeConsoleKey(key winConsoleKeyEvent) []byte {
	if key.KeyDown == 0 {
		return nil
	}
	altDown := key.ControlKeyState&winAltMask != 0
	ctrlDown := key.ControlKeyState&winCtrlMask != 0
	shiftDown := key.ControlKeyState&winShiftPressed != 0
	switch key.VirtualKeyCode {
	case winVKEscape:
		return []byte{0x1b}
	case winVKBack:
		if altDown && !ctrlDown {
			return []byte{0x1b, 0x7f}
		}
		return []byte{0x7f}
	case winVKReturn:
		if shiftDown {
			return []byte("\x1b[13;2u")
		}
		if ctrlDown {
			return []byte("\x1b[13;5u")
		}
		return []byte{'\r'}
	case winVKTab:
		if shiftDown {
			return []byte("\x1b[9;2u")
		}
		return []byte{'\t'}
	case winVKUp:
		return winModifiedCursorSequence('A', key.ControlKeyState)
	case winVKDown:
		return winModifiedCursorSequence('B', key.ControlKeyState)
	case winVKRight:
		return winModifiedCursorSequence('C', key.ControlKeyState)
	case winVKLeft:
		return winModifiedCursorSequence('D', key.ControlKeyState)
	case winVKHome:
		return winModifiedCursorSequence('H', key.ControlKeyState)
	case winVKEnd:
		return winModifiedCursorSequence('F', key.ControlKeyState)
	case winVKPrior:
		return []byte("\x1b[5~")
	case winVKNext:
		return []byte("\x1b[6~")
	case winVKInsert:
		return []byte("\x1b[2~")
	case winVKDelete:
		return []byte("\x1b[3~")
	}

	// Ctrl+Alt is commonly AltGr; preserve the layout-produced Unicode value.
	if altDown && !ctrlDown && key.VirtualKeyCode >= 'A' && key.VirtualKeyCode <= 'Z' {
		letter := byte(key.VirtualKeyCode)
		if !shiftDown {
			letter += 'a' - 'A'
		}
		return []byte{0x1b, letter}
	}
	ch := key.UnicodeChar
	if ch == 0 {
		return nil
	}
	if ch >= 0xD800 && ch <= 0xDBFF {
		r.highSurrogate = ch
		return nil
	}
	var value rune
	if ch >= 0xDC00 && ch <= 0xDFFF && r.highSurrogate >= 0xD800 && r.highSurrogate <= 0xDBFF {
		value = 0x10000 + (rune(r.highSurrogate)-0xD800)*0x400 + (rune(ch)-0xDC00)
		r.highSurrogate = 0
	} else {
		r.highSurrogate = 0
		value = rune(ch)
	}
	return utf8.AppendRune(nil, value)
}

// readConsoleKey translates the native key record into the same key stream
// used by Unix terminals. ConHost's Edit -> Paste is recognized only if the
// queued records exactly reproduce the Unicode clipboard, preventing normal
// bursts of menu navigation keys from being swallowed as a paste.
func (r *pausableTerminalInput) readConsoleKey() ([]byte, bool, error) {
	var record winConsoleInputRecord
	var count uint32
	ok, _, callErr := readConsoleInputW.Call(
		r.terminal.Fd(),
		uintptr(unsafe.Pointer(&record)),
		1,
		uintptr(unsafe.Pointer(&count)),
	)
	if ok == 0 {
		return nil, false, callErr
	}
	if count == 0 || record.EventType != winKeyEvent {
		return nil, false, nil
	}
	key := *(*winConsoleKeyEvent)(unsafe.Pointer(&record.Event[0]))
	if key.KeyDown == 0 {
		return nil, false, nil
	}
	if paste, ok := r.tryReadConsolePaste(key); ok {
		return paste, true, nil
	}

	sequence := r.decodeConsoleKey(key)
	if len(sequence) == 0 {
		return nil, false, nil
	}
	repeat := int(key.RepeatCount)
	if repeat < 1 {
		repeat = 1
	}
	if repeat > 128 {
		repeat = 128
	}
	if repeat > 1 {
		original := append([]byte(nil), sequence...)
		for i := 1; i < repeat; i++ {
			sequence = append(sequence, original...)
		}
	}
	return sequence, true, nil
}


// winModifiedCursorSequence keeps the existing xterm modifier mapping for
// Ctrl/Alt/Shift navigation when reading native Windows key events.
func winModifiedCursorSequence(final byte, state uint32) []byte {
	modifier := 1
	if state&0x0010 != 0 { modifier++ } // SHIFT_PRESSED
	if state&0x0003 != 0 { modifier += 2 } // either ALT key
	if state&0x000C != 0 { modifier += 4 } // either CTRL key
	if modifier == 1 {
		return []byte{0x1b, '[', final}
	}
	return []byte(fmt.Sprintf("\x1b[1;%d%c", modifier, final))
}
