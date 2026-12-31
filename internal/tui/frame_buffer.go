package tui

import "bytes"

const (
	frameOpenMarker  = "\x1b[?2026h"
	frameCloseMarker = "\x1b[?2026l"
	maxFrameBytes    = 4 << 20
)

// frameBuffer groups output between synchronized-update markers into one
// byte slice. Windows 7 classic conhost ignores DECSET 2026, so emitting the
// frame row by row produces a visible blank flash; buffering the frame and
// then executing it in one tight loop keeps the blank window as short as
// possible.
type frameBuffer struct {
	active bool
	buf    []byte
}

// feed consumes pending output and returns complete frames to flush. A frame
// is emitted as soon as its closing marker arrives; output outside markers is
// returned unchanged.
func (f *frameBuffer) feed(p []byte) [][]byte {
	var out [][]byte
	for len(p) > 0 {
		if !f.active {
			idx := bytes.Index(p, []byte(frameOpenMarker))
			if idx < 0 {
				out = append(out, p)
				return out
			}
			if idx > 0 {
				out = append(out, p[:idx])
			}
			f.active = true
			f.buf = append(f.buf[:0], frameOpenMarker...)
			p = p[idx+len(frameOpenMarker):]
			continue
		}
		idx := bytes.Index(p, []byte(frameCloseMarker))
		if idx < 0 {
			f.buf = append(f.buf, p...)
			if len(f.buf) > maxFrameBytes {
				// Never retain an unterminated frame indefinitely.
				out = append(out, f.buf)
				f.buf = nil
				f.active = false
			}
			return out
		}
		f.buf = append(f.buf, p[:idx+len(frameCloseMarker)]...)
		out = append(out, f.buf)
		f.buf = nil
		f.active = false
		p = p[idx+len(frameCloseMarker):]
	}
	return out
}
