package tui

import (
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/config"
)

func TestDisplayPromptKeepsTerminalOutputSafe(t *testing.T) {
	got := displayPrompt("hello\r\nworld")
	if got != "hello↵world" {
		t.Fatalf("displayPrompt = %q", got)
	}
}

func TestSpinnerFramesRotate(t *testing.T) {
	a := spinnerFrame(0)
	b := spinnerFrame(1)
	if a == b || a == "" || b == "" {
		t.Fatalf("spinner frames did not rotate: %q %q", a, b)
	}
}

func TestLineModeDoesNotPopulateRenderBuffer(t *testing.T) {
	u := &UI{lineMode: true}
	u.appendStreamText("hello ")
	u.appendStreamText("world")
	if len(u.lines) != 0 {
		t.Fatalf("line mode should not maintain a rendered output buffer: %#v", u.lines)
	}
	if u.streamLastByte != 'd' {
		t.Fatalf("stream last byte = %q", u.streamLastByte)
	}
}

func TestFullscreenOverlayRendersMenuFooterOnlyOnce(t *testing.T) {
	footer := "j/k move · Enter select · Esc back"
	u := &UI{
		overlay: &overlay{
			title:  "Roles",
			items:  []string{"coder", "researcher"},
			values: []string{"coder", "researcher"},
			kind:   "agents",
			footer: footer,
		},
		col:      colors{dim: "[dim]", bold: "[bold]", invert: "[invert]", reset: "[reset]"},
		termRows: 24,
	}
	rows, _ := u.overlayRows(80, 24)
	frame := strings.Join(rows, "\n")
	if got := strings.Count(frame, footer); got != 1 {
		t.Fatalf("overlay footer appears %d times, want once: %q", got, frame)
	}
}

func TestLineModeAlwaysKeepsPrimaryTerminalScreen(t *testing.T) {
	tests := []struct {
		name     string
		lineMode bool
		mode     string
		term     string
		want     bool
	}{
		{name: "line mode ignores always", lineMode: true, mode: "always", term: "xterm-256color", want: false},
		{name: "line mode ignores auto", lineMode: true, mode: "auto", term: "xterm-256color", want: false},
		{name: "fullscreen honors always", lineMode: false, mode: "always", term: "xterm-256color", want: true},
		{name: "fullscreen honors auto", lineMode: false, mode: "auto", term: "xterm-256color", want: true},
		{name: "dumb terminal stays primary", lineMode: false, mode: "auto", term: "dumb", want: false},
		{name: "never stays primary", lineMode: false, mode: "never", term: "xterm-256color", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wantsAltScreen(tt.lineMode, tt.mode, tt.term); got != tt.want {
				t.Fatalf("wantsAltScreen(%t, %q, %q) = %t, want %t", tt.lineMode, tt.mode, tt.term, got, tt.want)
			}
		})
	}
}

func TestTUIColorsApplyToPromptCommandsAndLiveResponses(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	palette := newColors(config.Config{ColorScheme: "terminal"})
	if palette.green == "" || palette.cyan == "" || palette.blue == "" {
		t.Fatalf("terminal palette is missing ANSI colors: %#v", palette)
	}
	ui := &UI{col: palette}
	if got := ui.paint("agent-stream", "response"); !strings.Contains(got, palette.green) {
		t.Fatalf("live response is not colored: %q", got)
	}
	if got := ui.paint("info", "agy-open"); !strings.Contains(got, palette.blue) {
		t.Fatalf("info line is not colored: %q", got)
	}
	if got := ui.paintPromptLine("/help"); !strings.Contains(got, palette.green) {
		t.Fatalf("slash command is not highlighted: %q", got)
	}
}

func TestForceColorOverridesNoColorAndDumbTerm(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "dumb")
	t.Setenv("FORCE_COLOR", "1")
	if !colorOutputEnabled() {
		t.Fatal("FORCE_COLOR should override NO_COLOR and TERM=dumb")
	}
	if palette := newColors(config.Config{}); palette.green == "" {
		t.Fatal("forced color palette is empty")
	}
}

func TestNoColorStillDisablesColorsWithoutForce(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	if colorOutputEnabled() {
		t.Fatal("NO_COLOR should disable ANSI output unless FORCE_COLOR is set")
	}
	if palette := newColors(config.Config{}); palette.green != "" {
		t.Fatalf("palette should be empty when color is disabled: %#v", palette)
	}
}

func TestTokyoNightUsesConfiguredPalette(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	palette := newColors(config.Config{ColorScheme: "tokyo-night"})
	if palette.cyan != "\x1b[38;5;117m" {
		t.Fatalf("tokyo-night cyan = %q", palette.cyan)
	}
}

func TestAuthLabelShowsEnvironmentRefreshToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AGY_OAUTH_REFRESH_TOKEN", "runner-token")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	if got := authLabel("gemini"); got != "Google account (refresh token)" {
		t.Fatalf("authLabel = %q, want Google account (refresh token)", got)
	}
}

func TestTerminalModeSelectionKeepsSupportedTTYsInRetainedMode(t *testing.T) {
	tests := []struct {
		goos, term string
		wantLine   bool
	}{
		{goos: "linux", term: "xterm-256color", wantLine: false},
		{goos: "linux", term: "dumb", wantLine: true},
		{goos: "linux", term: "", wantLine: true},
		{goos: "windows", term: "xterm-256color", wantLine: false},
		{goos: "windows", term: "", wantLine: false},
	}
	for _, tt := range tests {
		if got := lineModeForTerminal(tt.goos, tt.term); got != tt.wantLine {
			t.Errorf("lineModeForTerminal(%q, %q) = %t, want %t", tt.goos, tt.term, got, tt.wantLine)
		}
	}
}

func TestFoldedDetailsKeepSummaryAndCanExpand(t *testing.T) {
	ui := &UI{detailsFolded: true}
	folded := ui.renderVisualMessage("tool-output", "line one\nline two\nline three", 80)
	if len(folded) != 1 || !strings.Contains(folded[0].text, "3 lines") {
		t.Fatalf("folded tool output = %#v, want one 3-line summary", folded)
	}
	ui.detailsFolded = false
	expanded := ui.renderVisualMessage("tool-output", "line one\nline two\nline three", 80)
	if len(expanded) < 3 || !strings.Contains(expanded[0].text, "line one") {
		t.Fatalf("expanded tool output = %#v, want original output lines", expanded)
	}
	thought := foldedDetailSummary("thought-output", "summary")
	if !strings.Contains(thought, "Thought summary") || !strings.Contains(thought, "Ctrl+O") {
		t.Fatalf("thought summary = %q, expected label and toggle hint", thought)
	}
	user := ui.renderVisualMessage("user", "Please inspect the output", 80)
	if len(user) == 0 || !strings.HasPrefix(user[0].text, "› ") {
		t.Fatalf("rendered user message = %#v, want consistent user marker", user)
	}
	ui.detailsFolded = true
	ui.lines = []message{{kind: "tool-output", text: "line one\nline two"}}
	if got := ui.visualLines(80); len(got) != 1 {
		t.Fatalf("folded visual lines = %#v, want one row", got)
	}
	ui.detailsFolded = false
	if got := ui.visualLines(80); len(got) < 2 {
		t.Fatalf("expanded visual lines = %#v, want both original rows", got)
	}
}

// Rendering must stay nil-agent safe: the UI can render event-driven frames
// before an agent is attached (embedded UIs, tests). Regression guard for the
// panic that used to come from the header's WorkspaceRoot call.
func TestRenderWithoutAgentDoesNotPanic(t *testing.T) {
	u := &UI{termCols: 80, termRows: 24}
	u.handleEvent(uiEvent{kind: "tool_end", tool: "read_file", output: "data", ok: true})
	if !u.working && u.showStatus {
		// Force the working-status branch through the nil-agent path too.
		u.working, u.showStatus = true, true
		if detail := u.workingStatusDetail(); strings.Contains(detail, "model ") {
			t.Fatalf("nil-agent working status invented model detail: %q", detail)
		}
	}
	if got := u.workspaceHeader(); got != "" {
		t.Fatalf("nil-agent workspace header = %q, want empty", got)
	}
}

// The line-mode prompt redraw must be one buffered write: erase sequence and
// new frame are composed together (never separate partial writes), and the
// erase sequence must still clear every previously occupied row.
func TestErasePromptSequenceClearsAllRenderedRows(t *testing.T) {
	for _, rows := range []int{0, 1, 3} {
		u := &UI{
			promptRowsRendered: rows,
			promptCursorRow:    0,
			promptCursorLine:   0,
			promptCursorColumn: 0,
			promptLineWidths:   make([]int, rows),
		}
		var b strings.Builder
		u.erasePromptSequenceLocked(&b)
		seq := b.String()
		if seq == "" {
			t.Fatalf("rows=%d: erase sequence is empty", rows)
		}
		clears := strings.Count(seq, "\x1b[2K")
		if clears != max(1, rows) {
			t.Errorf("rows=%d: erase sequence cleared %d lines, want %d (seq=%q)", rows, clears, max(1, rows), seq)
		}
		if u.promptRowsRendered != 0 || u.promptLineWidths != nil {
			t.Errorf("rows=%d: erase sequence did not reset tracked state", rows)
		}
	}
}
