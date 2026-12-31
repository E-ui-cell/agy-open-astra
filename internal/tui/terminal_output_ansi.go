package tui

import "strings"

// Classic-console ANSI translation helpers that are pure Go and therefore
// testable on every platform. The Windows renderer delegates to these so its
// SGR and CSI decisions can be regression-tested without a Windows console.

// sgrState tracks the independent SGR components instead of swapping attribute
// nibbles in place. Swapping made SGR 27 turn reverse video on when it was
// already off, and let later colors cancel each other.
type sgrState struct {
	fg        uint16
	bg        uint16
	bold      bool
	reversed  bool
	defaultFg uint16
	defaultBg uint16
}

func newSGRState(defaultAttr uint16) sgrState {
	return sgrState{
		fg:        defaultAttr & 0x0f,
		bg:        (defaultAttr >> 4) & 0x0f,
		defaultFg: defaultAttr & 0x0f,
		defaultBg: (defaultAttr >> 4) & 0x0f,
	}
}

// apply updates the state for one SGR sequence and returns the Win32
// attribute that represents it.
func (s *sgrState) apply(parts []int) uint16 {
	if len(parts) == 0 {
		parts = []int{0}
	}
	for i := 0; i < len(parts); i++ {
		n := parts[i]
		switch {
		case n == 0:
			s.fg, s.bg = s.defaultFg, s.defaultBg
			s.bold, s.reversed = false, false
		case n == 1:
			s.bold = true
		case n == 2, n == 22:
			s.bold = false
		case n == 4, n == 24:
			// Classic console has no underline attribute.
		case n == 7:
			s.reversed = true
		case n == 27:
			s.reversed = false
		case n >= 30 && n <= 37:
			s.fg = ansiColor(n - 30)
		case n >= 90 && n <= 97:
			s.fg = ansiColor(n - 90 + 8)
		case n >= 40 && n <= 47:
			s.bg = ansiColor(n - 40)
		case n >= 100 && n <= 107:
			s.bg = ansiColor(n - 100 + 8)
		case n == 39:
			s.fg = s.defaultFg
		case n == 49:
			s.bg = s.defaultBg
		case (n == 38 || n == 48) && i+2 < len(parts) && parts[i+1] == 5:
			c := xtermColor(parts[i+2])
			i += 2
			if n == 38 {
				s.fg = c
			} else {
				s.bg = c
			}
		case (n == 38 || n == 48) && i+4 < len(parts) && parts[i+1] == 2:
			c := nearestConsoleColor(parts[i+2], parts[i+3], parts[i+4])
			i += 4
			if n == 38 {
				s.fg = c
			} else {
				s.bg = c
			}
		}
	}
	return s.attribute()
}

// attribute renders the tracked state as one Win32 console attribute. Reverse
// video swaps the complete foreground/background nibbles, including intensity.
func (s *sgrState) attribute() uint16 {
	fg, bg := s.fg&0x0f, s.bg&0x0f
	if s.bold {
		fg |= 0x08
	}
	if s.reversed {
		fg, bg = bg, fg
	}
	return (bg << 4) | fg
}

// csiPrivatePrefix reports whether a CSI sequence carries a private marker
// (kitty keyboard, secondary device attributes, modify-other-keys). Such
// sequences must never be interpreted as SGR or cursor operations: the classic
// console renderer used to turn ESC[>1u into "cursor to saved position" and
// ESC[>4;2m into an SGR reset.
func csiPrivatePrefix(raw string) bool {
	return len(raw) > 0 && (raw[0] == '>' || raw[0] == '<' || raw[0] == '=')
}

// splitUTF16Chunks returns slice bounds that never split a UTF-16 surrogate
// pair. Windows 7 classic console rejects very large WriteConsoleW calls.
func splitUTF16Chunks(u []uint16, limit int) [][]uint16 {
	if limit <= 0 {
		return [][]uint16{u}
	}
	var out [][]uint16
	for len(u) > 0 {
		n := len(u)
		if n > limit {
			n = limit
			// Do not end a chunk between a high and a low surrogate.
			if u[n-1] >= 0xD800 && u[n-1] <= 0xDBFF {
				n--
			}
		}
		if n == 0 {
			n = 1
		}
		out = append(out, u[:n])
		u = u[n:]
	}
	return out
}

func ansiColor(n int) uint16 {
	n &= 15
	// ANSI RGB bit order differs from the Win32 BGR attribute bit order.
	m := []uint16{0, 4, 2, 6, 1, 5, 3, 7, 8, 12, 10, 14, 9, 13, 11, 15}
	return m[n]
}

func nearestConsoleColor(r, g, b int) uint16 {
	palette := [][3]int{
		{0, 0, 0}, {128, 0, 0}, {0, 128, 0}, {128, 128, 0},
		{0, 0, 128}, {128, 0, 128}, {0, 128, 128}, {192, 192, 192},
		{128, 128, 128}, {255, 0, 0}, {0, 255, 0}, {255, 255, 0},
		{0, 0, 255}, {255, 0, 255}, {0, 255, 255}, {255, 255, 255},
	}
	best, bestDistance := 0, int(^uint(0)>>1)
	for i, color := range palette {
		dr, dg, db := r-color[0], g-color[1], b-color[2]
		distance := dr*dr + dg*dg + db*db
		if distance < bestDistance {
			best, bestDistance = i, distance
		}
	}
	return ansiColor(best)
}

func xtermColor(index int) uint16 {
	if index < 16 {
		return ansiColor(index)
	}
	if index > 255 {
		index = 255
	}
	if index < 232 {
		n := index - 16
		level := func(v int) int {
			if v == 0 {
				return 0
			}
			return 55 + 40*v
		}
		return nearestConsoleColor(level(n/36), level((n/6)%6), level(n%6))
	}
	gray := 8 + (index-232)*10
	return nearestConsoleColor(gray, gray, gray)
}

func parseParams(s string) []int {
	if s == "" {
		// Absent parameters must fall back to each command's default; returning
		// an explicit 0 here used to turn ESC[H into ESC[0;0H.
		return nil
	}
	parts := strings.Split(s, ";")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			out = append(out, 0)
			continue
		}
		n := 0
		for _, r := range p {
			if r < '0' || r > '9' {
				n = 0
				break
			}
			n = n*10 + int(r-'0')
		}
		out = append(out, n)
	}
	return out
}

func param(p []int, i, def int) int {
	if i >= len(p) {
		return def
	}
	return p[i]
}

// param1 is the cursor-movement form: ANSI treats a missing or zero count as
// one row/column.
func param1(p []int, i int) int {
	if v := param(p, i, 1); v > 0 {
		return v
	}
	return 1
}

// frameBurstPaste decides how a collected console burst is delivered. A
// paste-like burst (contains a newline or is long) is wrapped in bracketed
// paste markers; short bursts return every raw byte so fast typing never drops
// characters. trailing holds a non-paste key that ended the burst and must be
// delivered after the frame.
func frameBurstPaste(buf []rune, hasNewline bool, rawFallback, trailing []byte) []byte {
	if hasNewline || len(buf) >= 8 {
		out := make([]byte, 0, len(buf)*3+16)
		out = append(out, "\x1b[200~"...)
		out = append(out, string(buf)...)
		out = append(out, "\x1b[201~"...)
		return append(out, trailing...)
	}
	return append(rawFallback, trailing...)
}
