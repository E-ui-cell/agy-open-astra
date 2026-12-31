package tui

import (
	"strings"
	"unicode/utf8"
)

// ANSI-aware cell measurement and clipping.
//
// The retained-screen renderer composes rows as text plus SGR sequences, so a
// rune count is not a column count: escape sequences occupy zero cells and
// East-Asian wide glyphs occupy two. These helpers keep every emitted row
// inside the terminal width without splitting escape sequences or wide runes.

// ansiCellWidth returns the number of terminal cells s occupies.
func ansiCellWidth(s string) int {
	width := 0
	for _, r := range stripANSI(s) {
		width += runeCellWidth(r)
	}
	return width
}

// clipCellsANSI truncates s to at most width terminal cells. SGR and other
// escape sequences are preserved (they occupy no cells), and a wide glyph is
// never split. When truncation happens inside colored text, a reset sequence
// is appended so the color cannot bleed into the rest of the row.
func clipCellsANSI(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansiCellWidth(s) <= width {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	cells := 0
	truncated := false
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			seq := escapeSequenceAt(s, i)
			if seq > 0 {
				b.WriteString(s[i : i+seq])
				i += seq
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if cells+runeCellWidth(r) > width {
			truncated = true
			break
		}
		cells += runeCellWidth(r)
		b.WriteString(s[i : i+size])
		i += size
	}
	if truncated && strings.Contains(s, "\x1b[") {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

// wrapANSILine splits a single logical line containing ANSI CSI/OSC sequences
// into physical lines each occupying at most maxCols terminal cells. Active
// SGR styling is re-applied on continuation lines and closed cleanly.
// (Merged from heli's ansi_wrap.go: SGR tracking/continuation, tab-stop
// expansion, and CR skipping on top of gml's cell-accurate clipping above.)
func wrapANSILine(line string, maxCols int) []string {
	if maxCols < 1 {
		maxCols = 1
	}
	var out []string
	var cur strings.Builder
	var activeSGR string
	col := 0
	hasSGR := false

	flush := func() {
		if hasSGR {
			cur.WriteString("\x1b[0m")
		}
		out = append(out, cur.String())
		cur.Reset()
		col = 0
		if hasSGR && activeSGR != "" {
			cur.WriteString(activeSGR)
		}
	}

	for i := 0; i < len(line); {
		if line[i] == 0x1b && i+1 < len(line) {
			if line[i+1] == '[' {
				end := i + 2
				for end < len(line) && !(line[end] >= 0x40 && line[end] <= 0x7E) {
					end++
				}
				if end < len(line) {
					seq := line[i : end+1]
					cur.WriteString(seq)
					if line[end] == 'm' {
						if seq == "\x1b[0m" || seq == "\x1b[m" {
							activeSGR = ""
							hasSGR = false
						} else {
							activeSGR += seq
							hasSGR = true
						}
					}
					i = end + 1
					continue
				}
			} else if line[i+1] == ']' {
				end, step := i+2, 1
				for end < len(line) {
					if line[end] == 0x07 {
						step = 1
						break
					}
					if line[end] == 0x1b && end+1 < len(line) && line[end+1] == '\\' {
						step = 2
						break
					}
					end++
				}
				if end < len(line) {
					cur.WriteString(line[i : end+step])
					i = end + step
					continue
				}
			}
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		i += size
		if r == '\r' {
			continue
		}
		if r == '\t' {
			spaces := 4 - (col % 4)
			for s := 0; s < spaces; s++ {
				if col > 0 && col+1 > maxCols {
					flush()
				}
				cur.WriteByte(' ')
				col++
			}
			continue
		}
		w := runeCellWidth(r)
		if col > 0 && col+w > maxCols {
			flush()
		}
		cur.WriteRune(r)
		col += w
	}
	if hasSGR {
		cur.WriteString("\x1b[0m")
	}
	out = append(out, cur.String())
	return out
}

// escapeSequenceAt returns the byte length of the escape sequence starting at
// s[i], or 0 when s[i] is not the start of a complete sequence.
func escapeSequenceAt(s string, i int) int {
	if i >= len(s) || s[i] != 0x1b {
		return 0
	}
	if i+1 >= len(s) {
		return 0
	}
	switch s[i+1] {
	case '[':
		j := i + 2
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
			return j + 1 - i
		}
		return 0
	case ']':
		j := i + 2
		for j < len(s) {
			if s[j] == 0x07 {
				return j + 1 - i
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2 - i
			}
			j++
		}
		return 0
	case 'P', 'X', '^', '_':
		j := i + 2
		for j < len(s) {
			if s[j] == 0x07 {
				return j + 1 - i
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2 - i
			}
			j++
		}
		return 0
	case '(', ')', '*', '+', '-', '.', '/', '#', ' ', '%':
		if i+2 < len(s) {
			return 3
		}
		return 0
	default:
		return 2
	}
}
