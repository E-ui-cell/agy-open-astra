package config

import (
	"encoding/json"
	"testing"
)

func TestHotkeyDefaultsAndCtrlMAlias(t *testing.T) {
	cfg := defaults()
	if got := DefaultHotkeys()["toggleDetails"]; got != "CTRL-O" {
		t.Fatalf("toggleDetails default = %q, want CTRL-O", got)
	}
	if got := DefaultHotkeys()["openShell"]; got != "ALT-S" {
		t.Fatalf("openShell default = %q, want ALT-S", got)
	}
	if got := DefaultHotkeys()["toggleTrajectory"]; got != "ALT-O" {
		t.Fatalf("trajectory default = %q", got)
	}
	normalized, err := NormalizeHotkeys(map[string]string{"submit": "CTRL-M"})
	if err != nil {
		t.Fatal(err)
	}
	if normalized["submit"] != "ENTER" {
		t.Fatalf("Ctrl+M normalized to %q, want ENTER", normalized["submit"])
	}
	cfg.Hotkeys = normalized
	if got := ResolveHotkey(cfg, "ENTER"); got != "ENTER" {
		t.Fatalf("submit binding resolves to %q, want ENTER", got)
	}
}

func TestNormalizeHotkeysRejectsUnknownActionsAndCollisions(t *testing.T) {
	tests := []map[string]string{
		{"mystery": "CTRL-Q"},
		{"openShell": "CTRL-G"},
		{"openShell": "ALT-O"},
		{"openShell": "not-a-key"},
	}
	for _, bindings := range tests {
		if _, err := NormalizeHotkeys(bindings); err == nil {
			t.Errorf("NormalizeHotkeys(%v) should reject the mapping", bindings)
		}
	}
}

func TestHotkeysSettingRoundTripsRemapsAndUnbinds(t *testing.T) {
	cfg := defaults()
	value, err := SettingValue(cfg, "hotkeys")
	if err != nil {
		t.Fatal(err)
	}
	var bindings map[string]string
	if err := json.Unmarshal([]byte(value), &bindings); err != nil {
		t.Fatal(err)
	}
	bindings["openShell"] = "ALT-S"
	bindings["toggleTrajectory"] = ""
	data, err := json.Marshal(bindings)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetSetting(&cfg, "hotkeys", string(data)); err != nil {
		t.Fatal(err)
	}
	if got := ResolveHotkey(cfg, "ALT-S"); got != "CTRL-O" {
		t.Fatalf("remapped shell binding resolves to %q, want shell action", got)
	}
	if got := ResolveHotkey(cfg, "CTRL-O"); got != "TOGGLE-DETAILS" {
		t.Fatalf("Ctrl+O resolves to %q, want fold/unfold action", got)
	}
	if got := ResolveHotkey(cfg, "ALT-O"); got != "HOTKEY-UNBOUND" {
		t.Fatalf("cleared trajectory shortcut resolves to %q, want unbound", got)
	}
}

func TestLegacyCtrlOOpenShellBindingMovesToAltS(t *testing.T) {
	cfg := defaults()
	cfg.Hotkeys = map[string]string{"openShell": "CTRL-O"}
	bindings := EffectiveHotkeys(cfg)
	if bindings["toggleDetails"] != "CTRL-O" || bindings["openShell"] != "ALT-S" {
		t.Fatalf("legacy bindings = %#v, want fold=CTRL-O and shell=ALT-S", bindings)
	}
	if got := ResolveHotkey(cfg, "CTRL-O"); got != "TOGGLE-DETAILS" {
		t.Fatalf("legacy Ctrl+O resolves to %q, want fold/unfold", got)
	}
	if got := ResolveHotkey(cfg, "ALT-S"); got != "CTRL-O" {
		t.Fatalf("migrated shell binding resolves to %q, want shell action", got)
	}
}
