Note on line numbers: the attached snapshot has no line-number prefixes, so `internal/tui/terminal_text.go:41-59` is line-verified, and edits in `internal/tui/tui.go`, `internal/tui/scheduler_ui.go`, `internal/tui/teamwork_ui.go`, `internal/tui/skills_ui.go`, and `internal/tui/terminal_output_windows.go` are anchored by exact function signatures and verbatim code blocks rather than estimated line numbers.

---

### Root Causes of Blinking & Visual Roughness (Ranked by Severity)

---

#### Finding 1 — [CRITICAL] Line-mode menu overlays erase to blank before redrawing, spawn `stty size` per keypress, miscalculate CSI `0A`, and wrap on wide glyphs

- **Files / Functions**:
  - `internal/tui/tui.go` — `eraseLineOverlay`, `renderLineOverlay`, `handleLineOverlay`, `changeLineOverlaySelection`, `fetchModels`, `notifyMessage`
  - `internal/tui/scheduler_ui.go` — `showSchedulerOverlay`
  - `internal/tui/teamwork_ui.go` — `openTeamworkHome`, `openTeamworkRecoveries`
  - `internal/tui/skills_ui.go` — `openSkills`
- **Problems**:
  1. Every arrow/`j`/`k`/filter keypress runs `eraseLineOverlay()` (multiple unbuffered `fmt.Print("\r\x1b[2K")` syscalls, releases `streamMu`) and *then* `renderLineOverlay()` — leaving a visible blank frame between erase and paint, with the cursor visible and no DEC mode 2026 synchronized update (`\x1b[?2026h`…`\x1b[?2026l`).
  2. `eraseLineOverlay()` emits `\x1b[%dA` with `max(0, u.lineOverlayRows-1)`: when `u.lineOverlayRows == 1`, it sends **`\x1b[0A`**, which ANSI/VT100 and `terminal_output_windows.go` (`param(p, 0, 1)`) treat as **move up 1 row**, causing upward drift.
  3. `renderLineOverlay()` calls `u.refreshTerminalSize()` on **every keypress**; on Linux, `size()` forks and execs `stty size`, stalling between erase and repaint and magnifying flicker. (`watchTerminalResize` already keeps `u.termCols`/`u.termRows` current.)
  4. `renderLineOverlay()` never clips `overlaySearchTitle(o)`, clips items/footer by rune count (`clipVisible`) instead of terminal cell width (`clipCells`), and writes into the final terminal column (which triggers delayed autowrap on classic Windows ConHost).
  5. `handleLineOverlay()` redraws even when `PUP`/`PDOWN`/`HOME`/`END`/model-filter/search did not change state, and erases the entire overlay on pure submenu transitions (`settings` → `settings-category` → `credential-providers`, `ESC` back to parent, `ENTER` on read-only overlays).
  6. `showSchedulerOverlay`, `openTeamworkHome`, `openTeamworkRecoveries`, and `openSkills` call `u.clearPrompt()` unconditionally even when overwriting an already-open overlay.
  7. `fetchModels()` prints `"Loading current model catalog…"` without erasing an active line-mode overlay first.
- **Patches**:

**1a. `internal/tui/tui.go` — `eraseLineOverlay` and `renderLineOverlay`**:

Before:
```go
func (u *UI) eraseLineOverlay() {
	if u.lineOverlayRows <= 0 {
		return
	}
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	fmt.Printf("\x1b[%dA", u.lineOverlayRows)
	for i := 0; i < u.lineOverlayRows; i++ {
		fmt.Print("\r\x1b[2K")
		if i+1 < u.lineOverlayRows {
			fmt.Print("\x1b[1B")
		}
	}
	fmt.Printf("\x1b[%dA", max(0, u.lineOverlayRows-1))
	u.lineOverlayRows = 0
}

func (u *UI) renderLineOverlay() {
	o := u.overlay
	if o == nil {
		return
	}
	u.refreshTerminalSize()
	visible := min(len(o.items), 12)
	if visible < 1 {
		visible = 1
	}
	maxVisible := max(1, u.termRows-6)
	if visible > maxVisible {
		visible = maxVisible
	}
	start := 0
	if o.index >= visible {
		start = o.index - visible + 1
	}
	if start+visible > len(o.items) {
		start = max(0, len(o.items)-visible)
	}
	var b strings.Builder
	b.WriteString(u.col.bold + overlaySearchTitle(o) + u.col.reset + "\n")
	for i := 0; i < visible; i++ {
		idx := start + i
		prefix, style := "  ", ""
		if idx == o.index {
			prefix, style = "› ", u.col.invert
		}
		if o.kind == "models" && idx < len(o.values) && strings.EqualFold(o.values[idx], u.agent.Model()) {
			if idx == o.index {
				prefix = "›✓ "
			} else {
				prefix = "✓ "
			}
		}
		if o.kind == "agents" && idx < len(o.values) && strings.EqualFold(o.values[idx], o.selected) {
			if idx == o.index {
				prefix = "›✓ "
			} else {
				prefix = "✓ "
			}
		}
		b.WriteString(style + prefix + clipVisible(o.items[idx], max(1, u.termCols-6)) + u.col.reset + "\n")
	}
	if o.kind == "config-choice" && o.index < len(o.values) {
		b.WriteString(u.col.dim + clipVisible("Current: "+o.selected+" · "+o.footer, max(1, u.termCols-2)) + u.col.reset + "\n")
	} else {
		b.WriteString(u.col.dim + clipVisible(overlaySearchFooter(o), max(1, u.termCols-2)) + u.col.reset + "\n")
	}
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	_, _ = os.Stdout.Write([]byte(b.String()))
	u.lineOverlayRows = visible + 2
}
```

After:
```go
func (u *UI) eraseLineOverlay() {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	if u.lineOverlayRows <= 0 {
		return
	}
	var b strings.Builder
	b.WriteString("\x1b[?2026h\x1b[?25l")
	fmt.Fprintf(&b, "\x1b[%dA", u.lineOverlayRows)
	for i := 0; i < u.lineOverlayRows; i++ {
		b.WriteString("\r\x1b[K")
		if i+1 < u.lineOverlayRows {
			b.WriteString("\x1b[1B")
		}
	}
	if up := u.lineOverlayRows - 1; up > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", up)
	}
	b.WriteString("\r\x1b[?25h\x1b[?2026l")
	_, _ = os.Stdout.Write([]byte(b.String()))
	u.lineOverlayRows = 0
}

func (u *UI) renderLineOverlay() {
	o := u.overlay
	if o == nil {
		return
	}
	cols, rows := u.terminalSize()
	if cols < 10 {
		cols = 80
	}
	if rows < 8 {
		rows = 24
	}
	visible := min(len(o.items), 12)
	if visible < 1 {
		visible = 1
	}
	maxVisible := max(1, rows-6)
	if visible > maxVisible {
		visible = maxVisible
	}
	start := 0
	if o.index >= visible {
		start = o.index - visible + 1
	}
	if start+visible > len(o.items) {
		start = max(0, len(o.items)-visible)
	}
	// Reserve the final column to prevent delayed autowrap on classic ConHost.
	lineWidth := max(1, cols-1)
	title := overlaySearchTitle(o)
	if len(o.items) > visible {
		title += fmt.Sprintf("  (%d-%d/%d)", start+1, start+visible, len(o.items))
	}
	out := make([]string, 0, visible+2)
	out = append(out, u.col.bold+clipCells(title, lineWidth)+u.col.reset)
	for i := 0; i < visible; i++ {
		idx := start + i
		prefix, style := "  ", ""
		if idx == o.index {
			prefix, style = "› ", u.col.invert
		}
		if o.kind == "models" && u.agent != nil && idx < len(o.values) && strings.EqualFold(o.values[idx], u.agent.Model()) {
			if idx == o.index {
				prefix = "›✓ "
			} else {
				prefix = "✓ "
			}
		}
		if o.kind == "agents" && idx < len(o.values) && strings.EqualFold(o.values[idx], o.selected) {
			if idx == o.index {
				prefix = "›✓ "
			} else {
				prefix = "✓ "
			}
		}
		rowText := prefix + o.items[idx]
		if idx == o.index && style != "" {
			rowText = padCells(rowText, lineWidth)
		} else {
			rowText = clipCells(rowText, lineWidth)
		}
		out = append(out, style+rowText+u.col.reset)
	}
	footer := overlaySearchFooter(o)
	if o.kind == "config-choice" && o.index < len(o.values) {
		footer = "Current: " + o.selected + " · " + o.footer
	}
	out = append(out, u.col.dim+clipCells(footer, lineWidth)+u.col.reset)

	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	prevRows := u.lineOverlayRows
	var b strings.Builder
	b.Grow((len(out) + 2) * lineWidth)
	b.WriteString("\x1b[?2026h\x1b[?25l")
	if prevRows > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", prevRows)
	}
	for _, line := range out {
		b.WriteString("\r")
		b.WriteString(line)
		b.WriteString("\x1b[K\r\n")
	}
	if prevRows > len(out) {
		extra := prevRows - len(out)
		for i := 0; i < extra; i++ {
			b.WriteString("\r\x1b[K\r\n")
		}
		fmt.Fprintf(&b, "\x1b[%dA", extra)
	}
	b.WriteString("\r\x1b[?2026l")
	_, _ = os.Stdout.Write([]byte(b.String()))
	u.lineOverlayRows = len(out)
}
```

**1b. `internal/tui/tui.go` — `handleLineOverlay` (in-place redraw, no-op suppression, zero-flash submenu/back transitions)**:

Before:
```go
func (u *UI) handleLineOverlay(ctx context.Context, key string) {
	o := u.overlay
	if o == nil {
		return
	}
	if o.kind == "models" && key == "TAB" {
		u.eraseLineOverlay()
		u.changeLineOverlaySelection(ctx)
		return
	}
	if u.handleModelPickerKey(key) {
		u.eraseLineOverlay()
		u.renderLineOverlay()
		return
	}
	if u.handleOverlaySearchKey(key) {
		u.eraseLineOverlay()
		u.renderLineOverlay()
		return
	}
	switch key {
	case "ESC", "RUNE:q", "RUNE:Q", "CTRL-C":
		// Erase the current overlay before opening its parent. Scheduler
		// escape handlers render their destination immediately.
		u.eraseLineOverlay()
		if u.handleSchedulerEscape(o.kind) {
			return
		}
		if o.kind == "generated-role" {
			u.pendingRole = nil
		}
		u.backOverlay()
		if u.overlay != nil {
			u.renderLineOverlay()
		} else {
			u.printPrompt()
		}
	case "UP", "RUNE:k":
		if o.index > 0 {
			u.eraseLineOverlay()
			o.index--
			u.renderLineOverlay()
		}
	case "DOWN", "RUNE:j":
		if o.index+1 < len(o.items) {
			u.eraseLineOverlay()
			o.index++
			u.renderLineOverlay()
		}
	case "PUP", "CTRL-U":
		u.eraseLineOverlay()
		o.index -= max(1, u.visibleRows()/2)
		if o.index < 0 {
			o.index = 0
		}
		u.renderLineOverlay()
	case "PDOWN", "CTRL-D":
		u.eraseLineOverlay()
		o.index += max(1, u.visibleRows()/2)
		if o.index >= len(o.items) {
			o.index = len(o.items) - 1
		}
		u.renderLineOverlay()
	case "HOME", "RUNE:g":
		u.eraseLineOverlay()
		o.index = 0
		u.renderLineOverlay()
	case "END", "RUNE:G":
		u.eraseLineOverlay()
		o.index = max(0, len(o.items)-1)
		u.renderLineOverlay()
	case "ENTER":
		u.eraseLineOverlay()
		u.changeLineOverlaySelection(ctx)
	}
}
```

After:
```go
func (u *UI) handleLineOverlay(ctx context.Context, key string) {
	o := u.overlay
	if o == nil {
		return
	}
	if o.kind == "models" && key == "TAB" {
		u.eraseLineOverlay()
		u.changeLineOverlaySelection(ctx)
		return
	}
	prevIndex, prevFilter := o.index, o.filter
	prevItem := ""
	if o.index >= 0 && o.index < len(o.items) {
		prevItem = o.items[o.index]
	}
	if u.handleModelPickerKey(key) {
		currItem := ""
		if o.index >= 0 && o.index < len(o.items) {
			currItem = o.items[o.index]
		}
		if u.overlay != o || o.index != prevIndex || o.filter != prevFilter || currItem != prevItem {
			u.renderLineOverlay()
		}
		return
	}
	prevQuery, prevActive, prevEmpty := o.searchQuery, o.searchActive, o.searchEmpty
	if u.handleOverlaySearchKey(key) {
		if o.searchQuery != prevQuery || o.searchActive != prevActive || o.searchEmpty != prevEmpty {
			u.renderLineOverlay()
		}
		return
	}
	switch key {
	case "ESC", "RUNE:q", "RUNE:Q", "CTRL-C":
		if o.kind == "scheduler-home" {
			u.eraseLineOverlay()
			u.handleSchedulerEscape(o.kind)
			return
		}
		if u.handleSchedulerEscape(o.kind) {
			return
		}
		if o.kind == "generated-role" {
			u.pendingRole = nil
		}
		if o.parent != nil {
			u.backOverlay()
			u.renderLineOverlay()
			return
		}
		u.eraseLineOverlay()
		u.backOverlay()
		if u.overlay != nil {
			u.renderLineOverlay()
		} else {
			u.printPrompt()
		}
	case "UP", "RUNE:k":
		if o.index > 0 {
			o.index--
			u.renderLineOverlay()
		}
	case "DOWN", "RUNE:j":
		if o.index+1 < len(o.items) {
			o.index++
			u.renderLineOverlay()
		}
	case "PUP", "CTRL-U":
		next := max(0, o.index-max(1, u.visibleRows()/2))
		if next != o.index {
			o.index = next
			u.renderLineOverlay()
		}
	case "PDOWN", "CTRL-D":
		next := min(max(0, len(o.items)-1), o.index+max(1, u.visibleRows()/2))
		if next != o.index {
			o.index = next
			u.renderLineOverlay()
		}
	case "HOME", "RUNE:g":
		if o.index != 0 {
			o.index = 0
			u.renderLineOverlay()
		}
	case "END", "RUNE:G":
		last := max(0, len(o.items)-1)
		if o.index != last {
			o.index = last
			u.renderLineOverlay()
		}
	case "ENTER":
		if o.searchEmpty {
			return
		}
		switch o.kind {
		case "info", "scheduler-details":
			if u.lineOverlayRows == 0 {
				u.renderLineOverlay()
			}
			return
		case "settings", "settings-category", "credential-providers",
			"scheduler-home", "scheduler-triggers", "scheduler-duration", "scheduler-actions",
			"scheduler-tasks", "scheduler-empty", "teamwork-home":
			u.changeLineOverlaySelection(ctx)
			return
		}
		u.eraseLineOverlay()
		u.changeLineOverlaySelection(ctx)
	}
}
```

**1c. `internal/tui/tui.go` — `changeLineOverlaySelection`, `notifyMessage`, and `fetchModels`**:

In `changeLineOverlaySelection`, ensure `teamwork-home` redraws when switching to its read-only help overlay without prior erase:
Before:
```go
	case "teamwork-home":
		u.selectTeamworkHome(o.index)
```
After:
```go
	case "teamwork-home":
		u.selectTeamworkHome(o.index)
		if u.overlay != nil {
			u.renderLineOverlay()
		}
```

In `notifyMessage`, erase any open line-mode overlay before writing status lines to scrollback so messages never overwrite menu rows:
Before:
```go
func (u *UI) notifyMessage(kind, text string) {
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.paint(kind, text) + "\n")
		u.printPrompt()
	} else {
		u.lines = append(u.lines, message{kind, text})
	}
}
```
After:
```go
func (u *UI) notifyMessage(kind, text string) {
	if u.lineMode {
		u.eraseLineOverlay()
		u.clearPrompt()
		u.termWrite(u.paint(kind, text) + "\n")
		u.printPrompt()
	} else {
		u.lines = append(u.lines, message{kind, text})
	}
}
```

In `fetchModels`:
Before:
```go
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.col.dim + "Loading current model catalog…" + u.col.reset + "\n")
	}
```
After:
```go
	if u.lineMode {
		u.eraseLineOverlay()
		u.clearPrompt()
		u.termWrite(u.col.dim + "Loading current model catalog…" + u.col.reset + "\n")
	}
```

**1d. Skip redundant `u.clearPrompt()` when transitioning between overlays**:
- `internal/tui/scheduler_ui.go` (`showSchedulerOverlay`), `internal/tui/teamwork_ui.go` (`openTeamworkHome`, `openTeamworkRecoveries`), `internal/tui/skills_ui.go` (`openSkills`): replace `u.clearPrompt()` before `u.renderLineOverlay()` with:
```go
	if u.lineMode {
		if u.lineOverlayRows == 0 {
			u.clearPrompt()
		}
		u.renderLineOverlay()
	} else {
		u.render()
	}
```
- **Verify**: `go test ./internal/tui/...` (covers `TestSchedulerEscapeErasesCurrentOverlayBeforeClosing`, `TestLineModeReadOnlyOverlayRedrawsAfterEnter`, `TestLineModeSystemPromptPickerAppliesSelectionAndRestoresPrompt`).

---

#### Finding 2 — [HIGH] `printPrompt()` erases every prompt row with `\x1b[2K` in separate unbuffered `fmt.Print` calls on every keystroke

- **File / Functions**: `internal/tui/tui.go` — `printPrompt`, `appendCompletionSuggestions`.
- **Problems**:
  1. `printPrompt()` calls `u.erasePromptLocked()` (blanking every row via multiple `fmt.Print("\r\x1b[2K")`), then calls `fmt.Print("\x1b[2K")` again on every row, then prints suggestions with `\x1b[2K`, then jumps the cursor back up with separate `fmt.Printf` calls. No `\x1b[?2026h` / `\x1b[?25l`.
  2. `u.spinnerVisible = false` is written outside `u.streamMu.Lock()`.
  3. `if right := layout.cursorCol - 1` is not guarded against `0` (CSI `0C` advances 1 column).
  4. `appendCompletionSuggestions` emits `\x1b[2K` before each row instead of `\x1b[K` after text.
- **Patch (`internal/tui/tui.go`)**:

Before (`printPrompt`):
```go
func (u *UI) printPrompt() {
	u.spinnerVisible = false
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	u.erasePromptLocked()

	cols, _ := u.terminalSize()
	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	showModelHint := len(u.input) == 0 && u.configEdit == nil && !u.working &&
		u.overlay == nil && u.agent != nil
	modelHint := ""
	if showModelHint {
		modelHint = strings.TrimSpace(u.agent.Model())
	}
	lineWidths := make([]int, 0, len(layout.lines))
	for i, line := range layout.lines {
		if i > 0 {
			fmt.Print("\r\n")
		}
		fmt.Print("\x1b[2K")
		prefix := "  "
		if i == 0 {
			prefix = "› "
		}
		fmt.Print(u.col.bold + u.col.cyan + prefix + u.col.reset + u.paintPromptLine(line))
		lineWidth := displayCellWidth(prefix) + promptLineCellWidth(line)
		if i == 0 && modelHint != "" {
			modelWidth := displayCellWidth(modelHint)
			padding := promptModelHintPadding(cols, lineWidth, modelWidth)
			if padding >= 2 {
				fmt.Print(strings.Repeat(" ", padding) + u.col.dim + modelHint + u.col.reset)
				lineWidth += padding + modelWidth
			}
		}
		lineWidths = append(lineWidths, lineWidth)
	}

	if u.completionActive {
		matches := u.completionMatches()
		maxSuggestionRows := max(0, u.termRows-len(layout.lines)-2)
		if len(matches) > 0 && maxSuggestionRows >= 2 {
			var suggestions strings.Builder
			visible, completionWidths := u.appendCompletionSuggestions(&suggestions, "commands", cols)
			if visible > 0 {
				fmt.Print(suggestions.String())
				lineWidths = append(lineWidths, completionWidths...)
			}
		}
	}

	u.promptLineWidths = lineWidths
	u.promptCursorLine = layout.cursorRow
	u.promptCursorColumn = max(0, layout.cursorCol-1)
	u.promptRowsRendered, u.promptCursorRow = reflowPromptRows(
		u.promptLineWidths, u.promptCursorLine, u.promptCursorColumn, cols,
	)
	if down := u.promptRowsRendered - u.promptCursorRow - 1; down > 0 {
		fmt.Printf("\x1b[%dA", down)
	}
	fmt.Printf("\r\x1b[%dC", max(0, layout.cursorCol-1))
}
```

After (`printPrompt`):
```go
func (u *UI) printPrompt() {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	u.spinnerVisible = false

	cols, rows := u.terminalSize()
	prevRows := u.promptRowsRendered
	prevCursorRow := u.promptCursorRow
	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	showModelHint := len(u.input) == 0 && u.configEdit == nil && !u.working &&
		u.overlay == nil && u.agent != nil
	modelHint := ""
	if showModelHint {
		modelHint = strings.TrimSpace(u.agent.Model())
	}
	out := make([]string, 0, len(layout.lines))
	lineWidths := make([]int, 0, len(layout.lines))
	for i, line := range layout.lines {
		prefix := "  "
		if i == 0 {
			prefix = "› "
		}
		rendered := u.col.bold + u.col.cyan + prefix + u.col.reset + u.paintPromptLine(line)
		lineWidth := displayCellWidth(prefix) + promptLineCellWidth(line)
		if i == 0 && modelHint != "" {
			modelWidth := displayCellWidth(modelHint)
			padding := promptModelHintPadding(cols, lineWidth, modelWidth)
			if padding >= 2 {
				rendered += strings.Repeat(" ", padding) + u.col.dim + modelHint + u.col.reset
				lineWidth += padding + modelWidth
			}
		}
		out = append(out, rendered)
		lineWidths = append(lineWidths, lineWidth)
	}

	var suggestions strings.Builder
	hasSuggestions := false
	if u.completionActive {
		maxSuggestionRows := max(0, rows-len(layout.lines)-2)
		if maxSuggestionRows >= 2 {
			visible, completionWidths := u.appendCompletionSuggestions(&suggestions, "commands", cols)
			if visible > 0 {
				hasSuggestions = true
				lineWidths = append(lineWidths, completionWidths...)
			}
		}
	}

	u.promptLineWidths = lineWidths
	u.promptCursorLine = layout.cursorRow
	u.promptCursorColumn = max(0, layout.cursorCol-1)
	newRows, newCursorRow := reflowPromptRows(
		u.promptLineWidths, u.promptCursorLine, u.promptCursorColumn, cols,
	)

	var b strings.Builder
	b.Grow(max(256, len(out)*cols+suggestions.Len()+64))
	b.WriteString("\x1b[?2026h\x1b[?25l")
	if prevRows > 0 && prevCursorRow > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", prevCursorRow)
	}
	for i, line := range out {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("\r")
		b.WriteString(line)
		b.WriteString("\x1b[K")
	}
	if hasSuggestions {
		b.WriteString(suggestions.String())
		b.WriteString("\r\x1b[K")
	}
	if prevRows > newRows {
		extra := prevRows - newRows
		for i := 0; i < extra; i++ {
			b.WriteString("\r\n\r\x1b[K")
		}
		fmt.Fprintf(&b, "\x1b[%dA", extra)
	}
	if down := newRows - newCursorRow - 1; down > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", down)
	}
	b.WriteString("\r")
	if right := layout.cursorCol - 1; right > 0 {
		fmt.Fprintf(&b, "\x1b[%dC", right)
	}
	b.WriteString("\x1b[?25h\x1b[?2026l")
	_, _ = os.Stdout.Write([]byte(b.String()))
	u.promptRowsRendered = newRows
	u.promptCursorRow = newCursorRow
}
```

Before (`appendCompletionSuggestions`):
```go
	b.WriteString("\r\n" + u.col.dim + header + u.col.reset + "\r\n")
	for i := start; i < end; i++ {
		prefix, style := "  ", ""
		if i == u.completionIndex {
			prefix, style = "› ", u.col.invert
		}
		text := matches[i]
		if ctx.valid && ctx.mention {
			text = u.completionTokenText(ctx, text)
		}
		line := prefix + text
		if desc := commandDescription[matches[i]]; desc != "" {
			line += "  " + desc
		}
		rendered := clipVisible(line, max(1, cols-2))
		lineWidths = append(lineWidths, displayCellWidth(rendered))
		b.WriteString("\x1b[2K" + style + rendered + u.col.reset + "\r\n")
	}
```

After (`appendCompletionSuggestions`):
```go
	b.WriteString("\r\n\r" + u.col.dim + clipCells(header, max(1, cols-2)) + u.col.reset + "\x1b[K\r\n")
	for i := start; i < end; i++ {
		prefix, style := "  ", ""
		if i == u.completionIndex {
			prefix, style = "› ", u.col.invert
		}
		text := matches[i]
		if ctx.valid && ctx.mention {
			text = u.completionTokenText(ctx, text)
		}
		line := prefix + text
		if desc := commandDescription[matches[i]]; desc != "" {
			line += "  " + desc
		}
		width := max(1, cols-2)
		rendered := clipCells(line, width)
		if i == u.completionIndex && style != "" {
			rendered = padCells(line, width)
		}
		lineWidths = append(lineWidths, terminalCellWidth(rendered))
		b.WriteString("\r" + style + rendered + u.col.reset + "\x1b[K\r\n")
	}
```
- **Verify**: `go test ./internal/tui/...` (covers `TestCtrlLClearsVisibleScreenAndRedrawsPrompt`, `TestMentionPopupRowsShowOnlyTheToken`, `TestCompletionWindowKeepsSelectionVisibleBeyondFirstPage`).

---

#### Finding 3 — [HIGH] Full-screen `render()`, `renderPromptOnly()`, and `overlayFrame()` blink, break modal borders, show cursor behind modals, and repaint on no-op keys

- **File / Functions**: `internal/tui/tui.go` — `handleOverlay`, `animate`, `render`, `renderPromptOnly`, `overlayFrame`.
- **Problems**:
  1. `render()` starts with `\x1b[?2026h\x1b[H` **without `\x1b[?25l`**, blanks every row with `\x1b[2K` *before* writing text, computes `layoutPrompt` 3 times, and always jumps the cursor back to the hidden prompt + emits `\x1b[?25h` even while `u.overlay != nil`.
  2. `overlayFrame(cols)` emits `\x1b[2K` on every modal row (**wiping the entire screen outside the box**), forgets the left `│` border on title/items/description/footer, skips padding on the right edge, and measures `title` with `len([]rune(title))` instead of `terminalCellWidth`.
  3. `renderPromptOnly(cols)` blanks all rows with `\x1b[2K` before repainting and does not hide the cursor.
  4. `animate()` does not check `u.overlay != nil`, so the spinner keeps firing while a menu overlay is open.
  5. `handleOverlay()` calls `u.render()` unconditionally even on boundary no-ops (`UP` at 0, `DOWN` at end, unbound keys).
- **Patches (`internal/tui/tui.go`)**:

**3a. `animate`**:
Before:
```go
	if u.approval != nil || u.streamStarted {
		return
	}
```
After:
```go
	if u.approval != nil || u.streamStarted || u.overlay != nil {
		return
	}
```

**3b. `handleOverlay`**:
Before:
```go
func (u *UI) handleOverlay(ctx context.Context, key string) {
	o := u.overlay
	if o == nil {
		return
	}
	if o.kind == "models" && key == "TAB" {
		u.changeOverlaySelection(ctx)
		u.render()
		return
	}
	if u.handleModelPickerKey(key) {
		u.render()
		return
	}
	if u.handleOverlaySearchKey(key) {
		u.render()
		return
	}
	switch key {
	case "ESC", "RUNE:q", "RUNE:Q", "CTRL-C":
		if u.handleSchedulerEscape(o.kind) {
			break
		}
		if o.kind == "generated-role" {
			u.pendingRole = nil
		}
		u.backOverlay()
	case "UP", "RUNE:k":
		if o.index > 0 {
			o.index--
		}
	case "DOWN", "RUNE:j":
		if o.index+1 < len(o.items) {
			o.index++
		}
	case "PUP", "CTRL-U":
		o.index -= max(1, u.visibleRows()/2)
		if o.index < 0 {
			o.index = 0
		}
	case "PDOWN", "CTRL-D":
		o.index += max(1, u.visibleRows()/2)
		if o.index >= len(o.items) {
			o.index = len(o.items) - 1
		}
	case "HOME", "RUNE:g":
		o.index = 0
	case "END", "RUNE:G":
		o.index = max(0, len(o.items)-1)
	case "ENTER":
		u.changeOverlaySelection(ctx)
	}
	u.render()
}
```
After:
```go
func (u *UI) handleOverlay(ctx context.Context, key string) {
	o := u.overlay
	if o == nil {
		return
	}
	if o.kind == "models" && key == "TAB" {
		u.changeOverlaySelection(ctx)
		u.render()
		return
	}
	prevIndex, prevFilter := o.index, o.filter
	prevItem := ""
	if o.index >= 0 && o.index < len(o.items) {
		prevItem = o.items[o.index]
	}
	if u.handleModelPickerKey(key) {
		currItem := ""
		if o.index >= 0 && o.index < len(o.items) {
			currItem = o.items[o.index]
		}
		if u.overlay != o || o.index != prevIndex || o.filter != prevFilter || currItem != prevItem {
			u.render()
		}
		return
	}
	prevQuery, prevActive, prevEmpty := o.searchQuery, o.searchActive, o.searchEmpty
	if u.handleOverlaySearchKey(key) {
		if o.searchQuery != prevQuery || o.searchActive != prevActive || o.searchEmpty != prevEmpty {
			u.render()
		}
		return
	}
	changed := false
	switch key {
	case "ESC", "RUNE:q", "RUNE:Q", "CTRL-C":
		changed = true
		if u.handleSchedulerEscape(o.kind) {
			break
		}
		if o.kind == "generated-role" {
			u.pendingRole = nil
		}
		u.backOverlay()
	case "UP", "RUNE:k":
		if o.index > 0 {
			o.index--
			changed = true
		}
	case "DOWN", "RUNE:j":
		if o.index+1 < len(o.items) {
			o.index++
			changed = true
		}
	case "PUP", "CTRL-U":
		next := max(0, o.index-max(1, u.visibleRows()/2))
		if next != o.index {
			o.index = next
			changed = true
		}
	case "PDOWN", "CTRL-D":
		next := min(max(0, len(o.items)-1), o.index+max(1, u.visibleRows()/2))
		if next != o.index {
			o.index = next
			changed = true
		}
	case "HOME", "RUNE:g":
		if o.index != 0 {
			o.index = 0
			changed = true
		}
	case "END", "RUNE:G":
		last := max(0, len(o.items)-1)
		if o.index != last {
			o.index = last
			changed = true
		}
	case "ENTER":
		u.changeOverlaySelection(ctx)
		changed = true
	}
	if changed {
		u.render()
	}
}
```

**3c. `render` and `renderPromptOnly`**:
Before (`render`):
```go
	promptRows := u.promptRows(cols)
	completionRows := u.completionRows()
	bodyRows := rows - 4 - promptRows - completionRows
	if bodyRows < 1 {
		bodyRows = 1
	}

	all := u.visualLines(cols)
	maxScroll := max(0, len(all)-bodyRows)
	if u.followBottom {
		u.scrollTop = maxScroll
	} else {
		u.scrollTop = clamp(u.scrollTop, 0, maxScroll)
	}

	start := u.scrollTop
	end := min(len(all), start+bodyRows)

	var b strings.Builder
	b.Grow((rows + 8) * cols)
	b.WriteString("\x1b[?2026h\x1b[H")

	// Header: useful identity only. Model/permission/account state lives in the
	// status line when it is relevant instead of occupying the whole top bar.
	b.WriteString("\x1b[2K" + u.col.bold + "agy-open" + u.col.reset)
	b.WriteString("  " + u.col.dim + shortPath(u.agent.WorkspaceRoot()) + u.col.reset)
	b.WriteString("\r\n")
	b.WriteString("\x1b[2K" + strings.Repeat("─", cols) + "\r\n")

	for i := start; i < end; i++ {
		b.WriteString("\x1b[2K")
		b.WriteString(u.paint(all[i].kind, all[i].text))
		b.WriteString("\r\n")
	}
	for i := end; i < start+bodyRows; i++ {
		b.WriteString("\x1b[2K\r\n")
	}

	b.WriteString("\x1b[2K" + strings.Repeat("─", cols) + "\r\n")
	hint := "Enter send · Tab complete · Alt+P actions · PgUp/PgDn or Shift+↑/↓ scroll · Ctrl+C cancel/exit · / commands"
	if u.approval != nil {
		if u.approval.scheduled {
			hint = fmt.Sprintf("SCHEDULED TASK APPROVAL: %s%s%s  ·  1 allow once / 4 deny once",
				u.col.bold, u.approval.action, u.col.reset)
		} else {
			hint = fmt.Sprintf("ALLOW: %s%s%s  ·  1 once / 2 session / 3 persistent / 4 cancel",
				u.col.bold, u.approval.action, u.col.reset)
		}
	} else if u.working && u.showStatus {
		hint = fmt.Sprintf("%s%s%s  ·  model %s  ·  %s  ·  %s",
			u.col.cyan, runningText(u.status), u.col.reset,
			u.agent.Model(), permissionLabel(u.agent.ApprovalMode()), authLabel(u.cfg.ModelProvider))
	} else if u.completionActive {
		hint = "↑/↓ select · PgUp/PgDn page · Home/End first/last · Enter/Tab accept · Esc close"
	} else if maxScroll > 0 {
		hint += fmt.Sprintf(" · output %d%%", (u.scrollTop*100)/maxScroll)
	}
	b.WriteString("\x1b[2K" + u.paint("hint", clipVisible(hint, cols)) + "\r\n")

	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	b.WriteString("\x1b[2K")
	for i, line := range layout.lines {
		if i > 0 {
			b.WriteString("\r\n  ")
		} else {
			b.WriteString(u.col.bold + u.col.cyan + "› " + u.col.reset)
		}
		b.WriteString(u.paintPromptLine(line))
	}

	if u.completionActive {
		_, _ = u.appendCompletionSuggestions(&b, "suggestions", cols)
	}

	promptStartRow := rows - promptRows - completionRows + 1
	layoutCursor := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	b.WriteString(fmt.Sprintf("\x1b[%d;%dH", promptStartRow+layoutCursor.cursorRow, layoutCursor.cursorCol))

	if u.overlay != nil {
		b.WriteString(u.overlayFrame(cols))
		promptRow := rows - u.promptRows(cols) - u.completionRows() + 1
		if promptRow < 1 {
			promptRow = 1
		}
		layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
		b.WriteString(fmt.Sprintf("\x1b[%d;%dH", promptRow+layout.cursorRow, layout.cursorCol))
	}
	b.WriteString("\x1b[?25h\x1b[?2026l")
	_, _ = os.Stdout.Write([]byte(b.String()))
```

After (`render`):
```go
	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	promptRows := max(1, len(layout.lines))
	completionRows := u.completionRows()
	bodyRows := rows - 4 - promptRows - completionRows
	if bodyRows < 1 {
		bodyRows = 1
	}

	all := u.visualLines(cols)
	maxScroll := max(0, len(all)-bodyRows)
	if u.followBottom {
		u.scrollTop = maxScroll
	} else {
		u.scrollTop = clamp(u.scrollTop, 0, maxScroll)
	}

	start := u.scrollTop
	end := min(len(all), start+bodyRows)

	var b strings.Builder
	b.Grow((rows + 8) * cols)
	b.WriteString("\x1b[?2026h\x1b[?25l\x1b[H")

	b.WriteString(u.col.bold + "agy-open" + u.col.reset)
	b.WriteString("  " + u.col.dim + shortPath(u.agent.WorkspaceRoot()) + u.col.reset)
	b.WriteString("\x1b[K\r\n")
	b.WriteString(strings.Repeat("─", cols) + "\x1b[K\r\n")

	for i := start; i < end; i++ {
		b.WriteString(u.paint(all[i].kind, all[i].text))
		b.WriteString("\x1b[K\r\n")
	}
	for i := end; i < start+bodyRows; i++ {
		b.WriteString("\x1b[K\r\n")
	}

	b.WriteString(strings.Repeat("─", cols) + "\x1b[K\r\n")
	hint := "Enter send · Tab complete · Alt+P actions · PgUp/PgDn or Shift+↑/↓ scroll · Ctrl+C cancel/exit · / commands"
	if u.approval != nil {
		if u.approval.scheduled {
			hint = fmt.Sprintf("SCHEDULED TASK APPROVAL: %s%s%s  ·  1 allow once / 4 deny once",
				u.col.bold, u.approval.action, u.col.reset)
		} else {
			hint = fmt.Sprintf("ALLOW: %s%s%s  ·  1 once / 2 session / 3 persistent / 4 cancel",
				u.col.bold, u.approval.action, u.col.reset)
		}
	} else if u.working && u.showStatus {
		hint = fmt.Sprintf("%s%s%s  ·  model %s  ·  %s  ·  %s",
			u.col.cyan, runningText(u.status), u.col.reset,
			u.agent.Model(), permissionLabel(u.agent.ApprovalMode()), authLabel(u.cfg.ModelProvider))
	} else if u.completionActive {
		hint = "↑/↓ select · PgUp/PgDn page · Home/End first/last · Enter/Tab accept · Esc close"
	} else if maxScroll > 0 {
		hint += fmt.Sprintf(" · output %d%%", (u.scrollTop*100)/maxScroll)
	}
	b.WriteString(u.paint("hint", clipVisible(hint, cols)) + "\x1b[K\r\n")

	for i, line := range layout.lines {
		if i > 0 {
			b.WriteString("\r\n  ")
		} else {
			b.WriteString(u.col.bold + u.col.cyan + "› " + u.col.reset)
		}
		b.WriteString(u.paintPromptLine(line))
		b.WriteString("\x1b[K")
	}

	if u.completionActive {
		_, _ = u.appendCompletionSuggestions(&b, "suggestions", cols)
	}

	if u.overlay != nil {
		b.WriteString(u.overlayFrame(cols))
		// Keep cursor hidden while a modal overlay owns focus.
		b.WriteString("\x1b[?2026l")
	} else {
		promptStartRow := rows - promptRows - completionRows + 1
		fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h\x1b[?2026l", promptStartRow+layout.cursorRow, layout.cursorCol)
	}
	_, _ = os.Stdout.Write([]byte(b.String()))
```

Before (`renderPromptOnly`):
```go
	var b strings.Builder
	b.Grow(totalRows*max(1, cols/2) + 128)
	b.WriteString("\x1b[?2026h")
	b.WriteString(fmt.Sprintf("\x1b[%d;1H", startRow))
	for i := 0; i < totalRows; i++ {
		b.WriteString("\x1b[2K")
		if i+1 < totalRows {
			b.WriteString("\r\n")
		}
	}
	b.WriteString(fmt.Sprintf("\x1b[%d;1H", startRow))
	u.appendPrompt(&b, cols)
	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	b.WriteString(fmt.Sprintf("\x1b[%d;%dH", startRow+layout.cursorRow, layout.cursorCol))
	b.WriteString("\x1b[?2026l")
	_, _ = os.Stdout.Write([]byte(b.String()))
```

After (`renderPromptOnly` — overwrites in-place with `\x1b[K` per row instead of blanking first):
```go
	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	var b strings.Builder
	b.Grow(totalRows*max(1, cols/2) + 128)
	b.WriteString("\x1b[?2026h\x1b[?25l")
	fmt.Fprintf(&b, "\x1b[%d;1H", startRow)
	for i, line := range layout.lines {
		if i > 0 {
			b.WriteString("\r\n  ")
		} else {
			b.WriteString(u.col.bold + u.col.cyan + "› " + u.col.reset)
		}
		b.WriteString(u.paintPromptLine(line))
		b.WriteString("\x1b[K")
	}
	if u.completionActive {
		_, _ = u.appendCompletionSuggestions(&b, "suggestions", cols)
	}
	fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h\x1b[?2026l", startRow+layout.cursorRow, layout.cursorCol)
	_, _ = os.Stdout.Write([]byte(b.String()))
```

**3d. `overlayFrame`**:
Before:
```go
func (u *UI) overlayFrame(cols int) string {
	o := u.overlay
	if o == nil {
		return ""
	}

	width := min(82, cols-4)
	if width < 44 {
		width = max(1, cols-2)
	}
	visibleItems := min(len(o.items), 12)
	height := visibleItems + 5
	startRow := max(3, (u.termRows-height)/2+1)
	startCol := max(1, (cols-width)/2+1)

	var b strings.Builder
	b.Grow((height + 2) * width)
	b.WriteString(fmt.Sprintf("\x1b[%d;%dH", startRow, startCol))
	b.WriteString(u.col.bold + "┌" + strings.Repeat("─", width-2) + "┐" + u.col.reset)
	b.WriteString(fmt.Sprintf("\x1b[%d;%dH", startRow+1, startCol))
	title := " " + overlaySearchTitle(o) + " "
	b.WriteString(u.col.bold + title + strings.Repeat("─", max(0, width-2-len([]rune(title)))) + "┐" + u.col.reset)

	start := o.index - 5
	if start < 0 {
		start = 0
	}
	if start+visibleItems > len(o.items) {
		start = max(0, len(o.items)-visibleItems)
	}
	for i := 0; i < visibleItems; i++ {
		idx := start + i
		row := startRow + 2 + i
		prefix, style := "  ", ""
		if o.kind == "models" && idx < len(o.values) && o.values[idx] == u.agent.Model() {
			prefix = "✓ "
		}
		if o.kind == "agents" && idx < len(o.values) && strings.EqualFold(o.values[idx], o.selected) {
			prefix = "✓ "
		}
		if idx == o.index {
			if o.kind == "agents" && idx < len(o.values) && strings.EqualFold(o.values[idx], o.selected) {
				prefix = "›✓ "
			} else {
				prefix = "› "
			}
			style = u.col.invert
		}
		b.WriteString(fmt.Sprintf("\x1b[%d;%dH\x1b[2K%s%s%s", row, startCol,
			style, clipVisible(prefix+o.items[idx], width-2), u.col.reset))
	}

	descRow := startRow + 2 + visibleItems
	if o.kind == "settings-category" && len(o.keys) > 0 {
		description := ""
		if o.index >= 0 && o.index < len(o.keys) {
			for _, field := range config.Settings() {
				if field.Key == o.keys[o.index] {
					description = field.Description
					break
				}
			}
		}
		b.WriteString(fmt.Sprintf("\x1b[%d;%dH\x1b[2K%s%s%s", descRow, startCol,
			u.col.dim, clipVisible(description, width-2), u.col.reset))
	} else {
		b.WriteString(fmt.Sprintf("\x1b[%d;%dH\x1b[2K", descRow, startCol))
	}

	footerRow := descRow + 1
	footer := overlaySearchFooter(o)
	b.WriteString(fmt.Sprintf("\x1b[%d;%dH\x1b[2K%s%s%s", footerRow, startCol,
		u.col.bold, clipVisible(footer, width-2), u.col.reset))

	bottom := footerRow + 1
	b.WriteString(fmt.Sprintf("\x1b[%d;%dH%s└%s┘%s",
		bottom, startCol, u.col.bold, strings.Repeat("─", width-2), u.col.reset))

	return b.String()
}
```

After (`overlayFrame` — intact 4-sided frame, exact cell-width padding, never erases outside the modal):
```go
func (u *UI) overlayFrame(cols int) string {
	o := u.overlay
	if o == nil {
		return ""
	}

	width := min(82, cols-4)
	if width < 44 {
		width = max(4, cols-2)
	}
	inner := max(1, width-2)
	visibleItems := min(len(o.items), 12)
	height := visibleItems + 5
	startRow := max(3, (u.termRows-height)/2+1)
	startCol := max(1, (cols-width)/2+1)

	start := o.index - 5
	if start < 0 {
		start = 0
	}
	if start+visibleItems > len(o.items) {
		start = max(0, len(o.items)-visibleItems)
	}

	var b strings.Builder
	b.Grow((height + 2) * (width + 16))
	fmt.Fprintf(&b, "\x1b[%d;%dH%s┌%s┐%s", startRow, startCol,
		u.col.bold, strings.Repeat("─", inner), u.col.reset)

	title := " " + overlaySearchTitle(o)
	if len(o.items) > visibleItems {
		title += fmt.Sprintf("  (%d-%d/%d)", start+1, start+visibleItems, len(o.items))
	}
	fmt.Fprintf(&b, "\x1b[%d;%dH%s│%s│%s", startRow+1, startCol,
		u.col.bold, padCells(title, inner), u.col.reset)

	for i := 0; i < visibleItems; i++ {
		idx := start + i
		row := startRow + 2 + i
		prefix, style := "  ", ""
		if o.kind == "models" && u.agent != nil && idx < len(o.values) && o.values[idx] == u.agent.Model() {
			prefix = "✓ "
		}
		if o.kind == "agents" && idx < len(o.values) && strings.EqualFold(o.values[idx], o.selected) {
			prefix = "✓ "
		}
		if idx == o.index {
			if o.kind == "agents" && idx < len(o.values) && strings.EqualFold(o.values[idx], o.selected) {
				prefix = "›✓ "
			} else {
				prefix = "› "
			}
			style = u.col.invert
		}
		fmt.Fprintf(&b, "\x1b[%d;%dH%s│%s%s%s%s│%s", row, startCol,
			u.col.bold, u.col.reset, style, padCells(prefix+o.items[idx], inner), u.col.reset, u.col.bold)
		b.WriteString(u.col.reset)
	}

	descRow := startRow + 2 + visibleItems
	description := ""
	if o.kind == "settings-category" && len(o.keys) > 0 && o.index >= 0 && o.index < len(o.keys) {
		for _, field := range config.Settings() {
			if field.Key == o.keys[o.index] {
				description = field.Description
				break
			}
		}
	}
	fmt.Fprintf(&b, "\x1b[%d;%dH%s│%s%s%s%s│%s", descRow, startCol,
		u.col.bold, u.col.reset, u.col.dim, padCells(" "+description, inner), u.col.reset, u.col.bold)
	b.WriteString(u.col.reset)

	footerRow := descRow + 1
	footer := overlaySearchFooter(o)
	fmt.Fprintf(&b, "\x1b[%d;%dH%s│%s%s%s%s│%s", footerRow, startCol,
		u.col.bold, u.col.reset, u.col.dim, padCells(" "+footer, inner), u.col.reset, u.col.bold)
	b.WriteString(u.col.reset)

	bottom := footerRow + 1
	fmt.Fprintf(&b, "\x1b[%d;%dH%s└%s┘%s", bottom, startCol,
		u.col.bold, strings.Repeat("─", inner), u.col.reset)

	return b.String()
}
```
(Note: `TestFullscreenOverlayRendersMenuFooterOnlyOnce` checks `strings.Count(frame, footer) == 1`; `padCells(" "+footer, inner)` preserves the exact footer string once.)

**3e. Skip `renderPromptOnly` on `MOUSE-IGNORE` in `handleKey`**:
Before:
```go
	if full {
		u.render()
	} else {
		u.renderPromptOnly(cols)
	}
```
After:
```go
	if full {
		u.render()
	} else if key != "MOUSE-IGNORE" {
		u.renderPromptOnly(cols)
	}
```
- **Verify**: `go test ./internal/tui/...` (covers `TestFullscreenOverlayRendersMenuFooterOnlyOnce`, `TestAnimateDoesNotRedrawRequestStatusWhileApprovalPending`).

---

#### Finding 4 — [HIGH] Windows 7 ConHost translator issues redundant Win32 console syscalls on every cursor move, color reset, and cursor toggle

- **File / Functions**: `internal/tui/terminal_output_windows.go` — `cursorBuffer`, `setSGR`, `setCursorVisible`.
- **Problem**: `SetConsoleCursorPosition`, `SetConsoleTextAttribute`, and `SetConsoleCursorInfo` are invoked even when the target position, attribute, or visibility already matches `windowsConsoleOutput`'s current state — multiplying redraw cost and visible flicker on classic Windows 7 ConHost.
- **Patch (`internal/tui/terminal_output_windows.go`)**:

Before (`cursorBuffer`):
```go
	if y >= int(v.Size.Y) {
		y = int(v.Size.Y) - 1
	}
	_, _, _ = winSetConsoleCursorPosition.Call(uintptr(w.out), uintptr(uint16(x))|uintptr(uint16(y))<<16)
}
```
After:
```go
	if y >= int(v.Size.Y) {
		y = int(v.Size.Y) - 1
	}
	if int(v.Cursor.X) == x && int(v.Cursor.Y) == y {
		return
	}
	_, _, _ = winSetConsoleCursorPosition.Call(uintptr(w.out), uintptr(uint16(x))|uintptr(uint16(y))<<16)
}
```

Before (`setSGR` head and tail):
```go
func (w *windowsConsoleOutput) setSGR(parts []int) {
	if len(parts) == 0 {
		parts = []int{0}
	}
	for i := 0; i < len(parts); i++ {
...
	}
	_, _, _ = winSetConsoleTextAttribute.Call(uintptr(w.out), uintptr(w.attr))
}
```
After:
```go
func (w *windowsConsoleOutput) setSGR(parts []int) {
	if len(parts) == 0 {
		parts = []int{0}
	}
	prev := w.attr
	for i := 0; i < len(parts); i++ {
...
	}
	if w.attr != prev {
		_, _, _ = winSetConsoleTextAttribute.Call(uintptr(w.out), uintptr(w.attr))
	}
}
```

Before (`setCursorVisible`):
```go
func (w *windowsConsoleOutput) setCursorVisible(show bool) {
	v := winCursorInfo{Size: 25, Visible: 0}
	if show {
		v.Visible = 1
	}
	_, _, _ = winSetConsoleCursorInfo.Call(uintptr(w.out), unsafePointerCursor(&v))
}
```
After:
```go
func (w *windowsConsoleOutput) setCursorVisible(show bool) {
	if w.cursorVisible == show {
		return
	}
	v := winCursorInfo{Size: 25, Visible: 0}
	if show {
		v.Visible = 1
	}
	_, _, _ = winSetConsoleCursorInfo.Call(uintptr(w.out), unsafePointerCursor(&v))
	w.cursorVisible = show
}
```
- **Verify**: `GOOS=windows GOARCH=amd64 go build ./... && GOOS=windows GOARCH=amd64 go vet ./internal/tui/...`

---

#### Finding 5 — [MEDIUM] `clipCells` exceeds `width` by 1 cell when appending `"…"` (can wrap overlay rows and corrupt `lineOverlayRows`)

- **File / Line**: `internal/tui/terminal_text.go:41-59` (`clipCells`).
- **Problem**: `if used+w > width { return string(runes[:i]) + "…" }` does not reserve 1 cell for the ellipsis itself, so a truncated line has width `width + 1` (e.g., if `width == 10` and `runes[0..9]` are ASCII, `runes[10]` triggers the branch and returns 10 chars + `"…"` = 11 cells). Also add `padCells` (Go 1.20 safe, no builtin `max`) used by Findings 1, 2, and 3.
- **Patch (`internal/tui/terminal_text.go:41-59`)**:

Before:
```go
func clipCells(text string, width int) string {
	if width <= 0 {
		return ""
	}
	text = sanitizeTerminalText(text, true)
	runes := []rune(text)
	used := 0
	for i, r := range runes {
		w := runeCellWidth(r)
		if used+w > width {
			if width == 1 {
				return "…"
			}
			return string(runes[:i]) + "…"
		}
		used += w
	}
	return text
}
```

After:
```go
func clipCells(text string, width int) string {
	if width <= 0 {
		return ""
	}
	text = sanitizeTerminalText(text, true)
	if terminalCellWidth(text) <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	runes := []rune(text)
	used := 0
	limit := width - 1 // Reserve one cell for "…".
	for i, r := range runes {
		w := runeCellWidth(r)
		if used+w > limit {
			return string(runes[:i]) + "…"
		}
		used += w
	}
	return text
}

func padCells(text string, width int) string {
	if width <= 0 {
		return ""
	}
	clipped := clipCells(text, width)
	if pad := width - terminalCellWidth(clipped); pad > 0 {
		return clipped + strings.Repeat(" ", pad)
	}
	return clipped
}
```
- **Verify**: `go test ./internal/tui/...`

---

#### Finding 6 — [LOW] `printSpinner()` blanks the row before writing spinner text

- **File / Function**: `internal/tui/tui.go` — `printSpinner`.
- **Problem**: `\r\x1b[2K` clears the row before writing the spinner frame and status text on every 70–120 ms animation tick. Leave `requestStatusRenderSequence` untouched (`internal/tui/statusline_test.go` asserts its exact `\r\x1b[2K` sequence).
- **Patch (`internal/tui/tui.go`)**:

Before:
```go
	fmt.Print("\r\x1b[2K" + u.col.cyan + spinnerFrame(u.spinnerFrame) + " " + status + "…" + u.col.reset)
```
After:
```go
	fmt.Print("\r" + u.col.cyan + spinnerFrame(u.spinnerFrame) + " " + status + "…" + u.col.reset + "\x1b[K")
```
- **Verify**: `go test ./internal/tui/...`

---

### Full Verification Sequence

```sh
gofmt -w internal/tui/terminal_text.go internal/tui/terminal_output_windows.go internal/tui/tui.go internal/tui/scheduler_ui.go internal/tui/teamwork_ui.go internal/tui/skills_ui.go
go build ./...
go vet ./...
go test ./internal/tui/...
GOOS=windows GOARCH=amd64 go build ./...
GOOS=windows GOARCH=amd64 go vet ./internal/tui/...
```