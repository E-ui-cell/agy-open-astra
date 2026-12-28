package tui

import "testing"

func TestOverlaySearchFiltersAndPreservesSelectionValues(t *testing.T) {
	u := &UI{overlay: &overlay{
		title:      "Providers",
		kind:       "agents",
		items:      []string{"Google AI Studio", "Groq API", "NVIDIA API Catalog"},
		values:     []string{"ai-studio", "groq", "nvidia"},
		settingKey: "modelProvider",
	}}
	if !u.handleOverlaySearchKey("RUNE:/") {
		t.Fatal("slash did not activate menu search")
	}
	for _, key := range []string{"RUNE:n", "RUNE:v", "RUNE:d"} {
		if !u.handleOverlaySearchKey(key) {
			t.Fatalf("%s was not consumed while search was active", key)
		}
	}
	if got := u.overlay.items; len(got) != 1 || got[0] != "NVIDIA API Catalog" {
		t.Fatalf("filtered items = %#v", got)
	}
	if got := u.overlay.values; len(got) != 1 || got[0] != "nvidia" {
		t.Fatalf("filtered values = %#v", got)
	}
	if !u.handleOverlaySearchKey("ENTER") || u.overlay.searchActive {
		t.Fatal("Enter did not finish search mode")
	}
	if u.overlay.values[0] != "nvidia" {
		t.Fatal("finishing search changed the selected value")
	}
	if !u.handleOverlaySearchKey("ESC") {
		t.Fatal("Escape did not clear an inactive filtered search")
	}
	if len(u.overlay.items) != 3 || u.overlay.values[1] != "groq" {
		t.Fatalf("clearing search did not restore the original menu: %#v", u.overlay)
	}
}

func TestOverlaySearchNoMatchesCannotSelectPlaceholder(t *testing.T) {
	u := &UI{overlay: &overlay{
		title:  "Roles",
		kind:   "agents",
		items:  []string{"coder", "researcher"},
		values: []string{"coder", "researcher"},
	}}
	u.handleOverlaySearchKey("RUNE:/")
	for _, key := range []string{"RUNE:z", "RUNE:z", "RUNE:z"} {
		u.handleOverlaySearchKey(key)
	}
	if !u.overlay.searchEmpty || len(u.overlay.items) != 1 {
		t.Fatalf("empty result state = %#v", u.overlay)
	}
	if u.overlay.items[0] != "(no matches)" {
		t.Fatalf("empty result placeholder = %q", u.overlay.items[0])
	}
	if !u.handleOverlaySearchKey("ENTER") {
		t.Fatal("Enter should finish search even with no matches")
	}
	if !u.overlay.searchEmpty {
		t.Fatal("finishing search should preserve the empty result until cleared")
	}
	if !u.handleOverlaySearchKey("ESC") || len(u.overlay.items) != 2 {
		t.Fatal("Escape should restore entries when clearing the search")
	}
}

func TestOverlaySearchCanBeRefinedAndCancelled(t *testing.T) {
	u := &UI{overlay: &overlay{
		title: "Tools",
		items: []string{"read_file", "write_file", "search", "shell"},
	}}
	u.handleOverlaySearchKey("RUNE:/")
	u.handleOverlaySearchKey("RUNE:s")
	u.handleOverlaySearchKey("RUNE:h")
	if !u.overlay.searchActive || len(u.overlay.items) == 0 {
		t.Fatal("search mode did not produce candidates")
	}
	if !u.handleOverlaySearchKey("ESC") || u.overlay.searchActive {
		t.Fatal("Escape should leave search mode")
	}
	if len(u.overlay.items) != 4 {
		t.Fatalf("cancelled search left %d items, want 4", len(u.overlay.items))
	}
}

func TestConfigurationMenusDoNotCaptureSlashOrViKeys(t *testing.T) {
	for _, kind := range []string{
		"config-choice",
		"credential-providers",
		"credential-actions",
	} {
		u := &UI{overlay: &overlay{
			kind:  kind,
			items: []string{"first", "second"},
		}}
		if u.handleOverlaySearchKey("RUNE:/") {
			t.Errorf("%s: slash unexpectedly entered search mode", kind)
		}
		if u.overlay.searchActive || u.overlay.searchItems != nil || u.overlay.searchQuery != "" {
			t.Errorf("%s: slash changed search state: %#v", kind, u.overlay)
		}
		for _, key := range []string{"RUNE:j", "RUNE:k"} {
			if u.handleOverlaySearchKey(key) {
				t.Errorf("%s: %s was captured instead of reaching menu navigation", kind, key)
			}
		}
	}
}

// Settings browser overlays support the / filter (issue #1: searchable
// settings). Vi movement keys must stay free until search is active.
func TestSettingsMenusSupportSlashSearch(t *testing.T) {
	for _, kind := range []string{"settings", "settings-category"} {
		u := &UI{overlay: &overlay{
			kind:  kind,
			items: []string{"alpha", "beta"},
		}}
		for _, key := range []string{"RUNE:j", "RUNE:k"} {
			if u.handleOverlaySearchKey(key) {
				t.Errorf("%s: %s was captured before search started", kind, key)
			}
		}
		if !u.handleOverlaySearchKey("RUNE:/") {
			t.Fatalf("%s: slash should start search mode", kind)
		}
		if !u.overlay.searchActive {
			t.Fatalf("%s: search mode inactive", kind)
		}
		u.handleOverlaySearchKey("RUNE:b")
		u.handleOverlaySearchKey("RUNE:e")
		if len(u.overlay.items) != 1 || u.overlay.items[0] != "beta" {
			t.Errorf("%s: filtered items = %#v, want [beta]", kind, u.overlay.items)
		}
		if !u.handleOverlaySearchKey("ESC") || u.overlay.searchActive {
			t.Errorf("%s: Escape should leave search mode", kind)
		}
		if len(u.overlay.items) != 2 {
			t.Errorf("%s: cancelled search left %d items, want 2", kind, len(u.overlay.items))
		}
	}
}
