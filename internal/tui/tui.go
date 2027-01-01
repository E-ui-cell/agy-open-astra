package tui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/AmrUser-48/agy-open/internal/agent"
	"github.com/AmrUser-48/agy-open/internal/auth"
	"github.com/AmrUser-48/agy-open/internal/config"
	"github.com/AmrUser-48/agy-open/internal/fsutil"
	"github.com/AmrUser-48/agy-open/internal/gemini"
	"github.com/AmrUser-48/agy-open/internal/openaicompat"
	"github.com/AmrUser-48/agy-open/internal/scheduler"
	"github.com/AmrUser-48/agy-open/internal/session"
	"github.com/AmrUser-48/agy-open/internal/tools"
	tokenusage "github.com/AmrUser-48/agy-open/internal/usage"
)

type message struct {
	kind string
	text string
}

type approvalRequest struct {
	action    string
	target    string
	reply     chan tools.ApprovalDecision
	ctx       context.Context
	scheduled bool
}

type uiEvent struct {
	runGeneration     uint64
	requestGeneration uint64
	kind              string
	text              string
	tool              string
	target            string
	command           string
	arguments         string
	callID            string
	output            string
	ok                bool
	exitCode          int
	hasExitCode       bool
	at                time.Time
	duration          time.Duration
	workerID          string
	workerRole        string
	workerTask        string
	workerStatus      string
	approval          *approvalRequest
	models            []gemini.ModelOption
	role              *agent.RoleDefinition
}

type overlay struct {
	title          string
	items          []string
	values         []string
	keys           []string
	settingKey     string
	selected       string
	index          int
	kind           string
	footer         string
	parent         *overlay
	allItems       []string
	allValues      []string
	allFilterTerms [][]string
	filter         string
	filterActive   bool
	searchItems    []string
	searchValues   []string
	searchKeys     []string
	searchHints    []string
	searchQuery    string
	searchActive   bool
	searchEmpty    bool
}

// searchHintSource returns the per-row text the / filter ranks against when
// richer metadata than the visible row is available (settings browser).
func (o *overlay) searchHintSource() []string {
	if len(o.searchHints) == 0 {
		return nil
	}
	return o.searchHints
}

type settingEdit struct {
	key    string
	label  string
	hint   string
	secret bool
	parent *overlay
}

type credentialProviderOption struct {
	id    string
	label string
}

var credentialProviders = []credentialProviderOption{
	{id: "google-api", label: "Google APIs · shared key"},
	{id: "openai-api", label: "OpenAI API"},
	{id: "openai-compatible", label: "OpenAI-compatible server"},
	{id: "openrouter", label: "OpenRouter"},
	{id: "groq", label: "Groq API"},
	{id: "nvidia", label: "NVIDIA API Catalog"},
}

type colors struct {
	on              bool
	terminalPalette bool
	dim             string
	toolOutput      string
	bold            string
	cyan            string
	green           string
	yellow          string
	red             string
	blue            string
	invert          string
	reset           string
}

var commandNames = []string{
	"/agent", "/approve", "/ask", "/boost", "/cd", "/clear", "/codesearch",
	"/config", "/context", "/conversation", "/copy", "/diff", "/effort",
	"/exit", "/fast", "/feedback", "/goal", "/grill-me", "/help", "/hooks",
	"/keybindings", "/learn", "/login", "/logout", "/mcp", "/model", "/new", "/open",
	"/max-turns", "/permissions", "/plan", "/planning", "/quit",
	"/resume", "/rewind", "/schedule", "/settings",
	"/sandbox", "/shell", "/skills", "/statusline", "/system-prompt", "/switch", "/tasks", "/theme", "/teamwork", "/teamwork-preview", "/teamwork-recover", "/temperature",
	"/title", "/thoughts", "/tools", "/undo", "/usage", "/verbose",
}

var commandDescription = map[string]string{

	"/agent":   "Select a role or create one from a natural-language description",
	"/approve": "Enable autopilot permissions",
	"/ask":     "Enable approval for tool operations",

	"/boost": "Run a deep-reasoning task",
	"/cd":    "Change the workspace directory for this session",

	"/clear":        "Clear terminal and conversation context",
	"/codesearch":   "Search code with the agent",
	"/config":       "Open settings (alias: /settings)",
	"/context":      "Show context usage",
	"/conversation": "Resume a conversation (alias: /resume)",
	"/copy":         "Copy the last agent response",

	"/diff":        "Open the working-tree diff",
	"/effort":      "Set model-supported reasoning effort: default, none, minimal, low, medium, high, xhigh, max",
	"/temperature": "Set sampling temperature (0–2), or restore the model/provider default",
	"/exit":        "Exit the CLI",
	"/fast":        "Enable fast reasoning mode",
	"/feedback":    "Show project feedback information",

	"/goal":        "Run continuously toward a goal",
	"/grill-me":    "Interview before executing a task",
	"/help":        "Show commands and shortcuts",
	"/hooks":       "Browse hook files",
	"/keybindings": "Show keyboard shortcuts",
	"/learn":       "Turn session corrections into project rules/skills",
	"/login":       "Sign in with the active model provider",
	"/logout":      "Log out of the active model provider",
	"/mcp":         "Manage stdio MCP servers and discovered tools",
	"/model":       "Select a catalog model or try a custom Antigravity model ID",
	"/max-turns":   "Set the maximum agent turns (0–500; 0 disables the limit)",
	"/new":         "Clear conversation (alias: /clear)",
	"/open":        "Open a file in the external editor",
	"/permissions": "Set tool permission mode",
	"/plan":        "Plan a task before execution",
	"/planning":    "Enable high-effort planning mode",

	"/quit": "Exit the CLI",

	"/sandbox": "Enable, disable, or inspect the Bubblewrap terminal sandbox",
	"/shell":   "Show or set the shell backend: auto, cmd, powershell, pwsh, or bash",

	"/resume":           "Open the conversation picker",
	"/rewind":           "Roll back one conversation turn",
	"/schedule":         "Open the scheduled task manager",
	"/settings":         "Alias for /config",
	"/skills":           "Browse agent skills",
	"/statusline":       "Customize status line",
	"/system-prompt":    "Select a system prompt profile",
	"/switch":           "Alias for /resume",
	"/theme":            "Select color theme; terminal uses your terminal's default foreground/background and configured ANSI 16-color palette",
	"/tasks":            "Open scheduled task manager",
	"/teamwork":         "Run a collaborative team task",
	"/teamwork-preview": "Preview a worker plan without executing it",
	"/teamwork-recover": "List or recover interrupted isolated worker snapshots",
	"/thoughts":         "Expand or collapse thought summaries (on|off|status)",
	"/title":            "Toggle terminal title updates",
	"/tools":            "Enable or disable built-in tool groups and individual tools",
	"/undo":             "Alias for /rewind",
	"/usage":            "Display model quota usage",
	"/verbose":          "Control tool-result visibility and Gemini/NVIDIA thought summaries independently",
}

var permissionModeNames = []string{"disable", "read-only", "workspace-write", "ask", "autopilot"}

type settingsGroup struct {
	id          string
	title       string
	parent      string
	description string
	keys        []string
}

// settingsGroups is derived from config.SettingCategories() and the Category
// field on each config.Setting: one source of truth for the settings
// browser. The TUI must not keep a second hand-written category map.
var settingsGroups = buildSettingsGroups()

func buildSettingsGroups() []settingsGroup {
	categories := config.SettingCategories()
	fields := config.Settings()
	byID := make(map[string][]string, len(categories))
	for _, field := range fields {
		if field.Category == "" {
			continue
		}
		byID[field.Category] = append(byID[field.Category], field.Key)
	}
	groups := make([]settingsGroup, 0, len(categories))
	for _, category := range categories {
		groups = append(groups, settingsGroup{
			id:          category.ID,
			title:       category.Title,
			parent:      category.Parent,
			description: category.Description,
			keys:        byID[category.ID],
		})
	}
	return groups
}

func settingsGroupByID(id string) (settingsGroup, bool) {
	for _, group := range settingsGroups {
		if group.id == id {
			return group, true
		}
	}
	return settingsGroup{}, false
}

func settingsGroupChildren(parent string) []settingsGroup {
	var children []settingsGroup
	for _, group := range settingsGroups {
		if group.parent == parent {
			children = append(children, group)
		}
	}
	return children
}

func settingsGroupPath(id string) string {
	group, ok := settingsGroupByID(id)
	if !ok {
		return "Configuration"
	}
	var parts []string
	for ok {
		parts = append([]string{group.title}, parts...)
		if group.parent == "" {
			break
		}
		group, ok = settingsGroupByID(group.parent)
	}
	return "Configuration › " + strings.Join(parts, " › ")
}

type UI struct {
	agent         *agent.Agent
	cfg           config.Config
	taskScheduler *scheduler.Scheduler
	col           colors

	lines           []message
	input           []rune
	cursor          int
	killBuffer      string
	verticalGoalCol int
	verticalGoalSet bool

	history      promptHistory
	scrollTop    int
	followBottom bool
	undoStack    []string
	redoStack    []string

	working               bool
	requestGeneration     uint64
	interrupting          bool
	cancel                context.CancelFunc
	status                string
	ticker                *time.Ticker
	lastCtrlC             time.Time
	interruptStarted      time.Time
	interruptWarningShown bool

	requestStarted      time.Time
	requestUsageStart   tokenusage.Totals
	requestStatusActive bool
	requestStatusDrawn  bool
	requestStatusFrame  int

	completionActive         bool
	completionIndex          int
	completionOffset         int
	completionSessionCommand string
	completionSessionEntries []session.Entry
	completionSessionLoaded  bool

	overlay         *overlay
	configEdit      *settingEdit
	approval        *approvalRequest
	pendingRole     *agent.RoleDefinition
	toolCommands    map[string]string
	inputReader     *pausableTerminalInput
	terminalHandoff bool
	deferredEvents  []uiEvent

	schedulerDraft     *scheduleDraft
	schedulerEventName string
	selectedScheduleID string

	events       chan uiEvent
	streamNotify chan struct{}
	streamChunks []string
	keys         chan string
	resize       chan os.Signal

	showStatus      bool
	title           bool
	mouseMode       bool
	trajectory      bool
	detailsFolded   bool
	altScreenActive bool
	exit            bool

	modelOptions         []gemini.ModelOption
	modelLoading         bool
	modelOptionsLoadedAt time.Time
	modelOptionsProvider string
	pendingOverlayParent *overlay
	streaming            bool
	lineMode             bool
	spinnerFrame         int
	spinnerVisible       bool
	streamStarted        bool
	streamLastByte       byte
	raw                  rawState
	termCols             int
	termRows             int
	streamMu             sync.Mutex
	streamBufMu          sync.Mutex
	streamBuf            strings.Builder
	streamText           strings.Builder
	thoughtBuf           strings.Builder
	thoughtPending       bool
	lineMarkdown         *markdownStreamState
	lineOverlayRows      int
	promptRowsRendered   int
	promptCursorRow      int
	promptLineWidths     []int
	promptCursorLine     int
	promptCursorColumn   int

	visualCache          []message
	visualCacheCols      int
	visualCacheLines     int
	visualCacheLastStart int
	visualCacheLastText  string
	visualCacheLastKind  string
	visualCacheWorking   bool
	visualCacheStatus    string
	visualCacheFolded    bool
	visualCacheValid     bool
	showThoughtDetails   bool

	// lastFrame is the previous physical frame, used for row-diff writes.
	// Windows 7 classic console has no synchronized updates: clearing each
	// row before rewriting it produces a visible blank flash while streaming.
	lastFrame     []string
	lastFrameCols int
	lastFrameRows int
}

func New(a *agent.Agent, schedulers ...*scheduler.Scheduler) *UI {
	cfg := a.Config()
	var taskScheduler *scheduler.Scheduler
	if len(schedulers) > 0 {
		taskScheduler = schedulers[0]
	}
	u := &UI{
		agent:         a,
		cfg:           cfg,
		taskScheduler: taskScheduler,
		col:           newColors(cfg),
		events:        make(chan uiEvent, 64),
		streamNotify:  make(chan struct{}, 1),
		keys:          make(chan string, 32),
		resize:        make(chan os.Signal, 1),
		history:       newPromptHistory(nil),
		followBottom:  true,
		showStatus:    cfg.ShowStatus,
		title:         true,
		mouseMode:     cfg.MouseMode,
		lineMode:      true,
		trajectory:    cfg.Trajectory,
		detailsFolded: true,
		toolCommands:  make(map[string]string),
	}
	if taskScheduler != nil {
		taskScheduler.SetApprovalHandler(u.confirmScheduledOperation)
	}
	a.SetConfirm(u.confirm)
	a.SetConfirmContext(u.confirmContext)
	a.SetEventSink(u.agentEvent)
	sort.Strings(commandNames)
	u.restoreChatHistory()
	return u
}

func (u *UI) restoreChatHistory() {
	u.lines = nil
	for _, entry := range u.agent.ChatMessages() {
		switch entry.Kind {
		case "tool_call":
			mark, kind := "✓", "success"
			if !entry.OK {
				mark, kind = "✗", "error"
			}
			command := entry.ShellCommand()
			if entry.Tool == "shell" {
				if command != "" {
					u.lines = append(u.lines, message{"shell", "$ " + sanitizeTerminalText(command, true)})
				}
				if u.cfg.VerboseTools {
					if output := strings.TrimRight(sanitizeTerminalText(entry.Output, false), "\r\n"); output != "" {
						u.addBlock("", output, "tool-output")
					} else if !entry.OK {
						u.lines = append(u.lines, message{"error", "shell command failed"})
					}
				}
				continue
			}
			label := entry.Tool
			if entry.Target != "" && command == "" {
				label += "  " + entry.Target
			}
			if entry.DurationMS > 0 {
				label += fmt.Sprintf("  (%d ms)", entry.DurationMS)
			}
			if command != "" {
				u.lines = append(u.lines, message{"shell", "$ " + sanitizeTerminalText(command, true)})
			}
			u.lines = append(u.lines, message{kind, mark + " " + label})
			if entry.Arguments != "" {
				u.lines = append(u.lines, message{"dim", "  args: " + entry.Arguments})
			}
			if u.cfg.VerboseTools && u.trajectory && strings.TrimSpace(entry.Output) != "" {
				u.addBlock("", entry.Output, "tool-output")
			}
		case "tool_approval":
			label := entry.Decision + " " + entry.Tool
			if entry.Target != "" {
				label += "  " + entry.Target
			}
			u.lines = append(u.lines, message{"info", "⚑ " + label})
		case "team_phase":
			if strings.TrimSpace(entry.Content) != "" {
				u.lines = append(u.lines, message{"info", entry.Content})
			}
		case "team_worker":
			label := "Worker " + entry.WorkerID
			if entry.WorkerRole != "" {
				label += " · " + entry.WorkerRole
			}
			label += " · " + entry.WorkerStatus
			u.lines = append(u.lines, message{"info", label})
			if strings.TrimSpace(entry.WorkerTask) != "" {
				u.lines = append(u.lines, message{"dim", "  task: " + entry.WorkerTask})
			}
			if strings.TrimSpace(entry.Output) != "" {
				u.addBlock("  ↳ worker summary", entry.Output, "tool-output")
			}
		default:
			switch entry.Role {
			case "user":
				u.lines = append(u.lines, message{"user", entry.Content})
			case "model":
				if strings.TrimSpace(entry.Content) != "" {
					u.lines = append(u.lines, message{"agent", entry.Content})
				}
			}
		}
	}
	u.scrollTop = 0
	u.followBottom = true
	u.streamText.Reset()
	u.streamStarted = false
	u.visualCacheValid = false
}

func IsTerminal() bool {
	return fsutil.IsTerminalFile(os.Stdin)
}

func (u *UI) Run(ctx context.Context) error {
	state, err := rawMode()
	if err != nil {
		return err
	}
	u.raw = state
	restoreConsoleOutput, err := installWindowsConsoleOutput()
	if err != nil {
		u.raw.restore()
		return fmt.Errorf("initialize Windows console output: %w", err)
	}
	defer restoreConsoleOutput()
	inputReader, err := newPausableTerminalInput(os.Stdin)
	if err != nil {
		u.raw.restore()
		return fmt.Errorf("initialize terminal input reader: %w", err)
	}
	u.inputReader = inputReader
	defer func() {
		_ = inputReader.Close()
		u.inputReader = nil
	}()
	if !u.lineMode {
		setBracketedPaste(true)
		setEnhancedKeyboard(true)
	}
	u.refreshTerminalSize()
	u.lineMode = lineModeForTerminal(runtime.GOOS, os.Getenv("TERM"))
	u.applyTerminalMode()
	fmt.Print("\x1b[?25h\x1b[0m")
	u.setTitle()

	stopResize := watchTerminalResize(u.resize)
	defer stopResize()
	defer func() {
		setBracketedPaste(false)
		setEnhancedKeyboard(false)
		if u.cancel != nil {
			u.cancel()
		}
		if u.approval != nil {
			select {
			case u.approval.reply <- tools.ApprovalDeny:
			default:
			}
		}
		u.agent.SetTextSink(nil)
		u.agent.SetEventSink(nil)
		u.streamMu.Lock()
		fmt.Print("\r\x1b[2K\n\x1b[?25h\x1b[0m")
		u.streamMu.Unlock()
		disableMouseReporting()
		if u.altScreenActive {
			leaveAltScreen()
			u.altScreenActive = false
		}
		u.raw.restore()
	}()

	if prompts, err := session.RecentPrompts(200); err == nil {
		u.history = newPromptHistory(prompts)
	}

	if u.lineMode {
		u.termWrite(u.paint("info", "agy-open  ·  terminal agent") + "\n")
		u.termWrite(u.paint("dim", "workspace  "+u.agent.WorkspaceRoot()) + "\n")
		if u.cfg.ShowTips {
			u.termWrite(u.paint("hint", "scrollback mode · terminal owns output history · /config opens settings") + "\n")
			u.termWrite(u.paint("hint", "Ctrl+J inserts a newline · Ctrl+G edits the prompt in an external editor · ! runs an interactive shell") + "\n")
		}
		u.printPrompt()
	} else {
		u.render()
	}

	go u.keyLoop()
	ticker := time.NewTicker(u.animationSpeed())
	u.ticker = ticker
	defer func() {
		ticker.Stop()
		u.ticker = nil
	}()

	for !u.exit {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case key := <-u.keys:
			u.handleKey(ctx, key)
		case ev := <-u.events:
			u.handleEvent(ev)
		case <-u.streamNotify:
			if effectiveStreamingMode(u.cfg.StreamingMode) == "delta" {
				u.flushQueuedStreamDeltas()
			} else if u.flushStream() && !u.lineMode {
				u.render()
			}
		case <-ticker.C:
			u.warnIfInterruptStuck()
			u.animate()
		case <-u.resize:
			u.refreshTerminalSize()
			if !u.isTerminalHandedOff() {
				if u.lineMode {
					u.reflowPromptTracking(u.termCols)
					u.renderLinePrompt()
				} else {
					u.render()
				}
			}
		}
	}

	return nil
}

type terminalRuneReader interface {
	ReadRune() (rune, int, error)
}

type timedTerminalRuneReader interface {
	ReadRuneTimeout(time.Duration) (rune, int, error)
}

type runeReadResult struct {
	value rune
	size  int
	err   error
}

// asyncTerminalRuneReader lets the key decoder distinguish a standalone Escape
// press from the start of an ANSI key sequence. A plain bufio.Reader cannot do
// that because its second ReadRune blocks forever when Escape is pressed alone.
type asyncTerminalRuneReader struct {
	results chan runeReadResult
}

func newAsyncTerminalRuneReader(input io.Reader) *asyncTerminalRuneReader {
	r := &asyncTerminalRuneReader{results: make(chan runeReadResult, 64)}
	go func() {
		reader := bufio.NewReaderSize(input, 4096)
		defer close(r.results)
		for {
			value, size, err := reader.ReadRune()
			r.results <- runeReadResult{value: value, size: size, err: err}
			if err != nil {
				return
			}
		}
	}()
	return r
}

func (r *asyncTerminalRuneReader) ReadRune() (rune, int, error) {
	result, ok := <-r.results
	if !ok {
		return 0, 0, io.EOF
	}
	return result.value, result.size, result.err
}

func (r *asyncTerminalRuneReader) ReadRuneTimeout(timeout time.Duration) (rune, int, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result, ok := <-r.results:
		if !ok {
			return 0, 0, io.EOF
		}
		return result.value, result.size, result.err
	case <-timer.C:
		return 0, 0, errKeyReadTimeout
	}
}

var errKeyReadTimeout = errors.New("terminal key sequence timed out")

func readRuneTimeout(r terminalRuneReader, timeout time.Duration) (rune, int, error) {
	if timed, ok := r.(timedTerminalRuneReader); ok {
		return timed.ReadRuneTimeout(timeout)
	}
	return r.ReadRune()
}

func (u *UI) keyLoop() {
	var input io.Reader = os.Stdin
	if u.inputReader != nil {
		input = u.inputReader
	}
	r := newAsyncTerminalRuneReader(input)
	for {
		key, err := readKey(r)
		if err != nil {
			u.keys <- "EOF"
			return
		}
		u.keys <- key
	}
}

func (u *UI) handleKey(ctx context.Context, key string) {
	key = config.ResolveHotkey(u.cfg, key)
	if key == "HOTKEY-UNBOUND" {
		return
	}
	if key != "UP" && key != "DOWN" {
		u.verticalGoalSet = false
	}
	if u.handlePastedKey(key) {
		return
	}
	if u.lineMode {
		u.handleLineKey(ctx, key)
		return
	}
	cols, _ := u.terminalSize()
	beforePromptRows := u.promptRows(cols)
	beforeCompletionRows := u.completionRows()
	beforeCompletionIndex := u.completionIndex
	beforeCompletionOffset := u.completionOffset
	beforeOverlay := u.overlay != nil
	beforeLineCount := len(u.lines)
	beforeWorking := u.working
	beforeScrollTop := u.scrollTop
	beforeFollowBottom := u.followBottom
	beforeDetailsFolded := u.detailsFolded

	if key == "EOF" {
		u.exit = true
		return
	}
	if u.configEdit != nil {
		u.handleConfigEditKey(key)
		if !u.lineMode {
			u.render()
		}
		return
	}
	if u.approval != nil {
		u.handleApproval(key)
		return
	}
	if u.overlay != nil {
		u.handleOverlay(ctx, key)
		return
	}

	switch key {
	case "ENTER":
		u.submitOnEnter(ctx)
	case "CTRL-J", "SHIFT-ENTER":
		u.insertNewline()
	case "ALT-P":
		u.openQuickActions()
	case "TAB":
		if !u.tryAcceptCompletion() {
			u.complete()
		}
	case "UP", "DOWN", "CTRL-P", "CTRL-N":
		u.handlePromptNavigation(key)
	case "LEFT", "CTRL-B":
		if u.cursor > 0 {
			u.cursor--
		}
	case "RIGHT", "CTRL-F":
		if u.cursor < len(u.input) {
			u.cursor++
		}
	case "CTRL-A":
		start, _ := currentLineBounds(u.input, u.cursor)
		u.cursor = start
		u.updateCompletion()
	case "HOME":
		if u.completionActive {
			u.moveCompletionTo(0)
		} else {
			start, _ := currentLineBounds(u.input, u.cursor)
			u.cursor = start
			u.updateCompletion()
		}
	case "CTRL-E":
		_, end := currentLineBounds(u.input, u.cursor)
		u.cursor = end
		u.updateCompletion()
	case "END":
		if u.completionActive {
			u.moveCompletionTo(len(u.completionMatches()) - 1)
		} else {
			_, end := currentLineBounds(u.input, u.cursor)
			u.cursor = end
			u.updateCompletion()
		}
	case "BACKSPACE", "CTRL-H":
		// Editing stays live while a task runs so a steering draft can be fixed.
		u.history.edit()
		u.saveUndo()
		u.deleteBackward()
		u.updateCompletion()
	case "CTRL-D":
		if len(u.input) == 0 {
			if !u.working {
				u.exit = true
				return
			}
			return
		}
		u.history.edit()
		u.saveUndo()
		u.deleteForward()
		u.updateCompletion()
	case "CTRL-W":
		u.killWordBackward()
	case "CTRL-U":
		u.killToLineStart()
	case "CTRL-K":
		u.killToLineEnd()
	case "CTRL-L":
		u.followBottom = true
		u.scrollTop = 0
	case "PUP":
		if u.completionActive {
			u.pageCompletion(-1)
		} else {
			u.scrollOutput(-max(1, u.visibleRows()/2))
		}
	case "PDOWN":
		if u.completionActive {
			u.pageCompletion(1)
		} else {
			u.scrollOutput(max(1, u.visibleRows()/2))
		}
	case "MOUSE-UP":
		u.scrollOutput(-max(1, u.visibleRows()/2))
	case "MOUSE-DOWN":
		u.scrollOutput(max(1, u.visibleRows()/2))
	case "MOUSE-IGNORE":
		// Ignore mouse press/release/motion.
	case "CTRL-C":
		u.ctrlC()
	case "ESC":
		u.completionActive = false
		u.completionOffset = 0
		u.overlay = nil
	case "ALT-B":
		u.moveWordBackward()
	case "ALT-F":
		u.moveWordForward()
	case "ALT-D":
		u.killWordForward()
	case "ALT-BACKSPACE":
		u.killWordBackward()
	case "ALT-Z":
		u.undo()
	case "ALT-Y":
		u.redo()
	case "CTRL-V":
		u.paste()
	case "CTRL-G":
		if !u.working {
			u.openEditor()
		}
	case "CTRL-S":
		u.mouseMode = !u.mouseMode
		u.cfg.MouseMode = u.mouseMode
		setMouseReporting(u.mouseMode)
		u.persistConfig()
	case "CTRL-O":
		u.openShell()
	case "TOGGLE-DETAILS":
		u.toggleDetails()
	case "ALT-O":
		u.trajectory = !u.trajectory
		u.cfg.Trajectory = u.trajectory
		u.persistConfig()
	case "CTRL-R":
		if !u.working {
			u.showDiff()
		}
	case "CTRL-Y":
		u.yank()
	case "CTRL-T":
		u.transposeCharacters()
	case "SHIFT-TAB":
		if !u.working {
			u.cyclePermission()
		}
	default:
		if strings.HasPrefix(key, "RUNE:") {
			r := []rune(strings.TrimPrefix(key, "RUNE:"))
			if len(r) == 1 {
				u.history.edit()
				u.saveUndo()
				u.input = append(u.input[:u.cursor], append(r, u.input[u.cursor:]...)...)
				u.cursor++
				u.updateCompletion()
			}
		}
	}

	full := beforePromptRows != u.promptRows(cols) ||
		beforeCompletionRows != u.completionRows() ||
		beforeCompletionIndex != u.completionIndex ||
		beforeCompletionOffset != u.completionOffset ||
		beforeOverlay != (u.overlay != nil) ||
		beforeLineCount != len(u.lines) ||
		beforeWorking != u.working ||
		beforeScrollTop != u.scrollTop ||
		beforeFollowBottom != u.followBottom ||
		beforeDetailsFolded != u.detailsFolded ||
		key == "CTRL-L"

	if full {
		u.render()
	} else {
		u.renderPromptOnly(cols)
	}
}

func (u *UI) handleLineKey(ctx context.Context, key string) {
	if u.configEdit != nil {
		u.handleConfigEditKey(key)
		return
	}
	if u.overlay != nil {
		u.handleLineOverlay(ctx, key)
		return
	}
	if u.approval != nil {
		u.handleApproval(key)
		return
	}
	switch key {
	case "EOF":
		u.exit = true
		return
	case "ENTER":
		u.submitOnEnter(ctx)
	case "CTRL-J", "SHIFT-ENTER":
		u.insertNewline()
	case "ALT-P":
		u.openQuickActions()
	case "TAB":
		if !u.tryAcceptCompletion() {
			u.complete()
		}
	case "UP", "DOWN", "CTRL-P", "CTRL-N":
		u.handlePromptNavigation(key)
	case "LEFT", "CTRL-B":
		if u.cursor > 0 {
			u.cursor--
		}
	case "RIGHT", "CTRL-F":
		if u.cursor < len(u.input) {
			u.cursor++
		}
	case "CTRL-A":
		start, _ := currentLineBounds(u.input, u.cursor)
		u.cursor = start
		u.updateCompletion()
	case "HOME":
		if u.completionActive {
			u.moveCompletionTo(0)
		} else {
			start, _ := currentLineBounds(u.input, u.cursor)
			u.cursor = start
			u.updateCompletion()
		}
	case "CTRL-E":
		_, end := currentLineBounds(u.input, u.cursor)
		u.cursor = end
		u.updateCompletion()
	case "END":
		if u.completionActive {
			u.moveCompletionTo(len(u.completionMatches()) - 1)
		} else {
			_, end := currentLineBounds(u.input, u.cursor)
			u.cursor = end
			u.updateCompletion()
		}
	case "BACKSPACE", "CTRL-H":
		// Editing stays live while a task runs so a steering draft can be fixed.
		u.history.edit()
		u.saveUndo()
		u.deleteBackward()
		u.updateCompletion()
	case "CTRL-D":
		if len(u.input) == 0 {
			if !u.working {
				u.exit = true
				return
			}
			return
		}
		u.history.edit()
		u.saveUndo()
		u.deleteForward()
		u.updateCompletion()
	case "CTRL-W":
		u.killWordBackward()
	case "CTRL-U":
		u.killToLineStart()
	case "CTRL-K":
		u.killToLineEnd()
	case "CTRL-C":
		u.ctrlC()
	case "ESC":
		u.completionActive = false
		u.completionOffset = 0
	case "CTRL-L":
		u.clearLineScreen()
	case "PUP":
		if u.completionActive {
			u.pageCompletion(-1)
		}
	case "PDOWN":
		if u.completionActive {
			u.pageCompletion(1)
		}
	case "MOUSE-UP", "MOUSE-DOWN", "MOUSE-IGNORE":
		// Terminal scrollback owns output history and mouse selection.
	case "CTRL-S":
		// Deliberately keep mouse reporting disabled in scrollback mode.
	case "ALT-B":
		u.moveWordBackward()
	case "ALT-F":
		u.moveWordForward()
	case "ALT-D":
		u.killWordForward()
	case "ALT-BACKSPACE":
		u.killWordBackward()
	case "ALT-Z":
		u.undo()
	case "ALT-Y":
		u.redo()
	case "CTRL-V":
		u.paste()
	case "CTRL-G":
		if !u.working {
			u.openEditor()
		}
	case "CTRL-O":
		u.openShell()
	case "TOGGLE-DETAILS":
		u.toggleDetails()
	case "ALT-O":
		u.trajectory = !u.trajectory
		u.cfg.Trajectory = u.trajectory
		u.persistConfig()
	case "CTRL-R":
		if !u.working {
			u.showDiff()
		}
	case "CTRL-Y":
		u.yank()
	case "CTRL-T":
		u.transposeCharacters()
	case "SHIFT-TAB":
		if !u.working {
			u.cyclePermission()
		}
	default:
		// Typing stays possible while a task runs so the user can draft a
		// steering message; Enter queues it for the active run.
		if strings.HasPrefix(key, "RUNE:") {
			r := []rune(strings.TrimPrefix(key, "RUNE:"))
			if len(r) == 1 {
				u.history.edit()
				u.saveUndo()
				u.input = append(u.input[:u.cursor], append(r, u.input[u.cursor:]...)...)
				u.cursor++
				u.updateCompletion()
			}
		}
	}
	if u.overlay != nil {
		if !u.working && u.lineOverlayRows == 0 {
			u.clearPrompt()
			u.renderLineOverlay()
		}
		return
	}
	if !u.exit && !u.working {
		u.renderLinePrompt()
	} else if !u.exit && u.completionActive {
		u.renderLinePrompt()
	}
}

func (u *UI) ctrlC() {
	now := time.Now()
	if u.working {
		if u.interrupting {
			return
		}
		u.interrupting = true
		u.interruptStarted = now
		u.interruptWarningShown = false
		if u.cancel != nil {
			u.cancel()
		}
		u.status = "Interrupting"
		if u.requestStatusActive {
			u.streamMu.Lock()
			u.finishRequestStatusLocked()
			u.streamMu.Unlock()
		}
		u.clearSpinner()
		if u.lineMode {
			u.termWrite(u.paint("warning", "Interrupting; waiting for the active operation to stop.") + "\n")
		} else {
			u.lines = append(u.lines, message{"warning", "Interrupting; waiting for the active operation to stop."})
		}
		if u.approval != nil {
			select {
			case u.approval.reply <- tools.ApprovalDeny:
			default:
			}
			u.approval = nil
		}
		return
	}
	if !u.lastCtrlC.IsZero() && now.Sub(u.lastCtrlC) < 900*time.Millisecond {
		u.exit = true
		return
	}
	u.lastCtrlC = now
	if len(u.input) > 0 {
		u.input = nil
		u.cursor = 0
		u.completionActive = false
		if u.lineMode {
			u.renderLinePrompt()
		} else {
			u.lines = append(u.lines, message{"hint", "Prompt cleared. Press Ctrl+C again to exit."})
		}
	} else {
		if u.lineMode {
			u.clearPrompt()
			u.termWrite(u.paint("hint", "Press Ctrl+C again to exit.") + "\n")
			u.printPrompt()
		} else {
			u.lines = append(u.lines, message{"hint", "Press Ctrl+C again to exit."})
		}
	}
}

func (u *UI) submitOnEnter(ctx context.Context) {
	if u.completionActive && (u.completionIsCommandToken() || u.completionIsModelArgument()) {
		u.tryAcceptCompletion()
	}
	if !u.working {
		u.submit(ctx)
		return
	}
	// Steering: Enter while a task runs queues the message for the active
	// run instead of being silently dropped.
	u.steerCurrentInput()
}

func (u *UI) submit(ctx context.Context) {
	text := string(u.input)
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	u.history.add(text)
	u.history.reset()
	u.input = nil
	u.cursor = 0
	u.completionActive = false
	u.resetSessionCompletionCache()

	if strings.HasPrefix(text, "/") {
		u.command(text, ctx)
		return
	}
	if strings.HasPrefix(text, "!") {
		u.startShell(ctx, strings.TrimSpace(strings.TrimPrefix(text, "!")))
		return
	}
	u.startAgent(ctx, text)
}

func (u *UI) handlePastedKey(key string) bool {
	if strings.HasPrefix(key, "PASTE:") {
		if u.overlay != nil || u.approval != nil {
			return true
		}
		u.insertPastedText(strings.TrimPrefix(key, "PASTE:"))
		if !u.working {
			if u.lineMode {
				u.renderLinePrompt()
			} else {
				u.render()
			}
		}
		return true
	}
	if strings.HasPrefix(key, "PASTE_ERROR:") {
		u.notifyMessage("error", strings.TrimPrefix(key, "PASTE_ERROR:"))
		if !u.lineMode {
			u.render()
		}
		return true
	}
	return false
}

func normalizePastedText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Map(func(r rune) rune {
		if r == 0 || (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			return -1
		}
		return r
	}, text)
}

func (u *UI) insertPastedText(text string) {
	text = normalizePastedText(text)
	if text == "" {
		return
	}
	if u.configEdit == nil {
		u.history.edit()
	}
	u.saveUndo()
	inserted := []rune(text)
	cursor := clamp(u.cursor, 0, len(u.input))
	u.input = append(u.input[:cursor], append(inserted, u.input[cursor:]...)...)
	u.cursor = cursor + len(inserted)
	u.completionActive = false
}

func (u *UI) startAgent(parent context.Context, prompt string) {
	u.requestGeneration++
	requestGeneration := u.requestGeneration
	streamMode := effectiveStreamingMode(u.cfg.StreamingMode)
	u.lines = append(u.lines, message{"user", prompt})
	u.interrupting = false
	u.interruptStarted = time.Time{}
	u.interruptWarningShown = false
	u.working = true
	u.streaming = streamMode != "off"
	u.status = "Thinking"
	u.spinnerFrame = 0
	u.spinnerVisible = false
	u.streamStarted = false
	u.streamLastByte = 0
	u.lineMarkdown = nil
	if streamMode == "line" {
		u.lineMarkdown = &markdownStreamState{}
	}
	u.streamText.Reset()
	u.streamBufMu.Lock()
	u.streamBuf.Reset()
	u.streamChunks = nil
	u.streamBufMu.Unlock()
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.paint("user", "› "+displayPrompt(prompt)) + "\n")
	} else {
		u.visualCacheValid = false
	}
	_, u.requestUsageStart = u.agent.ProviderUsageSummary()
	u.requestStarted = time.Now()
	u.requestStatusDrawn = false
	u.requestStatusFrame = 0
	u.requestStatusActive = u.showStatus
	if u.requestStatusActive {
		u.streamLastByte = '\n'
	}
	if u.lineMode {
		u.printSpinner()
	} else {
		u.render()
	}

	runCtx, cancel := context.WithCancel(parent)
	u.cancel = cancel
	u.agent.SetTextSink(nil)
	if streamMode != "off" {
		u.agent.SetTextSink(func(s string) {
			u.receiveStreamChunk(s)
		})
	}

	go func() {
		var out bytes.Buffer
		err := u.agent.RunPrompt(runCtx, prompt, &out)
		u.events <- uiEvent{kind: "done", requestGeneration: requestGeneration, text: out.String(), output: errorText(err), ok: err == nil}
	}()
}

func (u *UI) startRoleGeneration(parent context.Context, description string) {
	u.requestGeneration++
	requestGeneration := u.requestGeneration
	description = strings.TrimSpace(description)
	if description == "" {
		u.notifyMessage("error", "usage: /agent create <description>")
		return
	}
	if u.working {
		u.notifyMessage("error", "another operation is already running")
		return
	}
	u.interrupting = false
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	u.cancel = cancel
	u.working = true
	u.status = "Generating agent role"
	u.streaming = false
	if u.lineMode {
		u.clearPrompt()
		u.printSpinner()
	} else {
		u.render()
	}
	go func() {
		role, err := u.agent.GenerateRole(ctx, description)
		ev := uiEvent{kind: "role_generated", requestGeneration: requestGeneration, ok: err == nil, text: errorText(err)}
		if err == nil {
			ev.role = &role
		}
		u.events <- ev
	}()
}

func (u *UI) finishGeneratedRole(ev uiEvent) {
	u.interrupting = false
	u.working = false
	if u.cancel != nil {
		u.cancel()
		u.cancel = nil
	}
	u.status = ""
	if !ev.ok || ev.role == nil {
		messageText := strings.TrimSpace(ev.text)
		if messageText == "" {
			messageText = "agent role generation failed"
		}
		u.notifyMessage("error", messageText)
		if !u.lineMode {
			u.render()
		}
		return
	}
	role := *ev.role
	u.pendingRole = &role
	preview, err := json.MarshalIndent(role, "", "  ")
	if err != nil {
		u.pendingRole = nil
		u.notifyMessage("error", "could not format generated role: "+err.Error())
		if !u.lineMode {
			u.render()
		}
		return
	}
	if u.lineMode {
		u.clearSpinner()
		u.termWrite(u.paint("info", "Generated agent role preview: "+role.Name) + "\n")
		for _, line := range strings.Split(string(preview), "\n") {
			u.termWrite(u.paint("dim", line) + "\n")
		}
	} else {
		u.addBlock("Generated agent role preview: "+role.Name, string(preview), "info")
	}
	u.overlay = &overlay{
		title:  "Save generated role?",
		items:  []string{"Save " + role.Name, "Discard"},
		values: []string{"save", "discard"},
		kind:   "generated-role",
		footer: "Review the JSON above · Enter confirm · Esc discard",
	}
	if u.lineMode {
		u.clearPrompt()
		u.renderLineOverlay()
	} else {
		u.render()
	}
}

func (u *UI) saveGeneratedRole() {
	if u.pendingRole == nil {
		u.overlay = nil
		u.notifyMessage("error", "no generated role is pending review")
		return
	}
	role := *u.pendingRole
	if err := u.agent.SaveRole(role); err != nil {
		u.overlay = nil
		u.pendingRole = nil
		u.notifyMessage("error", err.Error())
		return
	}
	u.pendingRole = nil
	u.overlay = nil
	u.notifyMessage("success", "Created agent role: "+role.Name+" (available in /agent)")
}

func (u *UI) discardGeneratedRole() {
	u.pendingRole = nil
	u.overlay = nil
	u.notifyMessage("info", "Generated role discarded")
}

func (u *UI) startTeamwork(parent context.Context, task string) {
	u.startTeamworkMode(parent, "run", task)
}

func agentEventToUIEvent(e agent.Event) uiEvent {
	command := e.Command
	if e.Tool == "shell" && strings.TrimSpace(command) == "" {
		command = e.Target
	}
	return uiEvent{
		runGeneration: e.RunGeneration,
		kind:          e.Kind, tool: e.Tool, target: e.Target, command: command, callID: e.CallID,
		arguments: e.Arguments, output: e.Output, ok: e.OK,
		exitCode: e.ExitCode, hasExitCode: e.HasExitCode, at: e.At, duration: e.Duration,
		workerID: e.WorkerID, workerRole: e.WorkerRole,
		workerTask: e.WorkerTask, workerStatus: e.WorkerStatus,
	}
}

func (u *UI) agentEvent(e agent.Event) {
	if e.RunGeneration != 0 && u.agent != nil && e.RunGeneration != u.agent.RunGeneration() {
		return
	}
	if u.taskScheduler != nil && e.Kind == "tool_end" && e.Tool == "shell" && e.HasExitCode {
		process := scheduler.ProcessName(e.Command)
		payload := fmt.Sprintf("process=%s exit_code=%d command=%s", process, e.ExitCode, e.Command)
		u.taskScheduler.NotifyProcessExit(process, e.ExitCode)
		u.taskScheduler.PublishEvent("process.exit", payload)
		u.taskScheduler.PublishEvent("shell.exit", payload)
	}
	u.events <- agentEventToUIEvent(e)
}

func (u *UI) confirm(action, target string) tools.ApprovalDecision {
	req := &approvalRequest{action: action, target: target, reply: make(chan tools.ApprovalDecision, 1)}
	u.events <- uiEvent{kind: "approval", approval: req}
	return <-req.reply
}

func (u *UI) confirmContext(ctx context.Context, action, target string) tools.ApprovalDecision {
	if ctx == nil {
		ctx = context.Background()
	}
	req := &approvalRequest{
		action: action, target: target, reply: make(chan tools.ApprovalDecision, 1), ctx: ctx,
	}
	runGeneration := uint64(0)
	if u.agent != nil {
		runGeneration = u.agent.RunGeneration()
	}
	select {
	case u.events <- uiEvent{kind: "approval", approval: req, runGeneration: runGeneration}:
	case <-ctx.Done():
		return tools.ApprovalDeny
	}
	select {
	case decision := <-req.reply:
		if ctx.Err() != nil {
			return tools.ApprovalDeny
		}
		return decision
	case <-ctx.Done():
		return tools.ApprovalDeny
	}
}

func (u *UI) confirmScheduledOperation(ctx context.Context, action, target string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	req := &approvalRequest{
		action:    action,
		target:    target,
		reply:     make(chan tools.ApprovalDecision, 1),
		ctx:       ctx,
		scheduled: true,
	}
	select {
	case u.events <- uiEvent{kind: "approval", approval: req}:
	case <-ctx.Done():
		return false
	}
	select {
	case decision := <-req.reply:
		return decision != tools.ApprovalDeny
	case <-ctx.Done():
		return false
	}
}

func (u *UI) setPendingApproval(req *approvalRequest) bool {
	if req == nil {
		return false
	}
	if req.ctx != nil {
		select {
		case <-req.ctx.Done():
			select {
			case req.reply <- tools.ApprovalDeny:
			default:
			}
			return false
		default:
		}
	}
	u.approval = req
	return true
}

// receiveStreamChunk keeps delta mode at provider-chunk granularity in
// scrollback mode. Line mode stays queued so its Markdown renderer can finish
// complete lines before writing them to the terminal.
func (u *UI) receiveStreamChunk(chunk string) {
	if chunk == "" {
		return
	}
	if effectiveStreamingMode(u.cfg.StreamingMode) == "delta" {
		u.streamBufMu.Lock()
		u.streamChunks = append(u.streamChunks, chunk)
		u.streamBufMu.Unlock()
	} else {
		u.streamBufMu.Lock()
		_, _ = u.streamBuf.WriteString(chunk)
		u.streamBufMu.Unlock()
	}
	select {
	case u.streamNotify <- struct{}{}:
	default:
	}
}

func (u *UI) renderStreamDelta(chunk string) {
	if chunk == "" {
		return
	}
	u.appendStreamText(chunk)
	if !u.lineMode {
		u.render()
	}
}

func (u *UI) flushQueuedStreamDeltas() {
	u.streamBufMu.Lock()
	chunks := u.streamChunks
	u.streamChunks = nil
	u.streamBufMu.Unlock()
	for _, chunk := range chunks {
		u.renderStreamDelta(chunk)
	}
}

func (u *UI) takeStreamText() string {
	u.streamBufMu.Lock()
	defer u.streamBufMu.Unlock()
	if u.streamBuf.Len() == 0 {
		return ""
	}
	text := u.streamBuf.String()
	u.streamBuf.Reset()
	return text
}

func (u *UI) flushStream() bool {
	if u.interrupting {
		u.streamBufMu.Lock()
		u.streamBuf.Reset()
		u.streamBufMu.Unlock()
		return false
	}
	if u.isTerminalHandedOff() {
		return false
	}
	text := u.takeStreamText()
	if text == "" {
		return false
	}
	u.appendStreamText(text)
	return true
}

func effectiveStreamingMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "off", "line", "delta":
		return mode
	default:
		return "line"
	}
}

// bufferThoughtDelta accumulates streamed thought-summary deltas so a turn's
// reasoning renders as a single dimmed block once it is flushed, instead of
// one row per provider delta.
func (u *UI) bufferThoughtDelta(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	u.thoughtBuf.WriteString(text)
	u.thoughtPending = true
	u.status = "Thinking"
}

// flushThoughtBlock renders the buffered thought summary when the turn moves
// on (answer text, a tool call, or completion) and resets the buffer. Partial
// thoughts are dropped on interrupt, matching the answer-stream behavior.
func (u *UI) flushThoughtBlock() {
	if !u.thoughtPending {
		return
	}
	u.thoughtPending = false
	text := strings.TrimSpace(u.thoughtBuf.String())
	u.thoughtBuf.Reset()
	if text == "" || u.interrupting {
		return
	}
	if u.lineMode {
		u.clearSpinner()
		cols, _ := u.terminalSize()
		if u.detailsFolded {
			u.termWrite(u.paint("dim", foldedDetailSummary("thought-output", text)) + "\n")
		} else {
			var block strings.Builder
			for _, line := range wrapText("[thought] "+text, cols) {
				block.WriteString(line)
				block.WriteString("\n")
			}
			u.termWrite(u.paint("tool-output", block.String()))
		}
		return
	}
	if u.detailsFolded {
		// Folded mode must produce exactly one row; a separate heading row
		// would keep an always-visible label above the fold summary.
		u.lines = append(u.lines, message{"thought-output", text})
	} else {
		u.lines = append(u.lines,
			message{"thought-heading", "Thought summary"},
			message{"thought-output", text},
		)
	}
	u.visualCacheValid = false
}

// commitStreamText freezes the active answer stream into a transcript row.
// visualLines reads the accumulated u.streamText only while the last row is an
// agent-stream row, so appending any other row would silently blank the text.
func (u *UI) commitStreamText() {
	if u.lineMode || len(u.lines) == 0 || u.lines[len(u.lines)-1].kind != "agent-stream" {
		return
	}
	u.lines[len(u.lines)-1].text = strings.Clone(u.streamText.String())
	u.lines[len(u.lines)-1].kind = "agent"
	u.streamText.Reset()
	u.visualCacheValid = false
}

// appendStreamText writes one answer-text chunk. A buffered thought summary is
// flushed first so reasoning always renders before the answer it precedes,
// including when answer chunks arrive through streamNotify instead of u.events.
func (u *UI) appendStreamText(text string) {
	if u.interrupting || text == "" {
		return
	}
	mode := effectiveStreamingMode(u.cfg.StreamingMode)
	if mode == "off" {
		return
	}
	u.flushThoughtBlock()
	if u.lineMode {
		u.streamMu.Lock()
		defer u.streamMu.Unlock()
		if !u.requestStatusActive {
			u.streamLastByte = text[len(text)-1]
		}
		if u.terminalHandoff {
			u.streamBufMu.Lock()
			_, _ = u.streamBuf.WriteString(text)
			u.streamBufMu.Unlock()
			return
		}
		if u.spinnerVisible {
			fmt.Print("\r\x1b[2K")
			u.spinnerVisible = false
		}
		if mode == "delta" {
			rendered := sanitizeMarkdownSource(text)
			if rendered != "" {
				u.trackRequestStatusOutputLocked(rendered)
				_, _ = os.Stdout.Write([]byte(u.paint("agent-stream", rendered)))
				u.streamLastByte = rendered[len(rendered)-1]
				u.streamStarted = true
			}
			return
		}
		cols, _ := u.terminalSize()
		if u.lineMarkdown == nil {
			u.lineMarkdown = &markdownStreamState{}
		}
		rendered := u.lineMarkdown.Write(text, cols, u.col)
		if rendered != "" {
			u.trackRequestStatusOutputLocked(rendered)
			_, _ = os.Stdout.Write([]byte(u.paint("agent-stream", rendered)))
			u.streamLastByte = rendered[len(rendered)-1]
		}
		u.streamStarted = true
		return
	}
	if len(u.lines) == 0 || u.lines[len(u.lines)-1].kind != "agent-stream" {
		u.lines = append(u.lines, message{"agent-stream", ""})
		u.streamText.Reset()
	}
	_, _ = u.streamText.WriteString(sanitizeMarkdownSource(text))
	u.status = "Responding"
}

func (u *UI) finishStreamAttemptForRetry() {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	if u.lineMarkdown == nil {
		return
	}
	cols, _ := u.terminalSize()
	final := u.lineMarkdown.Finish(cols, u.col)
	if final != "" {
		u.trackRequestStatusOutputLocked(final)
		_, _ = os.Stdout.Write([]byte(u.paint("agent-stream", final)))
		u.streamLastByte = final[len(final)-1]
	}
	if u.streamStarted && u.streamLastByte != '\n' {
		u.trackRequestStatusOutputLocked("\n")
		_, _ = os.Stdout.Write([]byte("\n"))
		u.streamLastByte = '\n'
	}
	u.lineMarkdown = &markdownStreamState{}
}

func (u *UI) handleEvent(ev uiEvent) {
	if ev.requestGeneration != 0 && ev.requestGeneration != u.requestGeneration {
		return
	}
	if ev.runGeneration != 0 && u.agent != nil && ev.runGeneration != u.agent.RunGeneration() {
		if ev.approval != nil {
			select {
			case ev.approval.reply <- tools.ApprovalDeny:
			default:
			}
		}
		return
	}
	if ev.kind != "text_delta" {
		u.flushQueuedStreamDeltas()
	}
	// Thought deltas are buffered, not rendered: flushing on every thought event
	// printed each provider delta as its own block. Only a non-thought event
	// closes the thought block.
	if ev.kind != "thought" {
		u.flushThoughtBlock()
	}
	if ev.kind != "text_delta" && ev.kind != "done" {
		u.commitStreamText()
	}
	u.streamMu.Lock()
	if u.terminalHandoff {
		u.deferredEvents = append(u.deferredEvents, ev)
		u.streamMu.Unlock()
		return
	}
	u.streamMu.Unlock()
	if ev.kind == "stream_retry" {
		u.finishStreamAttemptForRetry()
	}
	ev = u.reconcileToolCommand(ev)
	if ev.kind == "role_generated" {
		u.finishGeneratedRole(ev)
		return
	}
	if u.lineMode {
		u.handleLineEvent(ev)
		return
	}
	switch ev.kind {
	case "text_delta":
		u.flushThoughtBlock()
		if ev.text != "" {
			u.appendStreamText(ev.text)
		}
	case "stream_retry", "stream_warning":
		if ev.output != "" {
			u.lines = append(u.lines, message{"warning", ev.output})
		}
		if ev.kind == "stream_retry" {
			u.status = "Retrying response"
		}
	case "steered":
		u.lines = append(u.lines, message{"user", ev.output})
		u.lines = append(u.lines, message{"info", "Steering message delivered to the running task."})
	case "thought":
		// Provider thought summaries stream as deltas; they are buffered and
		// rendered as one dimmed block when the turn moves on, never mixed into
		// the answer stream, and are excluded from model history. Return without
		// invalidating the visual cache so a long reasoning stream does not
		// trigger a full-screen redraw per delta.
		u.bufferThoughtDelta(ev.output)
		return
	case "tool_start":
		u.status = "Running " + toolDisplayName(ev.tool)
		kind := "tool"
		if ev.tool == "shell" {
			kind = "shell"
		}
		u.lines = append(u.lines, message{kind, u.toolStartLine(ev)})
	case "tool_end":
		u.status = "Thinking"
		if u.cfg.VerboseTools {
			if output := rawToolOutput(ev.output); output != "" {
				u.lines = append(u.lines, message{"tool-output", output})
			}
		}
		if kind, line := u.toolEndLine(ev); line != "" {
			u.lines = append(u.lines, message{kind, line})
		}
	case "team_phase":
		u.status = "Teamwork choreography"
		u.lines = append(u.lines, message{"info", "↳ " + sanitizeTerminalText(ev.workerTask, false)})
	case "worker_start":
		u.status = "Worker " + ev.workerID + " · " + ev.workerRole
		u.lines = append(u.lines, message{"tool", u.workerStartLine(ev)})
	case "worker_end":
		u.status = "Thinking"
		kind, line := u.workerEndLine(ev)
		u.lines = append(u.lines, message{kind, line})
		if strings.TrimSpace(ev.output) != "" {
			u.addBlock("  ↳ worker summary", u.formatToolOutput(ev.output), "tool-output")
		}
	case "approval":
		if u.setPendingApproval(ev.approval) {
			u.status = "Waiting for approval"
		}
	case "models":
		u.status = ""
		u.modelLoading = false
		if !ev.ok || len(ev.models) == 0 {
			u.lines = append(u.lines, message{"error", ev.text})
			parent := u.pendingOverlayParent
			u.pendingOverlayParent = nil
			u.restoreOverlay(parent)
			if u.lineMode && u.overlay != nil {
				u.renderLineOverlay()
			}
			break
		}
		u.modelOptions = ev.models
		u.modelOptionsLoadedAt = time.Now()
		u.modelOptionsProvider = u.cfg.ModelProvider
		parent := u.pendingOverlayParent
		u.pendingOverlayParent = nil
		u.overlay = newModelPickerOverlay(ev.models, u.cfg.ModelFilter(u.cfg.ModelProvider), u.cfg)
		u.overlay.parent = parent
		if u.lineMode {
			u.clearPrompt()
			u.renderLineOverlay()
		}
	case "mcp_status":
		u.lines = append(u.lines, message{"warning", ev.output})
	case "message":
		u.status = ""
		kind := "info"
		if !ev.ok {
			kind = "error"
		}
		u.lines = append(u.lines, message{kind, ev.text})
	case "shell_done":
		u.interrupting = false
		u.working = false
		u.cancel = nil
		u.status = ""
		if ev.command != "" {
			u.lines = append(u.lines, message{"shell", "$ " + sanitizeTerminalText(ev.command, false)})
		}
		if ev.ok {
			if s := strings.TrimSpace(ev.text); s != "" {
				u.addBlock("shell", s, "shell")
			}
		} else if ev.output != "" {
			u.lines = append(u.lines, message{"error", ev.output})
		}
	case "done":
		u.agent.SetTextSink(nil)
		u.flushStream()
		if u.lineMode && u.lineMarkdown != nil && !u.interrupting {
			u.streamMu.Lock()
			cols, _ := u.terminalSize()
			final := u.lineMarkdown.Finish(cols, u.col)
			if final != "" {
				u.trackRequestStatusOutputLocked(final)
				_, _ = os.Stdout.Write([]byte(u.paint("agent-stream", final)))
				u.streamLastByte = final[len(final)-1]
			}
			u.lineMarkdown = nil
			u.streamMu.Unlock()
		}
		u.working = false
		u.followBottom = true
		u.streaming = false
		u.cancel = nil
		u.interrupting = false
		u.status = ""
		streamed := len(u.lines) > 0 && u.lines[len(u.lines)-1].kind == "agent-stream"
		if streamed {
			u.lines[len(u.lines)-1].text = strings.Clone(u.streamText.String())
			u.streamText.Reset()
			if ev.ok {
				u.lines[len(u.lines)-1].kind = "agent"
			}
		} else if ev.ok {
			if s := strings.TrimSpace(ev.text); s != "" {
				u.addBlock("agy", s, "agent")
			}
		}
		// A model can stream partial text and then fail (for example, when the
		// provider reports quota exhaustion). Always render the final error.
		if kind, text, show := runCompletionNotice(ev.ok, ev.output); show {
			u.lines = append(u.lines, message{kind, text})
		}
		if u.cfg.Notifications {
			fmt.Print("\a")
		}
		// Late steering messages queued after the run finished become fresh prompts.
		u.resubmitPendingSteering(context.Background())
	}
	if !u.lineMode {
		u.visualCacheValid = false
		u.render()
	}
}

func runCompletionNotice(ok bool, output string) (kind, text string, show bool) {
	if ok || strings.TrimSpace(output) == "" {
		return "", "", false
	}
	lower := strings.ToLower(output)
	if strings.Contains(lower, "canceled") || strings.Contains(lower, "context canceled") {
		return "warning", "Interrupted", true
	}
	return "error", output, true
}

func (u *UI) handleLineEvent(ev uiEvent) {
	switch ev.kind {
	case "text_delta":
		u.flushThoughtBlock()
		if ev.text != "" {
			u.appendStreamText(ev.text)
		}
	case "steered":
		u.clearSpinner()
		u.termWrite(u.paint("user", "> "+ev.output) + "\n")
		u.termWrite(u.paint("info", "Steering message delivered to the running task.") + "\n")
		u.printSpinner()
	case "thought":
		u.clearSpinner()
		u.bufferThoughtDelta(ev.output)
		u.printSpinner()
	case "tool_start":
		u.clearSpinner()
		u.status = "Running " + toolDisplayName(ev.tool)
		kind := "tool"
		if ev.tool == "shell" {
			kind = "shell"
		}
		u.termWrite(u.paint(kind, u.toolStartLine(ev)) + "\n")
		u.printSpinner()
	case "tool_end":
		u.clearSpinner()
		u.status = "Thinking"
		if u.cfg.VerboseTools {
			if output := rawToolOutput(ev.output); output != "" {
				if u.detailsFolded {
					u.termWrite(u.paint("dim", foldedDetailSummary("tool-output", output)) + "\n")
				} else {
					u.termWrite(u.paint("tool-output", output))
					if !strings.HasSuffix(output, "\n") {
						u.termWrite("\n")
					}
				}
			}
		}
		if kind, line := u.toolEndLine(ev); line != "" {
			u.termWrite(u.paint(kind, line) + "\n")
		}
		if u.working && u.approval == nil {
			u.printSpinner()
		}
	case "team_phase":
		u.clearSpinner()
		u.status = "Teamwork choreography"
		u.termWrite(u.paint("info", "↳ "+sanitizeTerminalText(ev.workerTask, false)) + "\n")
		if u.working && u.approval == nil {
			u.printSpinner()
		}
	case "worker_start":
		u.clearSpinner()
		u.status = "Worker " + ev.workerID + " · " + ev.workerRole
		u.termWrite(u.paint("tool", u.workerStartLine(ev)) + "\n")
		u.printSpinner()
	case "worker_end":
		u.clearSpinner()
		u.status = "Thinking"
		kind, line := u.workerEndLine(ev)
		u.termWrite(u.paint(kind, line) + "\n")
		if strings.TrimSpace(ev.output) != "" {
			u.termWrite(u.paint("dim", "  ↳ worker summary") + "\n")
			output := u.formatToolOutput(ev.output)
			if u.detailsFolded {
				u.termWrite(u.paint("dim", foldedDetailSummary("tool-output", output)) + "\n")
			} else {
				u.termWrite(u.paint("dim", output) + "\n")
			}
		}
		if u.working && u.approval == nil {
			u.printSpinner()
		}
	case "approval":
		if !u.setPendingApproval(ev.approval) {
			break
		}
		u.clearSpinner()
		command := strings.TrimSpace(ev.approval.target)
		if ev.approval.scheduled {
			targetLabel := command
			if ev.approval.action != "shell" {
				targetLabel = ev.approval.action + ": " + command
			}
			u.termWrite("\n" + u.col.yellow + "Scheduled task approval required for:\n   " + targetLabel + "\n\n" +
				"Allow this operation?\n  1. Allow once\n  4. Deny once\n" + u.col.reset + "> ")
		} else if ev.approval.action == "shell" && tools.RequiresLifecycleApproval(command) {
			u.termWrite("\n" + u.col.yellow + "One-time confirmation required for system action:\n   " + command + "\n\n" +
				"Run once?\n  1. Yes, run once\n  2. No, cancel\n" + u.col.reset + "> ")
		} else {
			targetLabel := command
			if ev.approval.action != "shell" {
				targetLabel = ev.approval.action + ": " + command
			}
			u.termWrite("\n" + u.col.yellow + "Approval required for:\n   " + targetLabel + "\n\n" +
				"Allow this operation?\n" +
				"  1. Allow once\n" +
				"  a. Allow remaining operations for this response\n" +
				"  d. Deny remaining operations for this response\n" +
				"  4. Deny once\n" + u.col.reset + "> ")
		}
	case "models":
		u.modelLoading = false
		u.status = ""
		if !ev.ok || len(ev.models) == 0 {
			u.termWrite(u.paint("error", ev.text) + "\n")
			parent := u.pendingOverlayParent
			u.pendingOverlayParent = nil
			u.restoreOverlay(parent)
			if u.overlay != nil {
				u.renderLineOverlay()
			} else {
				u.printPrompt()
			}
			return
		}
		u.modelOptions = ev.models
		u.modelOptionsLoadedAt = time.Now()
		u.modelOptionsProvider = u.cfg.ModelProvider
		parent := u.pendingOverlayParent
		u.pendingOverlayParent = nil
		u.overlay = newModelPickerOverlay(ev.models, u.cfg.ModelFilter(u.cfg.ModelProvider), u.cfg)
		u.overlay.parent = parent
		u.clearPrompt()
		u.renderLineOverlay()
	case "shell_done":
		u.clearSpinner()
		u.interrupting = false
		u.working = false
		u.cancel = nil
		u.status = ""
		if ev.command != "" {
			u.termWrite(u.paint("shell", "$ "+sanitizeTerminalText(ev.command, false)) + "\n")
		}
		if ev.ok && strings.TrimSpace(ev.text) != "" {
			u.termWrite(u.col.yellow + ev.text + u.col.reset)
			if !strings.HasSuffix(ev.text, "\n") {
				u.termWrite("\n")
			}
		} else if !ev.ok && ev.output != "" {
			u.termWrite(u.paint("error", ev.output) + "\n")
		}
		u.printPrompt()
	case "mcp_status", "stream_retry", "stream_warning":
		u.clearSpinner()
		if ev.output != "" {
			u.termWrite(u.paint("warning", ev.output) + "\n")
		}
		if u.working && u.approval == nil {
			u.printSpinner()
		} else if !u.working {
			u.printPrompt()
		}
	case "message":
		u.clearSpinner()
		kind := "info"
		if !ev.ok {
			kind = "error"
		}
		u.termWrite(u.paint(kind, ev.text) + "\n")
		if !u.working {
			u.printPrompt()
		}
	case "done":
		u.agent.SetTextSink(nil)
		u.flushStream()
		u.clearSpinner()
		u.working = false
		u.streaming = false
		u.cancel = nil
		u.interrupting = false
		u.status = ""
		u.streamMu.Lock()
		if u.lineMarkdown != nil {
			cols, _ := u.terminalSize()
			final := u.lineMarkdown.Finish(cols, u.col)
			if final != "" {
				u.trackRequestStatusOutputLocked(final)
				_, _ = os.Stdout.Write([]byte(u.paint("agent-stream", final)))
				u.streamLastByte = final[len(final)-1]
			}
			u.lineMarkdown = nil
		}
		if u.streamStarted {
			if u.streamLastByte != '\n' {
				u.trackRequestStatusOutputLocked("\n")
				_, _ = os.Stdout.Write([]byte("\n"))
			}
		} else if ev.ok && strings.TrimSpace(ev.text) != "" {
			cols, _ := u.terminalSize()
			lines := renderMarkdownLines(strings.TrimSpace(ev.text), cols, u.col)
			rendered := strings.Join(lines, "\n") + "\n"
			u.trackRequestStatusOutputLocked(rendered)
			_, _ = os.Stdout.Write([]byte(u.paint("agent-stream", rendered)))
		}
		if kind, text, show := runCompletionNotice(ev.ok, ev.output); show {
			u.trackRequestStatusOutputLocked(text + "\n")
			_, _ = os.Stdout.Write([]byte(u.paint(kind, text) + "\n"))
		}
		if u.requestStatusActive {
			u.finishRequestStatusLocked()
		}
		u.streamStarted = false
		u.streamLastByte = 0
		u.streamMu.Unlock()
		if u.cfg.Notifications {
			fmt.Print("\a")
		}
		// Late steering messages queued after the run finished become fresh prompts.
		u.resubmitPendingSteering(context.Background())
		u.printPrompt()
	}
}

func (u *UI) termWrite(s string) {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	u.trackRequestStatusOutputLocked(s)
	_, _ = os.Stdout.Write([]byte(s))
}

func displayPrompt(s string) string {
	return sanitizeTerminalText(s, true)
}

func (u *UI) clearPrompt() {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	u.erasePromptLocked()
}

func (u *UI) erasePromptLocked() {
	var b strings.Builder
	u.erasePromptSequenceLocked(&b)
	_, _ = os.Stdout.Write([]byte(b.String()))
}

// erasePromptSequenceLocked appends the escape sequence that clears the
// previously rendered prompt rows to b without writing to the terminal. Callers
// combine it with the new prompt frame so the terminal never shows the cleared
// intermediate state (the source of visible flicker on slow emulators).
func (u *UI) erasePromptSequenceLocked(b *strings.Builder) {
	rows := u.promptRowsRendered
	if rows <= 0 {
		b.WriteString("\r\x1b[2K")
	} else {
		cursorRow := clamp(u.promptCursorRow, 0, rows-1)
		if down := rows - cursorRow - 1; down > 0 {
			fmt.Fprintf(b, "\x1b[%dB", down)
		}
		b.WriteString("\r")
		if rows > 1 {
			fmt.Fprintf(b, "\x1b[%dA", rows-1)
		}
		for i := 0; i < rows; i++ {
			b.WriteString("\r\x1b[2K")
			if i+1 < rows {
				b.WriteString("\x1b[1B")
			}
		}
		if rows > 1 {
			fmt.Fprintf(b, "\x1b[%dA", rows-1)
		}
		b.WriteString("\r")
	}
	u.promptRowsRendered = 0
	u.promptCursorRow = 0
	u.promptLineWidths = nil
	u.promptCursorLine = 0
	u.promptCursorColumn = 0
}

// reflowPromptTracking recalculates the old prompt's physical footprint after
// the terminal emulator has rewrapped its hard lines to the new column count.
func (u *UI) reflowPromptTracking(cols int) {
	if u.promptRowsRendered <= 0 || len(u.promptLineWidths) == 0 {
		return
	}
	u.promptRowsRendered, u.promptCursorRow = reflowPromptRows(
		u.promptLineWidths, u.promptCursorLine, u.promptCursorColumn, cols,
	)
}

// clearLineScreen clears the visible display without deleting terminal
// scrollback or stored conversation history.
func (u *UI) clearLineScreen() {
	redrawSpinner := false
	u.streamMu.Lock()
	fmt.Print("\x1b[2J\x1b[H")
	u.promptRowsRendered = 0
	u.promptCursorRow = 0
	u.promptLineWidths = nil
	u.promptCursorLine = 0
	u.promptCursorColumn = 0
	u.lineOverlayRows = 0
	u.requestStatusDrawn = false
	u.streamLastByte = '\n'
	if u.requestStatusActive {
		u.renderRequestStatusLocked(false)
	} else {
		u.spinnerVisible = false
		redrawSpinner = u.working && !u.streamStarted && u.approval == nil
	}
	u.streamMu.Unlock()
	if redrawSpinner {
		u.printSpinner()
	}
}

func (u *UI) paintPromptLine(line string) string {
	leading := len(line) - len(strings.TrimLeft(line, " \t"))
	content := line[leading:]
	end := strings.IndexAny(content, " \t")
	command := content
	if end >= 0 {
		command = content[:end]
	}
	for _, name := range commandNames {
		if command == name {
			return u.col.cyan + line[:leading] + u.col.green + command +
				u.col.cyan + content[len(command):] + u.col.reset
		}
	}
	return u.paint("prompt", line)
}

// completionSuggestionRows includes the heading and the trailing cursor row
// emitted by appendCompletionSuggestions, not only the visible items.
func completionSuggestionRows(visible int) int {
	if visible <= 0 {
		return 0
	}
	return visible + 2
}

func (u *UI) promptDisplayInput() []rune {
	if u.configEdit == nil || !u.configEdit.secret {
		return u.input
	}
	masked := make([]rune, len(u.input))
	for i := range masked {
		masked[i] = '*'
	}
	return masked
}

func (u *UI) printPrompt() {
	u.spinnerVisible = false
	u.streamMu.Lock()
	defer u.streamMu.Unlock()

	var b strings.Builder
	// Synchronized update: terminals that support DECSET 2026 (Termux, most
	// modern emulators) hold the previous frame until the marker closes, so the
	// erase + reprint below is perceived as one atomic redraw instead of a
	// visible blank flash. Terminals without support ignore the marker and see
	// a single buffered write instead of dozens of partial ones.
	b.WriteString("\x1b[?2026h")
	u.erasePromptSequenceLocked(&b)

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
			b.WriteString("\r\n")
		}
		b.WriteString("\x1b[2K")
		prefix := "  "
		if i == 0 {
			prefix = "› "
		}
		b.WriteString(u.col.bold + u.col.cyan + prefix + u.col.reset + u.paintPromptLine(line))
		lineWidth := displayCellWidth(prefix) + promptLineCellWidth(line)
		if i == 0 && modelHint != "" {
			modelWidth := displayCellWidth(modelHint)
			padding := promptModelHintPadding(cols, lineWidth, modelWidth)
			if padding >= 2 {
				b.WriteString(strings.Repeat(" ", padding) + u.col.dim + modelHint + u.col.reset)
				lineWidth += padding + modelWidth
			}
		}
		lineWidths = append(lineWidths, lineWidth)
	}

	if u.completionActive {
		matches := u.completionMatches()
		maxSuggestionRows := max(0, u.termRows-len(layout.lines)-2)
		if len(matches) > 0 && maxSuggestionRows >= 2 {
			visible, completionWidths := u.appendCompletionSuggestions(&b, "commands", cols, -1, true)
			if visible > 0 {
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
		fmt.Fprintf(&b, "\x1b[%dA", down)
	}
	fmt.Fprintf(&b, "\r\x1b[%dC", max(0, layout.cursorCol-1))
	b.WriteString("\x1b[?2026l")
	_, _ = os.Stdout.Write([]byte(b.String()))
}

func (u *UI) renderLinePrompt() {
	if u.working {
		return
	}
	u.printPrompt()
}

func (u *UI) clearSpinner() {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	if u.requestStatusActive {
		return
	}
	if u.spinnerVisible {
		fmt.Print("\r\x1b[2K")
		u.spinnerVisible = false
	}
}

func (u *UI) printSpinner() {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	if u.terminalHandoff {
		return
	}
	if u.requestStatusActive {
		u.renderRequestStatusLocked(false)
		return
	}
	if !u.working || !u.cfg.ShowStatus || u.streamStarted || u.approval != nil {
		return
	}
	status := u.status
	if seg := u.tokenStatusSegment(); seg != "" {
		status += " · " + seg
	}
	width := u.termCols - 4
	if width < 24 {
		width = 72
	}
	status = clipVisible(status, width)
	fmt.Print("\r\x1b[2K" + u.col.cyan + spinnerFrame(u.spinnerFrame) + " " + status + "…" + u.col.reset)
	u.spinnerVisible = true
}

const interruptWarningDelay = 5 * time.Second

func (u *UI) warnIfInterruptStuck() {
	if !u.working || !u.interrupting || u.interruptWarningShown || u.interruptStarted.IsZero() ||
		time.Since(u.interruptStarted) < interruptWarningDelay {
		return
	}
	u.interruptWarningShown = true
	warning := "The active operation is still running after 5 seconds. Its provider or current tool may be non-cancellable; new requests remain blocked until it exits."
	if u.lineMode {
		u.termWrite(u.paint("warning", warning) + "\n")
	} else {
		u.lines = append(u.lines, message{"warning", warning})
		u.render()
	}
}

func (u *UI) animate() {
	if !u.working || !u.lineMode {
		return
	}
	// Approval prompts own the terminal until the user decides. Do not redraw
	// the request-status row underneath them; it creates stray terminal lines
	// on terminals that do not reliably restore the saved cursor position.
	if u.approval != nil || u.streamStarted {
		return
	}
	if u.requestStatusActive {
		u.requestStatusFrame++
		u.printSpinner()
		return
	}
	u.spinnerFrame++
	u.printSpinner()
}

func (u *UI) toggleDetails() {
	u.detailsFolded = !u.detailsFolded
	u.visualCacheValid = false
	if u.lineMode {
		state := "expanded"
		if u.detailsFolded {
			state = "folded"
		}
		u.notifyMessage("info", "Thought/tool details "+state+" for new output; existing scrollback cannot be redrawn in line mode.")
	}
}

func foldedDetailSummary(kind, text string) string {
	label := "Tool output"
	if kind == "thought-output" {
		label = "Thought summary"
	}
	trimmed := strings.Trim(text, "\r\n")
	lineCount := 0
	if trimmed != "" {
		lineCount = strings.Count(trimmed, "\n") + 1
	}
	return fmt.Sprintf("▸ %s folded · %d lines · Ctrl+O to expand", label, lineCount)
}

func (u *UI) requestStatusText(final bool) string {
	frame := spinnerFrame(u.requestStatusFrame)
	elapsed := time.Duration(0)
	if !u.requestStarted.IsZero() {
		elapsed = time.Since(u.requestStarted)
	}
	status := frame + "  " + fmt.Sprintf("%.1f", elapsed.Seconds())
	if final && u.agent != nil {
		_, totals := u.agent.ProviderUsageSummary()
		input := requestTokenDelta(totals.InputTokens, totals.InputSamples,
			u.requestUsageStart.InputTokens, u.requestUsageStart.InputSamples)
		output := requestTokenDelta(totals.OutputTokens, totals.OutputSamples,
			u.requestUsageStart.OutputTokens, u.requestUsageStart.OutputSamples)
		status += "      ↑ " + input + "  ↓ " + output
	}
	return status
}

func requestTokenDelta(total, samples, previousTotal, previousSamples int64) string {
	if samples <= previousSamples {
		return "—"
	}
	return strconv.FormatInt(total-previousTotal, 10)
}

// requestStatusEraseSequence clears the temporary status row below the
// response and restores the response cursor. The status row is either the
// current row after a hard newline or the next row after partial-line output.
func requestStatusEraseSequence(lastOutputByte byte) string {
	sequence := "\x1b[s"
	if lastOutputByte != '\n' {
		sequence += "\x1b[1B"
	}
	return sequence + "\r\x1b[2K\x1b[u"
}

// requestStatusRenderSequence draws the status row below the response. During
// streaming it restores the response cursor; on completion it leaves the
// cursor on the following line for the next prompt.
func requestStatusRenderSequence(lastOutputByte byte, status string, drawn, final bool) string {
	var sequence strings.Builder
	if drawn {
		sequence.WriteString(requestStatusEraseSequence(lastOutputByte))
	}
	sequence.WriteString("\x1b[s")
	if lastOutputByte != '\n' {
		sequence.WriteString("\r\n")
	}
	sequence.WriteString("\r\x1b[2K")
	sequence.WriteString(status)
	if final {
		sequence.WriteString("\r\n")
	} else {
		sequence.WriteString("\x1b[u")
	}
	return sequence.String()
}

// trackRequestStatusOutputLocked removes the previous bottom status row before
// new response or tool text is written, then records whether output ended in a
// hard newline.
func (u *UI) trackRequestStatusOutputLocked(text string) {
	if !u.requestStatusActive || text == "" {
		return
	}
	if u.requestStatusDrawn {
		fmt.Print(requestStatusEraseSequence(u.streamLastByte))
		u.requestStatusDrawn = false
	}
	plain := stripANSI(text)
	if plain == "" {
		return
	}
	if strings.HasSuffix(plain, "\n") {
		u.streamLastByte = '\n'
	} else {
		u.streamLastByte = plain[len(plain)-1]
	}
}

// renderRequestStatusLocked maintains one status row below the current output.
func (u *UI) renderRequestStatusLocked(final bool) {
	if !u.requestStatusActive {
		return
	}
	status := u.col.dim + u.requestStatusText(final) + u.col.reset
	width := u.termCols
	if width < 1 {
		width = 80
	}
	status = clipVisible(status, width)
	fmt.Print(requestStatusRenderSequence(u.streamLastByte, status, u.requestStatusDrawn, final))
	u.requestStatusDrawn = !final
	if final {
		u.requestStatusActive = false
	}
}

func (u *UI) finishRequestStatusLocked() {
	u.renderRequestStatusLocked(true)
}

func displayCellWidth(text string) int {
	width := 0
	for _, r := range text {
		if cells := runeCellWidth(r); cells > 0 {
			width += cells
		}
	}
	return width
}

func approvalDecisionForKey(key string, lifecycle, scheduled bool) (tools.ApprovalDecision, bool, bool) {
	if scheduled {
		switch key {
		case "RUNE:1":
			return tools.ApprovalOnce, false, true
		case "RUNE:2", "RUNE:4", "RUNE:n", "RUNE:N", "ESC":
			return tools.ApprovalDeny, false, true
		default:
			return tools.ApprovalDeny, false, false
		}
	}
	if lifecycle {
		switch key {
		case "RUNE:1":
			return tools.ApprovalOnce, false, true
		case "RUNE:2", "RUNE:4", "RUNE:n", "RUNE:N", "ESC":
			return tools.ApprovalDeny, false, true
		default:
			return tools.ApprovalDeny, false, false
		}
	}

	switch key {
	case "RUNE:1":
		return tools.ApprovalOnce, false, true
	case "RUNE:a", "RUNE:A":
		return tools.ApprovalOnce, true, true
	case "RUNE:d", "RUNE:D":
		return tools.ApprovalDeny, true, true
	case "RUNE:2", "RUNE:3", "RUNE:4", "RUNE:n", "RUNE:N", "ESC":
		return tools.ApprovalDeny, false, true
	default:
		return tools.ApprovalDeny, false, false
	}
}

func (u *UI) handleApproval(key string) {
	if key == "CTRL-C" {
		u.ctrlC()
		if !u.lineMode {
			u.render()
		}
		return
	}
	if u.approval == nil {
		return
	}

	lifecycle := u.approval.action == "shell" && tools.RequiresLifecycleApproval(u.approval.target)
	decision, responseDecision, selected := approvalDecisionForKey(key, lifecycle, u.approval.scheduled)
	if !selected {
		return
	}
	if responseDecision {
		if decision == tools.ApprovalOnce {
			u.agent.AllowCurrentResponse()
		} else {
			u.agent.DenyCurrentResponse()
		}
	}
	select {
	case u.approval.reply <- decision:
	default:
	}
	messageText, kind := "Denied", "warning"
	if responseDecision && decision == tools.ApprovalOnce {
		messageText, kind = "Allowed remaining operations for this response", "success"
	} else if responseDecision {
		messageText, kind = "Denied remaining operations for this response", "warning"
	} else if decision == tools.ApprovalOnce {
		messageText, kind = "Approved once", "success"
	}
	u.approval = nil
	if u.lineMode {
		u.streamMu.Lock()
		fmt.Print("\r\x1b[2K")
		u.trackRequestStatusOutputLocked(u.paint(kind, messageText) + "\n")
		fmt.Print(u.paint(kind, messageText) + "\n")
		u.streamMu.Unlock()
		if u.working {
			u.status = "Thinking"
			u.spinnerVisible = false
			u.printSpinner()
		} else {
			u.printPrompt()
		}
		return
	}
	u.lines = append(u.lines, message{kind, messageText})
	u.render()
}

func (u *UI) notifyMessage(kind, text string) {
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.paint(kind, text) + "\n")
		u.printPrompt()
	} else {
		u.lines = append(u.lines, message{kind, text})
	}
}

func (u *UI) scheduleCommand(_ string) {
	u.openSchedulerHome()
}

func (u *UI) mcpCommand(argument string, ctx context.Context) {
	fields := strings.Fields(argument)
	if len(fields) == 0 || fields[0] == "list" || fields[0] == "status" {
		cfg := u.agent.Config()
		state := "OFF"
		if cfg.MCPEnabled {
			state = "ON"
		}
		statuses := u.agent.MCPStatuses()
		lines := []string{"Remote MCP: " + state}
		if len(statuses) == 0 {
			lines = append(lines, "No MCP servers configured. Use /mcp add <name> <command> [args...]")
		}
		for _, status := range statuses {
			state := status.State
			if state == "" {
				state = "not connected"
			}
			if !cfg.MCPEnabled {
				state = "globally disabled"
			}
			line := fmt.Sprintf("%s · %s · %d tools", status.Name, state, status.ToolCount)
			if status.Error != "" {
				line += " · " + status.Error
			}
			lines = append(lines, line)
		}
		lines = append(lines, "Commands: /mcp on|off · /mcp add|remove|enable|disable · /mcp connect · /mcp tools")
		u.notifyMessage("info", strings.Join(lines, "\n"))
		return
	}

	switch fields[0] {
	case "help":
		u.notifyMessage("info", "MCP: /mcp on enables all non-disabled configured servers; /mcp off stops all remote servers and blocks all MCP traffic. /mcp add <name> <command> [args...] · /mcp remove <name> · /mcp enable|disable <name> · /mcp connect forces rediscovery · /mcp tools [server]. Global default: OFF.")
	case "on":
		cfg := u.agent.Config()
		if !cfg.MCPEnabled {
			cfg.MCPEnabled = true
			if err := u.agent.UpdateConfig(cfg); err != nil {
				u.notifyMessage("error", err.Error())
				return
			}
			u.cfg = u.agent.Config()
		} else if !u.agent.MCPNeedsRefresh() {
			u.notifyMessage("info", "Remote MCP is already enabled. Use /mcp connect to force rediscovery.")
			return
		}
		connectCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err := u.agent.RefreshMCP(connectCtx)
		cancel()
		statuses := u.agent.MCPStatuses()
		var lines []string
		for _, status := range statuses {
			line := fmt.Sprintf("%s · %s · %d tools", status.Name, status.State, status.ToolCount)
			if status.Error != "" {
				line += " · " + status.Error
			}
			lines = append(lines, line)
		}
		if err != nil {
			u.notifyMessage("warning", "Remote MCP enabled; connection errors:\n"+strings.Join(lines, "\n"))
		} else if len(lines) == 0 {
			u.notifyMessage("success", "Remote MCP enabled. No non-disabled servers are configured.")
		} else {
			u.notifyMessage("success", "Remote MCP enabled:\n"+strings.Join(lines, "\n"))
		}
	case "off":
		cfg := u.agent.Config()
		if !cfg.MCPEnabled {
			u.notifyMessage("info", "Remote MCP is already disabled.")
			return
		}
		cfg.MCPEnabled = false
		if err := u.agent.UpdateConfig(cfg); err != nil {
			u.notifyMessage("error", err.Error())
			return
		}
		u.cfg = u.agent.Config()
		u.notifyMessage("success", "Remote MCP disabled. All server processes stopped; regular chat will not start or contact MCP servers.")
	case "add":
		if len(fields) < 3 {
			u.notifyMessage("error", "usage: /mcp add <name> <command> [args...]")
			return
		}
		cfg := u.agent.Config()
		server := config.MCPServerConfig{Name: fields[1], Command: fields[2], Args: append([]string(nil), fields[3:]...)}
		if err := cfg.UpsertMCPServer(server); err != nil {
			u.notifyMessage("error", err.Error())
			return
		}
		if err := u.agent.UpdateConfig(cfg); err != nil {
			u.notifyMessage("error", err.Error())
			return
		}
		u.cfg = u.agent.Config()
		if cfg.MCPEnabled {
			u.notifyMessage("success", "Added MCP server "+server.Name+". Run /mcp connect to start it.")
		} else {
			u.notifyMessage("success", "Added MCP server "+server.Name+". Remote MCP is globally OFF; use /mcp on to activate servers.")
		}
	case "remove", "enable", "disable":
		if len(fields) != 2 {
			u.notifyMessage("error", "usage: /mcp "+fields[0]+" <name>")
			return
		}
		cfg := u.agent.Config()
		var err error
		switch fields[0] {
		case "remove":
			err = cfg.RemoveMCPServer(fields[1])
		case "enable":
			err = cfg.SetMCPServerDisabled(fields[1], false)
		case "disable":
			err = cfg.SetMCPServerDisabled(fields[1], true)
		}
		if err == nil {
			err = u.agent.UpdateConfig(cfg)
		}
		if err != nil {
			u.notifyMessage("error", err.Error())
			return
		}
		u.cfg = u.agent.Config()
		if !u.cfg.MCPEnabled {
			u.notifyMessage("success", "MCP server "+fields[1]+" updated. Global MCP remains OFF.")
		} else {
			u.notifyMessage("success", "MCP server "+fields[1]+" updated.")
		}
	case "connect":
		if !u.agent.Config().MCPEnabled {
			u.notifyMessage("warning", "Remote MCP is globally OFF. Run /mcp on first.")
			return
		}
		connectCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err := u.agent.RefreshMCP(connectCtx)
		cancel()
		u.cfg = u.agent.Config()
		statuses := u.agent.MCPStatuses()
		var lines []string
		for _, status := range statuses {
			line := fmt.Sprintf("%s · %s · %d tools", status.Name, status.State, status.ToolCount)
			if status.Error != "" {
				line += " · " + status.Error
			}
			lines = append(lines, line)
		}
		if err != nil {
			u.notifyMessage("warning", "MCP connection completed with errors:\n"+strings.Join(lines, "\n"))
		} else if len(lines) == 0 {
			u.notifyMessage("info", "No non-disabled MCP servers are configured.")
		} else {
			u.notifyMessage("success", "MCP servers connected:\n"+strings.Join(lines, "\n"))
		}
	case "tools":
		serverFilter := ""
		if len(fields) > 1 {
			serverFilter = fields[1]
		}
		var lines []string
		for _, tool := range u.agent.MCPTools() {
			if serverFilter != "" && !strings.EqualFold(serverFilter, tool.Server) {
				continue
			}
			lines = append(lines, tool.Name+" · "+tool.Server+" · "+tool.RemoteName)
		}
		if len(lines) == 0 {
			if !u.agent.Config().MCPEnabled {
				u.notifyMessage("info", "Remote MCP is OFF; no remote tools are available. Use /mcp on to enable.")
			} else {
				u.notifyMessage("info", "No MCP tools discovered. Run /mcp connect first.")
			}
		} else {
			u.notifyMessage("info", "Discovered MCP tools:\n"+strings.Join(lines, "\n"))
		}
	default:
		u.notifyMessage("error", "usage: /mcp [on|off|status|add|remove|enable|disable|connect|tools|help]")
	}
}

// changeDirectory implements /cd: re-root the session workspace (file
// tools + persistent shell) at another directory. Bare /cd reports the
// current workspace. Relative paths resolve against the current workspace;
// ~ expands to the home directory. Session-only — not persisted.
func (u *UI) changeDirectory(arg string) {
	target := strings.TrimSpace(arg)
	if target == "" {
		u.notifyMessage("info", "Workspace: "+u.agent.WorkspaceRoot()+" · usage: /cd <directory>")
		return
	}
	if target == "~" || strings.HasPrefix(target, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if target == "~" {
				target = home
			} else {
				target = filepath.Join(home, strings.TrimPrefix(target, "~/"))
			}
		}
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(u.agent.WorkspaceRoot(), target)
	}
	if err := u.agent.SetWorkspaceRoot(target); err != nil {
		u.notifyMessage("error", "cd: "+err.Error())
		return
	}
	u.cfg = u.agent.Config()
	u.notifyMessage("success", "Workspace: "+u.agent.WorkspaceRoot())
}

func (u *UI) command(raw string, ctx context.Context) {
	parts := strings.Fields(raw)
	if len(parts) == 0 {
		return
	}
	cmd := parts[0]
	arg := strings.TrimSpace(strings.TrimPrefix(raw, cmd))

	switch cmd {
	case "/help":
		if u.lineMode {
			u.printHelpLine()
		} else {
			u.openHelp()
		}
	case "/schedule":
		u.scheduleCommand(arg)
	case "/thoughts":
		u.setThoughtDetails(arg)
	case "/tools":
		u.openToolSettings()
		if u.lineMode {
			u.clearPrompt()
			u.renderLineOverlay()
		}
	case "/cd":
		u.changeDirectory(arg)
	case "/exit", "/quit":
		u.exit = true
	case "/keybindings":
		u.openKeybindings()
		if u.lineMode {
			u.clearPrompt()
			u.renderLineOverlay()
		}
	case "/clear", "/new":
		if u.cancel != nil {
			u.cancel()
		}
		if err := u.agent.NewSession(); err != nil {
			u.notifyMessage("error", "clear session: "+err.Error())
			break
		}
		u.requestGeneration++
		u.working = false
		u.streaming = false
		u.interrupting = false
		u.interruptStarted = time.Time{}
		u.interruptWarningShown = false
		u.status = ""
		u.cancel = nil
		u.restoreChatHistory()
		u.input = nil
		u.cursor = 0
		u.completionActive = false
		u.completionOffset = 0
		u.undoStack = nil
		u.redoStack = nil
		u.resetSessionCompletionCache()
		u.visualCacheValid = false
		if u.lineMode {
			u.clearLineScreen()
		}
	case "/agent":
		if arg == "" {
			u.fetchAgents()
		} else if strings.EqualFold(strings.Fields(arg)[0], "create") {
			description := strings.TrimSpace(strings.TrimPrefix(arg, strings.Fields(arg)[0]))
			u.startRoleGeneration(ctx, description)
		} else if err := u.agent.SetRole(arg); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			u.cfg = u.agent.Config()
			u.notifyMessage("success", "Active role: "+u.agent.RoleName())
		}
	case "/system-prompt":
		if arg == "" {
			u.fetchSystemPrompts()
		} else {
			u.selectSystemPromptProfile(arg)
		}
	case "/model":
		if arg == "" {
			u.fetchModels(ctx)
		} else if err := u.selectModelArg(arg); err != nil {
			u.lines = append(u.lines, message{"error", err.Error()})
		}
	case "/effort":
		if arg == "" {
			status := "Current effort: " + u.agent.Effort()
			if model, known := u.currentEffortOption(); known {
				if len(model.SupportedEfforts) == 0 {
					status += " · provider default only"
				} else {
					status += " · supported: " + strings.Join(model.SupportedEfforts, ", ")
				}
			} else if requiresModelEffortMetadata(u.cfg.ModelProvider) {
				status += " · no verified effort mapping; use default"
			}
			u.notifyMessage("info", status)
		} else if !u.supportsEffort(arg) {
			u.notifyMessage("error", "Effort "+strings.ToLower(strings.TrimSpace(arg))+" is not supported by "+u.agent.Model())
		} else if err := u.agent.SetEffort(arg); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			u.cfg.Effort = u.agent.Effort()
			u.persistConfig()
			u.notifyMessage("success", "Effort: "+u.agent.Effort())
		}
	case "/temperature":
		if arg == "" {
			value, _ := config.SettingValue(u.cfg, "temperature")
			if value == "default" {
				u.notifyMessage("info", "Sampling temperature: model/provider default (unset) · usage: /temperature <0–2|default>")
			} else {
				u.notifyMessage("info", "Sampling temperature: "+value+" · usage: /temperature <0–2|default>")
			}
		} else if err := u.applyConfigSetting("temperature", arg); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			value, _ := config.SettingValue(u.cfg, "temperature")
			if value == "default" {
				u.notifyMessage("success", "Sampling temperature: model/provider default")
			} else {
				u.notifyMessage("success", "Sampling temperature: "+value)
			}
		}
	case "/verbose":
		args := strings.Fields(strings.ToLower(strings.TrimSpace(arg)))
		target, value := "", ""
		if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
			state := func(enabled bool) string {
				if enabled {
					return "on"
				}
				return "off"
			}
			u.notifyMessage("info", "Verbose output: tools "+state(u.cfg.VerboseTools)+
				" · NVIDIA thoughts "+state(u.cfg.VerboseNVIDIA)+
				" · Gemini thoughts "+state(u.cfg.VerboseGemini)+
				" · OpenAI-compatible thoughts "+state(u.cfg.VerboseThoughts))
			break
		}
		if len(args) == 1 {
			switch args[0] {
			case "tools", "nvidia", "gemini", "thoughts":
				target = args[0]
				state := "off"
				if (target == "tools" && u.cfg.VerboseTools) ||
					(target == "nvidia" && u.cfg.VerboseNVIDIA) ||
					(target == "gemini" && u.cfg.VerboseGemini) ||
					(target == "thoughts" && u.cfg.VerboseThoughts) {
					state = "on"
				}
				u.notifyMessage("info", "Verbose "+target+": "+state+" · usage: /verbose "+target+" on|off")
				break
			case "on", "enable", "off", "disable":
				target = "gemini"
				if u.cfg.ModelProvider == "nvidia" {
					target = "nvidia"
				} else if u.cfg.ModelProvider == "openrouter" || u.cfg.ModelProvider == "groq" || u.cfg.ModelProvider == "openai-compatible" {
					target = "thoughts"
				} else if u.cfg.ModelProvider != "gemini" && u.cfg.ModelProvider != "gemini-api" &&
					u.cfg.ModelProvider != "ai-studio" && u.cfg.ModelProvider != "gemini-live" {
					u.notifyMessage("error", "select a Gemini, NVIDIA, OpenRouter, Groq, or local model before using /verbose on|off; use /verbose tools on|off for tool results")
					break
				}
				value = args[0]
			default:
				u.notifyMessage("error", "usage: /verbose [tools|nvidia|gemini|thoughts] [on|off|status]")
			}
		} else if len(args) == 2 && (args[0] == "tools" || args[0] == "nvidia" || args[0] == "gemini" || args[0] == "thoughts") &&
			(args[1] == "on" || args[1] == "off" || args[1] == "enable" || args[1] == "disable") {
			target, value = args[0], args[1]
		} else {
			u.notifyMessage("error", "usage: /verbose [tools|nvidia|gemini|thoughts] [on|off|status]")
			break
		}
		if target == "" || value == "" {
			break
		}
		if value == "enable" {
			value = "on"
		}
		if value == "disable" {
			value = "off"
		}
		enabled := value == "on"
		var err error
		if target == "tools" {
			err = u.agent.SetVerboseTools(enabled)
		} else {
			err = u.agent.SetVerboseThoughts(target, enabled)
		}
		if err != nil {
			u.notifyMessage("error", "Could not update verbose "+target+": "+err.Error())
		} else {
			u.cfg = u.agent.Config()
			u.notifyMessage("success", "Verbose "+target+": "+value)
		}
	case "/max-turns":
		if arg == "" {
			u.notifyMessage("info", fmt.Sprintf("Max turns: %d (range 0–500; 0 disables the limit)", u.cfg.MaxTurns))
			break
		}
		turns, err := strconv.Atoi(arg)
		if err != nil {
			u.notifyMessage("error", "usage: /max-turns <0-500>")
			break
		}
		if err := u.agent.SetMaxTurns(turns); err != nil {
			u.notifyMessage("error", err.Error())
			break
		}
		u.cfg.MaxTurns = turns
		u.persistConfig()
		u.notifyMessage("success", fmt.Sprintf("Max turns: %d", turns))
	case "/config", "/settings":
		u.openSettings()
		if u.lineMode {
			u.clearPrompt()
			u.renderLineOverlay()
		}
	case "/resume", "/switch", "/conversation":
		if arg == "" {
			if u.lineMode {
				u.printResumeLine()
			} else {
				u.openResume()
			}
		} else if err := u.agent.ResumeSession(arg); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			u.restoreChatHistory()
			u.notifyMessage("success", "Resumed "+arg)
		}
	case "/rewind", "/undo":
		if err := u.agent.Rewind(); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			u.notifyMessage("success", "Conversation rewound")
		}
	case "/diff":
		u.showDiff()
	case "/copy":
		u.copyLast()
	case "/open":
		if arg == "" {
			u.notifyMessage("error", "usage: /open <path>")
		} else if !u.working {
			u.openPath(arg)
		}
	case "/login":
		// OAuth login reads the authorization code from stdin. The TUI key loop
		// owns stdin, so pause it and restore the terminal mode for the login.
		u.suspendAndCall("login", "", func() error {
			return u.agent.Login(ctx)
		})
	case "/logout":
		if err := u.agent.Logout(); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			u.notifyMessage("success", "Logged out of "+u.cfg.ModelProvider)
		}
	case "/sandbox":
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "on", "enable", "enabled":
			if err := u.agent.SetTerminalSandbox(true); err != nil {
				u.notifyMessage("error", "Could not enable terminal sandbox: "+err.Error())
			} else {
				u.cfg = u.agent.Config()
				u.notifyMessage("success", "Terminal sandbox enabled (Bubblewrap; shell commands only)")
			}
		case "off", "disable", "disabled":
			if err := u.agent.SetTerminalSandbox(false); err != nil {
				u.notifyMessage("error", "Could not disable terminal sandbox: "+err.Error())
			} else {
				u.cfg = u.agent.Config()
				u.notifyMessage("success", "Terminal sandbox disabled")
			}
		case "", "status":
			state := "disabled"
			if u.cfg.EnableTerminalSandbox {
				state = "enabled"
			}
			backend := u.agent.ShellBackendSummary()
			u.notifyMessage("info", "Terminal sandbox: "+state+" · Shell backend: "+backend+" · usage: /sandbox on|off · /shell <backend>")
		default:
			u.notifyMessage("error", "usage: /sandbox [on|off|status]")
		}
	case "/shell":
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "":
			u.notifyMessage("info", "Shell backend: "+u.agent.ShellBackendSummary()+" · usage: /shell [auto|cmd|powershell|pwsh|bash] · ! opens an interactive shell")
		case "auto", "cmd", "powershell", "pwsh", "bash":
			if err := u.agent.SetShellBackend(strings.ToLower(strings.TrimSpace(arg))); err != nil {
				u.notifyMessage("error", err.Error())
			} else {
				u.cfg = u.agent.Config()
				u.notifyMessage("success", "Shell backend set to "+strings.ToLower(strings.TrimSpace(arg)))
			}
		default:
			u.notifyMessage("error", "usage: /shell [auto|cmd|powershell|pwsh|bash]")
		}
	case "/permissions":
		if arg != "" {
			if index := permissionModeIndex(arg); index >= 0 {
				u.setPermissionMode(permissionModeNames[index])
			} else {
				u.notifyMessage("error", "usage: /permissions [disable|read-only|workspace-write|ask|autopilot]")
			}
			return
		}
		u.overlay = &overlay{
			title:  "Permissions",
			items:  append([]string(nil), permissionModeNames...),
			kind:   "permissions",
			footer: "Enter apply · Esc close",
			index:  permissionIndex(u.agent.ApprovalMode()),
		}
		if u.lineMode {
			u.clearPrompt()
			u.renderLineOverlay()
		}
	case "/ask":
		u.setPermissionMode("ask")
	case "/approve":
		u.setPermissionMode("autopilot")
	case "/fast":
		_ = u.agent.SetEffort("low")
		u.cfg.Effort = "low"
		u.persistConfig()
	case "/planning":
		_ = u.agent.SetEffort("high")
		u.cfg.Effort = "high"
		u.persistConfig()
	case "/statusline":
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "", "toggle":
			u.showStatus = !u.showStatus
		case "on", "enable":
			u.showStatus = true
		case "off", "disable":
			u.showStatus = false
			u.notifyMessage("info", "Custom statusline commands are not configured in agy-open; restored the built-in status line.")
		case "help":
			u.notifyMessage("info", "/statusline [on|off|enable|disable|delete|reset|help]")
		default:
			u.notifyMessage("warning", "Custom statusline commands are not implemented; use /statusline on or off.")
			return
		}
		u.cfg.ShowStatus = u.showStatus
		u.persistConfig()
	case "/title":
		switch strings.ToLower(arg) {
		case "on":
			u.title = true
		case "off":
			u.title = false
		default:
			u.title = !u.title
		}
		u.setTitle()
	case "/hooks":
		u.openDirectory(".agents/hooks", "Hooks")
	case "/mcp":
		u.mcpCommand(arg, ctx)

	case "/skills":
		u.openSkills()
	case "/tasks":
		u.scheduleCommand("")
	case "/usage":
		last, totals := u.agent.ProviderUsageSummary()
		u.notifyMessage("info", strings.Join(formatUsageSummary(last, totals), "\n"))

	case "/feedback":
		u.notifyMessage("info", "Feedback: https://github.com/AmrUser-48/agy-open/issues")

	case "/teamwork", "/teamwork-preview":
		mode := "run"
		if cmd == "/teamwork-preview" {
			mode = "preview"
		}
		if arg == "" {
			u.openTeamworkHome()
		} else {
			u.startTeamworkMode(ctx, mode, arg)
		}
	case "/teamwork-recover":
		if arg == "" {
			u.openTeamworkRecoveries()
		} else if err := u.agent.RecoverTeamworkWorker(arg); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			u.notifyMessage("success", "Worker snapshot validated and integrated.")
		}
	case "/boost":
		if arg == "" {
			u.notifyMessage("error", "usage: "+cmd+" <task>")
		} else {
			u.startAgent(ctx, arg)
		}

	case "/context":
		metrics := u.agent.LastRequestMetrics()
		contextStatus := u.agent.ContextStatus()
		items := formatContextSummary(contextStatus, metrics, u.agent.ContextChars(),
			u.agent.SessionID(), u.agent.RoleName(), u.agent.Model())
		u.overlay = &overlay{
			title:  "Context",
			items:  items,
			kind:   "info",
			footer: "Esc close",
		}
		if u.lineMode {
			u.clearPrompt()
			u.renderLineOverlay()
		}

	case "/plan":
		if arg == "" {
			u.notifyMessage("error", "usage: /plan <task>")
		} else {
			_ = u.agent.SetEffort("high")
			u.cfg.Effort = "high"
			u.persistConfig()
			u.startAgent(ctx, "Plan the following task before making changes: "+arg)
		}
	case "/goal":
		if arg == "" {
			u.notifyMessage("error", "usage: /goal <task>")
		} else {
			_ = u.agent.SetApproval("autopilot")
			u.cfg.ApprovalMode = u.agent.ApprovalMode()
			u.persistConfig()
			u.startAgent(ctx, "Work continuously toward this goal and verify the result: "+arg)
		}
	case "/grill-me":
		if arg == "" {
			u.notifyMessage("error", "usage: /grill-me <task>")
		} else {
			u.startAgent(ctx, "Interview me about requirements, trade-offs, and edge cases before implementing: "+arg)
		}
	case "/learn":
		if arg == "" {
			u.notifyMessage("error", "usage: /learn <observation>")
		} else {
			u.startAgent(ctx, "Analyze this session correction and propose a persistent project rule or skill: "+arg)
		}
	case "/codesearch":
		if arg == "" {
			u.notifyMessage("error", "usage: /codesearch <query>")
		} else {
			u.startAgent(ctx, "Search this workspace for: "+arg)
		}
	case "/theme":
		if arg == "" {
			schemes := append([]string(nil), tuiColorSchemes...)
			items := make([]string, 0, len(schemes))
			current, _ := normalizeColorScheme(u.cfg.ColorScheme)
			for _, scheme := range schemes {
				if scheme == current {
					items = append(items, "✓ "+scheme)
				} else {
					items = append(items, "  "+scheme)
				}
			}
			u.overlay = &overlay{
				title:  "TUI color schemes",
				items:  items,
				values: schemes,
				kind:   "theme",
				footer: "↑/↓ select · Enter apply · Esc close",
			}
			if u.lineMode {
				u.clearPrompt()
				u.renderLineOverlay()
			}
		} else {
			if err := u.applyColorScheme(arg); err != nil {
				u.notifyMessage("error", err.Error())
			} else {
				u.notifyMessage("success", "TUI color scheme: "+u.cfg.ColorScheme)
			}
		}

	default:
		u.lines = append(u.lines, message{"error", "Unknown command: " + cmd})
	}
}

func permissionModeIndex(mode string) int {
	mode = strings.ToLower(strings.TrimSpace(mode))
	for i, candidate := range permissionModeNames {
		if mode == candidate {
			return i
		}
	}
	return -1
}

func permissionModeAt(index int) (string, bool) {
	if index < 0 || index >= len(permissionModeNames) {
		return "", false
	}
	return permissionModeNames[index], true
}

func permissionIndex(mode string) int {
	switch tools.NormalizeApprovalMode(mode) {
	case tools.ModeDisabled:
		return 0
	case tools.ModeReadOnly:
		return 1
	case tools.ModeWorkspace:
		return 2
	case tools.ModeAsk:
		return 3
	default:
		return 4
	}
}

func requiresModelEffortMetadata(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai-api", "openrouter", "groq", "nvidia":
		return true
	default:
		return false
	}
}

func (u *UI) currentEffortOption() (gemini.ModelOption, bool) {
	modelID := u.agent.Model()
	for _, option := range u.modelOptions {
		if strings.EqualFold(option.ID, modelID) {
			return option, true
		}
	}
	provider := strings.ToLower(strings.TrimSpace(u.cfg.ModelProvider))
	if provider == "groq" || provider == "nvidia" {
		option := openaicompat.ModelReasoningOption(provider, modelID)
		return option, option.ReasoningKnown
	}
	return gemini.ModelOption{}, false
}

func supportsEffortValue(level string, levels []string) bool {
	for _, supported := range levels {
		if strings.EqualFold(supported, level) {
			return true
		}
	}
	return false
}

func (u *UI) supportsEffort(level string) bool {
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "default" {
		return true
	}
	valid := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
	if !supportsEffortValue(level, valid) {
		return false
	}
	if option, found := u.currentEffortOption(); found {
		if option.ReasoningKnown {
			return supportsEffortValue(level, option.SupportedEfforts)
		}
		if len(option.SupportedEfforts) > 0 {
			return supportsEffortValue(level, option.SupportedEfforts)
		}
	}
	if requiresModelEffortMetadata(u.cfg.ModelProvider) {
		return false
	}
	return supportsEffortValue(level, []string{"low", "medium", "high", "xhigh"})
}

func (u *UI) cycleEffort() {
	levels := []string{"low", "medium", "high"}
	if option, found := u.currentEffortOption(); found {
		if option.ReasoningKnown {
			if len(option.SupportedEfforts) == 0 {
				u.notifyMessage("info", "This model has no configurable reasoning effort")
				return
			}
			levels = option.SupportedEfforts
		} else if len(option.SupportedEfforts) > 0 {
			levels = option.SupportedEfforts
		} else if requiresModelEffortMetadata(u.cfg.ModelProvider) {
			u.notifyMessage("info", "No verified reasoning options are available for this model")
			return
		}
	} else if requiresModelEffortMetadata(u.cfg.ModelProvider) {
		u.notifyMessage("info", "Load the provider model catalogue before changing reasoning effort")
		return
	}
	current := strings.ToLower(u.agent.Effort())
	next := levels[0]
	for i, level := range levels {
		if strings.EqualFold(level, current) {
			next = levels[(i+1)%len(levels)]
			break
		}
	}
	if err := u.agent.SetEffort(next); err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	u.cfg = u.agent.Config()
	u.notifyMessage("success", "Reasoning effort: "+u.agent.Effort())
}

func (u *UI) setPermissionMode(mode string) bool {
	if err := u.agent.SetApproval(mode); err != nil {
		u.notifyMessage("error", err.Error())
		return false
	}
	u.cfg = u.agent.Config()
	u.notifyMessage("success", "Permission mode: "+permissionLabel(u.agent.ApprovalMode()))
	return true
}

func (u *UI) cyclePermission() {
	i := (permissionIndex(u.agent.ApprovalMode()) + 1) % len(permissionModeNames)
	u.setPermissionMode(permissionModeNames[i])
}

func (u *UI) openHelp() {
	items := make([]string, 0, len(commandNames))
	for _, name := range commandNames {
		desc := commandDescription[name]
		if desc == "" {
			desc = "Compatibility command"
		}
		items = append(items, fmt.Sprintf("%-20s %s", name, desc))
	}
	u.overlay = &overlay{title: "Commands", items: items, kind: "info", footer: "↑/↓ scroll · Esc close"}
}

func (u *UI) openKeybindings() {
	bindings := config.EffectiveHotkeys(u.cfg)
	labels := []struct{ action, label string }{
		{"submit", "submit prompt"}, {"insertNewline", "insert newline"}, {"interrupt", "interrupt / exit"},
		{"toggleDetails", "fold/unfold thought and tool output (Ctrl+O)"},
		{"openShell", "open interactive shell"}, {"externalEditor", "open prompt in editor"},
		{"paste", "paste from clipboard"}, {"complete", "autocomplete / accept model"},
		{"toggleTrajectory", "toggle tool trajectory"}, {"showDiff", "show git diff"},
		{"toggleMouse", "toggle mouse mode"}, {"clearScreen", "clear visual screen"},
		{"lineStart", "start of input line"}, {"lineEnd", "end of input line"},
		{"cursorLeft", "move cursor left"}, {"cursorRight", "move cursor right"},
		{"cursorUp", "move cursor up"}, {"cursorDown", "move cursor down"},
		{"home", "start of prompt"}, {"end", "end of prompt"},
		{"historyPrevious", "previous history"}, {"historyNext", "next history"},
		{"pageUp", "scroll output up"}, {"pageDown", "scroll output down"},
		{"deletePreviousWord", "delete previous word"}, {"deleteNextWord", "delete next word"},
		{"wordBackward", "move word backward"}, {"wordForward", "move word forward"},
		{"wordDeleteBackward", "delete previous word (Alt+Backspace)"},
		{"killLineStart", "delete to line start"}, {"killLineEnd", "delete to line end"},
		{"forwardDelete", "forward delete"}, {"yank", "yank killed text"},
		{"transpose", "transpose characters"}, {"permissionMode", "cycle permission mode"},
		{"shiftEnter", "insert newline (Shift+Enter)"}, {"undo", "undo"}, {"redo", "redo"},
	}
	items := make([]string, 0, len(labels)+2)
	for _, item := range labels {
		key := bindings[item.action]
		if key == "" {
			key = "(unbound)"
		}
		items = append(items, fmt.Sprintf("%-18s %s", key, item.label))
	}
	items = append(items, "Ctrl+M is the same terminal input event as Enter.")
	items = append(items, "Edit all bindings in /config → Keyboard shortcuts (JSON).")
	u.overlay = &overlay{title: "Keybindings", items: items, kind: "info", footer: "Esc close"}
}

func (u *UI) pushOverlay(next *overlay) {
	if next == nil {
		return
	}
	next.parent = u.overlay
	u.overlay = next
}

func (u *UI) refreshOverlay(previous *overlay) *overlay {
	if previous == nil {
		return nil
	}
	var next *overlay
	switch previous.kind {
	case "settings":
		next = u.buildSettingsOverlay()
	case "settings-category":
		if previous.settingKey == "" {
			// All-settings flat list has no category key; rebuild top level.
			next = u.buildSettingsOverlay()
		} else {
			next = u.buildSettingsCategoryOverlay(previous.settingKey)
		}
	case "tools":
		next = u.buildToolSettingsOverlay()
	case "credential-providers":
		next = u.buildCredentialProvidersOverlay()
	case "credential-actions":
		var err error
		next, err = u.buildCredentialActionsOverlay(previous.settingKey)
		if err != nil {
			u.notifyMessage("error", err.Error())
			return previous
		}
	default:
		return previous
	}
	next.parent = previous.parent
	if len(next.items) > 0 {
		next.index = clamp(previous.index, 0, len(next.items)-1)
	}
	return next
}

func (u *UI) restoreOverlay(parent *overlay) {
	u.overlay = u.refreshOverlay(parent)
}

func (u *UI) openSettings() {
	u.overlay = u.buildSettingsOverlay()
}

func (u *UI) backOverlay() {
	if u.overlay == nil {
		return
	}
	u.restoreOverlay(u.overlay.parent)
}

func (u *UI) buildSettingsOverlay() *overlay {
	groups := settingsGroupChildren("")
	// "All settings" flat list first (from issue-1): searches every key.
	items := []string{"All settings"}
	values := []string{"all"}
	hints := []string{"all settings configuration every setting key label description category"}
	for _, group := range groups {
		items = append(items, group.title)
		values = append(values, group.id)
		hints = append(hints, group.title+" "+group.description)
	}
	return &overlay{
		title:       "Configuration",
		items:       items,
		values:      values,
		searchHints: hints,
		kind:        "settings",
		footer:      "j/k or ↑/↓ move · Enter open · / search · Esc close",
	}
}

// buildAllSettingsOverlay is issue-1's flat, searchable list of every
// setting key; the group tree above has no single "show me everything" view.
// settingKey is intentionally empty (refreshOverlay rebuilds the top level).
func (u *UI) buildAllSettingsOverlay() *overlay {
	fields := config.Settings()
	categories := make(map[string]config.SettingCategory, len(config.SettingCategories()))
	for _, category := range config.SettingCategories() {
		categories[category.ID] = category
	}
	items := make([]string, 0, len(fields))
	keys := make([]string, 0, len(fields))
	hints := make([]string, 0, len(fields))
	for _, field := range fields {
		value, err := config.SettingValue(u.cfg, field.Key)
		if err != nil {
			value = "unavailable"
		}
		category := categories[field.Category]
		items = append(items, fmt.Sprintf("%-30s %s", field.Label, settingValueLabel(field, value)))
		keys = append(keys, field.Key)
		hints = append(hints, strings.Join([]string{
			field.Key, field.Label, field.Description, field.Category, category.Title, category.Description,
		}, " "))
	}
	return &overlay{
		title:       "Configuration › All settings",
		items:       items,
		keys:        keys,
		searchHints: hints,
		kind:        "settings-category",
		footer:      "/ search · matches keys, labels, descriptions and categories · Enter edit · Esc back",
	}
}

func (u *UI) buildSettingsCategoryOverlay(id string) *overlay {
	group, ok := settingsGroupByID(id)
	if !ok {
		return &overlay{title: "Configuration", items: []string{"(unknown settings section)"}, kind: "info", footer: "Esc back"}
	}
	if id == "tools" {
		// The tools category opens the switchboard overlay, not raw text keys.
		return u.buildToolSettingsOverlay()
	}
	children := settingsGroupChildren(id)
	if len(children) > 0 {
		items := make([]string, 0, len(children))
		values := make([]string, 0, len(children))
		for _, child := range children {
			items = append(items, child.title)
			values = append(values, child.id)
		}
		return &overlay{
			title:      settingsGroupPath(id),
			items:      items,
			values:     values,
			settingKey: id,
			kind:       "settings-category",
			footer:     "j/k or ↑/↓ move · Enter open · Esc back",
		}
	}

	fields := config.Settings()
	items := make([]string, 0, len(group.keys))
	keys := make([]string, 0, len(group.keys))
	hints := make([]string, 0, len(group.keys))
	for _, key := range group.keys {
		for _, field := range fields {
			if field.Key != key {
				continue
			}
			value, err := config.SettingValue(u.cfg, field.Key)
			if err != nil {
				value = "unavailable"
			}
			items = append(items, fmt.Sprintf("%-30s %s", field.Label, settingValueLabel(field, value)))
			keys = append(keys, field.Key)
			hints = append(hints, field.Key+" "+field.Label+" "+field.Description)
			break
		}
	}
	return &overlay{
		title:       settingsGroupPath(id),
		items:       items,
		keys:        keys,
		settingKey:  id,
		searchHints: hints,
		kind:        "settings-category",
		footer:      "j/k or ↑/↓ move · Enter edit · / search · Esc back",
	}
}

func (u *UI) openSettingsGroup(id string) {
	u.pushOverlay(u.buildSettingsCategoryOverlay(id))
}

func (u *UI) selectSettingsOverlay(index int, ctx context.Context) {
	o := u.overlay
	if o == nil || index < 0 || index >= len(o.items) {
		return
	}
	switch o.kind {
	case "settings":
		if index < len(o.values) {
			if o.values[index] == "all" {
				u.pushOverlay(u.buildAllSettingsOverlay())
			} else {
				u.openSettingsGroup(o.values[index])
			}
		}
	case "settings-category":
		if len(o.values) > 0 {
			if index < len(o.values) {
				u.openSettingsGroup(o.values[index])
			}
		} else {
			u.changeSetting(index, ctx)
		}
	}
}

func settingValueLabel(field config.Setting, value string) string {
	switch field.Kind {
	case "bool":
		return onOff(value == "true")
	case "text-multiline":
		value = strings.ReplaceAll(value, "\n", " ↵ ")
		if value == "" {
			return "(empty)"
		}
	case "approval-rules":
		var rules []config.ApprovalRule
		if json.Unmarshal([]byte(value), &rules) == nil {
			if len(rules) == 0 {
				return "(none)"
			}
			return fmt.Sprintf("%d command prefixes", len(rules))
		}
	}
	if len([]rune(value)) > 52 {
		return string([]rune(value)[:49]) + "…"
	}
	return value
}

func providerDisplayName(provider string) string {
	switch provider {
	case "gemini":
		return "Google Antigravity · OAuth"
	case "google-api":
		return "Google APIs · shared key"
	case "gemini-api":
		return "Google Gemini Developer API"
	case "ai-studio":
		return "Google AI Studio"
	case "gemini-live":
		return "Google Gemini Live"
	case "openai":
		return "ChatGPT · OAuth"
	case "openai-api":
		return "OpenAI API"
	case "openai-compatible":
		return "OpenAI-compatible · local"
	case "openrouter":
		return "OpenRouter API"
	case "groq":
		return "Groq API"
	case "nvidia":
		return "NVIDIA API Catalog"
	default:
		return provider
	}
}

func credentialProviderLabel(provider string) string {
	return providerDisplayName(provider)
}

func (u *UI) buildCredentialProvidersOverlay() *overlay {
	items := make([]string, 0, len(credentialProviders))
	values := make([]string, 0, len(credentialProviders))
	for _, option := range credentialProviders {
		status, err := u.agent.ProviderAPIKeyStatus(option.id)
		state := "not configured"
		if err != nil {
			state = "status unavailable"
		} else {
			switch status.Source {
			case "saved":
				state = "saved locally"
			case "environment":
				state = "environment · " + status.Environment
			}
		}
		items = append(items, fmt.Sprintf("%-32s %s", option.label, state))
		values = append(values, option.id)
	}
	return &overlay{
		title:  "Configuration › Provider credentials",
		items:  items,
		values: values,
		kind:   "credential-providers",
		footer: "j/k or ↑/↓ move · Enter manage · Esc back · OAuth: /login and /logout",
	}
}

func (u *UI) openCredentialProviders() {
	u.pushOverlay(u.buildCredentialProvidersOverlay())
}

func (u *UI) buildCredentialActionsOverlay(provider string) (*overlay, error) {
	status, err := u.agent.ProviderAPIKeyStatus(provider)
	if err != nil {
		return nil, err
	}
	state := "not configured"
	switch status.Source {
	case "saved":
		state = "saved locally"
	case "environment":
		state = "environment · " + status.Environment
	}
	return &overlay{
		title:      "Configuration › Provider credentials › " + credentialProviderLabel(provider) + " · " + state,
		items:      []string{"Set or update API key", "Validate key via model catalogue", "Remove saved API key"},
		values:     []string{"set", "validate", "remove"},
		settingKey: provider,
		kind:       "credential-actions",
		footer:     "j/k or ↑/↓ move · Enter choose · Esc back",
	}, nil
}

func (u *UI) openCredentialActions(provider string) {
	next, err := u.buildCredentialActionsOverlay(provider)
	if err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	u.pushOverlay(next)
}

func (u *UI) runCredentialAction(provider, action string, ctx context.Context) {
	switch action {
	case "set":
		parent := u.overlay
		if u.lineMode {
			u.eraseLineOverlay()
		}
		u.overlay = nil
		u.configEdit = &settingEdit{
			key:    "credential:" + provider,
			label:  credentialProviderLabel(provider) + " API key",
			secret: true,
			parent: parent,
		}
		for i := range u.input {
			u.input[i] = 0
		}
		u.input = nil
		u.cursor = 0
		u.completionActive = false
		if u.lineMode {
			u.termWrite("\n" + u.col.bold + "Set " + credentialProviderLabel(provider) + " API key" + u.col.reset + "\n")
			u.termWrite(u.col.dim + "Input is hidden · Enter save · Esc cancel · Ctrl+V paste" + u.col.reset + "\n")
			u.renderLinePrompt()
		} else {
			u.render()
		}
		return
	case "validate":
		checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		if err := u.agent.ValidateProviderAPIKey(checkCtx, provider); err != nil {
			u.notifyMessage("error", credentialProviderLabel(provider)+" catalogue check failed: "+err.Error())
		} else {
			u.notifyMessage("success", credentialProviderLabel(provider)+" key accepted by its model catalogue; inference access depends on provider permissions and quota.")
		}
	case "remove":
		if err := u.agent.RemoveProviderAPIKey(provider); err != nil {
			u.notifyMessage("error", err.Error())
		} else {
			u.notifyMessage("success", "Saved "+credentialProviderLabel(provider)+" API key removed. Environment-provided keys are unchanged.")
		}
	default:
		u.notifyMessage("error", "unknown credential action")
	}
	current := u.overlay
	u.restoreOverlay(current)
	if u.lineMode {
		// notifyMessage redraws the prompt. Replace that transient prompt with
		// the refreshed credential menu exactly once.
		u.clearPrompt()
		u.renderLineOverlay()
	} else {
		u.render()
	}
}

func (u *UI) openSettingChoices(field config.Setting) {
	current, _ := config.SettingValue(u.cfg, field.Key)
	index := 0
	items := append([]string(nil), field.Options...)
	if field.Key == "modelProvider" {
		for i, provider := range field.Options {
			items[i] = providerDisplayName(provider)
		}
	}
	for i, value := range field.Options {
		if value == current {
			index = i
			break
		}
	}
	u.pushOverlay(&overlay{
		title:      field.Label,
		items:      items,
		values:     append([]string(nil), field.Options...),
		settingKey: field.Key,
		selected:   current,
		kind:       "config-choice",
		index:      index,
		footer:     "j/k or ↑/↓ move · Enter apply · Esc back",
	})
}

func effectiveSpinnerSpeed(speed string) string {
	if speed == "" {
		return "medium"
	}
	return speed
}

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

func (u *UI) changeOverlaySelection(ctx context.Context) {
	o := u.overlay
	if o == nil || len(o.items) == 0 || o.searchEmpty {
		return
	}
	switch o.kind {
	case "generated-role":
		if o.index == 0 {
			u.saveGeneratedRole()
		} else {
			u.discardGeneratedRole()
		}
	case "agents":
		if o.index < 0 || o.index >= len(o.values) {
			u.notifyMessage("error", "invalid agent role selection")
			return
		}
		u.selectAgentRole(o.values[o.index])
	case "system-prompts":
		if o.index >= 0 && o.index < len(o.values) {
			u.selectSystemPromptProfile(o.values[o.index])
		}
	case "quick-actions":
		u.selectQuickAction(o.index, ctx)
	case "skills":
		u.selectSkill(o.index)
	case "models":
		if o.index < 0 || o.index >= len(o.values) || strings.TrimSpace(o.values[o.index]) == "" {
			return
		}
		value := o.values[o.index]
		parent := o.parent
		u.selectModel(value)
		u.restoreOverlay(parent)
	case "model-providers":
		if o.index >= 0 && o.index < len(o.values) {
			u.selectModelProvider(o.values[o.index], ctx)
		}
	case "permissions":
		mode, ok := permissionModeAt(o.index)
		if !ok {
			u.notifyMessage("error", "invalid permission selection")
			return
		}
		u.setPermissionMode(mode)
	case "theme":
		if o.index < len(o.values) {
			u.overlay = nil
			if err := u.applyColorScheme(o.values[o.index]); err != nil {
				u.lines = append(u.lines, message{"error", err.Error()})
			} else {
				u.lines = append(u.lines, message{"success", "TUI color scheme: " + u.cfg.ColorScheme})
			}
		}
	case "resume":
		id := o.items[o.index]
		if o.index < len(o.values) && strings.TrimSpace(o.values[o.index]) != "" {
			id = o.values[o.index]
		}
		if err := u.agent.ResumeSession(id); err != nil {
			u.lines = append(u.lines, message{"error", err.Error()})
		} else {
			u.restoreChatHistory()
			u.lines = append(u.lines, message{"success", "Resumed " + id})
			u.overlay = nil
		}
	case "teamwork-home":
		u.selectTeamworkHome(o.index)
	case "teamwork-recoveries":
		u.selectTeamworkRecovery(o.index)
	case "scheduler-home":
		u.selectSchedulerHome(o.index)
	case "scheduler-triggers":
		u.selectSchedulerTrigger(o.index)
	case "scheduler-duration":
		u.selectSchedulerDuration(o.index)
	case "scheduler-actions":
		u.selectSchedulerAction(o.index)
	case "scheduler-review":
		u.selectSchedulerReview(o.index)
	case "scheduler-tasks":
		u.selectSchedulerTask(o.index)
	case "scheduler-task-actions":
		u.selectSchedulerTaskAction(o.index)
	case "scheduler-delete-confirm":
		u.confirmSchedulerDelete(o.index)
	case "scheduler-details":
		// Details are read-only; Enter has no action.
	case "scheduler-empty":
		u.startSchedulerDraft()
	case "completion":
		item := o.items[o.index]
		before := string(u.input[:u.cursor])
		idx := strings.LastIndex(before, "@")
		if idx >= 0 {
			u.saveUndo()
			u.input = []rune(before[:idx] + item + " " + string(u.input[u.cursor:]))
			u.cursor = len([]rune(before[:idx] + item + " "))
		}
		u.overlay = nil
	case "settings", "settings-category":
		u.selectSettingsOverlay(o.index, ctx)
	case "tools":
		u.toggleToolSetting(o.index)
	case "credential-providers":
		if o.index >= 0 && o.index < len(o.values) {
			u.openCredentialActions(o.values[o.index])
		}
	case "credential-actions":
		if o.index >= 0 && o.index < len(o.values) {
			provider, action := o.settingKey, o.values[o.index]
			u.runCredentialAction(provider, action, ctx)
		}
	case "config-choice":
		if o.index < len(o.values) {
			key, value := o.settingKey, o.values[o.index]
			parent := o.parent
			if err := u.applyConfigSetting(key, value); err != nil {
				u.notifyMessage("error", err.Error())
			}
			u.restoreOverlay(parent)
		}
	}
}

func (u *UI) changeSetting(index int, ctx context.Context) {
	if u.overlay == nil || index < 0 || index >= len(u.overlay.keys) {
		return
	}
	key := u.overlay.keys[index]
	var field config.Setting
	found := false
	for _, candidate := range config.Settings() {
		if candidate.Key == key {
			field = candidate
			found = true
			break
		}
	}
	if !found {
		return
	}

	switch field.Kind {
	case "bool":
		current, err := config.SettingValue(u.cfg, field.Key)
		if err != nil {
			u.notifyMessage("error", err.Error())
			return
		}
		next := "true"
		if current == "true" {
			next = "false"
		}
		parent := u.overlay
		if err := u.applyConfigSetting(field.Key, next); err != nil {
			u.notifyMessage("error", err.Error())
			return
		}
		u.restoreOverlay(parent)
	case "enum":
		u.openSettingChoices(field)
	case "model":
		u.fetchModels(ctx)
	case "credentials":
		u.openCredentialProviders()
	case "number", "text", "text-multiline", "approval-rules":
		u.beginSettingEdit(field)
	default:
		u.notifyMessage("error", "unsupported setting editor: "+field.Kind)
		return
	}
}

func (u *UI) applyConfigSetting(key, value string) error {
	next := u.cfg.Clone()
	if err := config.SetSetting(&next, key, value); err != nil {
		return err
	}
	if err := u.agent.UpdateConfig(next); err != nil {
		return err
	}
	u.cfg = u.agent.Config()
	u.showStatus = u.cfg.ShowStatus
	u.trajectory = u.cfg.Trajectory
	u.mouseMode = u.cfg.MouseMode
	u.col = newColors(u.cfg)
	u.visualCacheValid = false
	u.applyTerminalMode()
	if u.ticker != nil {
		u.ticker.Reset(u.animationSpeed())
	}
	if u.mouseMode && !u.lineMode {
		setMouseReporting(true)
	} else {
		setMouseReporting(false)
	}
	return nil
}

func (u *UI) beginSettingEdit(field config.Setting) {
	value, err := config.SettingValue(u.cfg, field.Key)
	if err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	if u.lineMode {
		u.eraseLineOverlay()
	}
	parent := u.overlay
	u.overlay = nil
	u.configEdit = &settingEdit{key: field.Key, label: field.Label, parent: parent}
	u.input = []rune(value)
	u.cursor = len(u.input)
	u.completionActive = false
	if u.lineMode {
		u.termWrite("\n" + u.col.bold + "Edit " + field.Label + u.col.reset + "\n")
		if description := strings.TrimSpace(field.Description); description != "" {
			u.termWrite(u.col.dim + description + u.col.reset + "\n")
		}
		u.termWrite(u.col.dim + "Enter save · Shift+Enter newline · Esc cancel · Ctrl+V paste" + u.col.reset + "\n")
		u.renderLinePrompt()
		return
	}
	u.render()
}

func (u *UI) finishSettingEdit(save bool) {
	edit := u.configEdit
	if edit == nil {
		return
	}
	if strings.HasPrefix(edit.key, "credential:") {
		provider := strings.TrimPrefix(edit.key, "credential:")
		var err error
		if save {
			err = u.agent.SetProviderAPIKey(provider, string(u.input))
		}
		for i := range u.input {
			u.input[i] = 0
		}
		u.configEdit = nil
		u.input = nil
		u.cursor = 0
		u.completionActive = false
		if err != nil {
			u.notifyMessage("error", "could not save provider API key: "+err.Error())
		} else if save {
			u.notifyMessage("success", credentialProviderLabel(provider)+" API key saved.")
		} else {
			u.notifyMessage("info", credentialProviderLabel(provider)+" API key unchanged.")
		}
		if edit.parent != nil {
			u.restoreOverlay(edit.parent)
		} else {
			u.openCredentialProviders()
		}
		if u.lineMode {
			if u.overlay != nil {
				u.renderLineOverlay()
			} else {
				u.printPrompt()
			}
		} else {
			u.render()
		}
		return
	}
	value := string(u.input)
	u.configEdit = nil
	u.input = nil
	u.cursor = 0
	u.completionActive = false

	if strings.HasPrefix(edit.key, "scheduler:") {
		field := strings.TrimPrefix(edit.key, "scheduler:")
		if save {
			u.handleSchedulerInput(field, value)
		} else {
			u.schedulerDraft = nil
			u.schedulerEventName = ""
			u.openSchedulerHome()
		}
		return
	}
	if strings.HasPrefix(edit.key, "teamwork:") {
		mode := teamworkModeFromEdit(edit.key)
		if save {
			u.startTeamworkMode(context.Background(), mode, value)
		} else {
			u.openTeamworkHome()
		}
		return
	}

	if save {
		if err := u.applyConfigSetting(edit.key, value); err != nil {
			u.notifyMessage("error", err.Error())
			if edit.parent != nil {
				u.restoreOverlay(edit.parent)
			} else {
				u.openSettings()
			}
			if u.lineMode {
				u.renderLineOverlay()
			} else {
				u.render()
			}
			return
		}
		u.notifyMessage("success", edit.label+" saved")
	} else {
		u.notifyMessage("info", edit.label+" unchanged")
	}
	if edit.parent != nil {
		u.restoreOverlay(edit.parent)
	} else {
		u.openSettings()
	}
	if u.lineMode {
		if u.overlay != nil {
			u.renderLineOverlay()
		} else {
			u.printPrompt()
		}
	} else {
		u.render()
	}
}

func (u *UI) handleConfigEditKey(key string) {
	if u.configEdit == nil {
		return
	}
	switch key {
	case "ENTER":
		u.finishSettingEdit(true)
		return
	case "SHIFT-ENTER", "CTRL-J":
		if u.configEdit.secret {
			u.notifyMessage("error", "API keys must be entered on one line.")
			return
		}
		u.input = append(u.input[:u.cursor], append([]rune{'\n'}, u.input[u.cursor:]...)...)
		u.cursor++
	case "ESC", "CTRL-C":
		u.finishSettingEdit(false)
		return
	case "LEFT", "CTRL-B":
		if u.cursor > 0 {
			u.cursor--
		}
	case "RIGHT", "CTRL-F":
		if u.cursor < len(u.input) {
			u.cursor++
		}
	case "UP", "CTRL-P":
		u.cursor = moveTextCursorVertical(u.input, u.cursor, -1)
	case "DOWN", "CTRL-N":
		u.cursor = moveTextCursorVertical(u.input, u.cursor, 1)
	case "HOME", "CTRL-A":
		start, _ := currentLineBounds(u.input, u.cursor)
		u.cursor = start
	case "END", "CTRL-E":
		_, end := currentLineBounds(u.input, u.cursor)
		u.cursor = end
	case "BACKSPACE", "CTRL-H":
		u.deleteBackward()
	case "CTRL-D":
		u.deleteForward()
	case "CTRL-W":
		u.killWordBackward()
	case "CTRL-U":
		u.killToLineStart()
	case "CTRL-K":
		u.killToLineEnd()
	case "ALT-B":
		u.moveWordBackward()
	case "ALT-F":
		u.moveWordForward()
	case "ALT-D":
		u.killWordForward()
	case "ALT-BACKSPACE":
		u.killWordBackward()
	case "CTRL-Y":
		u.yank()
	case "CTRL-T":
		u.transposeCharacters()
	case "CTRL-V":
		u.paste()
	default:
		if strings.HasPrefix(key, "RUNE:") {
			r := []rune(strings.TrimPrefix(key, "RUNE:"))
			if len(r) > 0 {
				u.input = append(u.input[:u.cursor], append(r, u.input[u.cursor:]...)...)
				u.cursor += len(r)
			}
		}
	}
	u.renderLinePrompt()
}

func moveTextCursorVertical(input []rune, cursor, direction int) int {
	cursor = clamp(cursor, 0, len(input))
	lineStart := cursor
	for lineStart > 0 && input[lineStart-1] != '\n' {
		lineStart--
	}
	column := cursor - lineStart
	if direction < 0 {
		if lineStart == 0 {
			return cursor
		}
		prevEnd := lineStart - 1
		prevStart := prevEnd
		for prevStart > 0 && input[prevStart-1] != '\n' {
			prevStart--
		}
		return prevStart + min(column, prevEnd-prevStart)
	}
	lineEnd := cursor
	for lineEnd < len(input) && input[lineEnd] != '\n' {
		lineEnd++
	}
	if lineEnd == len(input) {
		return cursor
	}
	nextStart := lineEnd + 1
	nextEnd := nextStart
	for nextEnd < len(input) && input[nextEnd] != '\n' {
		nextEnd++
	}
	return nextStart + min(column, nextEnd-nextStart)
}

func (u *UI) printHelpLine() {
	u.clearPrompt()
	u.termWrite(u.col.bold + "Commands" + u.col.reset + "\n")
	names := append([]string(nil), commandNames...)
	for _, name := range names {
		desc := commandDescription[name]
		if desc == "" {
			desc = "Compatibility command"
		}
		u.termWrite(fmt.Sprintf("  %-18s %s\n", name, desc))
	}
	u.printPrompt()
}

func (u *UI) eraseLineOverlay() {
	rows := u.lineOverlayRows
	if rows <= 0 {
		return
	}
	var b strings.Builder
	b.WriteString("\x1b[?2026h")
	fmt.Fprintf(&b, "\x1b[%dA", rows)
	for i := 0; i < rows; i++ {
		b.WriteString("\r\x1b[2K")
		if i+1 < rows {
			b.WriteString("\x1b[1B")
		}
	}
	// A one-row overlay must not emit ESC[0A: that moves the cursor up one
	// extra row and makes the next prompt overwrite transcript output.
	if rows > 1 {
		fmt.Fprintf(&b, "\x1b[%dA", rows-1)
	}
	b.WriteString("\r\x1b[?2026l")
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	_, _ = os.Stdout.WriteString(b.String())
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

func (u *UI) changeLineOverlaySelection(ctx context.Context) {
	o := u.overlay
	if o == nil || o.searchEmpty {
		return
	}
	switch o.kind {
	case "generated-role":
		if o.index == 0 {
			u.saveGeneratedRole()
		} else {
			u.discardGeneratedRole()
		}
	case "agents":
		if o.index >= 0 && o.index < len(o.values) {
			u.selectAgentRole(o.values[o.index])
		} else {
			u.overlay = nil
			u.notifyMessage("error", "invalid agent role selection")
		}
	case "system-prompts":
		if o.index >= 0 && o.index < len(o.values) {
			u.selectSystemPromptProfile(o.values[o.index])
		} else {
			u.overlay = nil
			u.notifyMessage("error", "invalid system prompt selection")
		}
	case "quick-actions":
		u.selectQuickAction(o.index, ctx)
	case "skills":
		u.selectSkill(o.index)
	case "completion":
		if o.index >= 0 && o.index < len(o.items) {
			item := o.items[o.index]
			before := string(u.input[:u.cursor])
			idx := strings.LastIndex(before, "@")
			if idx >= 0 {
				u.saveUndo()
				u.input = []rune(before[:idx] + item + " " + string(u.input[u.cursor:]))
				u.cursor = len([]rune(before[:idx] + item + " "))
			}
		}
		u.overlay = nil
		u.printPrompt()
	case "info":
		// Read-only overlays stay open when Enter is pressed.
	case "models":
		if o.index < 0 || o.index >= len(o.values) || strings.TrimSpace(o.values[o.index]) == "" {
			u.renderLineOverlay()
			return
		}
		value := o.values[o.index]
		parent := o.parent
		u.overlay = nil
		u.selectModel(value)
		u.restoreOverlay(parent)
		if u.overlay != nil {
			u.renderLineOverlay()
		} else {
			u.printPrompt()
		}
	case "model-providers":
		if o.index >= 0 && o.index < len(o.values) {
			u.selectModelProvider(o.values[o.index], ctx)
		}
		if u.overlay != nil {
			u.renderLineOverlay()
		} else if !u.modelLoading {
			u.printPrompt()
		}
	case "teamwork-home":
		u.selectTeamworkHome(o.index)
	case "teamwork-recoveries":
		u.selectTeamworkRecovery(o.index)
	case "scheduler-home":
		u.selectSchedulerHome(o.index)
	case "scheduler-triggers":
		u.selectSchedulerTrigger(o.index)
	case "scheduler-duration":
		u.selectSchedulerDuration(o.index)
	case "scheduler-actions":
		u.selectSchedulerAction(o.index)
	case "scheduler-review":
		u.selectSchedulerReview(o.index)
	case "scheduler-tasks":
		u.selectSchedulerTask(o.index)
	case "scheduler-task-actions":
		u.selectSchedulerTaskAction(o.index)
	case "scheduler-delete-confirm":
		u.confirmSchedulerDelete(o.index)
	case "scheduler-details":
		// Details are read-only; Enter has no action.
	case "scheduler-empty":
		u.startSchedulerDraft()
	case "settings", "settings-category":
		u.selectSettingsOverlay(o.index, ctx)
	case "tools":
		u.toggleToolSetting(o.index)
		if u.overlay != nil {
			u.renderLineOverlay()
		} else {
			u.printPrompt()
		}
	case "credential-providers":
		if o.index >= 0 && o.index < len(o.values) {
			u.openCredentialActions(o.values[o.index])
		}
		if u.overlay != nil {
			u.renderLineOverlay()
		} else {
			u.printPrompt()
		}
	case "credential-actions":
		if o.index >= 0 && o.index < len(o.values) {
			provider, action := o.settingKey, o.values[o.index]
			// runCredentialAction owns the single refresh/repaint for this
			// transition. Rendering again here duplicated the same menu.
			u.runCredentialAction(provider, action, ctx)
		}
	case "config-choice":
		if o.index < len(o.values) {
			key, value := o.settingKey, o.values[o.index]
			parent := o.parent
			if err := u.applyConfigSetting(key, value); err != nil {
				u.termWrite(u.paint("error", err.Error()) + "\n")
			}
			u.restoreOverlay(parent)
			if u.overlay != nil {
				u.renderLineOverlay()
			} else {
				u.printPrompt()
			}
		}
	case "permissions":
		mode, ok := permissionModeAt(o.index)
		if !ok {
			u.overlay = nil
			u.notifyMessage("error", "invalid permission selection")
			return
		}
		if !u.setPermissionMode(mode) {
			u.renderLineOverlay()
			return
		}
		u.openSettings()
		u.renderLineOverlay()
	case "theme":
		if o.index < len(o.values) {
			u.overlay = nil
			if err := u.applyColorScheme(o.values[o.index]); err != nil {
				u.notifyMessage("error", err.Error())
			} else {
				u.notifyMessage("success", "TUI color scheme: "+u.cfg.ColorScheme)
			}
		}
	case "resume":
		if o.index >= len(o.values) {
			u.overlay = nil
			u.printPrompt()
			return
		}
		id := o.values[o.index]
		if err := u.agent.ResumeSession(id); err != nil {
			u.overlay = nil
			u.termWrite(u.paint("error", err.Error()) + "\n")
			u.printPrompt()
			return
		}
		u.restoreChatHistory()
		u.overlay = nil
		u.termWrite(u.paint("success", "Resumed "+id) + "\n")
		u.printPrompt()
	}
	// Some read-only or validation-failure paths intentionally keep the menu open.
	// Enter erased the old line-mode rendering, so restore it instead of leaving a blank TUI.
	if u.overlay != nil && u.lineOverlayRows == 0 {
		u.renderLineOverlay()
	}
}
func (u *UI) printResumeLine() {
	entries, err := u.agent.SessionList(24)
	u.clearPrompt()
	if err != nil {
		u.termWrite(u.paint("error", err.Error()) + "\n")
		u.printPrompt()
		return
	}
	if len(entries) == 0 {
		u.termWrite("No saved conversations\n")
		u.printPrompt()
		return
	}
	u.termWrite(u.col.bold + "Conversations" + u.col.reset + "\n")
	for _, entry := range entries {
		u.termWrite(fmt.Sprintf("  %s  ·  %s\n", entry.ID, entry.ModTime.Local().Format("2006-01-02 15:04")))
	}
	u.termWrite(u.col.dim + "Use /resume <id> to continue one." + u.col.reset + "\n")
	u.printPrompt()
}

// modelCatalogCacheTTL bounds how often reopening the model picker re-fetches
// the provider catalogue; within the window the loaded list is reused.
const modelCatalogCacheTTL = 5 * time.Minute

func (u *UI) fetchModels(ctx context.Context) {
	if u.modelLoading {
		return
	}
	// Reuse a recently loaded catalogue for the same provider instead of
	// hitting the provider again on every picker open.
	if len(u.modelOptions) > 0 &&
		u.modelOptionsProvider == u.cfg.ModelProvider &&
		!u.modelOptionsLoadedAt.IsZero() &&
		time.Since(u.modelOptionsLoadedAt) < modelCatalogCacheTTL {
		u.pendingOverlayParent = u.overlay
		u.overlay = nil
		u.handleEvent(uiEvent{kind: "models", models: u.modelOptions, ok: true})
		return
	}
	u.pendingOverlayParent = u.overlay
	u.overlay = nil
	u.modelLoading = true
	u.status = "Loading models"
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.col.dim + "Loading current model catalog…" + u.col.reset + "\n")
	}
	go func() {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		models, err := u.agent.ListModelOptions(c)
		if err != nil {
			u.events <- uiEvent{kind: "models", text: err.Error(), ok: false}
			return
		}
		u.events <- uiEvent{kind: "models", models: models, ok: true}
	}()
}

type agentRoleOption struct {
	name        string
	description string
}

func newAgentRoleOverlay(roles []agentRoleOption, active string) (*overlay, error) {
	if len(roles) == 0 {
		return nil, fmt.Errorf("no agent roles are available")
	}
	items := make([]string, 0, len(roles))
	values := make([]string, 0, len(roles))
	seen := make(map[string]bool, len(roles))
	selected := ""
	index := 0
	for i, role := range roles {
		name := strings.TrimSpace(role.name)
		if name == "" {
			return nil, fmt.Errorf("agent role %d has an empty name", i+1)
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, fmt.Errorf("duplicate agent role %q", name)
		}
		seen[key] = true
		items = append(items, fmt.Sprintf("%-12s %s", name, strings.TrimSpace(role.description)))
		values = append(values, name)
		if strings.EqualFold(name, strings.TrimSpace(active)) {
			selected = name
			index = i
		}
	}
	return &overlay{
		title:    "Agent roles",
		items:    items,
		values:   values,
		selected: selected,
		index:    index,
		kind:     "agents",
		footer:   "↑/↓ select · Enter apply · Esc close",
	}, nil
}

func (u *UI) selectAgentRole(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		u.notifyMessage("error", "invalid agent role selection")
		return
	}
	if err := u.agent.SetRole(name); err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	u.cfg = u.agent.Config()
	u.overlay = nil
	u.notifyMessage("success", "Active role: "+u.agent.RoleName())
}

func (u *UI) fetchAgents() {
	roles, err := agent.ListRoles()
	if err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	options := make([]agentRoleOption, 0, len(roles))
	for _, role := range roles {
		options = append(options, agentRoleOption{name: role.Name, description: role.Description})
	}
	picker, err := newAgentRoleOverlay(options, u.agent.RoleName())
	if err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	u.overlay = picker
	if u.lineMode {
		u.clearPrompt()
		u.renderLineOverlay()
	}
}
func (u *UI) selectSystemPromptProfile(name string) {
	if u.agent == nil {
		u.notifyMessage("error", "system prompt selection requires an active agent")
		return
	}
	if err := u.agent.SetSystemPromptProfile(name); err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	u.cfg = u.agent.Config()
	u.overlay = nil
	u.notifyMessage("success", "Active system prompt: "+u.cfg.SystemPromptProfile)
}

func (u *UI) fetchSystemPrompts() {
	profiles, err := agent.ListSystemPromptProfiles()
	if err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	items := make([]string, 0, len(profiles))
	values := make([]string, 0, len(profiles))
	selected := 0
	for _, profile := range profiles {
		label := profile
		if strings.EqualFold(profile, u.cfg.SystemPromptProfile) {
			label += "  · active"
			selected = len(items)
		}
		items = append(items, label)
		values = append(values, profile)
	}
	if len(items) == 0 {
		u.notifyMessage("info", "No system prompt profiles found")
		return
	}
	u.overlay = &overlay{
		title:  "System prompts",
		items:  items,
		values: values,
		index:  selected,
		kind:   "system-prompts",
		footer: "↑/↓ select · Enter apply · Esc close · Tab completes filenames",
	}
	if u.lineMode {
		u.clearPrompt()
		u.renderLineOverlay()
	}
}

func modelOptionDisplayLabel(model gemini.ModelOption) string {
	label := formatModelOption(model)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(model.ID)), "gemini-") &&
		strings.TrimSpace(model.DisplayName) != "" &&
		!strings.EqualFold(strings.TrimSpace(model.DisplayName), strings.TrimSpace(model.ID)) {
		label += "  [" + model.ID + "]"
	}
	if len(model.SupportedEfforts) > 0 {
		label += "  [" + strings.Join(model.SupportedEfforts, "/") + "]"
	} else if model.ReasoningKnown {
		label += "  [default only]"
	}
	if model.NonChat {
		switch {
		case hasModelFilterTerm(model, "task:tts"):
			label += "  [TTS · not chat]"
		case hasModelFilterTerm(model, "task:stt"):
			label += "  [STT · not chat]"
		default:
			label += "  [not chat]"
		}
	}
	return label
}

func hasModelFilterTerm(model gemini.ModelOption, want string) bool {
	for _, term := range model.FilterTerms {
		if strings.EqualFold(strings.TrimSpace(term), want) {
			return true
		}
	}
	return false
}

// filterModelEntries performs case-insensitive AND matching over model IDs and labels.
func filterModelEntries(items, values []string, query string) ([]string, []string) {
	return filterModelEntriesWithTerms(items, values, nil, query)
}

func filterModelEntriesWithTerms(items, values []string, metadata [][]string, query string) ([]string, []string) {
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	filteredItems := make([]string, 0, len(items))
	filteredValues := make([]string, 0, len(values))
	for i, item := range items {
		if i >= len(values) {
			break
		}
		searchable := strings.ToLower(values[i] + " " + item)
		if i < len(metadata) {
			searchable += " " + strings.ToLower(strings.Join(metadata[i], " "))
		}
		matched := true
		for _, term := range terms {
			if !strings.Contains(searchable, term) {
				matched = false
				break
			}
		}
		if matched {
			filteredItems = append(filteredItems, item)
			filteredValues = append(filteredValues, values[i])
		}
	}
	return filteredItems, filteredValues
}

func newModelPickerOverlay(models []gemini.ModelOption, filter string, configs ...config.Config) *overlay {
	o := &overlay{
		title:  "Models",
		kind:   "models",
		filter: strings.TrimSpace(filter),
		footer: "type to filter · ↑/↓ move · w search mode · Enter select · ` providers · Esc back",
	}
	o.allItems = make([]string, 0, len(models))
	o.allValues = make([]string, 0, len(models))
	o.allFilterTerms = make([][]string, 0, len(models))
	idsOnly := len(configs) > 0 &&
		(strings.EqualFold(strings.TrimSpace(configs[0].ModelProvider), "gemini") ||
			strings.EqualFold(strings.TrimSpace(configs[0].ModelProvider), "gemini-api"))
	for _, model := range models {
		label := modelOptionDisplayLabel(model)
		if idsOnly {
			label = model.ID
		}
		if len(configs) > 0 {
			label += "  [search: " + configs[0].ModelSearchMode(configs[0].ModelProvider, model.ID) + "]"
		}
		o.allItems = append(o.allItems, label)
		o.allValues = append(o.allValues, model.ID)
		o.allFilterTerms = append(o.allFilterTerms, append([]string(nil), model.FilterTerms...))
	}
	applyModelPickerFilter(o, o.filter, "")
	return o
}

func (u *UI) cycleSelectedModelSearchMode() {
	o := u.overlay
	if o == nil || o.kind != "models" || o.index < 0 || o.index >= len(o.values) || u.agent == nil {
		return
	}
	modelID := o.values[o.index]
	modes := agent.SearchModesForModel(u.cfg.ModelProvider, modelID)
	current := u.cfg.ModelSearchMode(u.cfg.ModelProvider, modelID)
	nextMode := modes[0]
	for i, mode := range modes {
		if mode == current {
			nextMode = modes[(i+1)%len(modes)]
			break
		}
	}
	next := u.cfg
	if err := next.SetModelSearchMode(u.cfg.ModelProvider, modelID, nextMode); err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	if err := u.agent.UpdateConfig(next); err != nil {
		u.notifyMessage("error", "could not save model search mode: "+err.Error())
		return
	}
	u.cfg = u.agent.Config()
	for i, id := range o.allValues {
		if id != modelID {
			continue
		}
		label := id
		for _, model := range u.modelOptions {
			if model.ID == id {
				label = modelOptionDisplayLabel(model)
				break
			}
		}
		o.allItems[i] = label + "  [search: " + nextMode + "]"
		break
	}
	applyModelPickerFilter(o, o.filter, modelID)
}

func applyModelPickerFilter(o *overlay, query, selectedID string) {
	if o == nil || o.kind != "models" {
		return
	}
	o.filter = query
	o.items, o.values = filterModelEntriesWithTerms(o.allItems, o.allValues, o.allFilterTerms, query)
	o.index = 0
	if selectedID != "" {
		for i, id := range o.values {
			if strings.EqualFold(id, selectedID) {
				o.index = i
				break
			}
		}
	}
	o.title = "Models"
	if strings.TrimSpace(query) != "" {
		o.title += " · " + strings.TrimSpace(query)
	}
	if len(o.values) == 0 {
		o.items = []string{"(no models match this filter)"}
		o.values = []string{""}
	}
	updateModelPickerFooter(o)
}

func updateModelPickerFooter(o *overlay) {
	if o == nil || o.kind != "models" {
		return
	}
	matches := 0
	if len(o.values) > 0 && o.values[0] != "" {
		matches = len(o.values)
	}
	o.footer = fmt.Sprintf("%d/%d models · type to filter · ↑/↓ move · w search mode · Enter select · ` providers · Esc back", matches, len(o.allValues))
}

func (u *UI) updateModelPickerFilter(query string) {
	o := u.overlay
	if o == nil || o.kind != "models" {
		return
	}
	selectedID := ""
	if o.index >= 0 && o.index < len(o.values) {
		selectedID = o.values[o.index]
	}
	// Search is transient. Per-provider saved filters are configured in Settings.
	applyModelPickerFilter(o, query, selectedID)
}

var modelPickerProviders = []string{
	"gemini", "gemini-api", "ai-studio", "gemini-live",
	"openai", "openai-api", "openai-compatible", "openrouter", "groq", "nvidia",
}

func newModelProviderOverlay(active string) *overlay {
	o := &overlay{
		title:    "Model providers",
		kind:     "model-providers",
		selected: active,
		footer:   "↑/↓ move · Enter switch · Esc back",
	}
	for _, provider := range modelPickerProviders {
		label := providerDisplayName(provider)
		if provider == active {
			label = "✓ " + label + " · active"
			o.index = len(o.values)
		}
		o.items = append(o.items, fmt.Sprintf("%-40s (%s)", label, provider))
		o.values = append(o.values, provider)
	}
	return o
}

func (u *UI) openModelProviderSwitcher() {
	u.pushOverlay(newModelProviderOverlay(u.cfg.ModelProvider))
}

func (u *UI) selectModelProvider(provider string, ctx context.Context) {
	chooser := u.overlay
	if chooser == nil || chooser.kind != "model-providers" || chooser.parent == nil || chooser.parent.kind != "models" {
		return
	}
	modelPicker := chooser.parent
	if !config.IsSupportedModelProvider(provider) {
		u.notifyMessage("error", "unsupported model provider "+provider)
		return
	}
	if provider == u.cfg.ModelProvider {
		u.overlay = modelPicker
		return
	}

	// Drop the old picker before rebuilding the provider client. A failed
	// catalogue request must never leave stale model IDs available to select.
	u.overlay = modelPicker.parent
	if err := u.applyConfigSetting("modelProvider", provider); err != nil {
		u.overlay = chooser
		u.notifyMessage("error", "could not switch model provider: "+err.Error())
		return
	}
	u.modelOptions = nil
	u.setTitle()
	u.fetchModels(ctx)
}

func (u *UI) handleModelPickerKey(key string) bool {
	o := u.overlay
	if o == nil || o.kind != "models" {
		return false
	}
	if key == "RUNE:`" {
		u.openModelProviderSwitcher()
		return true
	}

	switch key {
	case "UP":
		if o.index > 0 {
			o.index--
		}
		return true
	case "DOWN":
		if o.index+1 < len(o.items) {
			o.index++
		}
		return true
	case "RUNE:w":
		if o.filter == "" {
			u.cycleSelectedModelSearchMode()
			return true
		}
	case "RUNE:j":
		// Consume vi movement even at the list boundary. Falling through used
		// to append "j" to the empty filter, silently entering search mode.
		if o.filter == "" {
			if o.index+1 < len(o.items) {
				o.index++
			}
			return true
		}
	case "RUNE:k":
		if o.filter == "" {
			if o.index > 0 {
				o.index--
			}
			return true
		}
	case "BACKSPACE", "CTRL-H":
		runes := []rune(o.filter)
		if len(runes) > 0 {
			u.updateModelPickerFilter(string(runes[:len(runes)-1]))
		}
		return true
	case "CTRL-U":
		u.updateModelPickerFilter("")
		return true
	case "CTRL-W":
		query := strings.TrimRight(o.filter, " \t")
		if cut := strings.LastIndexAny(query, " \t"); cut >= 0 {
			query = query[:cut+1]
		} else {
			query = ""
		}
		u.updateModelPickerFilter(query)
		return true
	}

	// Enter and Escape fall through to the normal overlay dispatcher:
	// Enter selects on the first press; Escape closes or returns to the parent.
	if strings.HasPrefix(key, "RUNE:") {
		runes := []rune(strings.TrimPrefix(key, "RUNE:"))
		if len(runes) == 0 || runes[0] < 0x20 {
			return false
		}
		if len([]rune(o.filter)) >= 256 {
			return true
		}
		u.updateModelPickerFilter(o.filter + string(runes))
		return true
	}
	return false
}

func formatModelOption(model gemini.ModelOption) string {
	return model.Label()
}

func (u *UI) selectModelArg(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("usage: /model <model-id>")
	}
	for _, model := range u.modelOptions {
		if strings.EqualFold(name, model.ID) || strings.EqualFold(name, model.Label()) {
			u.selectModelOption(model)
			return nil
		}
	}
	if u.cfg.ModelProvider == "gemini" {
		if !validCustomModelID(name) {
			return fmt.Errorf("invalid Antigravity model ID %q; use up to 256 letters, digits, '.', '-', '_', or '/' without spaces", name)
		}
		return u.selectCustomModel(name)
	}
	return fmt.Errorf("unknown model %q; use /model to choose an available model", name)
}

// validCustomModelID mirrors the identifier character set accepted by the
// Antigravity catalogue parser. It validates syntax only, not account access.
func validCustomModelID(id string) bool {
	if id == "" || len(id) > 256 || strings.TrimSpace(id) != id {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
			r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == '/') {
			return false
		}
	}
	return true
}

func (u *UI) selectCustomModel(name string) error {
	if err := u.agent.SetModel(name); err != nil {
		return err
	}
	u.cfg = u.agent.Config()
	u.persistConfig()
	u.setTitle()
	msg := "Custom Antigravity model: " + u.agent.Model() + " · availability unverified until first request"
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.paint("success", msg) + "\n")
		u.printPrompt()
	} else {
		u.lines = append(u.lines, message{"success", msg})
	}
	return nil
}

func (u *UI) selectModelOption(model gemini.ModelOption) {
	if err := u.agent.SetModelOption(model); err != nil {
		u.lines = append(u.lines, message{"error", err.Error()})
		return
	}
	u.cfg = u.agent.Config()
	u.persistConfig()
	u.setTitle()
	msg := "Model: " + u.agent.Model() + " · effort " + u.agent.Effort()
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.paint("success", msg) + "\n")
		u.printPrompt()
	} else {
		u.lines = append(u.lines, message{"success", msg})
	}
}

func (u *UI) selectModel(name string) {
	name = strings.TrimSpace(name)
	for _, model := range u.modelOptions {
		if strings.EqualFold(model.ID, name) {
			u.selectModelOption(model)
			return
		}
	}
	if err := u.agent.SetModel(name); err != nil {
		u.lines = append(u.lines, message{"error", err.Error()})
		return
	}
	u.cfg = u.agent.Config()
	u.persistConfig()
	u.setTitle()
	msg := "Model: " + u.agent.Model()
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.paint("success", msg) + "\n")
		u.printPrompt()
	} else {
		u.lines = append(u.lines, message{"success", msg})
	}
}

func (u *UI) openResume() {
	entries, err := u.agent.SessionList(24)
	if err != nil {
		u.lines = append(u.lines, message{"error", err.Error()})
		return
	}
	items := make([]string, 0, len(entries))
	values := make([]string, 0, len(entries))
	for _, entry := range entries {
		items = append(items, fmt.Sprintf("%s  ·  %s", entry.ID, entry.ModTime.Local().Format("2006-01-02 15:04")))
		values = append(values, entry.ID)
	}
	if len(items) == 0 {
		u.lines = append(u.lines, message{"info", "No saved conversations"})
		return
	}
	u.overlay = &overlay{
		title:  "Conversations",
		items:  items,
		values: values,
		kind:   "resume",
		footer: "↑/↓ select · Enter resume · Esc close",
	}
}

func (u *UI) openDirectory(rel, title string) {
	root := filepath.Join(u.agent.WorkspaceRoot(), rel)
	entries, err := os.ReadDir(root)
	if err != nil {
		u.lines = append(u.lines, message{"info", title + ": none found"})
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	items := make([]string, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.Name())
	}
	if len(items) == 0 {
		items = []string{"(empty)"}
	}
	u.overlay = &overlay{title: title, items: items, kind: "info", footer: "↑/↓ select · Esc close"}
}

func (u *UI) showDiff() {
	cmd := exec.Command("git", "-C", u.agent.WorkspaceRoot(), "diff", "--no-ext-diff")
	b, err := cmd.CombinedOutput()
	if err != nil {
		u.lines = append(u.lines, message{"error", "git diff: " + err.Error()})
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		s = "(no changes)"
	}
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.col.bold + "git diff" + u.col.reset + "\n")
		u.termWrite(u.paint("diff", s) + "\n")
		u.printPrompt()
	} else {
		u.addBlock("git diff", s, "diff")
	}
}

func (u *UI) startShell(ctx context.Context, command string) {
	if strings.TrimSpace(command) == "" {
		return
	}
	u.interrupting = false
	if u.lineMode {
		u.clearPrompt()
		u.termWrite(u.col.yellow + "$ " + command + u.col.reset + "\n")
		u.working = true
		u.status = "Waiting for approval"
	} else {
		u.lines = append(u.lines, message{"shell", "$ " + command})
		u.working = true
		u.status = "Waiting for approval"
	}
	runCtx, cancel := context.WithCancel(ctx)
	u.cancel = cancel
	go func() {
		result := u.agent.RunShell(runCtx, command)
		ev := uiEvent{kind: "shell_done", command: command, text: result.Output, ok: result.OK}
		if !result.OK {
			ev.output = result.Output
		}
		u.events <- ev
	}()
}

func (u *UI) openPath(path string) {
	u.suspendAndRun(editorName(u.cfg), []string{path}, "")
}

func (u *UI) openShell() {
	if backend := strings.TrimSpace(u.cfg.ShellBackend); runtime.GOOS == "windows" {
		// Honor the configured/detected shell backend for interactive
		// handoff; this stays strictly separate from tool execution.
		resolved := tools.ResolveShellBackend(strings.TrimSpace(backend))
		exe, err := tools.ShellBackendExecutable(resolved)
		if err == nil {
			u.suspendAndRun(exe, []string{}, "")
			return
		}
		u.notifyMessage("warning", err.Error())
		// Fall through to the legacy COMSPEC/$SHELL path.
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" && runtime.GOOS == "windows" {
		shell = strings.TrimSpace(os.Getenv("COMSPEC"))
		if shell == "" {
			root := strings.TrimSpace(os.Getenv("SystemRoot"))
			if root != "" {
				shell = filepath.Join(root, "System32", "cmd.exe")
			} else {
				shell = "cmd.exe"
			}
		}
		u.suspendAndRun(shell, []string{"/d"}, "")
		return
	}
	if shell == "" {
		if path, err := exec.LookPath("bash"); err == nil {
			shell = path
		} else if path, err := exec.LookPath("sh"); err == nil {
			shell = path
		} else {
			u.notifyMessage("error", "no interactive shell was found; set $SHELL")
			return
		}
	}
	u.suspendAndRun(shell, []string{"-i"}, "")
}

func (u *UI) openEditor() {
	f, err := os.CreateTemp("", "agy-prompt-*.txt")
	if err != nil {
		u.lines = append(u.lines, message{"error", err.Error()})
		return
	}
	name := f.Name()
	_, _ = f.WriteString(string(u.input))
	_ = f.Close()
	u.suspendAndRun(editorName(u.cfg), []string{name}, name)
}

func (u *UI) suspendAndRun(program string, args []string, editPath string) {
	u.suspendAndCall(program, editPath, func() error {
		cmd := exec.Command(program, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return runTerminalCommand(cmd)
	})
}

// suspendAndCall pauses terminal input, restores the caller's terminal mode,
// runs fn with the terminal, and then rebuilds the retained-screen UI. It is
// shared by the shell handoff, the external editor, and OAuth login so none of
// them fights the TUI key loop for stdin.
func (u *UI) suspendAndCall(label, editPath string, fn func() error) {
	pausedInput := false
	if u.inputReader != nil {
		if err := u.inputReader.Pause(); err != nil {
			u.notifyMessage("error", "pause terminal input: "+err.Error())
			return
		}
		pausedInput = true
		defer func() {
			if pausedInput {
				if err := u.inputReader.Resume(); err != nil {
					u.notifyMessage("error", "resume terminal input: "+err.Error())
				}
			}
		}()
	}
	for {
		select {
		case <-u.keys:
		default:
			goto inputDrained
		}
	}
inputDrained:
	if u.lineMode {
		u.clearPrompt()
	}
	u.streamMu.Lock()
	u.terminalHandoff = true
	u.streamMu.Unlock()
	u.raw.restore()
	setBracketedPaste(false)
	setEnhancedKeyboard(false)
	setMouseReporting(false)
	fmt.Print("\r\x1b[2K\x1b[?25h\x1b[0m")
	if u.altScreenActive {
		leaveAltScreen()
	}
	err := fn()
	if u.altScreenActive {
		enterAltScreen()
	}
	fmt.Print("\x1b[?25h\x1b[0m")
	next, rawErr := rawMode()
	if rawErr == nil {
		u.raw = next
		if !u.lineMode {
			setBracketedPaste(true)
			setEnhancedKeyboard(true)
		}
		u.applyTerminalMode()
	} else if u.lineMode {
		u.termWrite(u.paint("error", rawErr.Error()) + "\n")
	} else {
		u.lines = append(u.lines, message{"error", rawErr.Error()})
	}
	if err != nil {
		if u.lineMode {
			u.termWrite(u.paint("error", label+": "+err.Error()) + "\n")
		} else {
			u.lines = append(u.lines, message{"error", label + ": " + err.Error()})
		}
	}
	if editPath != "" {
		defer os.Remove(editPath)
		if b, readErr := os.ReadFile(editPath); readErr == nil {
			u.input = []rune(strings.TrimSuffix(string(b), "\n"))
			u.cursor = len(u.input)
		}
	}
	u.streamMu.Lock()
	u.terminalHandoff = false
	u.streamMu.Unlock()
	u.flushStream()
	deferred := u.deferredEvents
	u.deferredEvents = nil
	wasWorking := u.working
	for _, event := range deferred {
		u.handleEvent(event)
	}
	if u.lineMode {
		if u.overlay != nil || (wasWorking && !u.working) {
			return
		}
		u.printPrompt()
		return
	}
	u.visualCacheValid = false
	u.render()
}

func (u *UI) copyLast() {
	text := strings.TrimSpace(u.agent.LastResponse())
	if text == "" {
		u.lines = append(u.lines, message{"warning", "No response to copy"})
		return
	}
	if err := writeClipboard(text); err != nil {
		u.notifyMessage("warning", err.Error())
		return
	}
	u.lines = append(u.lines, message{"success", "Copied last response"})
}

func (u *UI) paste() {
	text, err := readClipboard()
	if err != nil {
		u.notifyMessage("warning", err.Error())
		return
	}
	u.insertPastedText(text)
}

func (u *UI) complete() {
	before := string(u.input[:clamp(u.cursor, 0, len(u.input))])
	if strings.HasPrefix(before, "/model ") {
		u.fetchModels(context.Background())
		return
	}
	u.updateCompletion()
}
func (u *UI) updateCompletion() {
	if !u.completionTokenContext().valid {
		u.completionActive = false
		u.completionIndex = 0
		u.completionOffset = 0
		u.resetSessionCompletionCache()
		return
	}
	u.completionIndex = 0
	u.completionOffset = 0
	u.completionActive = len(u.completionMatches()) > 0
}

func (u *UI) completionMatches() []string {
	ctx := u.completionTokenContext()
	if !ctx.valid {
		u.resetSessionCompletionCache()
		return nil
	}
	if ctx.commandOnly {
		u.resetSessionCompletionCache()
		return u.completionCommandMatches(ctx)
	}
	if ctx.command != "/resume" && ctx.command != "/conversation" && ctx.command != "/switch" {
		u.resetSessionCompletionCache()
	}
	return u.dynamicArgumentCompletions(ctx)
}

func (u *UI) resetSessionCompletionCache() {
	u.completionSessionCommand = ""
	u.completionSessionEntries = nil
	u.completionSessionLoaded = false
}
func (u *UI) tryAcceptCompletion() bool {
	if !u.completionActive {
		return false
	}
	ctx := u.completionTokenContext()
	matches := u.completionMatches()
	if len(matches) == 0 || !ctx.valid {
		u.completionActive = false
		u.completionOffset = 0
		return false
	}
	if u.completionIndex >= len(matches) {
		u.completionIndex = len(matches) - 1
	}
	u.history.edit()
	u.saveUndo()
	u.input = []rune(matches[u.completionIndex])
	u.cursor = ctx.start
	for u.cursor < len(u.input) && !isCompletionSpace(u.input[u.cursor]) {
		u.cursor++
	}
	u.completionActive = false
	u.completionOffset = 0
	if ctx.mention {
		u.finishMentionAccept()
	}
	return true
}

func (u *UI) moveCompletion(delta int) {
	matches := u.completionMatches()
	if len(matches) == 0 {
		u.completionActive = false
		u.completionOffset = 0
		return
	}
	u.completionIndex = (u.completionIndex + delta) % len(matches)
	if u.completionIndex < 0 {
		u.completionIndex += len(matches)
	}
	u.completionWindow()
}

func (u *UI) moveCompletionTo(index int) {
	matches := u.completionMatches()
	if len(matches) == 0 {
		u.completionActive = false
		u.completionOffset = 0
		return
	}
	u.completionIndex = clamp(index, 0, len(matches)-1)
	u.completionWindow()
}

func (u *UI) pageCompletion(direction int) {
	matches := u.completionMatches()
	if len(matches) == 0 {
		u.completionActive = false
		u.completionOffset = 0
		return
	}
	visible := max(1, u.completionVisibleRows())
	u.moveCompletionTo(u.completionIndex + direction*max(1, visible-1))
}

func (u *UI) completionVisibleRows() int {
	if !u.completionActive {
		return 0
	}
	matches := u.completionMatches()
	if len(matches) == 0 {
		return 0
	}
	cols, rows := u.terminalSize()
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	promptRows := u.promptRows(cols)

	if u.lineMode {
		// Keep two terminal rows below the suggestions for normal scrollback.
		available := max(0, rows-promptRows-2)
		if available < 2 {
			return 0
		}
		return min(len(matches), available-1)
	}

	// Reserve two transcript rows plus the header, separators, hint and prompt.
	// The physical row count is authoritative: clamping it up made the popup
	// taller than a small terminal and forced the whole frame to scroll.
	visible := rows - 4 - promptRows - 4
	return min(len(matches), max(0, visible))
}
func (u *UI) completionWindow() (matches []string, start, end int) {
	matches = u.completionMatches()
	if len(matches) == 0 {
		u.completionIndex = 0
		u.completionOffset = 0
		return matches, 0, 0
	}
	u.completionIndex = clamp(u.completionIndex, 0, len(matches)-1)
	visible := u.completionVisibleRows()
	if visible == 0 {
		u.completionOffset = 0
		return matches, 0, 0
	}
	maxOffset := max(0, len(matches)-visible)
	u.completionOffset = clamp(u.completionOffset, 0, maxOffset)
	if u.completionIndex < u.completionOffset {
		u.completionOffset = u.completionIndex
	} else if u.completionIndex >= u.completionOffset+visible {
		u.completionOffset = u.completionIndex - visible + 1
	}
	u.completionOffset = clamp(u.completionOffset, 0, maxOffset)
	return matches, u.completionOffset, min(len(matches), u.completionOffset+visible)
}

// completionFrameRows returns the popup's header and visible item rows as
// painted strings. The retained-screen renderer places them in the frame; the
// line-mode prompt writes them after the prompt.
func (u *UI) completionFrameRows(title string, cols, maxItems int) []string {
	matches, start, end := u.completionWindow()
	if maxItems >= 0 && end > start+maxItems {
		end = start + maxItems
	}
	if end <= start {
		return nil
	}
	ctx := u.completionTokenContext()
	header := fmt.Sprintf("%s (%d-%d/%d)", title, start+1, end, len(matches))
	rows := []string{u.col.dim + header + u.col.reset}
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
		rows = append(rows, style+clipCellsANSI(line, max(1, cols-2))+u.col.reset)
	}
	return rows
}

func (u *UI) appendCompletionSuggestions(b *strings.Builder, title string, cols, maxItems int, trailingNewline bool) (int, []int) {
	rows := u.completionFrameRows(title, cols, maxItems)
	if len(rows) == 0 {
		return 0, nil
	}
	lineWidths := make([]int, 0, len(rows))
	for _, row := range rows {
		// Leading newlines keep the frame inside its computed row budget: a
		// trailing newline moved the cursor one row past the last item and
		// scrolled the whole screen on every redraw while completion was open.
		b.WriteString("\r\n\x1b[2K" + row)
		lineWidths = append(lineWidths, displayCellWidth(row))
	}
	if trailingNewline {
		b.WriteString("\r\n")
		lineWidths = append(lineWidths, 0)
	}
	return len(rows) - 1, lineWidths
}

func (u *UI) handlePromptNavigation(key string) {
	switch key {
	case "UP":
		if u.completionActive {
			u.moveCompletion(-1)
		} else if !u.working && !u.moveCursorVertical(-1) {
			u.navigateHistory(-1)
		}
	case "DOWN":
		if u.completionActive {
			u.moveCompletion(1)
		} else if !u.working && !u.moveCursorVertical(1) {
			u.navigateHistory(1)
		}
	case "CTRL-P":
		if !u.working {
			u.navigateHistory(-1)
		}
	case "CTRL-N":
		if !u.working {
			u.navigateHistory(1)
		}
	}
}

func (u *UI) navigateHistory(direction int) {
	var value string
	var ok bool
	if direction < 0 {
		value, ok = u.history.up(string(u.input))
	} else {
		value, ok = u.history.down(string(u.input))
	}
	if !ok {
		return
	}
	u.input = []rune(value)
	u.cursor = len(u.input)
	u.completionActive = false
}

func (u *UI) saveUndo() {
	s := string(u.input)
	if len(u.undoStack) > 0 && u.undoStack[len(u.undoStack)-1] == s {
		return
	}
	u.undoStack = append(u.undoStack, s)
	u.redoStack = nil
	if len(u.undoStack) > 100 {
		u.undoStack = u.undoStack[len(u.undoStack)-100:]
	}
}

func (u *UI) undo() {
	if len(u.undoStack) == 0 {
		return
	}
	u.redoStack = append(u.redoStack, string(u.input))
	next := u.undoStack[len(u.undoStack)-1]
	u.undoStack = u.undoStack[:len(u.undoStack)-1]
	u.input = []rune(next)
	u.cursor = len(u.input)
	u.updateCompletion()
}

func (u *UI) redo() {
	if len(u.redoStack) == 0 {
		return
	}
	u.undoStack = append(u.undoStack, string(u.input))
	next := u.redoStack[len(u.redoStack)-1]
	u.redoStack = u.redoStack[:len(u.redoStack)-1]
	u.input = []rune(next)
	u.cursor = len(u.input)
	u.updateCompletion()
}

func (u *UI) deleteBackward() {
	if u.cursor == 0 {
		return
	}
	u.input = append(u.input[:u.cursor-1], u.input[u.cursor:]...)
	u.cursor--
}

func (u *UI) deleteForward() {
	if u.cursor >= len(u.input) {
		return
	}
	u.input = append(u.input[:u.cursor], u.input[u.cursor+1:]...)
}

func (u *UI) addBlock(title, text, kind string) {
	if kind == "tool-output" {
		if title != "" {
			text = title + "\n" + text
		}
		u.lines = append(u.lines, message{kind, strings.TrimRight(text, "\n")})
		return
	}
	if title != "" {
		u.lines = append(u.lines, message{kind, title})
	}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		u.lines = append(u.lines, message{kind, line})
	}
}

func (u *UI) persistConfig() {
	if err := u.agent.UpdateConfig(u.cfg); err != nil {
		u.notifyMessage("error", err.Error())
		return
	}
	u.cfg = u.agent.Config()
	u.showStatus = u.cfg.ShowStatus
	u.trajectory = u.cfg.Trajectory
	u.mouseMode = u.cfg.MouseMode
	u.col = newColors(u.cfg)
	u.visualCacheValid = false
	u.applyTerminalMode()
	if u.ticker != nil {
		u.ticker.Reset(u.animationSpeed())
	}
}

func (u *UI) setTitle() {
	if !u.title {
		fmt.Print("\x1b]0;\x07")
		return
	}
	fmt.Printf("\x1b]0;agy-open · %s · %s\x07", u.agent.Model(), filepath.Base(u.agent.WorkspaceRoot()))
}

func editorName(cfg config.Config) string {
	if strings.EqualFold(cfg.EditorMode, "advanced") {
		if visual := os.Getenv("VISUAL"); visual != "" {
			return visual
		}
	}
	if cfg.Editor != "" && cfg.Editor != "auto" {
		return cfg.Editor
	}
	if e := os.Getenv("EDITOR"); e != "" {
		return e
	}
	if runtime.GOOS == "windows" {
		// Notepad exists on every Windows 7 installation; vi does not.
		return "notepad.exe"
	}
	return "vi"
}

func colorOutputEnabled() bool {
	force := strings.TrimSpace(os.Getenv("FORCE_COLOR"))
	if force != "" && force != "0" {
		return true
	}
	return os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

func newColors(cfg config.Config) colors {
	if !colorOutputEnabled() {
		return colors{}
	}

	c := colors{
		on:  true,
		dim: "\x1b[2m", toolOutput: "\x1b[38;5;240m", bold: "\x1b[1m",
		cyan: "\x1b[36m", green: "\x1b[32m", yellow: "\x1b[33m",
		red: "\x1b[31m", blue: "\x1b[34m", invert: "\x1b[7m", reset: "\x1b[0m",
	}
	scheme := strings.ToLower(strings.TrimSpace(cfg.ColorScheme))
	switch scheme {
	case "terminal":
		// SGR palette references defer all actual RGB values to the terminal
		// profile. In particular, do not use 256-color or truecolor escapes.
		c.terminalPalette = true
		c.dim = "\x1b[90m" // ANSI bright black (palette slot 8).
		c.toolOutput = "\x1b[90m"
	case "tokyo-night", "tokyo night":
		c.cyan = "\x1b[38;5;117m"
		c.green = "\x1b[38;5;151m"
		c.yellow = "\x1b[38;5;222m"
		c.red = "\x1b[38;5;203m"
		c.blue = "\x1b[38;5;111m"
	case "solarized", "solarized dark":
		c.cyan = "\x1b[38;5;37m"
		c.green = "\x1b[38;5;64m"
		c.yellow = "\x1b[38;5;136m"
		c.red = "\x1b[38;5;124m"
		c.blue = "\x1b[38;5;33m"
	case "monokai":
		c.cyan = "\x1b[38;5;81m"
		c.green = "\x1b[38;5;148m"
		c.yellow = "\x1b[38;5;186m"
		c.red = "\x1b[38;5;197m"
		c.blue = "\x1b[38;5;141m"
	case "gruvbox":
		c.cyan = "\x1b[38;5;109m"
		c.green = "\x1b[38;5;142m"
		c.yellow = "\x1b[38;5;214m"
		c.red = "\x1b[38;5;167m"
		c.blue = "\x1b[38;5;108m"
	case "dracula":
		c.cyan = "\x1b[38;5;117m"
		c.green = "\x1b[38;5;84m"
		c.yellow = "\x1b[38;5;228m"
		c.red = "\x1b[38;5;203m"
		c.blue = "\x1b[38;5;141m"
	case "catppuccin":
		c.cyan = "\x1b[38;5;117m"
		c.green = "\x1b[38;5;121m"
		c.yellow = "\x1b[38;5;222m"
		c.red = "\x1b[38;5;210m"
		c.blue = "\x1b[38;5;111m"
	case "dark":
		c.cyan = "\x1b[38;5;110m"
		c.green = "\x1b[38;5;108m"
		c.yellow = "\x1b[38;5;179m"
		c.red = "\x1b[38;5;167m"
		c.blue = "\x1b[38;5;110m"
	case "lcd7s":
		c.cyan = "\x1b[38;5;37m"
		c.green = "\x1b[38;5;64m"
		c.yellow = "\x1b[38;5;136m"
		c.red = "\x1b[38;5;124m"
		c.blue = "\x1b[38;5;33m"
	}
	return c
}

func lineModeForTerminal(goos, term string) bool {
	if goos == "windows" {
		return false // the Win32 output bridge supports the retained-screen renderer on Windows 7
	}
	term = strings.ToLower(strings.TrimSpace(term))
	return term == "" || term == "dumb"
}

func wantsAltScreen(lineMode bool, mode, term string) bool {
	if lineMode {
		return false
	}
	return mode == "always" || (mode == "auto" && term != "" && term != "dumb")
}

func (u *UI) applyTerminalMode() {
	wantAlt := wantsAltScreen(u.lineMode, u.cfg.AltScreenMode, os.Getenv("TERM"))
	if wantAlt != u.altScreenActive {
		if wantAlt {
			enterAltScreen()
		} else {
			leaveAltScreen()
		}
		u.altScreenActive = wantAlt
	}
	if u.lineMode {
		setMouseReporting(false)
	} else {
		setMouseReporting(u.mouseMode)
	}
}

func (u *UI) formatToolOutput(output string) string {
	output = strings.TrimSpace(sanitizeTerminalText(output, false))
	if output == "" || u.cfg.Verbosity == "high" {
		return output
	}
	limit := 8
	if u.cfg.Verbosity == "low" {
		limit = 3
	}
	lines := strings.Split(output, "\n")
	if len(lines) <= limit {
		return output
	}
	visible := strings.Join(lines[:limit], "\n")
	return fmt.Sprintf("%s\n… %d more lines hidden (%s verbosity)", visible, len(lines)-limit, u.cfg.Verbosity)
}

func (u *UI) animationSpeed() time.Duration {
	switch u.cfg.RunningLightSpeed {
	case "fast":
		return 70 * time.Millisecond
	case "slow":
		return 220 * time.Millisecond
	case "off":
		return time.Second
	default:
		return 120 * time.Millisecond
	}
}

// workspaceHeader returns the short workspace path for the header, or an empty
// string when no agent is attached.
func (u *UI) workspaceHeader() string {
	if u.agent == nil {
		return ""
	}
	return shortPath(u.agent.WorkspaceRoot())
}

// workingStatusDetail builds the model/permission/account detail for the
// status line while a request is running. Fields that need an agent are
// omitted when the UI renders without one.
func (u *UI) workingStatusDetail() string {
	parts := make([]string, 0, 3)
	if u.agent != nil {
		parts = append(parts, "model "+u.agent.Model())
		if seg := u.tokenStatusSegment(); seg != "" {
			parts = append(parts, seg)
		}
		parts = append(parts, permissionLabel(u.agent.ApprovalMode()))
	}
	parts = append(parts, authLabel(u.cfg.ModelProvider))
	return strings.Join(parts, "  ·  ")
}

func (u *UI) render() {
	if u.lineMode {
		u.renderLinePrompt()
		return
	}
	if u.configEdit != nil {
		u.renderConfigEdit()
		return
	}
	cols, rows := u.terminalSize()
	// Never lay out a frame larger than the physical terminal: the old
	// clamp-up to 40x12 forced wrapping and scrolling on narrow Termux
	// portrait screens and small Windows 7 console windows.
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}

	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	promptRows := len(layout.lines)
	// Keep the prompt inside the rows left after the fixed chrome (header,
	// divider, divider, hint). On a very short terminal the prompt is trimmed
	// from the top so the cursor row stays visible.
	maxPromptRows := rows - 4
	if maxPromptRows < 1 {
		maxPromptRows = 1
	}
	if promptRows > maxPromptRows {
		delta := promptRows - maxPromptRows
		layout.lines = layout.lines[delta:]
		layout.cursorRow -= delta
		if layout.cursorRow < 0 {
			layout.cursorRow = 0
		}
		promptRows = maxPromptRows
	}
	completionRows := u.completionRows()
	if maxCompletionRows := rows - 4 - promptRows; completionRows > maxCompletionRows {
		completionRows = maxCompletionRows
	}
	if completionRows < 0 {
		completionRows = 0
	}
	completionItems := completionRows - 1
	if completionItems < 0 {
		completionItems = 0
	}
	bodyRows := rows - 4 - promptRows - completionRows
	if bodyRows < 0 {
		bodyRows = 0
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

	frame := make([]string, 0, rows)
	addRow := func(text string) {
		frame = append(frame, padFrameRow(text, cols))
	}

	// Header: useful identity only. Model/permission/account state lives in the
	// status line when it is relevant instead of occupying the whole top bar.
	// The agent can be absent while the UI renders standalone events (tests,
	// embedders), so every agent lookup here must stay nil-safe.
	header := u.col.bold + "agy-open" + u.col.reset
	if workspace := u.workspaceHeader(); workspace != "" {
		header += "  " + u.col.dim + clipCellsANSI(workspace, max(0, cols-11)) + u.col.reset
	}
	addRow(header)
	addRow(strings.Repeat("─", max(0, cols-1)))

	for i := start; i < end; i++ {
		addRow(u.paint(all[i].kind, clipCellsANSI(all[i].text, cols)))
	}
	for i := end; i < start+bodyRows; i++ {
		addRow("")
	}

	addRow(strings.Repeat("─", max(0, cols-1)))
	foldHint := "Ctrl+O unfold details"
	if !u.detailsFolded {
		foldHint = "Ctrl+O fold details"
	}
	hint := "Enter send · Tab complete · Alt+P actions · PgUp/PgDn or Shift+↑/↓ scroll · Ctrl+C cancel/exit · " + foldHint + " · / commands"
	if u.approval != nil {
		if u.approval.scheduled {
			hint = fmt.Sprintf("SCHEDULED TASK APPROVAL: %s%s%s  ·  1 allow once / 4 deny once",
				u.col.bold, u.approval.action, u.col.reset)
		} else {
			hint = fmt.Sprintf("ALLOW: %s%s%s  ·  1 once / 2 session / 3 persistent / 4 cancel",
				u.col.bold, u.approval.action, u.col.reset)
		}
	} else if u.working && u.showStatus {
		hint = fmt.Sprintf("%s%s%s  ·  %s",
			u.col.cyan, runningText(u.status), u.col.reset,
			u.workingStatusDetail())
	} else if u.completionActive {
		hint = "↑/↓ select · PgUp/PgDn page · Home/End first/last · Enter/Tab accept · Esc close"
	} else if maxScroll > 0 {
		hint += fmt.Sprintf(" · output %d%%", (u.scrollTop*100)/maxScroll)
	}
	// Idle status line leads with the token segment (when enabled) so the
	// context fill stays visible even on narrow phone terminals, where the
	// trailing keybinding hints clip away first.
	if u.showStatus && !u.working && u.approval == nil && !u.completionActive {
		if seg := u.tokenStatusSegment(); seg != "" {
			hint = seg + " · " + hint
		}
	}
	addRow(u.paint("hint", clipCellsANSI(hint, cols)))

	for i, line := range layout.lines {
		if i == 0 {
			addRow(u.col.bold + u.col.cyan + "› " + u.col.reset + u.paintPromptLine(line))
		} else {
			addRow("  " + u.paintPromptLine(line))
		}
	}

	if u.completionActive {
		for _, row := range u.completionFrameRows("suggestions", cols, completionItems) {
			addRow(row)
		}
	}

	// A modal overlay is spliced into the same frame, so menus diff like any
	// other row change and never trigger a full-screen clear.
	if u.overlay != nil {
		if overlay, overlayStart := u.overlayRows(cols, rows); overlayStart > 0 {
			for i, row := range overlay {
				if idx := overlayStart - 1 + i; idx >= 0 && idx < len(frame) {
					frame[idx] = padFrameRow(row, cols)
				}
			}
		}
	}
	u.flushFrame(frame, cols, rows, false)

	promptStartRow := rows - promptRows - completionRows + 1
	_, _ = fmt.Fprintf(os.Stdout, "\x1b[%d;%dH\x1b[?25h", promptStartRow+layout.cursorRow, layout.cursorCol)
}

// padFrameRow makes one painted row exactly cols terminal cells wide. Padding
// with spaces lets a changed row overwrite stale content in a single write,
// with no erase-line pass.
func padFrameRow(row string, cols int) string {
	// Leave the final column untouched. Writing into the last cell triggers
	// delayed auto-wrap on classic Windows consoles, which scrolls the whole
	// screen and duplicates the prompt row on every keystroke.
	limit := cols - 1
	if limit < 1 {
		limit = 1
	}
	width := ansiCellWidth(row)
	if width > limit {
		return clipCellsANSI(row, limit)
	}
	if width < limit {
		return row + strings.Repeat(" ", limit-width)
	}
	return row
}

// flushFrame writes only rows that changed since the previous frame. Classic
// Windows conhost ignores DECSET 2026 and shows every erase as a blank flash;
// writing complete padded rows in place avoids erasing unchanged rows at all.
func (u *UI) flushFrame(frame []string, cols, rows int, fullRepaint bool) {
	var b strings.Builder
	b.Grow(len(frame)*(cols+16) + 64)
	b.WriteString("\x1b[?2026h\x1b[?25l")
	if fullRepaint || len(u.lastFrame) != len(frame) || u.lastFrameCols != cols || u.lastFrameRows != rows {
		b.WriteString("\x1b[2J\x1b[H")
		for i, row := range frame {
			fmt.Fprintf(&b, "\x1b[%d;1H%s", i+1, row)
		}
	} else {
		for i, row := range frame {
			if i < len(u.lastFrame) && u.lastFrame[i] == row {
				continue
			}
			fmt.Fprintf(&b, "\x1b[%d;1H%s", i+1, row)
		}
	}
	b.WriteString("\x1b[?2026l")
	_, _ = os.Stdout.WriteString(b.String())
	u.lastFrame = append(u.lastFrame[:0], frame...)
	u.lastFrameCols = cols
	u.lastFrameRows = rows
}

// renderConfigEdit draws the setting/credential editor as a retained-screen
// frame. The editor previously reused the line-mode prompt writer, which
// corrupted the full-screen transcript and leaked raw prompt rows.
func (u *UI) renderConfigEdit() {
	edit := u.configEdit
	if edit == nil {
		u.render()
		return
	}
	cols, rows := u.terminalSize()
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	layout := layoutPrompt(u.input, u.cursor, max(1, cols-2))
	promptRows := len(layout.lines)
	maxPromptRows := rows - 6
	if maxPromptRows < 1 {
		maxPromptRows = 1
	}
	if promptRows > maxPromptRows {
		delta := promptRows - maxPromptRows
		layout.lines = layout.lines[delta:]
		layout.cursorRow -= delta
		if layout.cursorRow < 0 {
			layout.cursorRow = 0
		}
		promptRows = maxPromptRows
	}
	bodyRows := rows - 4 - promptRows
	if bodyRows < 0 {
		bodyRows = 0
	}

	frame := make([]string, 0, rows)
	addRow := func(text string) { frame = append(frame, padFrameRow(text, cols)) }
	addRow(u.col.bold + "Edit " + clipCellsANSI(edit.label, max(0, cols-6)) + u.col.reset)
	addRow(strings.Repeat("─", max(0, cols-1)))

	hint := strings.TrimSpace(edit.hint)
	if hint == "" {
		hint = "Enter save · Shift+Enter newline · Esc cancel · Ctrl+V paste"
	}
	descLines := wrapText(hint, max(1, cols-2))
	for i := 0; i < bodyRows; i++ {
		if i < len(descLines) {
			addRow(u.paint("dim", clipCellsANSI(descLines[i], cols)))
		} else {
			addRow("")
		}
	}
	addRow(strings.Repeat("─", max(0, cols-1)))
	addRow(u.paint("hint", clipCellsANSI("Enter save · Shift+Enter newline · Esc cancel · Ctrl+V paste", cols)))
	for i, line := range layout.lines {
		prefix := "  "
		if i == 0 {
			prefix = u.col.bold + u.col.cyan + "› " + u.col.reset
		}
		if edit.secret {
			addRow(prefix + strings.Repeat("*", len([]rune(line))))
		} else {
			addRow(prefix + u.paintPromptLine(line))
		}
	}

	u.flushFrame(frame, cols, rows, false)
	startRow := rows - promptRows + 1
	_, _ = fmt.Fprintf(os.Stdout, "\x1b[%d;%dH\x1b[?25h", startRow+layout.cursorRow, layout.cursorCol)
}

func (u *UI) renderPromptOnly(cols int) {
	if u.lineMode {
		u.renderLinePrompt()
		return
	}
	rows := u.termRows
	if rows < 1 {
		rows = 24
	}
	if cols < 1 {
		cols = 80
	}

	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	promptRows := len(layout.lines)
	maxPromptRows := rows - 2
	if maxPromptRows < 1 {
		maxPromptRows = 1
	}
	if promptRows > maxPromptRows {
		delta := promptRows - maxPromptRows
		layout.lines = layout.lines[delta:]
		layout.cursorRow -= delta
		if layout.cursorRow < 0 {
			layout.cursorRow = 0
		}
		promptRows = maxPromptRows
	}
	completionRows := u.completionRows()
	if maxCompletionRows := rows - 2 - promptRows; completionRows > maxCompletionRows {
		completionRows = maxCompletionRows
	}
	if completionRows < 0 {
		completionRows = 0
	}
	completionItems := completionRows - 1
	if completionItems < 0 {
		completionItems = 0
	}
	totalRows := promptRows + completionRows
	if totalRows < 1 {
		totalRows = 1
	}
	startRow := rows - totalRows + 1

	// Overwrite the whole previous prompt area with padded rows. Erasing rows
	// first made classic conhost flash on every keystroke.
	painted := make([]string, totalRows)
	for i, line := range layout.lines {
		prefix := "  "
		if i == 0 {
			prefix = u.col.bold + u.col.cyan + "› " + u.col.reset
		}
		painted[i] = prefix + u.paintPromptLine(line)
	}
	if u.completionActive {
		for i, row := range u.completionFrameRows("suggestions", cols, completionItems) {
			if promptRows+i < len(painted) {
				painted[promptRows+i] = row
			}
		}
	}

	var b strings.Builder
	b.Grow((totalRows + 2) * (cols + 16))
	b.WriteString("\x1b[?2026h\x1b[?25l")
	// Cover every row from the prompt start to the bottom so a shorter prompt
	// cannot leave stale rows behind, and never write past the last row.
	writeRows := rows - startRow + 1
	for i := 0; i < writeRows; i++ {
		row := ""
		if i < len(painted) {
			row = painted[i]
		}
		fmt.Fprintf(&b, "\x1b[%d;1H%s", startRow+i, padFrameRow(row, cols))
	}
	fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h", startRow+layout.cursorRow, layout.cursorCol)
	b.WriteString("\x1b[?2026l")
	_, _ = os.Stdout.WriteString(b.String())
}

func (u *UI) visualLines(cols int) []message {
	sourceLen := len(u.lines)
	lastText, lastKind := "", ""
	if sourceLen > 0 {
		lastKind = u.lines[sourceLen-1].kind
		if lastKind == "agent-stream" {
			lastText = u.streamText.String()
		} else {
			lastText = u.lines[sourceLen-1].text
		}
	}
	if u.visualCacheValid &&
		u.visualCacheCols == cols &&
		u.visualCacheLines == sourceLen &&
		u.visualCacheLastText == lastText &&
		u.visualCacheLastKind == lastKind &&
		u.visualCacheWorking == u.working &&
		u.visualCacheStatus == u.status &&
		u.visualCacheFolded == u.detailsFolded {
		return u.visualCache
	}

	if u.visualCacheValid &&
		u.visualCacheCols == cols &&
		u.visualCacheLines == sourceLen &&
		u.visualCacheWorking == u.working &&
		u.visualCacheStatus == u.status &&
		u.visualCacheFolded == u.detailsFolded {
		u.visualCache = u.visualCache[:u.visualCacheLastStart]
		if sourceLen > 0 {
			u.visualCache = append(u.visualCache, u.renderVisualMessage(lastKind, lastText, cols)...)
		}
	} else {
		u.visualCache = u.visualCache[:0]
		u.visualCacheLastStart = 0
		for i, line := range u.lines {
			if i == sourceLen-1 {
				u.visualCacheLastStart = len(u.visualCache)
			}
			u.visualCache = append(u.visualCache, u.renderVisualMessage(line.kind, line.text, cols)...)
		}
	}
	if u.working {
		u.visualCache = append(u.visualCache, message{kind: "working", text: "· " + runningText(u.status)})
	}
	u.visualCacheCols = cols
	u.visualCacheLines = sourceLen
	u.visualCacheLastText = lastText
	u.visualCacheLastKind = lastKind
	u.visualCacheWorking = u.working
	u.visualCacheStatus = u.status
	u.visualCacheFolded = u.detailsFolded
	u.visualCacheValid = true
	return u.visualCache
}

func (u *UI) renderVisualMessage(kind, text string, cols int) []message {
	if u.detailsFolded && (kind == "tool-output" || kind == "thought-output") {
		return []message{{kind: "dim", text: foldedDetailSummary(kind, text)}}
	}
	if kind == "user" {
		text = "› " + text
		cols -= 2
		if cols < 1 {
			cols = 1
		}
	}
	wrapped := u.transcriptMessageLines(message{kind: kind, text: text}, cols)
	lines := make([]message, 0, len(wrapped))
	for _, line := range wrapped {
		// Markdown highlighting emits its own SGR sequences, so wrapping has to
		// count terminal cells and keep those sequences attached to their text.
		for _, row := range wrapANSILine(line, cols) {
			lines = append(lines, message{kind: kind, text: row})
		}
	}
	return lines
}

func (u *UI) promptRows(cols int) int {
	return max(1, len(layoutPrompt(u.promptDisplayInput(), u.cursor, cols).lines))
}

func (u *UI) completionRows() int {
	visible := u.completionVisibleRows()
	if visible == 0 {
		return 0
	}
	// One header row plus the visible items. The old extra row existed only
	// because the popup ended with a newline, which scrolled the frame.
	return 1 + visible
}
func (u *UI) scrollOutput(delta int) {
	cols, rows := u.terminalSize()
	if cols < 40 {
		cols = 40
	}
	bodyRows := rows - 4 - u.promptRows(cols) - u.completionRows()
	if bodyRows < 1 {
		bodyRows = 1
	}
	maxScroll := max(0, len(u.visualLines(cols))-bodyRows)
	u.scrollTop = clamp(u.scrollTop+delta, 0, maxScroll)
	u.followBottom = u.scrollTop >= maxScroll
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (u *UI) visibleRows() int {
	cols, rows := u.terminalSize()
	if cols < 40 {
		cols = 40
	}
	body := rows - 4 - u.promptRows(cols) - u.completionRows()
	return max(1, body)
}

func (u *UI) appendPrompt(b *strings.Builder, cols, completionItems int) {
	layout := layoutPrompt(u.promptDisplayInput(), u.cursor, cols)
	b.WriteString(u.col.bold + u.col.cyan + "› " + u.col.reset)
	for i, line := range layout.lines {
		if i > 0 {
			b.WriteString("\r\n  ")
		}
		b.WriteString(u.paintPromptLine(line))
	}

	if u.completionActive {
		_, _ = u.appendCompletionSuggestions(b, "suggestions", cols, completionItems, false)
	}
}

// overlayRows returns the modal box as full-width physical rows plus its
// 1-based start row. The retained-screen renderer splices these rows into the
// frame, so opening or moving a menu is a normal row diff instead of a full
// screen clear.
func (u *UI) overlayRows(cols, rows int) ([]string, int) {
	o := u.overlay
	if o == nil {
		return nil, 0
	}
	if cols < 8 {
		cols = 8
	}
	if rows < 4 {
		rows = 4
	}
	width := min(82, cols-2)
	if width < 20 {
		width = max(4, cols-2)
	}
	visibleItems := min(len(o.items), 12)
	height := visibleItems + 5
	startRow := (rows-height)/2 + 1
	if startRow < 1 {
		startRow = 1
	}
	if maxStart := rows - height + 1; startRow > maxStart {
		startRow = max(1, maxStart)
	}
	startCol := max(1, (cols-width)/2+1)
	inner := width - 2
	if inner < 1 {
		inner = 1
	}

	pad := func(text string) string {
		clipped := clipCellsANSI(text, inner)
		if gap := inner - ansiCellWidth(clipped); gap > 0 {
			return clipped + strings.Repeat(" ", gap)
		}
		return clipped
	}
	fullRow := func(box string) string {
		gapLeft := startCol - 1
		gapRight := cols - 1 - (gapLeft + width)
		if gapRight < 0 {
			gapRight = 0
		}
		return strings.Repeat(" ", gapLeft) + box + strings.Repeat(" ", gapRight)
	}
	boxRow := func(left, body, right, style string) string {
		return fullRow(style + left + pad(body) + right + u.col.reset)
	}

	out := make([]string, 0, height+1)
	out = append(out, fullRow(u.col.bold+"┌"+strings.Repeat("─", inner)+"┐"+u.col.reset))
	out = append(out, boxRow("│", " "+overlaySearchTitle(o), "│", u.col.bold))

	start := o.index - 5
	if start < 0 {
		start = 0
	}
	if start+visibleItems > len(o.items) {
		start = max(0, len(o.items)-visibleItems)
	}
	for i := 0; i < visibleItems; i++ {
		idx := start + i
		prefix := "  "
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
		}
		style := ""
		if idx == o.index {
			style = u.col.invert
		}
		out = append(out, boxRow("│", prefix+o.items[idx], "│", style))
	}

	description := ""
	if o.kind == "settings-category" && len(o.keys) > 0 && o.index >= 0 && o.index < len(o.keys) {
		for _, field := range config.Settings() {
			if field.Key == o.keys[o.index] {
				description = field.Description
				break
			}
		}
	}
	out = append(out, boxRow("│", description, "│", u.col.dim))
	out = append(out, boxRow("│", overlaySearchFooter(o), "│", u.col.bold))
	out = append(out, fullRow(u.col.bold+"└"+strings.Repeat("─", inner)+"┘"+u.col.reset))
	return out, startRow
}

func settingDescription(index int) string {
	fields := config.Settings()
	if index < 0 || index >= len(fields) {
		return ""
	}
	return fields[index].Description
}

func (u *UI) paint(kind, text string) string {
	switch kind {
	case "info":
		return u.col.blue + text + u.col.reset
	case "prompt":
		return u.col.cyan + text + u.col.reset
	case "user":
		return u.col.bold + u.col.blue + text + u.col.reset
	case "agent", "agent-stream":
		return u.col.green + text + u.col.reset
	case "tool":
		return u.col.cyan + text + u.col.reset
	case "shell":
		return u.col.yellow + text + u.col.reset
	case "success":
		return u.col.green + text + u.col.reset
	case "error":
		return u.col.red + text + u.col.reset
	case "warning":
		return u.col.yellow + text + u.col.reset
	case "tool-output":
		return u.col.toolOutput + text + u.col.reset
	case "hint", "dim":
		return u.col.dim + text + u.col.reset
	case "working":
		return u.col.cyan + text + u.col.reset
	case "diff":
		return u.col.blue + text + u.col.reset
	default:
		return text
	}
}

func spinnerFrame(n int) string {
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[n%len(frames)]
}

func runningText(status string) string {
	if status == "" {
		return "working…"
	}
	return status + "…"
}

func permissionLabel(mode string) string {
	switch tools.NormalizeApprovalMode(mode) {
	case tools.ModeDisabled:
		return "disable"
	case tools.ModeReadOnly:
		return "read-only"
	case tools.ModeWorkspace:
		return "workspace-write"
	case tools.ModeAsk:
		return "ask"
	default:
		return "autopilot"
	}
}

func authLabel(provider string) string {
	if provider == "gemini" {
		if strings.TrimSpace(os.Getenv("AGY_OAUTH_REFRESH_TOKEN")) != "" {
			return "Google account (refresh token)"
		}
		if _, err := os.Stat((&auth.Manager{}).TokenPath()); err == nil {
			return "Google account"
		}
		return "not signed in to Google Antigravity"
	}
	if provider == "openai" {
		manager := &auth.OpenAIManager{}
		if !manager.Authenticated() {
			return "not signed in to ChatGPT"
		}
		if email := manager.Email(); email != "" {
			return "ChatGPT · " + email
		}
		return "ChatGPT account"
	}
	if auth.IsAPIKeyProvider(provider) {
		labels := map[string]string{
			"gemini-api":        "Gemini Developer API",
			"ai-studio":         "Google AI Studio",
			"gemini-live":       "Gemini Live",
			"openai-api":        "OpenAI API",
			"openai-compatible": "local OpenAI-compatible server",
			"openrouter":        "OpenRouter",
			"nvidia":            "NVIDIA API Catalog",
		}
		label := labels[provider]
		status, err := auth.NewAPIKeyStore().Status(provider)
		if err != nil {
			return label + " credential status unavailable"
		}
		switch status.Source {
		case "saved":
			return label + " · saved key"
		case "environment":
			return label + " · environment key"
		default:
			if provider == "openai-compatible" {
				return label
			}
			return label + " key required"
		}
	}
	return "unknown provider"
}

func shortPath(path string) string {
	home, err := os.UserHomeDir()
	if err == nil {
		if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return "~/" + rel
		}
	}
	return path
}

func wrapText(s string, width int) []string {
	if width < 1 {
		return []string{s}
	}
	out := []string{}
	for _, raw := range strings.Split(s, "\n") {
		raw = strings.ReplaceAll(raw, "\t", "    ")
		runes := []rune(raw)
		if len(runes) == 0 {
			out = append(out, "")
			continue
		}
		for len(runes) > 0 {
			cellWidth := 0
			end := 0
			lastBreak := -1
			for end < len(runes) {
				nextWidth := runeCellWidth(runes[end])
				if end > 0 && cellWidth+nextWidth > width {
					break
				}
				cellWidth += nextWidth
				if runes[end] == ' ' || runes[end] == '\t' {
					lastBreak = end
				}
				end++
				if end == 1 && cellWidth > width {
					break
				}
			}
			if end >= len(runes) {
				out = append(out, string(runes))
				break
			}
			cut := end
			if lastBreak > 0 && lastBreak < end-1 {
				cut = lastBreak + 1
			}
			if cut <= 0 {
				cut = 1
			}
			out = append(out, strings.TrimRight(string(runes[:cut]), " \t"))
			runes = runes[cut:]
		}
	}
	return out
}

func clipVisible(s string, width int) string {
	return clipCellsANSI(s, width)
}

func visualLen(s string) int {
	return ansiCellWidth(s)
}

func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			if n := escapeSequenceAt(s, i); n > 0 {
				i += n
				continue
			}
			// Incomplete trailing escape: drop it rather than leaking a
			// partial sequence into measured text.
			i++
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func setMouseReporting(enabled bool) {
	if enabled {
		fmt.Print("\x1b[?1000h\x1b[?1006h")
		return
	}
	disableMouseReporting()
}

func disableMouseReporting() {
	fmt.Print("\x1b[?1000l\x1b[?1006l")
}

func enterAltScreen() {
	fmt.Print("\x1b[?1049h")
}

func leaveAltScreen() {
	fmt.Print("\x1b[?1049l")
}

type rawState struct {
	saved            string
	windowsMode      uint32
	windowsModeValid bool
}

func (u *UI) isTerminalHandedOff() bool {
	u.streamMu.Lock()
	defer u.streamMu.Unlock()
	return u.terminalHandoff
}

func rawMode() (rawState, error) {
	if runtime.GOOS == "windows" {
		mode, err := windowsRawMode()
		if err != nil {
			return rawState{}, err
		}
		return rawState{windowsMode: mode, windowsModeValid: true}, nil
	}
	cmd := exec.Command("stty", "-g")
	cmd.Stdin = os.Stdin
	b, err := cmd.Output()
	if err != nil {
		return rawState{}, err
	}
	saved := strings.TrimSpace(string(b))
	cmd = exec.Command("stty", "-icanon", "-echo", "-isig", "-ixon", "-iexten", "-icrnl", "min", "1", "time", "0")
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return rawState{}, err
	}
	return rawState{saved: saved}, nil
}

func (s rawState) restore() {
	if s.windowsModeValid {
		_ = windowsRestoreMode(s.windowsMode)
		return
	}
	if s.saved != "" {
		cmd := exec.Command("stty", s.saved)
		cmd.Stdin = os.Stdin
		if cmd.Run() == nil {
			return
		}
	}
	cmd := exec.Command("stty", "sane")
	cmd.Stdin = os.Stdin
	_ = cmd.Run()
}

func readKey(r terminalRuneReader) (string, error) {
	ch, _, err := r.ReadRune()
	if err != nil {
		return "", err
	}
	switch ch {
	case '\r':
		return "ENTER", nil
	case '\n':
		return "CTRL-J", nil
	case '\t':
		return "TAB", nil
	case 1:
		return "CTRL-A", nil
	case 2:
		return "CTRL-B", nil
	case 3:
		return "CTRL-C", nil
	case 4:
		return "CTRL-D", nil
	case 5:
		return "CTRL-E", nil
	case 6:
		return "CTRL-F", nil
	case 7:
		return "CTRL-G", nil
	case 8, 127:
		return "BACKSPACE", nil
	case 11:
		return "CTRL-K", nil
	case 12:
		return "CTRL-L", nil
	case 14:
		return "CTRL-N", nil
	case 15:
		return "CTRL-O", nil
	case 16:
		return "CTRL-P", nil
	case 18:
		return "CTRL-R", nil
	case 19:
		return "CTRL-S", nil
	case 20:
		return "CTRL-T", nil
	case 21:
		return "CTRL-U", nil
	case 22:
		return "CTRL-V", nil
	case 23:
		return "CTRL-W", nil
	case 25:
		return "CTRL-Y", nil
	case 26:
		return "ALT-Z", nil
	case 27:
		return readEscape(r)
	default:
		return "RUNE:" + string(ch), nil
	}
}

func setBracketedPaste(enabled bool) {
	if enabled {
		fmt.Print("\x1b[?2004h")
	} else {
		fmt.Print("\x1b[?2004l")
	}
}

// Enable Kitty's disambiguated key events and xterm's modified-key reporting.
// Terminals without either protocol ignore the corresponding mode sequences.
func setEnhancedKeyboard(enabled bool) {
	if enabled {
		fmt.Print("\x1b[>1u\x1b[>4;2m")
	} else {
		fmt.Print("\x1b[<u\x1b[>4;0m")
	}
}

const maxBracketedPasteBytes = 8 << 20

func readBracketedPaste(r terminalRuneReader) (string, error) {
	var paste strings.Builder
	for {
		ch, _, err := r.ReadRune()
		if err != nil {
			return "", fmt.Errorf("read bracketed paste: %w", err)
		}
		if ch == 0x1b {
			var sequence strings.Builder
			for i := 0; i < 5; i++ {
				next, _, readErr := r.ReadRune()
				if readErr != nil {
					return "", fmt.Errorf("read bracketed paste terminator: %w", readErr)
				}
				sequence.WriteRune(next)
			}
			if sequence.String() == "[201~" {
				return normalizePastedText(paste.String()), nil
			}
			paste.WriteRune(ch)
			paste.WriteString(sequence.String())
		} else {
			paste.WriteRune(ch)
		}
		if paste.Len() > maxBracketedPasteBytes {
			return "", fmt.Errorf("pasted text exceeds %d bytes", maxBracketedPasteBytes)
		}
	}
}

func decodeKittyKey(sequence string) (string, bool) {
	body := strings.TrimSuffix(sequence, "u")
	parts := strings.Split(body, ";")
	if len(parts) == 0 {
		return "", false
	}
	code, err := strconv.Atoi(strings.Split(parts[0], ":")[0])
	if err != nil {
		return "", false
	}
	modifiers := 1
	if len(parts) > 1 {
		modifiers, err = strconv.Atoi(strings.Split(parts[1], ":")[0])
		if err != nil {
			return "", false
		}
	}
	return decodeModifiedKey(code, modifiers)
}

func decodeModifyOtherKeys(sequence string) (string, bool) {
	if !strings.HasPrefix(sequence, "27;") || !strings.HasSuffix(sequence, "~") {
		return "", false
	}
	parts := strings.Split(strings.TrimSuffix(sequence, "~"), ";")
	if len(parts) != 3 {
		return "", false
	}
	modifiers, err1 := strconv.Atoi(parts[1])
	code, err2 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil {
		return "", false
	}
	return decodeModifiedKey(code, modifiers)
}

func decodeModifiedCursorKey(sequence string) (string, bool) {
	if sequence == "" {
		return "", false
	}
	final := sequence[len(sequence)-1]
	if !strings.ContainsRune("ABCDHF", rune(final)) {
		return "", false
	}
	params := sequence[:len(sequence)-1]
	fields := strings.Split(params, ";")
	first := ""
	if len(fields) > 0 {
		first = strings.SplitN(fields[0], ":", 2)[0]
	}
	if first == "" {
		first = "1"
	}
	if first != "1" || len(fields) > 2 {
		return "", false
	}
	modifier := 1
	if len(fields) == 2 {
		value, err := strconv.Atoi(strings.SplitN(fields[1], ":", 2)[0])
		if err != nil || value < 1 {
			return "", false
		}
		modifier = value
	}
	// Alt/Ctrl+Left and Right retain the existing word-navigation bindings.
	if modifier == 3 || modifier == 5 {
		switch final {
		case 'C':
			return "ALT-F", true
		case 'D':
			return "ALT-B", true
		}
	}
	switch final {
	case 'A':
		return "UP", true
	case 'B':
		return "DOWN", true
	case 'C':
		return "RIGHT", true
	case 'D':
		return "LEFT", true
	case 'H':
		return "HOME", true
	case 'F':
		return "END", true
	}
	return "", false
}

func decodeModifiedKey(code, modifiers int) (string, bool) {
	if modifiers < 1 {
		modifiers = 1
	}
	mods := modifiers - 1
	shift, alt, ctrl := mods&1 != 0, mods&2 != 0, mods&4 != 0
	switch code {
	case 13:
		if shift {
			return "SHIFT-ENTER", true
		}
		return "ENTER", true
	case 10:
		return "CTRL-J", true
	case 9:
		if shift {
			return "SHIFT-TAB", true
		}
		return "TAB", true
	case 8, 127:
		if alt {
			return "ALT-BACKSPACE", true
		}
		return "BACKSPACE", true
	case 57352:
		return "UP", true
	case 57353:
		return "DOWN", true
	case 57354:
		return "RIGHT", true
	case 57355:
		return "LEFT", true
	case 57356:
		return "HOME", true
	case 57357:
		return "END", true
	case 57358:
		return "PUP", true
	case 57359:
		return "PDOWN", true
	}
	if code < 0 || code > unicode.MaxRune {
		return "", false
	}
	key := rune(code)
	if ctrl && unicode.IsLetter(key) {
		return "CTRL-" + strings.ToUpper(string(key)), true
	}
	if alt {
		return "ALT-" + strings.ToUpper(string(key)), true
	}
	if shift {
		key = shiftedRune(key)
	}
	if unicode.IsPrint(key) {
		return "RUNE:" + string(key), true
	}
	return "", false
}

func shiftedRune(r rune) rune {
	if unicode.IsLetter(r) {
		return unicode.ToUpper(r)
	}
	const unshifted = "`" + "1234567890-=[]\\;',./"
	const shifted = "~!@#$%^&*()_+{}|:\"<>?"
	for i, ch := range unshifted {
		if ch == r {
			return []rune(shifted)[i]
		}
	}
	return r
}

func readEscape(r terminalRuneReader) (string, error) {
	// Escape is both a complete key and the prefix for ANSI sequences. Wait
	// briefly for the latter, but never leave the input goroutine blocked on a
	// standalone Escape press.
	ch, _, err := readRuneTimeout(r, 120*time.Millisecond)
	if err != nil {
		return "ESC", nil
	}
	if ch == '\r' || ch == '\n' {
		return "SHIFT-ENTER", nil
	}
	switch ch {
	case 'b', 'B':
		return "ALT-B", nil
	case 'f', 'F':
		return "ALT-F", nil
	case 'd', 'D':
		return "ALT-D", nil
	case 8, 127:
		return "ALT-BACKSPACE", nil
	case 'z', 'Z':
		return "ALT-Z", nil
	case 'y', 'Y':
		return "ALT-Y", nil
	case 'o', 'O':
		return "ALT-O", nil
	case 'p', 'P':
		return "ALT-P", nil
	}
	// Any other Alt+letter is a valid remappable hotkey (for example Alt+S).
	// Returning ESC here silently dropped every binding outside the list above.
	if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
		return "ALT-" + strings.ToUpper(string(ch)), nil
	}
	if ch != '[' {
		return "ESC", nil
	}
	seq := make([]rune, 0, 64)
	for len(seq) < 64 {
		ch, _, err = readRuneTimeout(r, 250*time.Millisecond)
		if err != nil {
			return "ESC", nil
		}
		seq = append(seq, ch)
		if ch >= '@' && ch <= '~' {
			break
		}
	}
	s := string(seq)
	if key, ok := decodeModifiedCursorKey(s); ok {
		return key, nil
	}
	if strings.HasSuffix(s, "u") {
		if key, ok := decodeKittyKey(s); ok {
			return key, nil
		}
	}
	if key, ok := decodeModifyOtherKeys(s); ok {
		return key, nil
	}
	if strings.HasPrefix(s, "<") {
		// SGR mouse: wheel is useful for scrolling; clicks/releases must never
		// masquerade as ESC and mutate the prompt.
		fields := strings.Split(s, ";")
		if len(fields) > 0 {
			codeText := strings.TrimPrefix(fields[0], "<")
			var code int
			if _, err := fmt.Sscanf(codeText, "%d", &code); err == nil {
				switch {
				case code == 64:
					return "MOUSE-UP", nil
				case code == 65:
					return "MOUSE-DOWN", nil
				default:
					return "MOUSE-IGNORE", nil
				}
			}
		}
		return "MOUSE-IGNORE", nil
	}
	switch s {
	case "200~":
		paste, err := readBracketedPaste(r)
		if err != nil {
			return "PASTE_ERROR:" + err.Error(), nil
		}
		return "PASTE:" + paste, nil
	case "A":
		return "UP", nil
	case "B":
		return "DOWN", nil
	case "C":
		return "RIGHT", nil
	case "D":
		return "LEFT", nil
	case "H", "1~", "7~":
		return "HOME", nil
	case "F", "4~", "8~":
		return "END", nil
	case "Z":
		return "SHIFT-TAB", nil
	case "5~":
		return "PUP", nil
	case "6~":
		return "PDOWN", nil
	case "3~":
		return "CTRL-D", nil
	case "13;2u", "27;2;13~":
		return "SHIFT-ENTER", nil
	default:
		return "ESC", nil
	}
}

func (u *UI) refreshTerminalSize() {
	cols, rows := size()
	u.termCols = cols
	u.termRows = rows
}

func (u *UI) terminalSize() (int, int) {
	if u.termCols == 0 || u.termRows == 0 {
		u.refreshTerminalSize()
	}
	return u.termCols, u.termRows
}

func size() (int, int) {
	if runtime.GOOS == "windows" {
		return windowsTerminalSize()
	}
	cmd := exec.Command("stty", "size")
	cmd.Stdin = os.Stdin
	b, err := cmd.Output()
	if err != nil {
		return 80, 24
	}
	p := strings.Fields(string(b))
	if len(p) != 2 {
		return 80, 24
	}
	rows, _ := strconv.Atoi(p[0])
	cols, _ := strconv.Atoi(p[1])
	// "stty size" can report 0x0 on a detached or closing terminal. Returning
	// that makes every layout divide by a zero-size frame.
	if cols < 1 || rows < 1 {
		return 80, 24
	}
	return cols, rows
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var _ io.Writer
var _ session.Entry
