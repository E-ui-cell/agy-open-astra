package config

import "testing"

func TestConfigCloneDoesNotShareBackingStorage(t *testing.T) {
	temperature := 0.7
	cfg := Config{
		ModelFilters:    map[string]string{"gemini": "flash"},
		Hotkeys:         map[string]string{"openShell": "ALT-S"},
		ApprovalRules:   []ApprovalRule{{Tool: "shell", CommandPrefix: "git"}},
		DisabledTools:   []string{"shell"},
		MCPServers:      []MCPServerConfig{{Name: "docs", Args: []string{"run"}, Env: map[string]string{"TOKEN": "x"}}},
		SafetySettings:  []SafetySetting{{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "BLOCK_NONE"}},
		Temperature:     &temperature,
		VerboseThoughts: true,
	}
	clone := cfg.Clone()
	clone.ModelFilters["gemini"] = "pro"
	clone.Hotkeys["openShell"] = "CTRL-O"
	clone.ApprovalRules[0].Tool = "write_file"
	clone.DisabledTools[0] = "read_file"
	clone.MCPServers[0].Args[0] = "changed"
	clone.MCPServers[0].Env["TOKEN"] = "leaked"
	clone.SafetySettings[0].Threshold = "BLOCK_ALL"
	*clone.Temperature = 0.1
	clone.VerboseThoughts = false

	if cfg.ModelFilters["gemini"] != "flash" || cfg.Hotkeys["openShell"] != "ALT-S" {
		t.Fatal("clone shares map storage with the original")
	}
	if cfg.ApprovalRules[0].Tool != "shell" || cfg.DisabledTools[0] != "shell" {
		t.Fatal("clone shares slice storage with the original")
	}
	if cfg.MCPServers[0].Args[0] != "run" || cfg.MCPServers[0].Env["TOKEN"] != "x" {
		t.Fatal("clone shares MCP server argument or environment storage")
	}
	if cfg.SafetySettings[0].Threshold != "BLOCK_NONE" {
		t.Fatal("clone shares safety setting storage")
	}
	if *cfg.Temperature != 0.7 || !cfg.VerboseThoughts {
		t.Fatal("clone shares temperature pointer or scalar state")
	}
}
