package tui

import (
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/config"
)

func captureRender(t *testing.T, fn func()) string {
	t.Helper()
	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = writePipe
	fn()
	if err := writePipe.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = old
	out, err := io.ReadAll(readPipe)
	if err != nil {
		t.Fatal(err)
	}
	_ = readPipe.Close()
	return string(out)
}

// frameRowsFromOutput splits a retained-screen write into its physical rows.
// The diff renderer addresses each row with an absolute cursor position and
// does not emit newlines between rows.
func frameRowsFromOutput(out string) []string {
	re := regexp.MustCompile(`\x1b\[(\d+);1H`)
	locs := re.FindAllStringSubmatchIndex(out, -1)
	rows := make([]string, 0, len(locs))
	for i, loc := range locs {
		end := len(out)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		rows = append(rows, out[loc[1]:end])
	}
	return rows
}

// A full-screen frame must fit the physical terminal exactly: no row wider than
// the terminal and no trailing newline that scrolls row 1 off-screen.
func TestRenderFrameStaysInsideTerminal(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {80, 24}, {20, 6}, {20, 3}} {
		cols, rows := size[0], size[1]
		u := completionTestUI(rows, false)
		u.termCols = cols
		u.termRows = rows
		u.lines = []message{
			{kind: "agent", text: strings.Repeat("long line without spaces ", 12)},
			{kind: "user", text: "a very long user message that must wrap instead of overflowing the row"},
		}
		out := captureRender(t, u.render)

		if got := strings.Count(out, "\r\n"); got > rows-1 {
			t.Fatalf("%dx%d: frame emitted %d newlines, want at most %d", cols, rows, got, rows-1)
		}
		for i, row := range frameRowsFromOutput(out) {
			// The final column stays untouched: classic conhost auto-wraps
			// when it is written, scrolling the screen and duplicating rows.
			if width := displayCellWidth(stripANSI(row)); width > cols-1 {
				t.Fatalf("%dx%d: row %d is %d cells wide, want at most %d: %q", cols, rows, i, width, cols-1, stripANSI(row))
			}
		}
	}
}

// The completion popup is part of the same frame budget: opening it must not
// add a trailing row.
func TestCompletionDoesNotScrollFrame(t *testing.T) {
	u := completionTestUI(24, false)
	out := captureRender(t, u.render)
	if got := len(frameRowsFromOutput(out)); got != 24 {
		t.Fatalf("frame rows = %d, want exactly 24 for a 24-row terminal", got)
	}
	if strings.Contains(out, "\r\n") {
		t.Fatalf("retained frame still uses scrolling newlines: %q", out)
	}
}

// Modal overlay rows are all exactly the box width, so the border stays a
// rectangle on narrow screens and long titles cannot push it out of shape.
func TestOverlayFrameHasUniformWidth(t *testing.T) {
	u := &UI{}
	u.overlay = &overlay{
		title:  "Credentials",
		kind:   "generic",
		items:  []string{"entry with a very long label that must be clipped", "second"},
		footer: "type to filter · Esc close",
		index:  0,
	}
	rows, start := u.overlayRows(40, 12)
	if start < 1 {
		t.Fatalf("overlay start row = %d, want >= 1", start)
	}
	// Rows are full-width physical rows with the final column left unused.
	const want = 39
	for i, row := range rows {
		if got := displayCellWidth(stripANSI(row)); got != want {
			t.Fatalf("overlay row %d width = %d, want %d: %q", i, got, want, stripANSI(row))
		}
	}
}

// The settings editor must render as a retained-screen frame. It used to call
// the line-mode prompt writer, which printed raw rows into the full-screen
// transcript and left ghost prompts behind.
func TestConfigEditRendersAsRetainedFrame(t *testing.T) {
	u := &UI{termCols: 60, termRows: 12}
	u.configEdit = &settingEdit{key: "temperature", label: "Sampling temperature", hint: "Optional override for models that support it."}
	u.input = []rune("0.5")
	u.cursor = 3
	out := captureRender(t, u.render)
	if !strings.Contains(out, "Edit Sampling temperature") {
		t.Fatalf("editor frame missing title: %q", stripANSI(out))
	}
	if strings.Contains(out, "\nEdit ") {
		t.Fatalf("editor used a raw line-mode write: %q", out)
	}
	if got := strings.Count(out, "\r\n"); got > 11 {
		t.Fatalf("editor frame emitted %d newlines, want at most 11", got)
	}
}

func TestBeginSettingEditDoesNotWriteLineModeRows(t *testing.T) {
	u := &UI{termCols: 60, termRows: 12}
	out := captureRender(t, func() {
		u.beginSettingEdit(config.Setting{Key: "temperature", Label: "Sampling temperature", Kind: "number"})
	})
	if strings.Contains(out, "\nEdit ") || strings.Contains(out, "\r\n› ") {
		t.Fatalf("full-screen setting edit emitted line-mode rows: %q", out)
	}
	if !strings.Contains(out, "Edit Sampling temperature") {
		t.Fatalf("full-screen setting edit did not render its frame: %q", stripANSI(out))
	}
}

// Streaming must not repaint the whole screen: Windows 7 classic conhost has
// no synchronized updates, so every rewritten row is a visible flash. Only
// rows whose content actually changed may be emitted.
func TestStreamingRedrawWritesOnlyChangedRows(t *testing.T) {
	u := &UI{termCols: 80, termRows: 24}
	u.lines = []message{{kind: "agent", text: "first line"}}
	first := captureRender(t, u.render)
	if got := len(frameRowsFromOutput(first)); got != 24 {
		t.Fatalf("initial frame rows = %d, want 24", got)
	}
	u.lines = append(u.lines, message{kind: "agent", text: "second line"})
	second := captureRender(t, u.render)
	if got := len(frameRowsFromOutput(second)); got > 4 {
		t.Fatalf("streaming redraw emitted %d rows, want at most 4 changed rows", got)
	}
}

// Opening or moving a menu must be a normal row diff, not a full-screen clear.
func TestOverlayDoesNotClearScreenOnEveryFrame(t *testing.T) {
	u := &UI{termCols: 80, termRows: 24}
	u.lines = []message{{kind: "agent", text: "hello"}}
	first := captureRender(t, u.render)
	if !strings.Contains(first, "\x1b[2J") {
		t.Fatal("initial frame should clear the screen once")
	}
	u.overlay = &overlay{kind: "settings", title: "Configuration", items: []string{"first", "second"}, footer: "Esc close"}
	second := captureRender(t, u.render)
	if strings.Contains(second, "\x1b[2J") {
		t.Fatal("opening a menu cleared the whole screen")
	}
	u.overlay.index = 1
	third := captureRender(t, u.render)
	if strings.Contains(third, "\x1b[2J") {
		t.Fatal("moving in a menu cleared the whole screen")
	}
}

// Typing must overwrite the prompt row in place. Newlines or last-column
// writes make classic conhost scroll, which duplicated the prompt on every key.
func TestPromptOnlyRedrawStaysInPlace(t *testing.T) {
	u := &UI{termCols: 20, termRows: 6}
	u.input = []rune("abc")
	u.cursor = 3
	out := captureRender(t, func() { u.renderPromptOnly(20) })
	if strings.Contains(out, "\r\n") || strings.Contains(out, "\n") {
		t.Fatalf("prompt redraw emitted a newline: %q", out)
	}
	rows := frameRowsFromOutput(out)
	if len(rows) == 0 {
		t.Fatalf("prompt redraw emitted no rows: %q", out)
	}
	for i, row := range rows {
		if width := displayCellWidth(stripANSI(row)); width > 19 {
			t.Fatalf("prompt row %d is %d cells wide, want at most 19: %q", i, width, stripANSI(row))
		}
	}
}
