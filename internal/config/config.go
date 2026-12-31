package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func IsSupportedModelProvider(provider string) bool {
	switch provider {
	case "gemini", "gemini-api", "ai-studio", "gemini-live", "openai", "openai-api", "openai-compatible", "openrouter", "groq", "nvidia":
		return true
	default:
		return false
	}
}

// Search modes are stored independently for each provider/model pair.
const (
	SearchModeOff    = "off"
	SearchModeGoogle = "google"
	SearchModeTavily = "tavily"
)

func modelSearchModeKey(provider, model string) string {
	return strings.TrimSpace(provider) + "/" + strings.TrimSpace(model)
}

func (cfg Config) ModelSearchMode(provider, model string) string {
	mode := strings.ToLower(strings.TrimSpace(cfg.ModelSearchModes[modelSearchModeKey(provider, model)]))
	if mode == SearchModeGoogle || mode == SearchModeTavily {
		return mode
	}
	return SearchModeOff
}

func (cfg *Config) SetModelSearchMode(provider, model, mode string) error {
	if cfg == nil {
		return errors.New("nil config")
	}
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !IsSupportedModelProvider(provider) {
		return fmt.Errorf("unsupported model search provider %q", provider)
	}
	if model == "" {
		return errors.New("model search mode requires a model ID")
	}
	if mode != SearchModeOff && mode != SearchModeGoogle && mode != SearchModeTavily {
		return fmt.Errorf("search mode must be off, google, or tavily")
	}
	next := make(map[string]string, len(cfg.ModelSearchModes)+1)
	for key, value := range cfg.ModelSearchModes {
		next[key] = value
	}
	key := modelSearchModeKey(provider, model)
	if mode == SearchModeOff {
		delete(next, key)
	} else {
		next[key] = mode
	}
	if len(next) == 0 {
		cfg.ModelSearchModes = nil
	} else {
		cfg.ModelSearchModes = next
	}
	return nil
}

// ModelFilter returns the saved catalogue search query for one provider.
func (cfg Config) ModelFilter(provider string) string {
	return strings.TrimSpace(cfg.ModelFilters[provider])
}

// SetModelFilter persists one provider's catalogue search query. Empty queries
// remove only that provider's entry; filters for all other providers remain.
func (cfg *Config) SetModelFilter(provider, filter string) error {
	if cfg == nil {
		return errors.New("nil config")
	}
	if !IsSupportedModelProvider(provider) {
		return fmt.Errorf("unsupported model provider %q", provider)
	}
	filter = strings.TrimSpace(filter)
	if len(filter) > 256 {
		return errors.New("model filter must be 256 bytes or fewer")
	}
	next := make(map[string]string, len(cfg.ModelFilters)+1)
	for key, value := range cfg.ModelFilters {
		next[key] = value
	}
	if filter == "" {
		delete(next, provider)
	} else {
		next[provider] = filter
	}
	if len(next) == 0 {
		cfg.ModelFilters = nil
	} else {
		cfg.ModelFilters = next
	}
	return nil
}

// DefaultModelForProvider returns the provider's initial model selection.
// An empty value is intentional for local servers that require model discovery.
func DefaultModelForProvider(provider string) string {
	switch provider {
	case "gemini":
		return "gemini-3.8-flash-medium"
	case "gemini-api":
		return "gemini-3.8-flash"
	case "ai-studio":
		return "gemini-3.8-flash"
	case "gemini-live":
		return "gemini-3.8-live"
	case "openai":
		return "gpt-6.1-sol"
	case "openai-api":
		return "gpt-4.1"
	case "openrouter":
		return "openrouter/auto"
	case "groq":
		return "groq:qwen/qwen3.8-27b"
	case "nvidia":
		return "nvidia:nvidia/nemotron-3-super-120b-a12b"
	default:
		return ""
	}
}

// ModelMatchesFilter applies a case-insensitive AND filter to a model ID and
// display name. Each whitespace-separated term must occur in either field.
func ModelMatchesFilter(modelID, displayName, filter string) bool {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return true
	}
	haystack := strings.ToLower(modelID + " " + displayName)
	for _, term := range strings.Fields(filter) {
		if !strings.Contains(haystack, term) {
			return false
		}
	}
	return true
}

type SafetySetting struct {
	Category  string `json:"category"`
	Threshold string `json:"threshold"`
}

type ApprovalRule struct {
	Tool          string `json:"tool"`
	CommandPrefix string `json:"commandPrefix"`
}

const (
	currentConfigVersion               = 7
	defaultMaxTurns                    = 0
	DefaultMaxWorkers                  = 3
	MaxTeamWorkers                     = 4
	defaultMaxToolCalls                = 0
	defaultMaxRunSeconds               = 0
	legacyDefaultMaxTurns              = 12
	legacyDefaultNVIDIAMaxOutputTokens = 2048
	DefaultLocalModelBaseURL           = "http://127.0.0.1:11434/v1"
	DefaultNVIDIARPM                   = 38
	DefaultNVIDIAMaxOutputTokens       = 32768
	DefaultNVIDIAMaxBackoffSeconds     = 30
)

type Config struct {
	ConfigVersion               int               `json:"configVersion,omitempty"`
	SessionCompression          string            `json:"sessionCompression,omitempty"`
	AgentRole                   string            `json:"agentRole,omitempty"`
	ModelProvider               string            `json:"modelProvider"`
	ModelBaseURL                string            `json:"modelBaseURL,omitempty"`
	Model                       string            `json:"model"`
	ModelFilters                map[string]string `json:"modelFilters,omitempty"`
	ModelSearchModes            map[string]string `json:"modelSearchModes,omitempty"`
	MCPServers                  []MCPServerConfig `json:"mcpServers,omitempty"`
	MCPEnabled                  bool              `json:"mcpEnabled,omitempty"`
	Hotkeys                     map[string]string `json:"hotkeys,omitempty"`
	GroqRPM                     int               `json:"groqRPM"`
	GroqRPD                     int               `json:"groqRPD"`
	GroqITPM                    int               `json:"groqITPM"`
	GroqOTPM                    int               `json:"groqOTPM"`
	GroqTPM                     int               `json:"groqTPM"`
	GroqTPD                     int               `json:"groqTPD"`
	GroqMaxOutputTokens         int               `json:"groqMaxOutputTokens"`
	GroqRetryOn429              bool              `json:"groqRetryOn429"`
	GroqMaxBackoff              int               `json:"groqMaxBackoff"`
	NVIDIARPM                   int               `json:"nvidiaRPM"`
	NVIDIATPM                   int               `json:"nvidiaTPM"`
	NVIDIAMaxOutputTokens       int               `json:"nvidiaMaxOutputTokens"`
	NVIDIARetryOn429            bool              `json:"nvidiaRetryOn429"`
	NVIDIAMaxBackoff            int               `json:"nvidiaMaxBackoff"`
	MaxTurns                    int               `json:"maxTurns"`
	MaxToolCalls                int               `json:"maxToolCalls"`
	MaxRunSeconds               int               `json:"maxRunSeconds"`
	MaxWorkers                  int               `json:"maxWorkers"`
	ContextWindowTokens         int               `json:"contextWindowTokens,omitempty"`
	ContextOutputReserveTokens  int               `json:"contextOutputReserveTokens,omitempty"`
	ContextSafetyHeadroomTokens int               `json:"contextSafetyHeadroomTokens,omitempty"`
	ApprovalMode                string            `json:"approvalMode"`
	ApprovalRules               []ApprovalRule    `json:"approvalRules"`
	Theme                       string            `json:"theme"`
	WebBackground               string            `json:"webBackground,omitempty"`
	WebForeground               string            `json:"webForeground,omitempty"`
	WebAccent                   string            `json:"webAccent,omitempty"`
	WebFont                     string            `json:"webFont,omitempty"`
	WebCodeFont                 string            `json:"webCodeFont,omitempty"`
	ColorScheme                 string            `json:"colorScheme,omitempty"`
	AltScreenMode               string            `json:"altScreenMode,omitempty"`
	StreamingMode               string            `json:"streamingMode,omitempty"`
	Notifications               bool              `json:"notifications,omitempty"`
	ShowTips                    bool              `json:"showTips,omitempty"`
	Verbosity                   string            `json:"verbosity,omitempty"`
	RunningLightSpeed           string            `json:"runningLightSpeed,omitempty"`
	ShowStatus                  bool              `json:"showStatus,omitempty"`
	Trajectory                  bool              `json:"trajectory,omitempty"`
	MouseMode                   bool              `json:"mouseMode,omitempty"`
	Editor                      string            `json:"editor,omitempty"`
	EditorMode                  string            `json:"editorMode,omitempty"`
	EnableTerminalSandbox       bool              `json:"enableTerminalSandbox,omitempty"`
	AllowNonWorkspaceAccess     bool              `json:"allowNonWorkspaceAccess,omitempty"`
	DisabledTools               []string          `json:"disabledTools,omitempty"`
	DisabledToolGroups          []string          `json:"disabledToolGroups,omitempty"`
	ShellBackend                string            `json:"shellBackend,omitempty"`
	Effort                      string            `json:"effort"`
	Temperature                 *float64          `json:"temperature,omitempty"`
	VerboseTools                bool              `json:"verboseTools"`
	VerboseNVIDIA               bool              `json:"verboseNVIDIA"`
	VerboseGemini               bool              `json:"verboseGemini"`
	// VerboseThoughts controls reasoning summaries from OpenAI-compatible
	// providers (OpenRouter, Groq, local/openai-compatible endpoints),
	// including <think> blocks embedded in message content.
	VerboseThoughts       bool `json:"verboseThoughts,omitempty"`
	ShowThoughts          bool `json:"showThoughts,omitempty"`
	GoogleSearchGrounding bool `json:"googleSearchGrounding,omitempty"` // legacy migration only

	SystemPrompt        string          `json:"systemPrompt"`
	SystemPromptProfile string          `json:"systemPromptProfile,omitempty"`
	SafetySettings      []SafetySetting `json:"safetySettings"`
}

func defaults() Config {
	return Config{
		ConfigVersion:         currentConfigVersion,
		SessionCompression:    "gzip",
		AgentRole:             "default",
		ModelProvider:         "gemini",
		ModelBaseURL:          DefaultLocalModelBaseURL,
		Model:                 "gemini-3.8-flash-medium",
		Hotkeys:               nil,
		GroqRPM:               0,
		GroqRPD:               0,
		GroqITPM:              0,
		GroqOTPM:              0,
		GroqTPM:               0,
		GroqTPD:               0,
		GroqMaxOutputTokens:   2048,
		GroqRetryOn429:        true,
		GroqMaxBackoff:        30,
		NVIDIARPM:             DefaultNVIDIARPM,
		NVIDIATPM:             0,
		NVIDIAMaxOutputTokens: DefaultNVIDIAMaxOutputTokens,
		NVIDIARetryOn429:      true,
		NVIDIAMaxBackoff:      DefaultNVIDIAMaxBackoffSeconds,
		MaxTurns:              defaultMaxTurns,
		MaxToolCalls:          defaultMaxToolCalls,
		MaxRunSeconds:         defaultMaxRunSeconds,
		MaxWorkers:            DefaultMaxWorkers,
		ApprovalMode:          "ask",
		ApprovalRules:         []ApprovalRule{},
		Theme:                 "dark",
		ColorScheme:           "terminal",
		AltScreenMode:         "auto",
		StreamingMode:         "line",
		VerboseTools:          true,
		VerboseNVIDIA:         false,
		VerboseGemini:         false,
		Notifications:         false,
		ShowTips:              true,
		Verbosity:             "high",
		RunningLightSpeed:     "medium",
		ShowStatus:            true,
		Trajectory:            false,
		MouseMode:             false,
		Editor:                "auto",
		EditorMode:            "default",
		Effort:                "medium",
		SystemPrompt:          "",
		SafetySettings: []SafetySetting{
			{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "BLOCK_NONE"},
			{Category: "HARM_CATEGORY_HATE_SPEECH", Threshold: "BLOCK_NONE"},
			{Category: "HARM_CATEGORY_SEXUALLY_EXPLICIT", Threshold: "BLOCK_NONE"},
			{Category: "HARM_CATEGORY_DANGEROUS_CONTENT", Threshold: "BLOCK_NONE"},
		},
	}
}

// path returns agy-open's canonical per-user settings location.
func path() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "agy-open", "settings.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "agy-open", "settings.json")
}

// legacyPath is the pre-0.6.4 agy-open settings location.
func legacyPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "agy", "settings.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "agy", "settings.json")
}

// previousSettingsPath preserves settings created by versions that used
// Antigravity's settings directory. agy-open no longer writes there.
func previousSettingsPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
}

func Load() (Config, error) {
	cfg := defaults()

	// Prefer agy-open's own config directory, then migrate older locations.
	for _, p := range []string{path(), legacyPath(), previousSettingsPath()} {
		b, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return cfg, err
		}
		var stored struct {
			ConfigVersion         int   `json:"configVersion"`
			MaxTurns              *int  `json:"maxTurns"`
			MaxToolCalls          *int  `json:"maxToolCalls"`
			MaxRunSeconds         *int  `json:"maxRunSeconds"`
			NVIDIAMaxOutputTokens *int  `json:"nvidiaMaxOutputTokens"`
			ShowThoughts          *bool `json:"showThoughts"`
			VerboseNVIDIA         *bool `json:"verboseNVIDIA"`
			VerboseGemini         *bool `json:"verboseGemini"`
			VerboseTools          *bool `json:"verboseTools"`
			GoogleSearchGrounding *bool `json:"googleSearchGrounding"`
		}
		if err := json.Unmarshal(b, &stored); err != nil {
			return cfg, fmt.Errorf("decode settings file %q: %w", p, err)
		}
		if err := json.Unmarshal(b, &cfg); err != nil {
			return cfg, fmt.Errorf("decode settings file %q: %w", p, err)
		}
		needsSave := false
		// Migrate the former global thought-visibility switch only when neither
		// provider-specific setting has ever been stored.
		if stored.ShowThoughts != nil && stored.VerboseNVIDIA == nil && stored.VerboseGemini == nil {
			cfg.VerboseNVIDIA = *stored.ShowThoughts
			cfg.VerboseGemini = *stored.ShowThoughts
			cfg.ShowThoughts = false
			needsSave = true
		}
		// Convert the former global Google grounding flag into a mode attached
		// only to the provider/model that was active when the flag was saved.
		if stored.GoogleSearchGrounding != nil && *stored.GoogleSearchGrounding {
			if cfg.ModelSearchMode(cfg.ModelProvider, cfg.Model) == SearchModeOff {
				if err := cfg.SetModelSearchMode(cfg.ModelProvider, cfg.Model, SearchModeGoogle); err != nil {
					return cfg, err
				}
			}
			cfg.GoogleSearchGrounding = false
			needsSave = true
		}

		// Remove shipped request caps by default. Preserve limits that users
		// deliberately changed from the historical shipped values.
		// Replace the old Gemini API defaults that no longer work for new API
		// projects. Both text API providers now use the Interactions endpoint.
		if cfg.ModelProvider == "gemini-api" && cfg.Model == "gemini-2.5-flash" {
			cfg.Model = DefaultModelForProvider("gemini-api")
			needsSave = true
		}
		if cfg.ModelProvider == "ai-studio" && cfg.Model == "gemini-4-hydrogen" {
			cfg.Model = DefaultModelForProvider("ai-studio")
			needsSave = true
		}
		if stored.ConfigVersion < currentConfigVersion {
			if stored.MaxTurns != nil {
				switch {
				case stored.ConfigVersion == 0 && *stored.MaxTurns == legacyDefaultMaxTurns,
					stored.ConfigVersion == 1 && *stored.MaxTurns == 50,
					*stored.MaxTurns == 100:
					cfg.MaxTurns = defaultMaxTurns
				}
			}
			if stored.MaxToolCalls != nil && *stored.MaxToolCalls == 200 {
				cfg.MaxToolCalls = defaultMaxToolCalls
			}
			if stored.MaxRunSeconds != nil && *stored.MaxRunSeconds == 1800 {
				cfg.MaxRunSeconds = defaultMaxRunSeconds
			}
			// The previous NVIDIA default silently capped every completion at
			// 2,048 tokens. Migrate only that historical default; preserve
			// values the user deliberately customized.
			if stored.NVIDIAMaxOutputTokens != nil && *stored.NVIDIAMaxOutputTokens == legacyDefaultNVIDIAMaxOutputTokens {
				cfg.NVIDIAMaxOutputTokens = DefaultNVIDIAMaxOutputTokens
			}
			cfg.ConfigVersion = currentConfigVersion
			needsSave = true
		}
		if cfg.MaxTurns < 0 {
			cfg.MaxTurns = defaultMaxTurns
			needsSave = true
		}
		if cfg.MaxToolCalls < 0 {
			cfg.MaxToolCalls = defaultMaxToolCalls
			needsSave = true
		}
		if cfg.MaxRunSeconds < 0 {
			cfg.MaxRunSeconds = defaultMaxRunSeconds
			needsSave = true
		}
		if cfg.MaxWorkers < 2 || cfg.MaxWorkers > MaxTeamWorkers {
			cfg.MaxWorkers = DefaultMaxWorkers
			needsSave = true
		}
		if cfg.ContextWindowTokens < 0 || cfg.ContextWindowTokens > 2000000 {
			cfg.ContextWindowTokens = 0
			needsSave = true
		}
		if cfg.ContextOutputReserveTokens < 0 || cfg.ContextOutputReserveTokens > 500000 ||
			(cfg.ContextWindowTokens > 0 && cfg.ContextOutputReserveTokens >= cfg.ContextWindowTokens) {
			cfg.ContextOutputReserveTokens = 0
			needsSave = true
		}
		if cfg.ContextSafetyHeadroomTokens < 0 || cfg.ContextSafetyHeadroomTokens > 500000 ||
			(cfg.ContextWindowTokens > 0 && cfg.ContextOutputReserveTokens+cfg.ContextSafetyHeadroomTokens >= cfg.ContextWindowTokens) {
			cfg.ContextSafetyHeadroomTokens = 0
			needsSave = true
		}
		if needsSave {
			if err := Save(cfg); err != nil {
				return cfg, err
			}
		}
		return cfg, nil
	}
	return cfg, nil
}

// Save persists the settings file atomically: the serialized bytes go to a
// temporary file in the settings directory, are flushed to disk, and then
// replace the previous settings via rename. A crash or power loss mid-write
// leaves either the old complete file or the new complete file on disk instead
// of a truncated settings.json (the corruption reported after running a
// modified build). Windows rename over an existing file uses
// MoveFileEx(REPLACE_EXISTING), which Go has applied since Go 1.5, so the
// same code path is safe on Windows 7.
func Save(cfg Config) error {
	p := path()
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(b); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	// Best-effort directory sync so the rename itself survives power loss on
	// POSIX systems; Windows does not support opening directories this way.
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// ToolGroup maps a tool name to its switchboard group. Group names are the
// stable identifiers used by disabledToolGroups.
func ToolGroup(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "list_files", "find_files", "read_file", "write_file", "edit_file", "apply_patch", "read_graphics", "read_video":
		return "files"
	case "search":
		return "search"
	case "shell":
		return "shell"
	case "web_search", "web_fetch", "research":
		return "web"
	case "mcp", "mcp_search_tools":
		return "mcp"
	case "read_tool_output", "search_tool_output":
		return "artifacts"
	default:
		if strings.HasPrefix(name, "mcp__") {
			return "mcp"
		}
		return "other"
	}
}

// IsToolDisabled reports whether a tool (or its whole group) is switched off
// in configuration. Tool enablement is strictly separate from approval modes.
func (cfg Config) IsToolDisabled(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, disabled := range cfg.DisabledTools {
		if strings.EqualFold(strings.TrimSpace(disabled), name) {
			return true
		}
	}
	group := ToolGroup(name)
	for _, disabledGroup := range cfg.DisabledToolGroups {
		if strings.EqualFold(strings.TrimSpace(disabledGroup), group) {
			return true
		}
	}
	return false
}

// KnownToolGroups lists the switchboard groups recognized by
// SetToolGroupEnabled and the /tools overlay. (From issue-1 tool switches.)
func KnownToolGroups() []string {
	return []string{"files", "search", "shell", "web", "mcp", "artifacts"}
}

// IsKnownToolName reports whether name maps to a switchboard group.
// ToolGroup returns "other" for anything unrecognized.
func IsKnownToolName(name string) bool {
	return ToolGroup(name) != "other"
}

// ToolDisabled is the switchboard-facing alias of IsToolDisabled.
func (cfg Config) ToolDisabled(name string) bool {
	return cfg.IsToolDisabled(name)
}

// SetToolEnabled toggles one tool in DisabledTools. Approval mode is a
// separate authorization layer and is never touched here.
func (cfg *Config) SetToolEnabled(name string, enabled bool) error {
	if cfg == nil {
		return errors.New("nil config")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if !IsKnownToolName(name) {
		return fmt.Errorf("unknown tool %q", name)
	}
	next := make([]string, 0, len(cfg.DisabledTools)+1)
	for _, current := range cfg.DisabledTools {
		if !strings.EqualFold(strings.TrimSpace(current), name) {
			next = append(next, current)
		}
	}
	if !enabled {
		next = append(next, name)
	}
	if len(next) == 0 {
		cfg.DisabledTools = nil
	} else {
		cfg.DisabledTools = next
	}
	return nil
}

// SetToolGroupEnabled toggles a whole group in DisabledToolGroups. Group
// switches override individual switches but never erase them: re-enabling a
// group restores every tool that was not individually disabled.
func (cfg *Config) SetToolGroupEnabled(group string, enabled bool) error {
	if cfg == nil {
		return errors.New("nil config")
	}
	group = strings.ToLower(strings.TrimSpace(group))
	known := false
	for _, candidate := range KnownToolGroups() {
		if candidate == group {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("unknown tool group %q", group)
	}
	next := make([]string, 0, len(cfg.DisabledToolGroups)+1)
	for _, current := range cfg.DisabledToolGroups {
		if !strings.EqualFold(strings.TrimSpace(current), group) {
			next = append(next, current)
		}
	}
	if !enabled {
		next = append(next, group)
	}
	if len(next) == 0 {
		cfg.DisabledToolGroups = nil
	} else {
		cfg.DisabledToolGroups = next
	}
	return nil
}

// IsSupportedShellBackend validates the shellBackend setting and the --shell
// CLI override. "auto" detects the launching shell's ancestry.
func IsSupportedShellBackend(value string) bool {
	return oneOf(strings.ToLower(strings.TrimSpace(value)),
		"auto", "cmd", "powershell", "pwsh", "bash", "sh")
}

// SetShellBackend validates and stores the shell backend preference.
// (From issue-1; used by its tool_switches tests and settings validation.)
func (cfg *Config) SetShellBackend(backend string) error {
	if cfg == nil {
		return errors.New("nil config")
	}
	backend = strings.ToLower(strings.TrimSpace(backend))
	switch backend {
	case "auto", "cmd", "powershell", "pwsh", "bash", "sh":
		cfg.ShellBackend = backend
		return nil
	default:
		return fmt.Errorf("shell backend must be auto, cmd, powershell, pwsh, bash, or sh")
	}
}

// parseNameList parses a comma- or space-separated tool name list.
func parseNameList(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field != "" {
			out = append(out, field)
		}
	}
	return out
}
