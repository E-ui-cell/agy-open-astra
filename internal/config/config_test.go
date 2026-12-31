package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func isolateSettingsHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	// On Windows os.UserHomeDir reads USERPROFILE, not HOME; isolate legacy
	// settings paths too so migration tests never touch a developer's profile.
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	return home
}

func TestLegacyGlobalGroundingMigratesToTheActiveModel(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"configVersion":6,"modelProvider":"gemini","model":"gemini-3.1-flash-lite","googleSearchGrounding":true}`)
	if err := os.WriteFile(path(), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelSearchMode("gemini", "gemini-3.1-flash-lite") != SearchModeGoogle {
		t.Fatalf("legacy grounding did not migrate to the selected model: %#v", got.ModelSearchModes)
	}
	if got.GoogleSearchGrounding {
		t.Fatal("legacy global grounding flag was not cleared")
	}
	if got.ConfigVersion != currentConfigVersion {
		t.Fatalf("config version = %d, want %d", got.ConfigVersion, currentConfigVersion)
	}
}

func TestLegacyThoughtVisibilityMigratesToProviderFlags(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"showThoughts":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !got.VerboseGemini || !got.VerboseNVIDIA || got.ShowThoughts {
		t.Fatalf("legacy thought setting migration = Gemini:%t NVIDIA:%t legacy:%t", got.VerboseGemini, got.VerboseNVIDIA, got.ShowThoughts)
	}
	if !got.VerboseTools {
		t.Fatal("legacy settings did not retain the default visible tool output")
	}
}

func TestProviderSpecificVerboseSettingsDoNotMigrateOverExplicitValues(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"showThoughts":true,"verboseGemini":false,"verboseNVIDIA":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.VerboseGemini || !got.VerboseNVIDIA {
		t.Fatalf("explicit provider settings were overwritten: Gemini:%t NVIDIA:%t", got.VerboseGemini, got.VerboseNVIDIA)
	}
}

func TestWebCodeFontPersists(t *testing.T) {
	isolateSettingsHome(t)
	cfg := defaults()
	cfg.WebFont = "system"
	cfg.WebCodeFont = "terminus"
	if err := Save(cfg); err != nil {
		t.Fatalf("save appearance settings: %v", err)
	}
	got, err := Load()
	if err != nil {
		t.Fatalf("load appearance settings: %v", err)
	}
	if got.WebFont != "system" || got.WebCodeFont != "terminus" {
		t.Fatalf("loaded font choices = UI:%q code:%q, want system/terminus", got.WebFont, got.WebCodeFont)
	}
}

func TestDefaultSessionCompressionIsGzip(t *testing.T) {
	if got := defaults().SessionCompression; got != "gzip" {
		t.Fatalf("default session compression = %q, want gzip", got)
	}
}

func TestDefaultExecutionBudgets(t *testing.T) {
	cfg := defaults()
	if cfg.MaxTurns != 0 || cfg.MaxToolCalls != 0 || cfg.MaxRunSeconds != 0 || cfg.MaxWorkers != DefaultMaxWorkers {
		t.Fatalf("default execution budgets = turns:%d tools:%d seconds:%d; want unlimited (0/0/0)", cfg.MaxTurns, cfg.MaxToolCalls, cfg.MaxRunSeconds)
	}
}

func TestLegacyDefaultMaxTurnsIsMigrated(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatalf("create settings directory: %v", err)
	}
	if err := os.WriteFile(path(), []byte(`{"maxTurns":12,"model":"gemini-3.8-flash-medium"}`), 0600); err != nil {
		t.Fatalf("write old settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.MaxTurns != 0 {
		t.Fatalf("migrated MaxTurns = %d, want unlimited (0)", got.MaxTurns)
	}
	if got.ConfigVersion != currentConfigVersion {
		t.Fatalf("configVersion = %d, want %d", got.ConfigVersion, currentConfigVersion)
	}
}

func TestLegacyCustomMaxTurnsIsPreserved(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatalf("create settings directory: %v", err)
	}
	if err := os.WriteFile(path(), []byte(`{"maxTurns":24}`), 0600); err != nil {
		t.Fatalf("write old settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.MaxTurns != 24 {
		t.Fatalf("MaxTurns = %d, want preserved value 24", got.MaxTurns)
	}
}

func TestInvalidStoredMaxTurnsUsesDefault(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatalf("create settings directory: %v", err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":2,"maxTurns":-1}`), 0600); err != nil {
		t.Fatalf("write invalid settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.MaxTurns != 0 {
		t.Fatalf("MaxTurns = %d, want unlimited default 0", got.MaxTurns)
	}
}

func TestMalformedSettingsReturnsErrorAndPreservesFile(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	malformed := []byte(`{"model":"truncated"`)
	if err := os.WriteFile(path(), malformed, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), strconv.Quote(path())) {
		t.Fatalf("Load() error = %v, want a diagnostic naming %q", err, path())
	}
	got, readErr := os.ReadFile(path())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != string(malformed) {
		t.Fatalf("malformed settings were modified: %q", got)
	}
}

func TestVersionedMaxTurns12IsPreserved(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatalf("create settings directory: %v", err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":1,"maxTurns":12}`), 0600); err != nil {
		t.Fatalf("write versioned settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.MaxTurns != 12 {
		t.Fatalf("MaxTurns = %d, want 12", got.MaxTurns)
	}
}

func TestStaleGeminiAPIDefaultMigratesToGemini38Flash(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":4,"modelProvider":"gemini-api","model":"gemini-2.5-flash"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelProvider != "gemini-api" || got.Model != "gemini-3.8-flash" {
		t.Fatalf("migrated Gemini API settings = provider %q model %q", got.ModelProvider, got.Model)
	}
}

func TestStaleAIStudioDefaultMigratesToGemini38Flash(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":4,"modelProvider":"ai-studio","model":"gemini-4-hydrogen"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelProvider != "ai-studio" || got.Model != "gemini-3.8-flash" {
		t.Fatalf("migrated AI Studio settings = provider %q model %q", got.ModelProvider, got.Model)
	}
}

func TestModelFiltersPersistInSettingsJSON(t *testing.T) {
	isolateSettingsHome(t)
	cfg := defaults()
	for provider, filter := range map[string]string{
		"openrouter": "qwen 27b",
		"groq":       "qwen",
		"gemini-api": "gemini-3.8",
		"nvidia":     "nemotron",
	} {
		if err := cfg.SetModelFilter(provider, filter); err != nil {
			t.Fatal(err)
		}
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("save provider filters: %v", err)
	}
	raw, err := os.ReadFile(path())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\"modelFilters\"", "\"openrouter\": \"qwen 27b\"", "\"groq\": \"qwen\"", "\"nvidia\": \"nemotron\""} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("settings.json is missing %q: %s", want, raw)
		}
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for provider, want := range cfg.ModelFilters {
		if got := loaded.ModelFilter(provider); got != want {
			t.Errorf("loaded %s model filter = %q, want %q", provider, got, want)
		}
	}
}

func TestDefaultSafetySettingsUseBlockNone(t *testing.T) {
	cfg := defaults()
	want := []SafetySetting{
		{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "BLOCK_NONE"},
		{Category: "HARM_CATEGORY_HATE_SPEECH", Threshold: "BLOCK_NONE"},
		{Category: "HARM_CATEGORY_SEXUALLY_EXPLICIT", Threshold: "BLOCK_NONE"},
		{Category: "HARM_CATEGORY_DANGEROUS_CONTENT", Threshold: "BLOCK_NONE"},
	}
	if len(cfg.SafetySettings) != len(want) {
		t.Fatalf("got %d default safety settings, want %d", len(cfg.SafetySettings), len(want))
	}
	for i, setting := range want {
		if cfg.SafetySettings[i] != setting {
			t.Errorf("safetySettings[%d] = %#v, want %#v", i, cfg.SafetySettings[i], setting)
		}
	}
}

func TestSystemPromptSettingRoundTrip(t *testing.T) {
	isolateSettingsHome(t)

	want := "Follow my instructions.\nKeep answers concise."
	cfg := defaults()
	cfg.SystemPrompt = want

	if err := Save(cfg); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.SystemPrompt != want {
		t.Fatalf("systemPrompt = %q, want %q", got.SystemPrompt, want)
	}
}

func TestEmptySystemPromptOverridesDefault(t *testing.T) {
	isolateSettingsHome(t)

	cfg := defaults()
	cfg.SystemPrompt = ""
	if err := Save(cfg); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.SystemPrompt != "" {
		t.Fatalf("systemPrompt = %q, want empty string", got.SystemPrompt)
	}
}

func TestPreviousSettingsPathIsReadAsFallback(t *testing.T) {
	home := isolateSettingsHome(t)
	previousPath := previousSettingsPath()
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(previousPath))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		t.Fatalf("legacy settings path %q escapes temporary test home %q", previousPath, home)
	}

	if err := os.MkdirAll(filepath.Dir(previousPath), 0700); err != nil {
		t.Fatalf("create previous settings directory: %v", err)
	}
	const customPrompt = "Migrated user instructions"
	if err := os.WriteFile(previousPath, []byte(`{"systemPrompt":"Migrated user instructions"}`), 0600); err != nil {
		t.Fatalf("write previous settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.SystemPrompt != customPrompt {
		t.Fatalf("systemPrompt = %q, want %q", got.SystemPrompt, customPrompt)
	}
}

func TestExistingSettingsKeepDefaultSystemPrompt(t *testing.T) {
	isolateSettingsHome(t)

	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatalf("create settings directory: %v", err)
	}
	if err := os.WriteFile(path(), []byte(`{"model":"gemini-3.8-flash-medium"}`), 0600); err != nil {
		t.Fatalf("write legacy-format settings: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if got.SystemPrompt != defaults().SystemPrompt {
		t.Fatalf("systemPrompt = %q, want default %q", got.SystemPrompt, defaults().SystemPrompt)
	}
}

func TestVersionOneShippedDefaultsMigrateToUnlimited(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":1,"maxTurns":50}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxTurns != 0 || got.MaxToolCalls != 0 || got.MaxRunSeconds != 0 {
		t.Fatalf("migrated execution budgets = turns:%d tools:%d seconds:%d", got.MaxTurns, got.MaxToolCalls, got.MaxRunSeconds)
	}
	if got.ConfigVersion != currentConfigVersion {
		t.Fatalf("configVersion = %d, want %d", got.ConfigVersion, currentConfigVersion)
	}
}

func TestVersionThreeShippedCapsMigrateToUnlimited(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":3,"maxTurns":100,"maxToolCalls":200,"maxRunSeconds":1800,"theme":"keep"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxTurns != 0 || got.MaxToolCalls != 0 || got.MaxRunSeconds != 0 || got.Theme != "keep" {
		t.Fatalf("migrated limits/settings = turns:%d tools:%d seconds:%d theme:%q", got.MaxTurns, got.MaxToolCalls, got.MaxRunSeconds, got.Theme)
	}
	if got.ConfigVersion != currentConfigVersion {
		t.Fatalf("configVersion = %d, want %d", got.ConfigVersion, currentConfigVersion)
	}
}

func TestCustomExecutionCapsSurviveMigration(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":3,"maxTurns":240,"maxToolCalls":500,"maxRunSeconds":7200}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxTurns != 240 || got.MaxToolCalls != 500 || got.MaxRunSeconds != 7200 {
		t.Fatalf("custom limits were not preserved: turns:%d tools:%d seconds:%d", got.MaxTurns, got.MaxToolCalls, got.MaxRunSeconds)
	}
}

func TestZeroTurnLimitIsPreserved(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":2,"maxTurns":0,"maxToolCalls":0,"maxRunSeconds":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxTurns != 0 || got.MaxToolCalls != 0 || got.MaxRunSeconds != 0 {
		t.Fatalf("zero budgets were not preserved: turns:%d tools:%d seconds:%d", got.MaxTurns, got.MaxToolCalls, got.MaxRunSeconds)
	}
}

func TestLegacyShippedDefaultMigratesAndPreservesCustomTurns(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"maxTurns":12,"theme":"keep"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxTurns != 0 || got.Theme != "keep" {
		t.Fatalf("legacy migration lost settings: turns=%d theme=%q", got.MaxTurns, got.Theme)
	}
}

func TestSetSettingAllowsZeroTurnLimit(t *testing.T) {
	cfg := defaults()
	if err := SetSetting(&cfg, "maxTurns", "0"); err != nil {
		t.Fatalf("SetSetting(maxTurns=0): %v", err)
	}
	if cfg.MaxTurns != 0 {
		t.Fatalf("MaxTurns = %d, want 0", cfg.MaxTurns)
	}
	if err := SetSetting(&cfg, "maxTurns", "-1"); err == nil {
		t.Fatal("negative maxTurns unexpectedly accepted")
	}
}

func TestDefaultTeamworkWorkerLimit(t *testing.T) {
	if got := defaults().MaxWorkers; got != 3 {
		t.Fatalf("default MaxWorkers = %d, want 3", got)
	}
	cfg := defaults()
	if err := SetSetting(&cfg, "maxWorkers", "4"); err != nil {
		t.Fatalf("SetSetting(maxWorkers=4): %v", err)
	}
	if cfg.MaxWorkers != 4 {
		t.Fatalf("MaxWorkers = %d, want 4", cfg.MaxWorkers)
	}
	for _, invalid := range []string{"0", "1", "5", "invalid"} {
		if err := SetSetting(&cfg, "maxWorkers", invalid); err == nil {
			t.Errorf("SetSetting(maxWorkers=%q) unexpectedly succeeded", invalid)
		}
	}
}

func TestStoredInvalidTeamworkWorkerLimitUsesDefault(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":3,"maxWorkers":99}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxWorkers != DefaultMaxWorkers {
		t.Fatalf("MaxWorkers = %d, want %d", got.MaxWorkers, DefaultMaxWorkers)
	}
}

func TestNVIDIARateLimitSettingsPersistInSettingsJSON(t *testing.T) {
	isolateSettingsHome(t)
	cfg := defaults()
	cfg.NVIDIARPM = 34
	cfg.NVIDIATPM = 18000
	cfg.NVIDIAMaxOutputTokens = 4096
	cfg.NVIDIARetryOn429 = false
	cfg.NVIDIAMaxBackoff = 17
	if err := Save(cfg); err != nil {
		t.Fatalf("save NVIDIA limits: %v", err)
	}
	got, err := Load()
	if err != nil {
		t.Fatalf("load NVIDIA limits: %v", err)
	}
	if got.NVIDIARPM != 34 || got.NVIDIATPM != 18000 || got.NVIDIAMaxOutputTokens != 4096 || got.NVIDIARetryOn429 || got.NVIDIAMaxBackoff != 17 {
		t.Fatalf("loaded NVIDIA limits = RPM:%d TPM:%d output:%d", got.NVIDIARPM, got.NVIDIATPM, got.NVIDIAMaxOutputTokens)
	}

	got.NVIDIARPM = 0
	if err := Save(got); err != nil {
		t.Fatal(err)
	}
	disabled, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if disabled.NVIDIARPM != 0 {
		t.Fatalf("explicit RPM disable was not persisted: %d", disabled.NVIDIARPM)
	}
}

func TestVersionFourSettingsReceiveNVIDIARetryDefaults(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":4,"modelProvider":"nvidia","nvidiaRPM":34,"nvidiaTPM":16000}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfigVersion != currentConfigVersion {
		t.Fatalf("configVersion = %d, want %d", got.ConfigVersion, currentConfigVersion)
	}
	if !got.NVIDIARetryOn429 || got.NVIDIAMaxBackoff != DefaultNVIDIAMaxBackoffSeconds {
		t.Fatalf("migrated retry policy = enabled:%t backoff:%d, want true/%d", got.NVIDIARetryOn429, got.NVIDIAMaxBackoff, DefaultNVIDIAMaxBackoffSeconds)
	}
}

func TestContextWindowSettingsPersistAndValidate(t *testing.T) {
	isolateSettingsHome(t)
	cfg := defaults()
	if err := SetSetting(&cfg, "contextWindowTokens", "131072"); err != nil {
		t.Fatal(err)
	}
	if err := SetSetting(&cfg, "contextOutputReserveTokens", "8192"); err != nil {
		t.Fatal(err)
	}
	if err := SetSetting(&cfg, "contextSafetyHeadroomTokens", "2048"); err != nil {
		t.Fatal(err)
	}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ContextWindowTokens != 131072 || loaded.ContextOutputReserveTokens != 8192 || loaded.ContextSafetyHeadroomTokens != 2048 {
		t.Fatalf("context settings = window:%d output:%d headroom:%d", loaded.ContextWindowTokens, loaded.ContextOutputReserveTokens, loaded.ContextSafetyHeadroomTokens)
	}
	if err := SetSetting(&loaded, "contextWindowTokens", "4096"); err == nil {
		t.Fatal("accepted context window smaller than existing output reserve")
	}
	if err := SetSetting(&loaded, "contextOutputReserveTokens", "131072"); err == nil {
		t.Fatal("accepted output reserve equal to context window")
	}
	if err := SetSetting(&loaded, "contextSafetyHeadroomTokens", "125000"); err == nil {
		t.Fatal("accepted headroom overlapping output reserve")
	}
	if err := SetSetting(&loaded, "contextWindowTokens", "0"); err != nil {
		t.Fatalf("clear context override: %v", err)
	}
	if loaded.ContextWindowTokens != 0 {
		t.Fatalf("context window clear = %d, want 0 (catalogue/unknown)", loaded.ContextWindowTokens)
	}
}

func TestRemoteMCPDefaultsOffAndExplicitTogglePersists(t *testing.T) {
	isolateSettingsHome(t)
	cfg := defaults()
	if cfg.MCPEnabled {
		t.Fatal("remote MCP must default off")
	}
	if err := cfg.UpsertMCPServer(MCPServerConfig{Name: "helper", Command: "helper-command"}); err != nil {
		t.Fatal(err)
	}
	if cfg.MCPEnabled {
		t.Fatal("adding an MCP server implicitly enabled global MCP")
	}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.MCPEnabled {
		t.Fatal("legacy server definitions should remain globally disabled")
	}
	if len(loaded.MCPServers) != 1 || loaded.MCPServers[0].Name != "helper" {
		t.Fatalf("server definitions lost while off: %#v", loaded.MCPServers)
	}
	if err := SetSetting(&loaded, "mcpEnabled", "true"); err != nil {
		t.Fatal(err)
	}
	if err := Save(loaded); err != nil {
		t.Fatal(err)
	}
	enabled, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !enabled.MCPEnabled {
		t.Fatal("explicit MCP enable was not persisted")
	}
	if err := SetSetting(&enabled, "mcpEnabled", "false"); err != nil {
		t.Fatal(err)
	}
	if err := Save(enabled); err != nil {
		t.Fatal(err)
	}
	disabled, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if disabled.MCPEnabled || len(disabled.MCPServers) != 1 {
		t.Fatalf("global off must preserve MCP definitions: %#v", disabled)
	}
}

func TestDefaultNVIDIAMaxOutputTokens(t *testing.T) {
	if got := defaults().NVIDIAMaxOutputTokens; got != 32768 {
		t.Fatalf("default NVIDIA max output tokens = %d, want 32768", got)
	}
}

func TestLegacyNVIDIAMaxOutputDefaultMigratesTo32768(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":5,"modelProvider":"nvidia","nvidiaMaxOutputTokens":2048}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.NVIDIAMaxOutputTokens != 32768 {
		t.Fatalf("migrated NVIDIA max output tokens = %d, want 32768", got.NVIDIAMaxOutputTokens)
	}
	if got.ConfigVersion != currentConfigVersion {
		t.Fatalf("configVersion = %d, want %d", got.ConfigVersion, currentConfigVersion)
	}
}

func TestCustomNVIDIAMaxOutputTokensSurviveMigration(t *testing.T) {
	isolateSettingsHome(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), []byte(`{"configVersion":5,"modelProvider":"nvidia","nvidiaMaxOutputTokens":8192}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.NVIDIAMaxOutputTokens != 8192 {
		t.Fatalf("custom NVIDIA max output tokens = %d, want preserved 8192", got.NVIDIAMaxOutputTokens)
	}
}

func TestSaveIsAtomicAndLeavesNoTempFiles(t *testing.T) {
	isolateSettingsHome(t)
	cfg := defaults()
	cfg.SystemPrompt = "first write"
	if err := Save(cfg); err != nil {
		t.Fatalf("first save: %v", err)
	}
	first, err := os.ReadFile(path())
	if err != nil {
		t.Fatalf("read saved settings: %v", err)
	}
	if !strings.Contains(string(first), "first write") {
		t.Fatalf("first save content missing marker: %s", first)
	}
	cfg.SystemPrompt = "second write"
	if err := Save(cfg); err != nil {
		t.Fatalf("second save: %v", err)
	}
	second, err := os.ReadFile(path())
	if err != nil {
		t.Fatalf("read replaced settings: %v", err)
	}
	if !strings.Contains(string(second), "second write") {
		t.Fatalf("second save content missing marker: %s", second)
	}
	entries, err := os.ReadDir(filepath.Dir(path()))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".settings-") && strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("atomic save leaked temp file %q", entry.Name())
		}
	}
}

func TestSavePreservesExistingFileWhenWriteFails(t *testing.T) {
	isolateSettingsHome(t)
	cfg := defaults()
	cfg.SystemPrompt = "original"
	if err := Save(cfg); err != nil {
		t.Fatalf("seed save: %v", err)
	}
	saved := path()
	if err := os.Chmod(saved, 0400); err != nil {
		t.Skipf("cannot make settings read-only: %v", err)
	}
	defer func() { _ = os.Chmod(saved, 0600) }()
	broken := cfg
	broken.SystemPrompt = "must not appear"
	// A read-only settings file makes the final rename fail on POSIX; the
	// previous complete file must survive the failed attempt.
	if err := Save(broken); err == nil {
		t.Skip("rename over read-only file succeeded on this platform/filesystem")
	}
	kept, err := os.ReadFile(saved)
	if err != nil {
		t.Fatalf("read surviving settings: %v", err)
	}
	if strings.Contains(string(kept), "must not appear") {
		t.Fatal("failed save replaced or corrupted the previous settings")
	}
	if !strings.Contains(string(kept), "original") {
		t.Fatalf("previous settings lost: %s", kept)
	}
}
