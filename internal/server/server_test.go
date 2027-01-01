package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AmrUser-48/agy-open/internal/config"
	"github.com/AmrUser-48/agy-open/internal/gemini"
	"github.com/AmrUser-48/agy-open/internal/theme"
	"github.com/AmrUser-48/agy-open/internal/tools"
	terminalui "github.com/AmrUser-48/agy-open/internal/tui"
)

func TestWebSettingsCatalogExposesValidatedSettingsWithoutSecrets(t *testing.T) {
	cfg := config.Config{ModelProvider: "gemini", ApprovalMode: "ask"}
	catalog := makeWebSettingsCatalog(cfg)
	if len(catalog.Categories) == 0 || len(catalog.Settings) != len(config.Settings()) {
		t.Fatalf("settings catalog categories=%d settings=%d; want categories and %d settings", len(catalog.Categories), len(catalog.Settings), len(config.Settings()))
	}
	found := map[string]webSettingItem{}
	for _, setting := range catalog.Settings {
		found[setting.Key] = setting
		if setting.Secret && setting.Value != "" {
			t.Errorf("secret setting %q leaked a value", setting.Key)
		}
		if !setting.Secret {
			if _, err := config.SettingValue(cfg, setting.Key); err != nil {
				t.Errorf("catalog setting %q has no readable value: %v", setting.Key, err)
			}
		}
		if setting.Kind == "enum" && len(setting.Options) == 0 {
			t.Errorf("enum setting %q has no options", setting.Key)
		}
	}
	for _, key := range []string{"model", "temperature", "approvalMode", "systemPrompt", "modelFilter:gemini"} {
		if _, ok := found[key]; !ok {
			t.Errorf("settings catalog missing %q", key)
		}
	}
	if !strings.Contains(htmlUI, "full-settings-dialog") || !strings.Contains(htmlUI, "fetch('/api/settings/catalog')") || !strings.Contains(htmlUI, "fetch('/api/settings/value'") {
		t.Error("full settings browser interface or API call is missing")
	}
}

func TestWebSlashCommandCatalogUsesTerminalCommands(t *testing.T) {
	commands := terminalui.SlashCommandCatalog()
	// 52 baseline + /thoughts + /tools + /cd (experiment-branch grafts).
	if len(commands) != 55 {
		t.Fatalf("slash command catalog has %d entries, want 55", len(commands))
	}
	previous := ""
	for _, command := range commands {
		if !strings.HasPrefix(command.Name, "/") || command.Description == "" {
			t.Errorf("invalid slash command metadata: %#v", command)
		}
		if command.Name <= previous {
			t.Errorf("command catalog is not strictly sorted: %q after %q", command.Name, previous)
		}
		previous = command.Name
	}
	for _, required := range []string{"fetch('/api/commands')", "e.key === 'Tab'", "role=\"listbox\"", "This command was not sent to the model.", "terminal command; web action not available"} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("web prompt command completion is missing %q", required)
		}
	}
}

func TestWaitForApprovalReturnsExplicitDecision(t *testing.T) {
	reply := make(chan tools.ApprovalDecision, 1)
	reply <- tools.ApprovalOnce

	if got := waitForApproval(context.Background(), reply, time.Minute); got != tools.ApprovalOnce {
		t.Fatalf("waitForApproval() = %v, want ApprovalOnce", got)
	}
}

func TestWaitForApprovalReturnsDenialWhenRequestIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if got := waitForApproval(ctx, make(chan tools.ApprovalDecision), time.Minute); got != tools.ApprovalDeny {
		t.Fatalf("waitForApproval() = %v, want ApprovalDeny after cancellation", got)
	}
}

func TestWaitForApprovalReturnsDenialOnTimeout(t *testing.T) {
	if got := waitForApproval(context.Background(), make(chan tools.ApprovalDecision), time.Millisecond); got != tools.ApprovalDeny {
		t.Fatalf("waitForApproval() = %v, want ApprovalDeny on timeout", got)
	}
}

func TestChatRequestDecodesSeparateWebCodeFont(t *testing.T) {
	var request ChatRequest
	if err := json.Unmarshal([]byte(`{"webFont":"system","webCodeFont":"terminus"}`), &request); err != nil {
		t.Fatalf("decode appearance settings: %v", err)
	}
	if request.WebFont != "system" || request.WebCodeFont != "terminus" {
		t.Fatalf("font preferences decoded as UI:%q code:%q", request.WebFont, request.WebCodeFont)
	}
}

func TestInteractiveWebUIHasNoExternalMarkdownDependencies(t *testing.T) {
	for _, dependency := range []string{
		"cdn.jsdelivr.net",
		"cdnjs.cloudflare.com",
		"marked.",
		"hljs.",
	} {
		if strings.Contains(htmlUI, dependency) {
			t.Errorf("interactive UI still references external dependency %q", dependency)
		}
	}
	for _, required := range []string{
		"function renderMarkdown",
		"function appendInline",
		"contentDiv.textContent = text",
		"noopener noreferrer",
		"@media (max-width: 760px)",
		"sidebar-backdrop",
		"--font-ui",
		"id=\"web-background-color\"",
		"id=\"web-foreground-color\"",
		"id=\"web-accent-color\"",
		"id=\"web-font-select\"",
		"id=\"web-code-font-select\"",
		"id=\"theme-matrix\"",
		"prefers-reduced-motion: reduce",
		"prefers-color-scheme: light",
		"font-family: \"Terminus Web\"",
		"terminus-regular-32px-square.woff2",
		"color-mix(in srgb",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive UI is missing expected safe/minimal feature %q", required)
		}
	}
}

func TestWebThemeListIncludesSystemAndLightModes(t *testing.T) {
	for _, name := range []string{"system", "light", "catppuccin", "monokai", "gruvbox", "solarized", "tokyo-night", "dracula", "dark", "lcd7s"} {
		if !theme.IsValid(name) {
			t.Errorf("theme %q is not registered", name)
		}
	}
	if theme.IsValid("not-a-theme") {
		t.Fatal("unknown web theme was accepted")
	}
}

func TestPlainChatAndApprovalPagesRequireNoJavaScript(t *testing.T) {
	for name, page := range map[string]string{
		"plain chat":     plainUI,
		"plain approval": plainApprovalUI,
	} {
		if strings.Contains(strings.ToLower(page), "<script") {
			t.Errorf("%s page must not contain JavaScript", name)
		}
		if !strings.Contains(page, "<form") || !strings.Contains(page, "method=\"post\"") {
			t.Errorf("%s page must use ordinary HTML form submission", name)
		}
	}
	if !strings.Contains(plainUI, "action=\"/plain\"") {
		t.Fatal("plain chat form does not submit to /plain")
	}
	for _, required := range []string{
		"Allow once",
		"Deny",
		"{{.Target}}",
		"{{.Action}}",
		"one-time approval only",
	} {
		if !strings.Contains(plainApprovalUI, required) {
			t.Errorf("plain approval page missing %q", required)
		}
	}
}

func TestWebAppearanceValidation(t *testing.T) {
	for _, color := range []string{"#000000", "#aBcD09", "#FFFFFF"} {
		if !validWebHexColor(color) {
			t.Errorf("expected valid color %q", color)
		}
	}
	for _, color := range []string{"", "#fff", "000000", "#gggggg", "#00000000"} {
		if validWebHexColor(color) {
			t.Errorf("expected invalid color %q", color)
		}
	}
	for _, font := range []string{"system", "sans", "mono", "terminus"} {
		if !validWebFont(font) {
			t.Errorf("expected valid web font %q", font)
		}
	}
	if validWebFont("comic-sans") {
		t.Fatal("unsupported web font was accepted")
	}
}

func TestInteractiveWebUIExposesTerminalSandboxAndLifecycleApproval(t *testing.T) {
	for _, required := range []string{
		"terminal-sandbox-checkbox",
		"enableTerminalSandbox",
		"Bubblewrap isolates shell commands only",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive UI is missing sandbox/lifecycle feature %q", required)
		}
	}
}

func TestSameOriginRequest(t *testing.T) {
	tests := []struct {
		name   string
		origin string
		host   string
		want   bool
	}{
		{name: "no origin for local client", host: "127.0.0.1:8080", want: true},
		{name: "same http origin", origin: "http://127.0.0.1:8080", host: "127.0.0.1:8080", want: true},
		{name: "same https origin", origin: "https://agy.example.test", host: "agy.example.test", want: true},
		{name: "cross origin", origin: "https://evil.example", host: "127.0.0.1:8080", want: false},
		{name: "different port", origin: "http://127.0.0.1:9000", host: "127.0.0.1:8080", want: false},
		{name: "null origin", origin: "null", host: "127.0.0.1:8080", want: false},
		{name: "origin with path", origin: "http://127.0.0.1:8080/evil", host: "127.0.0.1:8080", want: false},
		{name: "origin with credentials", origin: "http://user@127.0.0.1:8080", host: "127.0.0.1:8080", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "http://"+tt.host+"/api/approval/respond", nil)
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			if got := sameOriginRequest(r); got != tt.want {
				t.Fatalf("sameOriginRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInteractiveWebUIExposesPermissionPoliciesAndResponseApprovals(t *testing.T) {
	for _, required := range []string{
		"disable all tools",
		"read-only · list/read/search",
		"workspace read/write · restricted commands",
		"ask for every tool operation",
		"autopilot · unrestricted",
		"allowResponse",
		"denyResponse",
		"lifecycle",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive UI is missing permission feature %q", required)
		}
	}
}

func TestInteractiveWebUIAllowsUnlimitedTurns(t *testing.T) {
	if !strings.Contains(htmlUI, `id="max-turns-input" min="0" max="500"`) {
		t.Fatal("Web UI must allow maxTurns=0")
	}
}

func TestWebUIRestoresToolActivityAndConfigNavigation(t *testing.T) {
	for _, required := range []string{
		`id="config-btn"`,
		`const configBtn = document.getElementById('config-btn')`,
		`configBtn.onclick = openConfiguration;`,
		`setSidebarOpen(true);`,
		`settings.scrollIntoView({ behavior: reduceMotionPreference.matches ? 'auto' : 'smooth', block: 'start' });`,
		"function appendHistoryItem(m)",
		"m.kind === 'tool_call'",
		"m.kind === 'tool_approval'",
		"details.className = 'tool-history'",
		"args.textContent = 'Arguments: ' + m.arguments",
		"output.textContent = m.output",
		"appendHistoryItem(m)",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive UI is missing tool-history/config behavior %q", required)
		}
	}
}

func TestPlainChatRendersStructuredToolHistory(t *testing.T) {
	for _, required := range []string{
		`eq .Kind "tool_call"`,
		`eq .Kind "tool_approval"`,
		"TOOL · {{.Tool}}",
		"APPROVAL · {{.Decision}}",
		"{{.Arguments}}",
		"{{.Output}}",
	} {
		if !strings.Contains(plainUI, required) {
			t.Errorf("plain UI is missing structured history field %q", required)
		}
	}
}

func TestLiveToolActivityStreamsExactShellCommand(t *testing.T) {
	for _, required := range []string{
		"function addToolActivity(event)",
		"event.command",
		"event.callId",
		"data.toolPhase",
		"m.command",
		"{{.Command}}",
		"$ {{.Command}}",
	} {
		if !strings.Contains(htmlUI+plainUI, required) {
			t.Errorf("tool activity UI is missing %q", required)
		}
	}

	payload, err := json.Marshal(StreamEvent{
		ToolPhase: "end", Tool: "shell", Command: "make oldconfig",
		DurationMS: 655700,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"\"toolPhase\":\"end\"", "\"command\":\"make oldconfig\"", "\"durationMs\":655700"} {
		if !strings.Contains(string(payload), required) {
			t.Errorf("stream event JSON is missing %q: %s", required, payload)
		}
	}
}

func TestPendingApprovalResponseExposesOnlyValidReusableChoices(t *testing.T) {
	cases := []struct {
		action, target    string
		oneTime, reusable bool
	}{
		{"shell", "git status --short", false, true},
		{"shell", "git commit -m test", true, false},
		{"shell", "sudo reboot", true, false},
		{"write_file", "src/main.go", false, false},
		{"web_search", "search for Go docs", false, false},
		{"teamwork", "split the work into independent tasks", false, false},
	}
	for _, tc := range cases {
		got := pendingApprovalResponse(tc.action, tc.target)
		if got["oneTimeOnly"] != tc.oneTime {
			t.Errorf("%s %q oneTimeOnly = %#v, want %v", tc.action, tc.target, got["oneTimeOnly"], tc.oneTime)
		}
		if got["reusable"] != tc.reusable {
			t.Errorf("%s %q reusable = %#v, want %v", tc.action, tc.target, got["reusable"], tc.reusable)
		}
	}
	if got := pendingApprovalResponse("shell", "sudo reboot"); got["lifecycle"] != true {
		t.Fatalf("lifecycle flag = %#v, want true", got["lifecycle"])
	}
	if got := pendingApprovalResponse("teamwork", "reboot the test runner after validation"); got["lifecycle"] != false {
		t.Fatalf("non-shell lifecycle label = %#v, want false", got["lifecycle"])
	}
}

func TestWebStreamPreservesExactShellCommand(t *testing.T) {
	command := "make -C /work/linux oldconfig"
	mapped := streamToolCommand("shell", "", command)
	if mapped != command {
		t.Fatalf("stream command = %q, want %q", mapped, command)
	}
	payload, err := json.Marshal(StreamEvent{
		ToolPhase: "tool_end",
		Tool:      "shell",
		Target:    command,
		Command:   mapped,
		Output:    "HOSTCC scripts/kconfig/conf.o",
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Command string `json:"command"`
		Output  string `json:"output"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Command != command {
		t.Fatalf("serialized command = %q, want exact command %q", decoded.Command, command)
	}
	if decoded.Output == "" {
		t.Fatal("serialized stream lost tool output")
	}
}

func TestEveryWebInterfaceRendersShellCommands(t *testing.T) {
	for name, source := range map[string]string{
		"interactive":    htmlUI,
		"plain":          plainUI,
		"plain approval": plainApprovalUI,
	} {
		if name == "plain approval" {
			if !strings.Contains(source, "<pre>{{.Target}}</pre>") {
				t.Errorf("%s UI does not show the exact pending command", name)
			}
			continue
		}
		if !strings.Contains(source, "$ {{.Command}}") && name == "plain" {
			t.Errorf("%s UI does not render the persisted shell command", name)
		}
	}
	for _, required := range []string{
		"event.command || event.target || ''",
		"command.textContent = (event.tool === 'shell' ? '$ ' : '') + commandText",
		"m.command || (m.tool === 'shell' ? m.target : '')",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive UI is missing shell command rendering %q", required)
		}
	}
}

func TestWebStreamRecoversShellCommandFromCorrelatedEvents(t *testing.T) {
	cache := &streamCommandCache{}
	command := "make -C /work/linux oldconfig"
	if got := cache.resolve("tool_start", "", "call-42", "shell", "", command); got != command {
		t.Fatalf("start command = %q, want %q", got, command)
	}
	got := cache.resolve("tool_end", "", "call-42", "shell", "", "")
	if got != command {
		t.Fatalf("completion command = %q, want recovered %q", got, command)
	}
	if _, exists := cache.commands[streamCommandCacheKey("", "call-42")]; exists {
		t.Fatal("completed command was not removed from stream cache")
	}
}

func TestModelStreamErrorPreservesQuotaMetadata(t *testing.T) {
	resetAt := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	providerErr := &gemini.HTTPError{
		StatusCode:      http.StatusTooManyRequests,
		Status:          "429 Too Many Requests",
		QuotaExhausted:  true,
		QuotaReason:     "QUOTA_EXHAUSTED",
		QuotaModel:      "gemini-3.1-flash-image",
		QuotaMessage:    "You have exhausted your capacity on this model.",
		QuotaResetAt:    resetAt,
		QuotaResetDelay: 48 * time.Hour,
	}
	event := modelStreamError(providerErr)
	if !event.QuotaExhausted || event.QuotaReason != "QUOTA_EXHAUSTED" {
		t.Fatalf("quota event = %#v", event)
	}
	if event.QuotaModel != "gemini-3.1-flash-image" || event.QuotaMessage == "" {
		t.Fatalf("quota model/message missing: %#v", event)
	}
	if event.QuotaResetAt != resetAt.Format(time.RFC3339Nano) {
		t.Fatalf("quota reset target = %q", event.QuotaResetAt)
	}
	if event.QuotaResetAfterSeconds <= 0 {
		t.Fatalf("quota reset seconds = %d", event.QuotaResetAfterSeconds)
	}
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"\"quotaExhausted\":true",
		"\"quotaReason\":\"QUOTA_EXHAUSTED\"",
		"\"quotaModel\":\"gemini-3.1-flash-image\"",
		"\"quotaResetAt\":",
		"\"quotaResetAfterSeconds\":",
	} {
		if !strings.Contains(string(payload), required) {
			t.Errorf("quota stream payload missing %q: %s", required, payload)
		}
	}
}

func TestModelStreamErrorLeavesOrdinaryErrorsUnstructured(t *testing.T) {
	event := modelStreamError(fmt.Errorf("connection reset"))
	if event.Error != "connection reset" || event.QuotaExhausted || event.QuotaModel != "" {
		t.Fatalf("ordinary error was incorrectly classified: %#v", event)
	}
}

func TestInteractiveWebUIHasLiveQuotaResetPresentation(t *testing.T) {
	for _, required := range []string{
		".model-quota-error",
		"function addModelQuotaError(parent, event)",
		"data.quotaModel",
		"event.quotaResetAt",
		"Estimated time remaining:",
		"Reset target reached",
		"retry to check availability",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive UI is missing quota presentation %q", required)
		}
	}
}

func TestWebCommandCorrelationIsScopedToWorker(t *testing.T) {
	cache := &streamCommandCache{}
	const sharedCallID = "call_1"
	commands := map[string]string{
		"worker-a": "make -C kernel oldconfig",
		"worker-b": "make -C userspace test",
	}
	for workerID, command := range commands {
		if got := cache.resolve("tool_start", workerID, sharedCallID, "shell", "", command); got != command {
			t.Errorf("%s start command = %q, want %q", workerID, got, command)
		}
	}
	for workerID, command := range commands {
		got := cache.resolve("tool_end", workerID, sharedCallID, "shell", "", "")
		if got != command {
			t.Errorf("%s completion command = %q, want %q", workerID, got, command)
		}
	}
	if len(cache.commands) != 0 {
		t.Fatalf("web command cache retained entries: %#v", cache.commands)
	}
}

func TestWebWorkerActivityKeysDoNotCollideOnCallID(t *testing.T) {
	for _, required := range []string{
		"event.workerId ? event.workerId + ':' : ''",
		"const key = callKey ||",
		"command.textContent = (event.tool === 'shell' ? '$ ' : '') + commandText",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive web UI does not isolate worker activity: missing %q", required)
		}
	}
}

func TestAllWebUIsKeepShellCommandAttachedToOutput(t *testing.T) {
	for _, required := range []string{
		"event.tool === 'shell' && commandText",
		"Output — $ ' + commandText",
		"m.tool === 'shell' && commandText",
		"Output{{if eq .Tool \"shell\"}} — $",
		"{{if .Command}}{{.Command}}{{else}}{{.Target}}{{end}}",
	} {
		if !strings.Contains(htmlUI+plainUI, required) {
			t.Errorf("Web UI output renderer is missing command association %q", required)
		}
	}
}

func TestConfigurationMarkupHasUniqueIDsAndOrganizedControls(t *testing.T) {
	ids := regexp.MustCompile(`(?:^|[[:space:]])id="([^"]+)"`).FindAllStringSubmatch(htmlUI, -1)
	seen := make(map[string]bool, len(ids))
	for _, match := range ids {
		id := match[1]
		if seen[id] {
			t.Errorf("duplicate HTML id %q", id)
		}
		seen[id] = true
	}

	provider := strings.Index(htmlUI, `id="provider-select"`)
	for _, option := range []string{
		`value="gemini"`, `value="gemini-api"`, `value="ai-studio"`, `value="gemini-live"`,
		`value="openai"`, `value="openai-api"`, `value="openai-compatible"`, `value="openrouter"`, `value="groq"`, `value="nvidia"`,
	} {
		if !strings.Contains(htmlUI, option) {
			t.Errorf("web provider selector is missing %s", option)
		}
	}
	for _, required := range []string{
		"Run once?\\n' + data.target",
		"':\\n' + data.target",
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("approval prompt is missing JavaScript newline escape %q", required)
		}
	}
	for _, incorrect := range []string{
		"Run once?\\\\n' + data.target",
		"':\\\\n' + data.target",
	} {
		if strings.Contains(htmlUI, incorrect) {
			t.Errorf("approval prompt contains a literal backslash sequence %q", incorrect)
		}
	}
	if !strings.Contains(htmlUI, "Provider credentials") || !strings.Contains(htmlUI, "not sent through this browser UI") {
		t.Fatal("web UI must direct API-key management to the masked terminal credential manager")
	}
	model := strings.Index(htmlUI, `id="model-select"`)
	localURL := strings.Index(htmlUI, `id="local-model-url-group"`)
	role := strings.Index(htmlUI, `id="agent-role-select"`)
	if provider < 0 || model < 0 || localURL < 0 || role < 0 || !(provider < model && model < localURL && localURL < role) {
		t.Fatalf("configuration order must be provider, model, local URL, role: provider=%d model=%d localURL=%d role=%d", provider, model, localURL, role)
	}

	appearanceStart := strings.Index(htmlUI, `<details class="settings-dropdown" id="appearance-settings">`)
	if appearanceStart < 0 {
		t.Fatal("appearance dropdown is missing")
	}
	appearanceEnd := strings.Index(htmlUI[appearanceStart:], "</details>")
	theme := strings.Index(htmlUI, `id="theme-matrix"`)
	reset := strings.Index(htmlUI, `id="appearance-reset"`)
	if appearanceEnd < 0 || theme < appearanceStart || reset < appearanceStart ||
		theme > appearanceStart+appearanceEnd || reset > appearanceStart+appearanceEnd {
		t.Fatal("theme matrix and appearance reset must live inside the appearance dropdown")
	}
	if got := strings.Count(htmlUI, "Reset appearance"); got != 1 {
		t.Fatalf("Reset appearance label count = %d, want exactly one", got)
	}

	rulesStart := strings.Index(htmlUI, `<details class="settings-dropdown" id="command-rules-settings">`)
	if rulesStart < 0 {
		t.Fatal("command allow rules dropdown is missing")
	}
	rulesEnd := strings.Index(htmlUI[rulesStart:], "</details>")
	rulesList := strings.Index(htmlUI, `id="approval-rules-list"`)
	if rulesEnd < 0 || rulesList < rulesStart || rulesList > rulesStart+rulesEnd {
		t.Fatal("command allow rules must live inside their own dropdown")
	}

	if strings.Contains(htmlUI, `id="scheduler-settings"`) ||
		strings.Contains(htmlUI, "/api/tasks") {
		t.Fatal("scheduled task management must be exposed only through the TUI")
	}
}

// Sidebar setting saves must go through one shared helper with visible
// pending/success/error state, and settings-load failures must surface in the
// same status area instead of being swallowed (review F-07).
func TestWebSidebarSettingsSavesShareErrorHandler(t *testing.T) {
	required := []string{
		`id="sidebar-setting-status"`,
		`role="status"`,
		"async function saveSetting(payload, label)",
		"Could not load settings: ",
	}
	for _, fragment := range required {
		if !strings.Contains(htmlUI, fragment) {
			t.Errorf("web settings UI is missing %q", fragment)
		}
	}
	if got := strings.Count(htmlUI, "saveSetting("); got < 18 {
		t.Errorf("sidebar controls post through the shared helper only %d times (definition + call sites); want at least 18", got)
	}
	if strings.Contains(htmlUI, "window.alert(") {
		t.Error("settings saves still use window.alert instead of the shared status area")
	}
	start := strings.Index(htmlUI, "async function loadSettings(reloadChat)")
	if start < 0 {
		t.Fatal("loadSettings function not found in web UI")
	}
	end := strings.Index(htmlUI[start:], "\n        }")
	if end < 0 {
		t.Fatal("loadSettings function end not found in web UI")
	}
	body := htmlUI[start : start+end]
	if strings.Contains(body, "catch (e) {}") {
		t.Error("loadSettings still swallows errors; failures must surface in the sidebar status area")
	}
	if !strings.Contains(body, "Could not load settings") {
		t.Error("loadSettings does not report load failures to the user")
	}
}
