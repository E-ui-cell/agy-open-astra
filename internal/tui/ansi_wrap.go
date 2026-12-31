package tui

import (
	"strings"
	"unicode/utf8"
)

// wrapANSILine splits a single logical line containing ANSI CSI/OSC sequences
// into physical lines each occupying at most maxCols terminal cells. Active
// SGR styling is re-applied on continuation lines and closed cleanly.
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

// clipANSILine truncates a single line containing ANSI CSI/OSC sequences to at
// most maxCols visible terminal cells, closing any active SGR styling.
func clipANSILine(line string, maxCols int) string {
	if maxCols < 1 {
		return ""
	}
	var cur strings.Builder
	col := 0
	hasSGR := false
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
						hasSGR = seq != "\x1b[0m" && seq != "\x1b[m"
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
		if r == '\r' || r == '\n' {
			break
		}
		w := runeCellWidth(r)
		if col+w > maxCols {
			break
		}
		cur.WriteRune(r)
		col += w
	}
	if hasSGR {
		cur.WriteString("\x1b[0m")
	}
	return cur.String()
}
