package roles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLoadSeedsDefaultRoles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)

	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"default", "coder", "reviewer", "researcher", "planner", "implementer", "tester", "documentation", "no-tools"} {
		if _, ok := Find(got, name); !ok {
			t.Fatalf("missing seeded role %q", name)
		}
	}
	info, err := os.Stat(filepath.Join(root, "agy-open", "roles"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("role directory permissions = %o, want private permissions", info.Mode().Perm())
	}
}

func TestReadOnlyRolesCanReadSessionOutputArtifacts(t *testing.T) {
	for _, name := range []string{"coder", "reviewer", "researcher", "planner", "implementer", "tester", "documentation"} {
		role, ok := Find(Defaults(), name)
		if !ok {
			t.Fatalf("missing role %q", name)
		}
		if !role.AllowsTool("read_tool_output") || !role.AllowsTool("search_tool_output") {
			t.Errorf("role %q cannot inspect session output artifacts: %#v", name, role.AllowedTools)
		}
	}
	noTools, _ := Find(Defaults(), "no-tools")
	if noTools.AllowsTool("read_tool_output") || noTools.AllowsTool("search_tool_output") {
		t.Fatal("no-tools role unexpectedly gained artifact access")
	}
}

func TestLoadPreservesCustomizedRole(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(root, "agy-open", "roles", "coder.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	custom := string(data)
	custom = replaceOnce(custom, "Software development, repository changes, and targeted tests.", "My customized coder role.")
	if err := os.WriteFile(path, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}

	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	role, ok := Find(got, "coder")
	if !ok || role.Description != "My customized coder role." {
		t.Fatalf("custom role was not preserved: %#v", role)
	}
}

func replaceOnce(value, old, next string) string {
	for i := 0; i+len(old) <= len(value); i++ {
		if value[i:i+len(old)] == old {
			return value[:i] + next + value[i+len(old):]
		}
	}
	return value
}

func TestLoadRestoresBuiltinAllowlistWhenLegacyRoleOmitsField(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	dir := filepath.Join(root, "agy-open", "roles")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"name":"default","description":"legacy default","instructions":"legacy role without an allowlist"}`)
	path := filepath.Join(dir, "default.json")
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}

	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	role, ok := Find(got, "default")
	if !ok || !role.AllowsTool("list_files") || !role.AllowsTool("write_file") || !role.AllowsTool("shell") {
		t.Fatalf("legacy default role did not receive its built-in allowlist: %#v", role.AllowedTools)
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(legacy) {
		t.Fatal("loading a legacy role unexpectedly rewrote the user's role file")
	}
}

func TestLoadPreservesExplicitEmptyBuiltinAllowlist(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	dir := filepath.Join(root, "agy-open", "roles")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "default.json")
	if err := os.WriteFile(path, []byte(`{"name":"default","allowedTools":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	role, ok := Find(got, "default")
	if !ok || role.AllowsTool("list_files") || len(role.AllowedTools) != 0 {
		t.Fatalf("explicit empty allowlist was not preserved: %#v", role.AllowedTools)
	}
}

func TestReadOnlyRoleCannotAllowWriteTools(t *testing.T) {
	role := Definition{
		Name:           "unsafe-reviewer",
		AllowedTools:   []string{"read_file", "write_file"},
		PermissionMode: PermissionReadOnly,
	}
	if err := validate(role); err == nil {
		t.Fatal("expected read-only role with write tool to be rejected")
	}
}

func TestRoleExecutionOverridesAndWorkspaceScopeValidate(t *testing.T) {
	role := Definition{
		Name: "scoped", Description: "Scoped worker", Instructions: "Inspect only assigned files.",
		AllowedTools:   []string{"list_files", "read_file", "search", "write_file", "edit_file"},
		PermissionMode: PermissionInherit, Model: "local-coder", Effort: "high",
		WorkspaceSubdir: "internal/agent", MaxConcurrent: 1, MaxTurns: 40,
		MaxToolCalls: 80, MaxRunSeconds: 600, MaxOutputBytes: 8192,
	}
	if err := validate(role); err != nil {
		t.Fatalf("valid role overrides rejected: %v", err)
	}
	role.PermissionMode = PermissionAsk
	if err := validate(role); err != nil {
		t.Fatalf("ask-mode role rejected: %v", err)
	}

	tests := []struct {
		name string
		edit func(*Definition)
	}{
		{"absolute workspace", func(r *Definition) { r.WorkspaceSubdir = os.TempDir() }},
		{"parent traversal", func(r *Definition) { r.WorkspaceSubdir = "../outside" }},
		{"invalid effort", func(r *Definition) { r.Effort = "turbo" }},
		{"too many concurrent workers", func(r *Definition) { r.MaxConcurrent = 5 }},
		{"negative turns", func(r *Definition) { r.MaxTurns = -1 }},
		{"excessive tool budget", func(r *Definition) { r.MaxToolCalls = 2001 }},
		{"excessive runtime", func(r *Definition) { r.MaxRunSeconds = 86401 }},
		{"excessive output", func(r *Definition) { r.MaxOutputBytes = 65537 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate := role
			test.edit(&candidate)
			if err := validate(candidate); err == nil {
				t.Fatal("invalid role override was accepted")
			}
		})
	}
}

func TestLoadPreservesRoleExecutionOverrides(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	dir := filepath.Join(root, "agy-open", "roles")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	want := Definition{
		Name: "scoped", Description: "Scoped worker", Instructions: "Stay in the assigned directory.",
		AllowedTools: []string{"list_files", "read_file"}, PermissionMode: PermissionReadOnly,
		Model: "local-coder", Effort: "high", WorkspaceSubdir: "internal/agent",
		MaxConcurrent: 1, MaxTurns: 25, MaxToolCalls: 40, MaxRunSeconds: 300, MaxOutputBytes: 4096,
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scoped.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	role, ok := Find(got, "scoped")
	if !ok {
		t.Fatal("custom scoped role was not loaded")
	}
	if role.Model != want.Model || role.Effort != want.Effort || role.WorkspaceSubdir != want.WorkspaceSubdir ||
		role.MaxConcurrent != want.MaxConcurrent || role.MaxTurns != want.MaxTurns ||
		role.MaxToolCalls != want.MaxToolCalls || role.MaxRunSeconds != want.MaxRunSeconds ||
		role.MaxOutputBytes != want.MaxOutputBytes {
		t.Fatalf("role execution overrides changed during load: %#v", role)
	}
}

func TestAllowsTool(t *testing.T) {
	role := Definition{AllowedTools: []string{"read_file"}}
	if !role.AllowsTool("read_file") {
		t.Fatal("expected read_file to be allowed")
	}
	if role.AllowsTool("shell") {
		t.Fatal("unexpected shell permission")
	}
}

func TestNoToolsRoleHasEmptyAllowlist(t *testing.T) {
	got := Defaults()
	role, ok := Find(got, "no-tools")
	if !ok {
		t.Fatal("no-tools role is missing")
	}
	if len(role.AllowedTools) != 0 || role.AllowsTool("read_file") {
		t.Fatalf("no-tools role unexpectedly allows tools: %#v", role.AllowedTools)
	}
	if err := validate(role); err != nil {
		t.Fatalf("empty allowlist should be valid: %v", err)
	}
}

func TestTeamworkRolesHaveBoundedCapabilities(t *testing.T) {
	got := Defaults()
	for _, name := range []string{"planner", "reviewer", "researcher"} {
		role, ok := Find(got, name)
		if !ok {
			t.Fatalf("missing read-only teamwork role %q", name)
		}
		if !role.IsReadOnly() || role.AllowsTool("write_file") || role.AllowsTool("edit_file") || role.AllowsTool("shell") {
			t.Errorf("role %q is not strictly read-only: %#v", name, role)
		}
		if err := validate(role); err != nil {
			t.Errorf("role %q is invalid: %v", name, err)
		}
	}
	for _, name := range []string{"implementer", "tester", "documentation"} {
		role, ok := Find(got, name)
		if !ok {
			t.Fatalf("missing writer teamwork role %q", name)
		}
		if role.IsReadOnly() {
			t.Errorf("writer role %q unexpectedly read-only", name)
		}
		if err := validate(role); err != nil {
			t.Errorf("role %q is invalid: %v", name, err)
		}
	}
}

func TestSaveCreatesPrivateRoleWithoutOverwriting(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	role := Definition{
		Name: "log-auditor", Description: "Audits application logs.",
		Instructions:   "Inspect configured logs and report actionable errors.",
		AllowedTools:   []string{"list_files", "read_file", "search"},
		PermissionMode: PermissionReadOnly,
	}
	if err := Save(role); err != nil {
		t.Fatalf("Save: %v", err)
	}
	path := filepath.Join(root, "agy-open", "roles", "log-auditor.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("role file mode = %o, want 0600", info.Mode().Perm())
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := Find(loaded, role.Name)
	if !ok || got.Description != role.Description || got.Instructions != role.Instructions {
		t.Fatalf("saved role not loaded correctly: %#v", got)
	}
	if err := os.WriteFile(path, []byte("user-edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(role); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("Save over existing role error = %v, want already-exists error", err)
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != "user-edited" {
		t.Fatal("Save overwrote the existing role file")
	}
}

func TestSaveRejectsUnsafeOrIncompleteGeneratedRole(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	role := Definition{
		Name: "unsafe-role", Description: "Unsafe role",
		Instructions: "Do anything.", AllowedTools: []string{"*"},
		PermissionMode: PermissionReadOnly,
	}
	if err := Save(role); err == nil {
		t.Fatal("Save accepted a read-only role with wildcard tools")
	}
	role.AllowedTools = []string{"read_file"}
	role.Instructions = ""
	if err := Save(role); err == nil || !strings.Contains(err.Error(), "instructions are required") {
		t.Fatalf("Save incomplete role error = %v", err)
	}
}

func TestResearcherDefaultsToAntigravityGoogleGrounding(t *testing.T) {
	researcher, ok := Find(Defaults(), "researcher")
	if !ok {
		t.Fatal("researcher role is missing")
	}
	if researcher.Provider != "gemini" || researcher.Model != "gemini-3.1-flash-lite" || researcher.SearchMode != "google" {
		t.Fatalf("researcher backend = provider %q model %q searchMode %q", researcher.Provider, researcher.Model, researcher.SearchMode)
	}
	if researcher.AllowsTool("research") {
		t.Fatal("researcher role must not be able to recursively invoke research")
	}
	for _, name := range []string{"default", "coder", "reviewer", "planner", "implementer", "tester", "documentation"} {
		role, ok := Find(Defaults(), name)
		if !ok || !role.AllowsTool("research") {
			t.Errorf("role %q cannot delegate grounded research: %#v", name, role.AllowedTools)
		}
	}
	noTools, _ := Find(Defaults(), "no-tools")
	if noTools.AllowsTool("research") {
		t.Fatal("no-tools role unexpectedly gained research access")
	}
}

func TestLoadAddsGroundedBackendToLegacyResearcherRole(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	dir := filepath.Join(root, "agy-open", "roles")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"name":"researcher","description":"custom researcher","instructions":"Keep my instructions.","allowedTools":["list_files","read_file"],"permissionMode":"read-only"}`)
	path := filepath.Join(dir, "researcher.json")
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	role, ok := Find(loaded, "researcher")
	if !ok || role.Provider != "gemini" || role.Model != "gemini-3.1-flash-lite" || role.SearchMode != "google" {
		t.Fatalf("legacy researcher did not receive grounded backend defaults: %#v", role)
	}
	if role.Description != "custom researcher" || role.Instructions != "Keep my instructions." || len(role.AllowedTools) != 2 {
		t.Fatalf("legacy researcher customization was overwritten: %#v", role)
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(legacy) {
		t.Fatal("loading a legacy role unexpectedly rewrote the user's role file")
	}
}

func TestRoleProviderAndSearchModeValidation(t *testing.T) {
	role := Definition{
		Name: "grounded", Description: "Grounded worker", Instructions: "Research.",
		AllowedTools: []string{"web_search"}, PermissionMode: PermissionReadOnly,
		Provider: "gemini", Model: "gemini-3.1-flash-lite", SearchMode: "google",
	}
	if err := validate(role); err != nil {
		t.Fatalf("valid provider/search mode rejected: %v", err)
	}
	role.Provider = "unknown-provider"
	if err := validate(role); err == nil {
		t.Fatal("unsupported role provider was accepted")
	}
	role.Provider = "gemini"
	role.SearchMode = "browser"
	if err := validate(role); err == nil {
		t.Fatal("unsupported role search mode was accepted")
	}
}

func TestLoadUpgradesUnmodifiedBuiltinAllowlistForResearchTool(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	coder, ok := Find(loaded, "coder")
	if !ok {
		t.Fatal("coder role is missing")
	}
	// Recreate the allowlist shipped before the research tool was added.
	legacyTools := make([]string, 0, len(coder.AllowedTools))
	for _, name := range coder.AllowedTools {
		if name != "research" {
			legacyTools = append(legacyTools, name)
		}
	}
	coder.AllowedTools = legacyTools
	data, err := json.Marshal(coder)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "agy-open", "roles", "coder.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	loaded, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	upgraded, ok := Find(loaded, "coder")
	if !ok || !upgraded.AllowsTool("research") {
		t.Fatalf("unchanged built-in allowlist was not upgraded: %#v", upgraded.AllowedTools)
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(data) {
		t.Fatal("loading the role migration rewrote the user's role file")
	}
}
