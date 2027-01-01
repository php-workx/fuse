package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexNativeCanonicalFeaturePrecedence(t *testing.T) {
	for _, tc := range []struct {
		text    string
		enabled bool
	}{
		{"[features]\nhooks = false\ncodex_hooks = true\n", false},
		{"[features]\nhooks = true\n", true},
		{"[features]\ncodex_hooks = true\n", true},
		{"[features]\nhooks = true\ncodex_hooks = true\n", true},
		{"allow_managed_hooks_only = true\n[features]\nhooks = true\n", false},
	} {
		doc, err := parseCodexConfig(tc.text)
		if err != nil {
			t.Fatal(err)
		}
		if got := codexNativeHooksEnabled(doc); got != tc.enabled {
			t.Errorf("%q: enabled=%v want %v", tc.text, got, tc.enabled)
		}
	}
}

func TestCodexNativeInstallRepairsCanonicalFeature(t *testing.T) {
	dir := isolatedCodexInstall(t, true)
	path := filepath.Join(dir, "config.toml")
	const initial = "[features]\nhooks = false # canonical\ncodex_hooks = false # legacy\nfixture = true\n"
	writeInstallFixture(t, path, initial)
	if err := installCodexWithProfile(""); err != nil {
		t.Fatal(err)
	}
	bytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data := string(bytes)
	doc, err := parseCodexConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	f := doc["features"].(map[string]interface{})
	if f["hooks"] != true || f["codex_hooks"] != true || f["fixture"] != true || !strings.Contains(data, "# canonical") {
		t.Fatalf("canonical feature not enabled or unrelated setting changed: %s", data)
	}
	if got := checkCodexSecurityPosture(); got.status != "PASS" || !strings.Contains(got.detail, "live unverified") {
		t.Fatalf("doctor %s: %s", got.status, got.detail)
	}
}

func TestCodexNativeInstallRespectsManagedOnly(t *testing.T) {
	dir := isolatedCodexInstall(t, true)
	path := filepath.Join(dir, "config.toml")
	const initial = "allow_managed_hooks_only = true\n[features]\nhooks = true\n"
	writeInstallFixture(t, path, initial)
	if err := installCodexWithProfile(""); err == nil {
		t.Fatal("installer claimed native hooks despite managed-only setting")
	}
	assertInstallFixture(t, path, initial)
	if got := checkCodexSecurityPosture(); got.status != "WARN" || !strings.Contains(got.detail, "managed hooks only") {
		t.Fatalf("managed-only diagnostic missing: %#v", got)
	}
}

func TestCodexDoctorDoesNotAcceptAsyncNativeHook(t *testing.T) {
	dir := isolatedCodexInstall(t, true)
	config := filepath.Join(dir, "config.toml")
	hooks := filepath.Join(dir, "hooks.json")
	writeInstallFixture(t, config, "[features]\nhooks = true\ncodex_hooks = true\n")
	writeInstallFixture(t, hooks, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"FUSE_HOOK_AGENT=codex fuse hook evaluate","timeout":300,"async":true}]}]}}`)
	if got := checkCodexSecurityPosture(); got.status != "WARN" {
		t.Fatalf("doctor accepted non-blocking Codex hook: %#v", got)
	}
}

func TestBooleanTOMLCommentDoesNotParseQuotedHash(t *testing.T) {
	if booleanTOMLComment(`hooks = "false # string"`) != "" {
		t.Fatal("quoted hash treated as a boolean comment")
	}
	if got := booleanTOMLComment("hooks = false # comment\r"); got != " # comment" {
		t.Fatalf("boolean comment lost: %q", got)
	}
}
