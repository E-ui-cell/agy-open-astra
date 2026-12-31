//go:build windows

package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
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
	terminal      *os.File
	pauseEvent    windows.Handle
	resumeEvent   windows.Handle
	closeEvent    windows.Handle
	pauseAck      chan struct{}
	resumeAck     chan struct{}
	closeAck      chan struct{}
	closeOnce     sync.Once
	ackOnce       sync.Once
	pending       []byte
	highSurrogate uint16
}

type winConsoleKeyEvent struct {
	KeyDown         uint32
	RepeatCount     uint16
	VirtualKeyCode  uint16
	VirtualScanCode uint16
	UnicodeChar     uint16
	ControlKeyState uint32
}

type winConsoleInputRecord struct {
	EventType uint16
	_         uint16
	Event     [16]byte
}

var (
	winInputKernel32              = syscall.NewLazyDLL("kernel32.dll")
	readConsoleInputW             = winInputKernel32.NewProc("ReadConsoleInputW")
	peekConsoleInputW             = winInputKernel32.NewProc("PeekConsoleInputW")
	getNumberOfConsoleInputEvents = winInputKernel32.NewProc("GetNumberOfConsoleInputEvents")
)

const (
	winKeyEvent = 0x0001
	winVKBack   = 0x08
	winVKTab    = 0x09
	winVKReturn = 0x0D
	winVKEscape = 0x1B
	winVKPrior  = 0x21
	winVKNext   = 0x22
	winVKEnd    = 0x23
	winVKHome   = 0x24
	winVKLeft   = 0x25
	winVKUp     = 0x26
	winVKRight  = 0x27
	winVKDown   = 0x28
	winVKInsert = 0x2D
	winVKDelete = 0x2E

	winRightAltPressed = 0x0001
	winLeftAltPressed  = 0x0002
	winRightCtrlPress  = 0x0004
	winLeftCtrlPress   = 0x0008
	winShiftPressed    = 0x0010
	winAltMask         = winRightAltPressed | winLeftAltPressed
	winCtrlMask        = winRightCtrlPress | winLeftCtrlPress
)

func newPausableTerminalInput(terminal *os.File) (*pausableTerminalInput, error) {
	if terminal == nil {
		return nil, errors.New("terminal input is nil")
	}
	create := func() (windows.Handle, error) {
		return windows.CreateEvent(nil, 1, 0, nil)
	}
	pause, err := create()
	if err != nil {
		return nil, err
	}
	resume, err := create()
	if err != nil {
		_ = windows.CloseHandle(pause)
		return nil, err
	}
	closed, err := create()
	if err != nil {
		_ = windows.CloseHandle(pause)
		_ = windows.CloseHandle(resume)
		return nil, err
	}
	return &pausableTerminalInput{
		terminal:    terminal,
		pauseEvent:  pause,
		resumeEvent: resume,
		closeEvent:  closed,
		pauseAck:    make(chan struct{}, 1),
		resumeAck:   make(chan struct{}, 1),
		closeAck:    make(chan struct{}),
	}, nil
}

func (r *pausableTerminalInput) Pause() error {
	if err := windows.SetEvent(r.pauseEvent); err != nil {
		return err
	}
	select {
	case <-r.pauseAck:
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("terminal input reader did not pause")
	}
}

func (r *pausableTerminalInput) Resume() error {
	if err := windows.SetEvent(r.resumeEvent); err != nil {
		return err
	}
	select {
	case <-r.resumeAck:
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("terminal input reader did not resume")
	}
}

func (r *pausableTerminalInput) Close() error {
	if r == nil {
		return nil
	}
	var first error
	r.closeOnce.Do(func() {
		if err := windows.SetEvent(r.closeEvent); err != nil {
			first = err
		}
		select {
		case <-r.closeAck:
		case <-time.After(time.Second):
		}
		for _, handle := range []windows.Handle{r.pauseEvent, r.resumeEvent, r.closeEvent} {
			if err := windows.CloseHandle(handle); err != nil && first == nil {
				first = err
			}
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

// pendingConsoleEvents reports how many input records are already queued.
// It powers burst-paste detection: a classic ConHost paste (Edit menu or
// right-click) arrives as a long run of queued KEY_EVENT_RECORDs.
func (r *pausableTerminalInput) pendingConsoleEvents() uint32 {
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

// queuedKeyDowns counts already-queued key-down records without consuming
// them. Burst detection must ignore key-up, focus, mouse, and resize records:
// counting every record made a quick Enter look like a paste because its own
// key-up event was still queued.
func (r *pausableTerminalInput) queuedKeyDowns() int {
	var records [64]winConsoleInputRecord
	var count uint32
	ok, _, _ := peekConsoleInputW.Call(
		r.terminal.Fd(),
		uintptr(unsafe.Pointer(&records[0])),
		uintptr(len(records)),
		uintptr(unsafe.Pointer(&count)),
	)
	if ok == 0 {
		return 0
	}
	keyDowns := 0
	for i := 0; i < int(count); i++ {
		if records[i].EventType != winKeyEvent {
			continue
		}
		key := *(*winConsoleKeyEvent)(unsafe.Pointer(&records[i].Event[0]))
		if key.KeyDown != 0 {
			keyDowns++
		}
	}
	return keyDowns
}

// decodeSingleKey converts one KEY_EVENT_RECORD. pasteRune/pasteChar report
// whether the decoded value is plain text that may participate in a paste
// burst (printable characters, newlines, tabs).
func (r *pausableTerminalInput) decodeSingleKey(key winConsoleKeyEvent) (seq []byte, pasteRune rune, isPasteChar bool) {
	if key.KeyDown == 0 {
		return nil, 0, false
	}
	altDown := key.ControlKeyState&winAltMask != 0
	ctrlDown := key.ControlKeyState&winCtrlMask != 0
	shiftDown := key.ControlKeyState&winShiftPressed != 0

	switch key.VirtualKeyCode {
	case winVKEscape:
		return []byte{0x1b}, 0, false
	case winVKBack:
		if altDown {
			return []byte{0x1b, 0x7f}, 0, false
		}
		return []byte{0x7f}, 0, false
	case winVKReturn:
		if shiftDown {
			return []byte("\x1b[13;2u"), '\n', true
		}
		if ctrlDown {
			return []byte("\x1b[13;5u"), '\n', true
		}
		return []byte{'\r'}, '\n', true
	case winVKTab:
		if shiftDown {
			return []byte("\x1b[9;2u"), '\t', true
		}
		return []byte{'\t'}, '\t', true
	case winVKUp:
		return winModifiedCursorSequence('A', key.ControlKeyState), 0, false
	case winVKDown:
		return winModifiedCursorSequence('B', key.ControlKeyState), 0, false
	case winVKRight:
		return winModifiedCursorSequence('C', key.ControlKeyState), 0, false
	case winVKLeft:
		return winModifiedCursorSequence('D', key.ControlKeyState), 0, false
	case winVKHome:
		return winModifiedCursorSequence('H', key.ControlKeyState), 0, false
	case winVKEnd:
		return winModifiedCursorSequence('F', key.ControlKeyState), 0, false
	case winVKPrior:
		return []byte("\x1b[5~"), 0, false
	case winVKNext:
		return []byte("\x1b[6~"), 0, false
	case winVKInsert:
		return []byte("\x1b[2~"), 0, false
	case winVKDelete:
		return []byte("\x1b[3~"), 0, false
	}

	// Handle Alt+<letter> (Alt+P, Alt+O, Alt+B, Alt+F, Alt+D, Alt+Z, Alt+Y,
	// ...). Ignore AltGr (Ctrl+Alt pressed together), which on international
	// layouts produces real Unicode characters that must be delivered as-is.
	if altDown && !ctrlDown && key.VirtualKeyCode >= 'A' && key.VirtualKeyCode <= 'Z' {
		ch := byte(key.VirtualKeyCode)
		if !shiftDown {
			ch += 'a' - 'A'
		}
		return []byte{0x1b, ch}, 0, false
	}

	ch := key.UnicodeChar
	if ch == 0 {
		return nil, 0, false
	}
	if ch >= 0xD800 && ch <= 0xDBFF {
		r.highSurrogate = ch
		return nil, 0, false
	}
	var value rune
	if ch >= 0xDC00 && ch <= 0xDFFF && r.highSurrogate >= 0xD800 && r.highSurrogate <= 0xDBFF {
		value = 0x10000 + (rune(r.highSurrogate)-0xD800)*0x400 + (rune(ch) - 0xDC00)
		r.highSurrogate = 0
	} else {
		r.highSurrogate = 0
		value = rune(ch)
	}
	encoded := utf8.AppendRune(nil, value)
	if !ctrlDown && !altDown && (value == '\n' || value == '\t' || value >= 0x20) {
		return encoded, value, true
	}
	return encoded, 0, false
}

// readConsoleKey reads native KEY_EVENT_RECORDs instead of relying on the
// console's ReadFile translation. This preserves Escape and Backspace as
// individual keys and converts navigation keys into sequences understood by
// AGY's platform-independent key decoder.
//
// When several printable events are already queued (classic ConHost paste),
// the whole burst is drained and returned wrapped in bracketed-paste markers
// so embedded newlines are inserted as text instead of submitting the
// prompt line by line.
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
	seq, firstRune, canPaste := r.decodeSingleKey(key)
	if len(seq) == 0 {
		return nil, false, nil
	}

	repeat := int(key.RepeatCount)
	if repeat < 1 {
		repeat = 1
	}
	if repeat > 128 {
		repeat = 128
	}

	// If more console input events are already queued and the first event is
	// a printable/newline/tab character, collect the whole burst as a paste.
	// Only queued key-down records count: key-up, focus, and resize records are
	// not paste characters.
	if canPaste && repeat == 1 && r.queuedKeyDowns() >= 2 {
		var buf []rune
		hasNewline := firstRune == '\n'
		buf = append(buf, firstRune)
		// rawFallback keeps every byte seen so a short burst (fast typing)
		// returns all characters, not just the first one.
		rawFallback := append([]byte(nil), seq...)
		var trailing []byte
		const maxBurstRunes = maxBracketedPasteBytes / 4

	outer:
		for r.pendingConsoleEvents() > 0 && len(buf) < maxBurstRunes {
			var next winConsoleInputRecord
			var n uint32
			ok, _, err := readConsoleInputW.Call(
				r.terminal.Fd(),
				uintptr(unsafe.Pointer(&next)),
				1,
				uintptr(unsafe.Pointer(&n)),
			)
			if ok == 0 {
				return nil, false, err
			}
			if n == 0 {
				break
			}
			if next.EventType != winKeyEvent {
				continue
			}
			nk := *(*winConsoleKeyEvent)(unsafe.Pointer(&next.Event[0]))
			if nk.KeyDown == 0 {
				continue
			}
			ns, nr, okPaste := r.decodeSingleKey(nk)
			if len(ns) == 0 {
				continue
			}
			rep := int(nk.RepeatCount)
			if rep < 1 {
				rep = 1
			}
			if rep > 128 {
				rep = 128
			}
			for i := 0; i < rep; i++ {
				if !okPaste {
					// A non-paste key ends the burst. It must be delivered
					// after any paste frame instead of being swallowed.
					trailing = append(trailing, ns...)
					break outer
				}
				if nr == '\n' {
					hasNewline = true
				}
				buf = append(buf, nr)
				rawFallback = append(rawFallback, ns...)
			}
		}

		// Only frame as a paste when the burst is actually paste-like: a
		// newline is present or the burst is long. Short bursts (fast typing)
		// pass through as raw key events with every character preserved.
		return frameBurstPaste(buf, hasNewline, rawFallback, trailing), true, nil
	}

	if repeat > 1 {
		original := seq
		for i := 1; i < repeat; i++ {
			seq = append(seq, original...)
		}
	}
	return seq, true, nil
}

// winModifiedCursorSequence keeps the existing xterm modifier mapping for
// Ctrl/Alt/Shift navigation when reading native Windows key events.
func winModifiedCursorSequence(final byte, state uint32) []byte {
	modifier := 1
	if state&0x0010 != 0 {
		modifier++
	} // SHIFT_PRESSED
	if state&0x0003 != 0 {
		modifier += 2
	} // either ALT key
	if state&0x000C != 0 {
		modifier += 4
	} // either CTRL key
	if modifier == 1 {
		return []byte{0x1b, '[', final}
	}
	return []byte(fmt.Sprintf("\x1b[1;%d%c", modifier, final))
}
