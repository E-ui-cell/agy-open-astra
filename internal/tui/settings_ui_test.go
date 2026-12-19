package tui

import (
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/config"
)

func TestSettingsOverlayIncludesAllSettingsAndTools(t *testing.T) {
	u := &UI{cfg: config.Config{}}
	o := u.buildSettingsOverlay()
	found := map[string]bool{}
	for _, value := range o.values {
		found[value] = true
	}
	if len(o.searchTerms) != len(o.items) {
		t.Fatalf("settings search terms = %d, items = %d", len(o.searchTerms), len(o.items))
	}
	if !found["all"] || !found["tools"] {
		t.Fatalf("configuration menu values = %#v; want all and tools entries", o.values)
	}
}

func TestAllSettingsSearchIndexesKeyAndDescription(t *testing.T) {
	u := &UI{cfg: config.Config{}}
	u.overlay = u.buildAllSettingsOverlay()
	before := len(u.overlay.items)
	if before == 0 || len(u.overlay.searchTerms) != before {
		t.Fatalf("all-settings overlay has invalid search index: %#v", u.overlay)
	}
	u.handleOverlaySearchKey("RUNE:/")
	for _, r := range "bubblewrap" {
		u.handleOverlaySearchKey("RUNE:" + string(r))
	}
	found := false
	for _, key := range u.overlay.keys {
		if key == "enableTerminalSandbox" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("description search did not find Terminal sandbox: %#v keys=%#v", u.overlay.items, u.overlay.keys)
	}
	u.handleOverlaySearchKey("ESC")
	if len(u.overlay.items) != before {
		t.Fatalf("clearing all-settings search restored %d entries, want %d", len(u.overlay.items), before)
	}
	if !strings.Contains(u.overlay.searchTerms[0], "nvidiaRPM") {
		t.Fatal("all-settings overlay did not index the setting key")
	}
}

func TestSettingValueLabelShowsDefaultUnsetAndRestartMarkers(t *testing.T) {
	if got := settingValueLabel(config.Setting{Kind: "text", Default: "auto"}, "auto"); !strings.Contains(got, "default") {
		t.Fatalf("default marker missing: %q", got)
	}
	if got := settingValueLabel(config.Setting{Kind: "text"}, ""); !strings.Contains(got, "unset") {
		t.Fatalf("unset marker missing: %q", got)
	}
	if got := settingValueLabel(config.Setting{Kind: "text", RequiresRestart: true}, "value"); !strings.Contains(got, "restart") {
		t.Fatalf("restart marker missing: %q", got)
	}
}
