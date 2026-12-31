package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/agent"
	"github.com/AmrUser-48/agy-open/internal/config"
)

func completionTestUI(rows int, lineMode bool) *UI {
	return &UI{
		input:            []rune("/"),
		cursor:           1,
		completionActive: true,
		lineMode:         lineMode,
		termCols:         80,
		termRows:         rows,
	}
}

func newResumeCompletionAgent(t *testing.T, sessionID string) (*agent.Agent, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	historyDir := filepath.Join(home, ".agy", "history")
	if err := os.MkdirAll(historyDir, 0700); err != nil {
		t.Fatalf("create history directory: %v", err)
	}
	path := filepath.Join(historyDir, sessionID+".jsonl")
	if err := os.WriteFile(path, []byte("{\"role\":\"user\",\"content\":\"saved conversation\"}\n"), 0600); err != nil {
		t.Fatalf("write saved conversation: %v", err)
	}

	cfg := config.Config{
		AgentRole:          "default",
		ModelProvider:      "openai-compatible",
		ModelBaseURL:       config.DefaultLocalModelBaseURL,
		Model:              "test-model",
		SessionCompression: "gzip",
		ApprovalMode:       "ask",
		MaxWorkers:         2,
	}
	a, err := agent.New(t.TempDir(), cfg)
	if err != nil {
		t.Fatalf("create test agent: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a, path
}

func TestVerboseCommandTogglesIndependentSettings(t *testing.T) {
	a, _ := newResumeCompletionAgent(t, "20261110T130000.000Z")
	u := &UI{agent: a, cfg: a.Config(), lines: make([]message, 0)}
	effort := a.Effort()

	u.command("/verbose tools on", context.Background())
	if !a.Config().VerboseTools {
		t.Fatal("/verbose tools on did not enable tool output")
	}
	u.command("/verbose tools", context.Background())
	if !a.Config().VerboseTools {
		t.Fatal("/verbose tools status unexpectedly changed the setting")
	}
	u.command("/verbose nvidia on", context.Background())
	u.command("/verbose gemini on", context.Background())
	cfg := a.Config()
	if !cfg.VerboseTools || !cfg.VerboseNVIDIA || !cfg.VerboseGemini {
		t.Fatalf("verbose controls not enabled independently: tools=%t nvidia=%t gemini=%t", cfg.VerboseTools, cfg.VerboseNVIDIA, cfg.VerboseGemini)
	}
	u.command("/verbose nvidia off", context.Background())
	cfg = a.Config()
	if !cfg.VerboseTools || cfg.VerboseNVIDIA || !cfg.VerboseGemini {
		t.Fatalf("NVIDIA toggle changed other controls: tools=%t nvidia=%t gemini=%t", cfg.VerboseTools, cfg.VerboseNVIDIA, cfg.VerboseGemini)
	}
	if a.Effort() != effort {
		t.Fatalf("verbose command changed reasoning effort from %q to %q", effort, a.Effort())
	}
}

func TestVerboseSubcommandsCompleteIndependently(t *testing.T) {
	for input, want := range map[string]string{
		"/verbose nvid":     "/verbose nvidia",
		"/verbose tools o":  "/verbose tools on",
		"/verbose gemini o": "/verbose gemini on",
	} {
		u := &UI{input: []rune(input), cursor: len([]rune(input)), history: newPromptHistory(nil)}
		matches := u.completionMatches()
		found := false
		for _, match := range matches {
			if match == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("completion for %q = %#v; missing %q", input, matches, want)
		}
	}
}

func TestResumeCommandsAreIncludedInSlashCompletion(t *testing.T) {
	u := completionTestUI(24, false)
	for prefix, want := range map[string]string{
		"/resu":   "/resume",
		"/conver": "/conversation",
	} {
		u.input = []rune(prefix)
		u.cursor = len(u.input)
		matches := u.completionMatches()
		joined := "\n" + strings.Join(matches, "\n") + "\n"
		if !strings.Contains(joined, "\n"+want+"\n") {
			t.Errorf("completion for %q = %#v, missing %q", prefix, matches, want)
		}
	}
}

func TestResumeAliasesCompleteSavedSessionIDs(t *testing.T) {
	for _, command := range []string{"/resume", "/conversation", "/switch"} {
		t.Run(command, func(t *testing.T) {
			const sessionID = "20261110T120000.000Z"
			a, _ := newResumeCompletionAgent(t, sessionID)
			u := &UI{
				agent:   a,
				input:   []rune(command + " 20261110"),
				cursor:  len(command) + 9,
				history: newPromptHistory(nil),
			}
			u.updateCompletion()
			if !u.completionActive {
				t.Fatal("session-ID completion is inactive")
			}
			matches := u.completionMatches()
			want := command + " " + sessionID
			if len(matches) != 1 || matches[0] != want {
				t.Fatalf("completion matches = %#v, want [%q]", matches, want)
			}
			if !u.tryAcceptCompletion() {
				t.Fatal("could not accept session completion")
			}
			if got := string(u.input); got != want {
				t.Fatalf("accepted completion = %q, want %q", got, want)
			}
		})
	}
}

func TestLineModeResumeAliasesAcceptExplicitSessionIDs(t *testing.T) {
	for _, command := range []string{"/resume", "/conversation", "/switch"} {
		t.Run(command, func(t *testing.T) {
			const sessionID = "20261110T120000.000Z"
			a, savedPath := newResumeCompletionAgent(t, sessionID)
			u := &UI{
				agent:    a,
				cfg:      a.Config(),
				lineMode: true,
				termCols: 80,
				termRows: 24,
				history:  newPromptHistory(nil),
			}
			u.command(command+" "+sessionID, context.Background())
			if got := a.SessionPath(); got != savedPath {
				t.Fatalf("active session path = %q, want %q", got, savedPath)
			}
		})
	}
}

func TestCompletionViewportUsesAvailableTerminalHeight(t *testing.T) {
	short := completionTestUI(12, false)
	tall := completionTestUI(24, false)

	shortRows := short.completionVisibleRows()
	tallRows := tall.completionVisibleRows()
	if shortRows < 1 {
		t.Fatalf("short terminal visible rows = %d, want at least one", shortRows)
	}
	if tallRows <= 8 {
		t.Fatalf("24-row terminal visible rows = %d, want more than eight", tallRows)
	}
	if tallRows <= shortRows {
		t.Fatalf("tall terminal visible rows = %d, short terminal = %d", tallRows, shortRows)
	}

	bodyRows := 24 - 4 - tall.promptRows(80) - tall.completionRows()
	if bodyRows < 2 {
		t.Fatalf("completion leaves only %d transcript rows, want at least two", bodyRows)
	}
}

func TestLineModeCompletionViewportUsesAvailableTerminalHeight(t *testing.T) {
	u := completionTestUI(24, true)
	visible := u.completionVisibleRows()
	if visible <= 8 {
		t.Fatalf("line-mode visible rows = %d, want more than eight", visible)
	}
	if visible > len(u.completionMatches()) {
		t.Fatalf("visible rows = %d exceeds matches = %d", visible, len(u.completionMatches()))
	}
}

func TestCompletionWindowKeepsSelectionVisibleBeyondFirstPage(t *testing.T) {
	u := completionTestUI(24, false)
	matches := u.completionMatches()
	if len(matches) < 10 {
		t.Fatalf("test requires at least ten commands; got %d", len(matches))
	}

	u.moveCompletion(len(matches) - 1)
	got, start, end := u.completionWindow()
	if start == 0 {
		t.Fatal("completion viewport did not scroll to the last selection")
	}
	if end != len(matches) {
		t.Fatalf("window end = %d, want %d", end, len(matches))
	}
	if u.completionIndex < start || u.completionIndex >= end {
		t.Fatalf("selected index %d is outside visible window [%d,%d)", u.completionIndex, start, end)
	}
	if got[u.completionIndex] != matches[len(matches)-1] {
		t.Fatalf("selected command = %q, want %q", got[u.completionIndex], matches[len(matches)-1])
	}

	u.moveCompletionTo(0)
	_, start, _ = u.completionWindow()
	if start != 0 {
		t.Fatalf("window start after Home = %d, want 0", start)
	}
}

func TestCompletionPageNavigationMovesByVisiblePage(t *testing.T) {
	u := completionTestUI(24, false)
	visible := u.completionVisibleRows()

	u.pageCompletion(1)
	if u.completionIndex != visible-1 {
		t.Fatalf("index after page down = %d, want %d", u.completionIndex, visible-1)
	}
	_, start, end := u.completionWindow()
	if u.completionIndex < start || u.completionIndex >= end {
		t.Fatalf("selected index %d is outside visible window [%d,%d)", u.completionIndex, start, end)
	}

	u.pageCompletion(-1)
	if u.completionIndex != 0 {
		t.Fatalf("index after page up = %d, want 0", u.completionIndex)
	}
}

func TestAgentRoleOverlayStoresRawValuesAndSelectsActiveRole(t *testing.T) {
	got, err := newAgentRoleOverlay([]agentRoleOption{
		{name: "coder", description: "Implements changes"},
		{name: "reviewer", description: "Reviews changes"},
		{name: "tester", description: "Runs tests"},
	}, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if got.kind != "agents" {
		t.Fatalf("overlay kind = %q, want agents", got.kind)
	}
	if got.index != 1 {
		t.Fatalf("active role index = %d, want 1", got.index)
	}
	if got.selected != "reviewer" {
		t.Fatalf("selected role = %q, want reviewer", got.selected)
	}
	if len(got.values) != 3 || got.values[1] != "reviewer" {
		t.Fatalf("raw role values = %#v", got.values)
	}
	if len(got.items[1]) < len(got.values[1]) || got.items[1] == got.values[1] {
		t.Fatalf("display item should be separate from raw role value: %q", got.items[1])
	}
}

func TestAgentRoleOverlayRejectsEmptyAndInvalidRoleLists(t *testing.T) {
	tests := []struct {
		name  string
		roles []agentRoleOption
	}{
		{name: "empty list"},
		{name: "blank name", roles: []agentRoleOption{{name: "  "}}},
		{name: "duplicate names", roles: []agentRoleOption{{name: "coder"}, {name: "Coder"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := newAgentRoleOverlay(tt.roles, "coder"); err == nil {
				t.Fatal("expected invalid role list to be rejected")
			}
		})
	}
}

func TestEveryRegisteredCommandAppearsInSlashCompletion(t *testing.T) {
	u := completionTestUI(24, false)
	for _, command := range commandNames {
		u.input = []rune(command)
		u.cursor = len(u.input)
		matches := u.completionMatches()
		found := false
		for _, match := range matches {
			if match == command {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("slash completion for %q = %#v; command is missing", command, matches)
		}
	}
}

func TestSlashCompletionUsesFuzzyRankingAndReplacesOnlyCurrentToken(t *testing.T) {
	u := completionTestUI(24, false)
	u.input = []rune("/conf --keep")
	u.cursor = len("/conf")
	u.updateCompletion()
	if !u.completionActive || !u.completionIsCommandToken() {
		t.Fatal("partial command completion is not active at the cursor")
	}
	found := false
	for _, match := range u.completionMatches() {
		if match == "/config --keep" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("command completion did not preserve suffix: %#v", u.completionMatches())
	}
	if !u.tryAcceptCompletion() {
		t.Fatal("could not accept fuzzy command completion")
	}
	if got := string(u.input); got != "/config --keep" {
		t.Fatalf("accepted command = %q, want %q", got, "/config --keep")
	}
	if got := string(u.input[:u.cursor]); got != "/config" {
		t.Fatalf("cursor after acceptance is in %q, want command token", got)
	}
}

func TestArgumentCompletionUsesCursorTokenAndPreservesSuffix(t *testing.T) {
	u := completionTestUI(24, false)
	u.input = []rune("/theme tok suffix")
	u.cursor = len("/theme tok")
	u.updateCompletion()
	want := "/theme tokyo-night suffix"
	found := false
	for _, match := range u.completionMatches() {
		if match == want {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("theme completion did not preserve suffix: %#v", u.completionMatches())
	}
	if !u.tryAcceptCompletion() {
		t.Fatal("could not accept theme argument completion")
	}
	if got := string(u.input); got != want {
		t.Fatalf("accepted argument = %q, want %q", got, want)
	}
	if got := string(u.input[:u.cursor]); got != "/theme tokyo-night" {
		t.Fatalf("cursor after accepting argument = %q", got)
	}
	if u.completionIsCommandToken() {
		t.Fatal("argument completion was misclassified as command-name completion")
	}
}

func TestPartialSlashCommandExecutesOnSingleEnter(t *testing.T) {
	u := completionTestUI(24, true)
	u.history = newPromptHistory(nil)
	u.input = []rune("/exi")
	u.cursor = len(u.input)
	u.updateCompletion()
	if !u.completionActive || !u.completionIsCommandToken() {
		t.Fatalf("partial slash command did not activate completion: %#v", u.completionMatches())
	}

	u.handleLineKey(context.Background(), "ENTER")
	if !u.exit {
		t.Fatal("single Enter did not accept and execute the highlighted /exit completion")
	}
	if len(u.input) != 0 {
		t.Fatalf("executed command was not cleared: %q", string(u.input))
	}
}

func TestDiscreteCommandArgumentsHaveMatchingCompletions(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"/effort x", "/effort xhigh"},
		{"/temperature def", "/temperature default"},
		{"/permissions wor", "/permissions workspace-write"},
		{"/statusline tog", "/statusline toggle"},
		{"/title o", "/title on"},
		{"/theme tok", "/theme tokyo-night"},
		{"/sandbox st", "/sandbox status"},
	}
	u := completionTestUI(24, false)
	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			u.input = []rune(test.input)
			u.cursor = len(u.input)
			u.updateCompletion()
			if !u.completionActive {
				t.Fatalf("completion inactive for %q", test.input)
			}
			for _, match := range u.completionMatches() {
				if match == test.want {
					return
				}
			}
			t.Fatalf("completion for %q = %#v; missing %q", test.input, u.completionMatches(), test.want)
		})
	}
}

func TestMaxTurnsCompletionOffersValidNumericValues(t *testing.T) {
	u := completionTestUI(24, false)
	for input, want := range map[string]string{
		"/max-turns 0":  "/max-turns 0",
		"/max-turns 20": "/max-turns 20",
		"/max-turns 50": "/max-turns 50",
	} {
		u.input = []rune(input)
		u.cursor = len(u.input)
		matches := u.completionMatches()
		found := false
		for _, match := range matches {
			if match == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("completion for %q = %#v; missing %q", input, matches, want)
		}
	}
}

func TestAgentRoleCompletionCanBeAcceptedAndApplied(t *testing.T) {
	a, _ := newResumeCompletionAgent(t, "20261111T120000.000Z")
	if err := a.SetRole("coder"); err != nil {
		t.Fatalf("set initial role: %v", err)
	}
	u := &UI{
		agent:   a,
		cfg:     a.Config(),
		history: newPromptHistory(nil),
	}
	u.input = []rune("/agent de")
	u.cursor = len(u.input)
	u.updateCompletion()
	if !u.completionActive {
		t.Fatal("role completion is inactive")
	}
	matches := u.completionMatches()
	if len(matches) != 1 || matches[0] != "/agent default" {
		t.Fatalf("role completion = %#v, want [/agent default]", matches)
	}
	if !u.tryAcceptCompletion() {
		t.Fatal("could not accept default-role completion")
	}
	if got := string(u.input); got != "/agent default" {
		t.Fatalf("accepted completion = %q, want %q", got, "/agent default")
	}

	// Exercise the same command-dispatch and persistence path used by Enter.
	u.command(string(u.input), context.Background())
	if got := a.RoleName(); got != "default" {
		t.Fatalf("active role after /agent default = %q, want default", got)
	}
	if got := a.Config().AgentRole; got != "default" {
		t.Fatalf("persisted role = %q, want default", got)
	}
}

func TestCompletionSuggestionRowsIncludeHeadingAndCursorRow(t *testing.T) {
	for _, test := range []struct {
		visible int
		want    int
	}{
		{visible: 0, want: 0},
		{visible: 1, want: 3},
		{visible: 7, want: 9},
	} {
		if got := completionSuggestionRows(test.visible); got != test.want {
			t.Errorf("completionSuggestionRows(%d) = %d, want %d", test.visible, got, test.want)
		}
	}
}

func TestPartialSlashCommandExecutesTopFuzzyMatchOnEnter(t *testing.T) {
	for _, lineMode := range []bool{false, true} {
		name := "fullscreen"
		if lineMode {
			name = "scrollback"
		}
		t.Run(name, func(t *testing.T) {
			a, _ := newResumeCompletionAgent(t, "20261115T091500.000Z")
			u := completionTestUI(24, lineMode)
			u.agent = a
			u.cfg = a.Config()
			u.col = newColors(a.Config())
			u.history = newPromptHistory(nil)
			u.input = []rune("/com")
			u.cursor = len(u.input)
			u.updateCompletion()
			matches := u.completionMatches()
			if len(matches) == 0 || matches[0] != "/config" {
				t.Fatalf("fuzzy command matches = %#v, want /config first", matches)
			}

			if lineMode {
				u.handleLineKey(context.Background(), "ENTER")
			} else {
				u.handleKey(context.Background(), "ENTER")
			}
			if u.overlay == nil || u.overlay.kind != "settings" {
				t.Fatalf("Enter did not execute the top completion /config: %#v", u.overlay)
			}
			if len(u.input) != 0 {
				t.Fatalf("executed command left input behind: %q", string(u.input))
			}
		})
	}
}

func TestLineModeEnterSubmitsTypedSlashCommand(t *testing.T) {
	u := completionTestUI(24, true)
	u.history = newPromptHistory(nil)
	u.input = []rune("/exit")
	u.cursor = len(u.input)
	u.completionActive = true

	u.handleLineKey(context.Background(), "ENTER")

	if !u.exit {
		t.Fatal("line-mode Enter should execute the exact typed slash command")
	}
	if len(u.input) != 0 {
		t.Fatalf("submitted prompt was not cleared: %q", string(u.input))
	}
}

func TestRemovedAgentsAliasIsNotCompletedOrDispatched(t *testing.T) {
	u := completionTestUI(24, false)
	for _, command := range commandNames {
		if command == "/agents" {
			t.Fatal("/agents must not be a registered TUI command")
		}
	}

	u.input = []rune("/agents")
	u.cursor = len(u.input)
	for _, match := range u.completionMatches() {
		if match == "/agents" {
			t.Fatalf("removed /agents alias still appears in completion: %#v", u.completionMatches())
		}
	}

	u.command("/agents", context.Background())
	if len(u.lines) != 1 || u.lines[0].kind != "error" || u.lines[0].text != "Unknown command: /agents" {
		t.Fatalf("removed /agents alias dispatch result = %#v, want unknown-command error", u.lines)
	}
}

func TestAgentCompletionIncludesRoleCreationAction(t *testing.T) {
	a, _ := newResumeCompletionAgent(t, "20261112T120000.000Z")
	u := &UI{
		agent:  a,
		input:  []rune("/agent cr"),
		cursor: len("/agent cr"),
	}
	matches := u.completionMatches()
	if len(matches) != 1 || matches[0] != "/agent create" {
		t.Fatalf("agent completion matches = %#v, want [/agent create]", matches)
	}
}

func TestSystemPromptCompletionAndDirectSelection(t *testing.T) {
	a, _ := newResumeCompletionAgent(t, "20261114T120000.000Z")
	u := &UI{
		agent:   a,
		cfg:     a.Config(),
		history: newPromptHistory(nil),
	}
	u.input = []rune("/system-prompt t")
	u.cursor = len(u.input)
	u.updateCompletion()
	matches := u.completionMatches()
	if len(matches) != 1 || matches[0] != "/system-prompt t800.md" {
		t.Fatalf("system prompt completion = %#v, want [/system-prompt t800.md]", matches)
	}
	if !u.tryAcceptCompletion() {
		t.Fatal("could not accept system prompt completion")
	}
	u.command(string(u.input), context.Background())
	cfg := a.Config()
	if cfg.SystemPromptProfile != "t800.md" {
		t.Fatalf("active prompt profile = %q, want t800.md", cfg.SystemPromptProfile)
	}
	if !strings.Contains(cfg.SystemPrompt, "Cyberdyne Systems Series 800") {
		t.Fatal("T-800 prompt content was not applied")
	}
}

func TestSystemPromptPickerAppliesSelectedProfile(t *testing.T) {
	a, _ := newResumeCompletionAgent(t, "20261114T120001.000Z")
	u := &UI{
		agent:   a,
		cfg:     a.Config(),
		history: newPromptHistory(nil),
	}
	u.command("/system-prompt", context.Background())
	if u.overlay == nil || u.overlay.kind != "system-prompts" {
		t.Fatalf("system prompt overlay = %#v", u.overlay)
	}
	index := -1
	for i, value := range u.overlay.values {
		if value == "t800.md" {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatalf("T-800 profile missing from picker: %#v", u.overlay.values)
	}
	u.overlay.index = index
	u.changeOverlaySelection(context.Background())
	if got := a.Config().SystemPromptProfile; got != "t800.md" {
		t.Fatalf("selected system prompt profile = %q, want t800.md", got)
	}
	if u.overlay != nil {
		t.Fatal("system prompt picker remained open after selection")
	}
}

func TestSystemPromptCommandIsRegisteredAndOnlyHasSingularName(t *testing.T) {
	u := completionTestUI(24, false)
	found := false
	for _, command := range commandNames {
		if command == "/system-prompt" {
			found = true
		}
		if command == "/system-prompts" {
			t.Fatal("unexpected /system-prompts alias")
		}
	}
	if !found {
		t.Fatal("/system-prompt is missing from slash command registration")
	}
	u.input = []rune("/system-p")
	u.cursor = len(u.input)
	matches := u.completionMatches()
	if len(matches) != 1 || matches[0] != "/system-prompt" {
		t.Fatalf("slash command completion = %#v", matches)
	}
}

func TestVerboseCommandCompletesProviderVisibilityArguments(t *testing.T) {
	u := completionTestUI(24, false)
	u.input = []rune("/verbose nvidia o")
	u.cursor = len(u.input)
	matches := u.completionMatches()
	joined := "\n" + strings.Join(matches, "\n") + "\n"
	if !strings.Contains(joined, "\n/verbose nvidia on\n") || !strings.Contains(joined, "\n/verbose nvidia off\n") {
		t.Fatalf("verbose argument completions = %#v", matches)
	}
}

func TestLineModeSystemPromptPickerAppliesSelectionAndRestoresPrompt(t *testing.T) {
	a, _ := newResumeCompletionAgent(t, "20261117T120001.000Z")
	u := &UI{
		agent: a, cfg: a.Config(), lineMode: true, termCols: 80, termRows: 24,
		history: newPromptHistory(nil),
	}
	u.command("/system-prompt", context.Background())
	if u.overlay == nil || u.overlay.kind != "system-prompts" {
		t.Fatalf("system prompt picker = %#v", u.overlay)
	}
	for i, value := range u.overlay.values {
		if value == "t800.md" {
			u.overlay.index = i
			break
		}
	}
	u.handleLineOverlay(context.Background(), "ENTER")
	if got := a.Config().SystemPromptProfile; got != "t800.md" {
		t.Fatalf("selected profile = %q, want t800.md", got)
	}
	if u.overlay != nil {
		t.Fatalf("system prompt picker remained open: %#v", u.overlay)
	}
}

func TestLineModeReadOnlyOverlayRedrawsAfterEnter(t *testing.T) {
	for _, kind := range []string{"info", "scheduler-details"} {
		t.Run(kind, func(t *testing.T) {
			u := completionTestUI(24, true)
			u.termCols = 80
			u.overlay = &overlay{title: "Read-only", items: []string{"Details"}, kind: kind}
			u.handleLineOverlay(context.Background(), "ENTER")
			if u.overlay == nil || u.lineOverlayRows == 0 {
				t.Fatalf("read-only overlay was not redrawn: overlay=%#v rows=%d", u.overlay, u.lineOverlayRows)
			}
		})
	}
}

func TestMCPCommandCompletesSubcommandsAndServerArguments(t *testing.T) {
	u := completionTestUI(24, false)
	for input, want := range map[string]string{
		"/mcp con": "/mcp connect",
		"/mcp dis": "/mcp disable",
	} {
		u.input = []rune(input)
		u.cursor = len(u.input)
		matches := u.completionMatches()
		found := false
		for _, match := range matches {
			if match == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("completion for %q = %#v; missing %q", input, matches, want)
		}
	}
}
