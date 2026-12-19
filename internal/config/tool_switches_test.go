package config

import "testing"

func TestToolSwitchesAreIndependentFromApprovalMode(t *testing.T) {
	cfg := Config{ApprovalMode: "ask"}
	if cfg.ToolDisabled("shell") {
		t.Fatal("shell should be enabled by default")
	}
	if err := cfg.SetToolEnabled("shell", false); err != nil {
		t.Fatal(err)
	}
	if !cfg.ToolDisabled("shell") {
		t.Fatal("individual shell switch did not disable the tool")
	}
	if cfg.ApprovalMode != "ask" {
		t.Fatalf("tool switch changed approval mode to %q", cfg.ApprovalMode)
	}
	if err := cfg.SetToolEnabled("shell", true); err != nil {
		t.Fatal(err)
	}
	if cfg.ToolDisabled("shell") {
		t.Fatal("individual shell switch did not re-enable the tool")
	}
}

func TestToolGroupSwitchOverridesIndividualToolSwitch(t *testing.T) {
	cfg := Config{}
	if err := cfg.SetToolEnabled("find_files", false); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetToolGroupEnabled("files", false); err != nil {
		t.Fatal(err)
	}
	if !cfg.ToolDisabled("list_files") || !cfg.ToolDisabled("find_files") {
		t.Fatal("file group switch did not disable all file tools")
	}
	if err := cfg.SetToolGroupEnabled("files", true); err != nil {
		t.Fatal(err)
	}
	if cfg.ToolDisabled("list_files") {
		t.Fatal("enabling file group did not restore tools without individual disable")
	}
	if !cfg.ToolDisabled("find_files") {
		t.Fatal("enabling group should not erase individual disabled state")
	}
}

func TestToolSwitchesRejectUnknownNamesAndGroups(t *testing.T) {
	cfg := Config{}
	if err := cfg.SetToolEnabled("not-a-tool", false); err == nil {
		t.Fatal("unknown tool should be rejected")
	}
	if err := cfg.SetToolGroupEnabled("not-a-group", false); err == nil {
		t.Fatal("unknown tool group should be rejected")
	}
}

func TestShellBackendSettingValidation(t *testing.T) {
	cfg := Config{}
	for _, backend := range []string{"auto", "cmd", "powershell", "pwsh", "bash", "sh"} {
		if err := cfg.SetShellBackend(backend); err != nil {
			t.Errorf("SetShellBackend(%q): %v", backend, err)
		}
	}
	if err := cfg.SetShellBackend("zsh"); err == nil {
		t.Fatal("unsupported shell backend should be rejected")
	}
}
