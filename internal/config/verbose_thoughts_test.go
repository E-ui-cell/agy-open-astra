package config

import "testing"

func TestVerboseThoughtsSettingRoundTrip(t *testing.T) {
	cfg := defaults()
	if cfg.VerboseThoughts {
		t.Fatal("verboseThoughts must default to off")
	}
	if err := SetSetting(&cfg, "verboseThoughts", "true"); err != nil {
		t.Fatalf("enable verboseThoughts: %v", err)
	}
	if !cfg.VerboseThoughts {
		t.Fatal("verboseThoughts did not enable")
	}
	value, err := SettingValue(cfg, "verboseThoughts")
	if err != nil {
		t.Fatal(err)
	}
	if value != "true" {
		t.Fatalf("SettingValue(verboseThoughts) = %q, want true", value)
	}
	if err := SetSetting(&cfg, "verboseThoughts", "false"); err != nil {
		t.Fatalf("disable verboseThoughts: %v", err)
	}
	if cfg.VerboseThoughts {
		t.Fatal("verboseThoughts did not disable")
	}
	if err := SetSetting(&cfg, "verboseThoughts", "maybe"); err == nil {
		t.Fatal("verboseThoughts accepted a non-boolean value")
	}
}

func TestCatalogExposesVerboseThoughts(t *testing.T) {
	for _, setting := range Settings() {
		if setting.Key == "verboseThoughts" {
			if setting.Category != "verbose" || setting.Kind != "bool" {
				t.Fatalf("verboseThoughts catalog entry = %#v, want verbose/bool", setting)
			}
			return
		}
	}
	t.Fatal("settings catalog does not expose verboseThoughts")
}
