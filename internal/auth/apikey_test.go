package auth

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAPIKeyStoreSeparatesProvidersAndProtectsFiles(t *testing.T) {
	for _, provider := range []string{"gemini-api", "openai-api"} {
		for _, name := range APIKeyEnvironmentNames(provider) {
			t.Setenv(name, "")
		}
	}
	root := t.TempDir()
	store := &APIKeyStore{Path: filepath.Join(root, "config", "agy-open", "api-keys.json")}
	if err := store.Set("gemini-api", "gemini-secret-value"); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("openai-api", "openai-secret-value"); err != nil {
		t.Fatal(err)
	}
	for provider, want := range map[string]string{
		"gemini-api": "gemini-secret-value",
		"openai-api": "openai-secret-value",
	} {
		got, err := store.Get(provider)
		if err != nil || got != want {
			t.Fatalf("%s key = %q, err=%v", provider, got, err)
		}
		status, err := store.Status(provider)
		if err != nil {
			t.Fatal(err)
		}
		if status.Source != "saved" || strings.Contains(status.Source, want) || strings.Contains(status.Environment, want) {
			t.Fatalf("credential status leaked or misreported key: %#v", status)
		}
	}
	info, err := os.Stat(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if got := info.Mode().Perm(); got != 0600 {
			t.Fatalf("API-key file mode = %04o, want 0600", got)
		}
	}
	dirInfo, err := os.Stat(filepath.Dir(store.Path))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if got := dirInfo.Mode().Perm(); got != 0700 {
			t.Fatalf("API-key directory mode = %04o, want 0700", got)
		}
	}
	if err := store.Remove("gemini-api"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get("openai-api"); err != nil || got != "openai-secret-value" {
		t.Fatalf("removing Gemini key affected OpenAI key: %q, %v", got, err)
	}
	if got, err := store.Get("gemini-api"); err != nil || got != "" {
		t.Fatalf("removed Gemini key = %q, %v", got, err)
	}
}

func TestResolveAPIKeyUsesOnlySelectedProviderEnvironment(t *testing.T) {
	t.Setenv("AGY_GEMINI_API_KEY", "gemini-env-key")
	t.Setenv("AGY_AI_STUDIO_API_KEY", "ai-studio-env-key")
	t.Setenv("AGY_GEMINI_LIVE_API_KEY", "gemini-live-env-key")
	t.Setenv("GEMINI_LIVE_API_KEY", "shared-live-key")
	t.Setenv("GEMINI_API_KEY", "shared-google-key")
	t.Setenv("GOOGLE_API_KEY", "shared-fallback-key")
	t.Setenv("AGY_OPENAI_API_KEY", "openai-env-key")
	t.Setenv("OPENAI_API_KEY", "shared-openai-key")
	t.Setenv("AGY_LOCAL_API_KEY", "local-env-key")
	t.Setenv("OPENROUTER_API_KEY", "openrouter-env-key")
	t.Setenv("AGY_OPENROUTER_API_KEY", "openrouter-prefixed-key")
	t.Setenv("AGY_GROQ_API_KEY", "groq-prefixed-key")

	t.Setenv("AGY_GOOGLE_API_KEY", "google-shared-env-key")
	t.Setenv("GROQ_API_KEY", "groq-shared-key")
	t.Setenv("AGY_NVIDIA_API_KEY", "nvidia-prefixed-key")
	t.Setenv("NVIDIA_API_KEY", "nvidia-shared-key")
	t.Setenv("AGY_GOOGLE_API_KEY", "google-shared-env-key")
	store := &APIKeyStore{Path: filepath.Join(t.TempDir(), "missing.json")}

	cases := map[string]string{
		"gemini-api":        "gemini-env-key",
		"ai-studio":         "ai-studio-env-key",
		"gemini-live":       "gemini-live-env-key",
		"openai-api":        "openai-env-key",
		"openai-compatible": "local-env-key",
		"openrouter":        "openrouter-prefixed-key",
		"groq":              "groq-prefixed-key",
		"nvidia":            "nvidia-prefixed-key",
		"gemini":            "",
		"openai":            "",
	}
	for provider, want := range cases {
		got, err := ResolveAPIKey(provider, store)
		if err != nil {
			t.Fatalf("ResolveAPIKey(%s): %v", provider, err)
		}
		if got != want {
			t.Errorf("ResolveAPIKey(%s) = %q, want %q", provider, got, want)
		}
	}
}

func TestGoogleAPIProvidersShareOneSavedKey(t *testing.T) {
	for _, name := range []string{"AGY_GEMINI_API_KEY", "AGY_AI_STUDIO_API_KEY", "AGY_GEMINI_LIVE_API_KEY", "GEMINI_LIVE_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "AGY_GOOGLE_API_KEY"} {
		t.Setenv(name, "")
	}
	store := &APIKeyStore{Path: filepath.Join(t.TempDir(), "keys.json")}
	if err := store.Set("gemini-api", "one-google-key"); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"gemini-api", "ai-studio", "gemini-live"} {
		got, err := store.Get(provider)
		if err != nil || got != "one-google-key" {
			t.Errorf("%s shared key = %q, %v", provider, got, err)
		}
	}
	if err := store.Set("google-api", "updated-google-key"); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"gemini-api", "ai-studio", "gemini-live", "google-api"} {
		got, err := store.Get(provider)
		if err != nil || got != "updated-google-key" {
			t.Errorf("%s updated shared key = %q, %v", provider, got, err)
		}
	}
	raw, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []string{"gemini-api", "ai-studio", "gemini-live"} {
		if strings.Contains(string(raw), "\""+legacy+"\"") {
			t.Errorf("shared store retained duplicate per-provider entry %q: %s", legacy, raw)
		}
	}
	if err := store.Remove("gemini-live"); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"gemini-api", "ai-studio", "gemini-live"} {
		got, err := store.Get(provider)
		if err != nil || got != "" {
			t.Errorf("%s key after shared removal = %q, %v", provider, got, err)
		}
	}
}

func TestGoogleLegacyProviderKeysMigrateWhenTheyMatch(t *testing.T) {
	for _, name := range []string{"AGY_GEMINI_API_KEY", "AGY_AI_STUDIO_API_KEY", "AGY_GEMINI_LIVE_API_KEY", "GEMINI_LIVE_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "AGY_GOOGLE_API_KEY"} {
		t.Setenv(name, "")
	}
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(path, []byte("{\"gemini-api\":\"same-key\",\"ai-studio\":\"same-key\",\"gemini-live\":\"same-key\"}"), 0600); err != nil {
		t.Fatal(err)
	}
	store := &APIKeyStore{Path: path}
	got, err := store.Get("ai-studio")
	if err != nil || got != "same-key" {
		t.Fatalf("legacy Google key = %q, %v", got, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), "same-key") != 1 || !strings.Contains(string(raw), "\"google-api\"") {
		t.Fatalf("legacy credentials were not consolidated: %s", raw)
	}
}

func TestGoogleLegacyDifferentKeysAreNotSilentlyMerged(t *testing.T) {
	for _, name := range []string{"AGY_GEMINI_API_KEY", "AGY_AI_STUDIO_API_KEY", "AGY_GEMINI_LIVE_API_KEY", "GEMINI_LIVE_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "AGY_GOOGLE_API_KEY"} {
		t.Setenv(name, "")
	}
	path := filepath.Join(t.TempDir(), "keys.json")
	original := "{\"gemini-api\":\"first-key\",\"ai-studio\":\"different-key\"}"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	store := &APIKeyStore{Path: path}
	if _, err := store.Get("gemini-api"); err == nil {
		t.Fatal("different legacy Google API keys should require explicit reconciliation")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != original {
		t.Fatalf("conflicting legacy keys were modified: %s", raw)
	}
}

func TestGoogleSharedCredentialStatusAndStoreAlias(t *testing.T) {
	for _, name := range []string{"AGY_GEMINI_API_KEY", "AGY_AI_STUDIO_API_KEY", "AGY_GEMINI_LIVE_API_KEY", "GEMINI_LIVE_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "AGY_GOOGLE_API_KEY"} {
		t.Setenv(name, "")
	}
	store := &APIKeyStore{Path: filepath.Join(t.TempDir(), "keys.json")}
	if err := store.Set("google-api", "one-shared-key"); err != nil {
		t.Fatal(err)
	}
	status, err := store.Status("google-api")
	if err != nil || status.Source != "saved" {
		t.Fatalf("Google shared credential status = %#v, %v", status, err)
	}
	for _, provider := range []string{"gemini-api", "ai-studio", "gemini-live"} {
		got, err := ResolveAPIKey(provider, store)
		if err != nil || got != "one-shared-key" {
			t.Errorf("%s did not use the shared stored key: %q, %v", provider, got, err)
		}
	}
	if err := store.Remove("google-api"); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"gemini-api", "ai-studio", "gemini-live"} {
		got, err := ResolveAPIKey(provider, store)
		if err != nil || got != "" {
			t.Errorf("%s still has the removed shared key: %q, %v", provider, got, err)
		}
	}
}

func TestAPIKeyStoreStatusIdentifiesEnvironmentWithoutReturningValue(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "router-secret-value")
	store := &APIKeyStore{Path: filepath.Join(t.TempDir(), "missing.json")}
	status, err := store.Status("openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if status.Source != "environment" || status.Environment != "OPENROUTER_API_KEY" {
		t.Fatalf("OpenRouter status = %#v", status)
	}
	if strings.Contains(status.Environment, "secret-value") || strings.Contains(status.Source, "router-secret-value") {
		t.Fatalf("credential value leaked in status: %#v", status)
	}
}

func TestGoogleProviderEnvironmentKeysAreSharedWithProviderSpecificPriority(t *testing.T) {
	allNames := []string{
		"AGY_GOOGLE_API_KEY", "AGY_GEMINI_API_KEY", "AGY_AI_STUDIO_API_KEY",
		"AGY_GEMINI_LIVE_API_KEY", "GEMINI_LIVE_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
	}
	for _, name := range allNames {
		t.Setenv(name, "")
	}
	store := &APIKeyStore{Path: filepath.Join(t.TempDir(), "missing.json")}

	// Any AGY-specific Google key is a fallback for the other Google providers.
	for _, source := range allNames[:4] {
		for _, name := range allNames {
			t.Setenv(name, "")
		}
		t.Setenv(source, "shared-"+source)
		for _, provider := range []string{"gemini-api", "ai-studio", "gemini-live"} {
			got, err := ResolveAPIKey(provider, store)
			if err != nil || got != "shared-"+source {
				t.Errorf("%s resolving %s = %q, %v; want shared key", provider, source, got, err)
			}
		}
	}

	// A selected provider's own environment variable remains highest priority.
	for _, name := range allNames {
		t.Setenv(name, "")
	}
	t.Setenv("AGY_GOOGLE_API_KEY", "shared-google-key")
	t.Setenv("AGY_AI_STUDIO_API_KEY", "provider-specific-ai-studio-key")
	got, err := ResolveAPIKey("ai-studio", store)
	if err != nil || got != "provider-specific-ai-studio-key" {
		t.Fatalf("AI Studio credential priority = %q, %v", got, err)
	}
}
