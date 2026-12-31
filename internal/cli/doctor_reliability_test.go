package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
)

func isolatedDoctorHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("FUSE_HOME", filepath.Join(root, "fuse"))
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("PATH", t.TempDir())
	if err := config.EnsureDirectories(); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestDoctorReportsInvalidRuntimeConfiguration(t *testing.T) {
	isolatedDoctorHome(t)
	writeInstallFixture(t, config.ConfigPath(), "profile: [malformed")
	for _, check := range []func() checkResult{checkConfigYAML, checkCurrentProfile, checkJudgeAvailability, checkMCPProxyConfiguration, checkPolicyYAML} {
		got := check()
		if got.status != "FAIL" {
			t.Fatalf("invalid config accepted by %s: %+v", got.name, got)
		}
	}
	if got := checkMCPMediationPosture(); got.status != "WARN" || !strings.Contains(got.detail, "cannot assess") {
		t.Fatalf("invalid config mediation posture: %+v", got)
	}
}

func TestDoctorReportsDirectoryPermissionsAndInvalidMode(t *testing.T) {
	isolatedDoctorHome(t)
	if runtime.GOOS != "windows" {
		if got := checkDirectoryStructure(); got.status != "PASS" {
			t.Fatalf("valid directories rejected: %+v", got)
		}
		if err := os.Chmod(config.StateDir(), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := checkDirectoryStructure(); got.status != "WARN" || !strings.Contains(got.detail, "permissions") {
			t.Fatalf("insecure state mode not detected: %+v", got)
		}
	}
	if err := os.Mkdir(config.EnabledMarkerPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := checkPolicyYAML(); got.status != "FAIL" || !strings.Contains(got.detail, "mode_invalid") {
		t.Fatalf("invalid mode marker accepted: %+v", got)
	}
}

func TestDoctorCodexFallbackInvalidRegistrations(t *testing.T) {
	cases := []struct{ name, text, want string }{
		{"missing features", `[mcp_servers.fuse-shell]
command = "fuse"
args = ["proxy", "codex-shell"]`, "not explicitly disabled"},
		{"wrong command", `[features]
shell_tool = false
[mcp_servers.fuse-shell]
command = "fixture-other"
args = ["proxy", "codex-shell"]`, "command should be"},
		{"wrong args", `[features]
shell_tool = false
[mcp_servers.fuse-shell]
command = "fuse"
args = ["unrelated"]`, "args should be"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolatedCodexInstall(t, false)
			writeInstallFixture(t, filepath.Join(dir, "config.toml"), tc.text)
			got := checkCodexSecurityPosture()
			if got.status != "WARN" || !strings.Contains(got.detail, tc.want) {
				t.Fatalf("wrong diagnostic: %+v", got)
			}
		})
	}
}

func TestDoctorCodexNativeHookContainerErrors(t *testing.T) {
	cases := []string{"", `{bad JSON`, `{"hooks":"invalid"}`, `{"hooks":{"PreToolUse":"invalid"}}`, `{"hooks":{"PreToolUse":[null,{"matcher":"Other","hooks":[]},{"matcher":"Bash","hooks":[null]}]}}`}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			dir := isolatedCodexInstall(t, true)
			writeInstallFixture(t, filepath.Join(dir, "config.toml"), "[features]\ncodex_hooks = true\n")
			if body != "" {
				writeInstallFixture(t, filepath.Join(dir, "hooks.json"), body)
			}
			got := checkCodexSecurityPosture()
			if got.status != "WARN" || !strings.Contains(got.detail, "expected Fuse Bash") {
				t.Fatalf("unverified native hook accepted: %+v", got)
			}
		})
	}
}

func TestDoctorCodexNonregularInputWarns(t *testing.T) {
	for _, file := range []string{"config.toml", "hooks.json"} {
		t.Run(file, func(t *testing.T) {
			dir := isolatedCodexInstall(t, true)
			if file == "hooks.json" {
				writeInstallFixture(t, filepath.Join(dir, "config.toml"), "[features]\ncodex_hooks = true\n")
			}
			if err := os.Mkdir(filepath.Join(dir, file), 0o700); err != nil {
				t.Fatal(err)
			}
			got := checkCodexSecurityPosture()
			if got.status != "WARN" || !strings.Contains(got.detail, "non-regular file") {
				t.Fatalf("nonregular input not reported: %+v", got)
			}
		})
	}
}

func TestDoctorClaudeReportsInvalidSecurityContainers(t *testing.T) {
	cases := []struct {
		name     string
		settings map[string]interface{}
		want     string
	}{
		{"permissions", map[string]interface{}{"permissions": "bad"}, "permissions must be an object"},
		{"sandbox", map[string]interface{}{"sandbox": "bad"}, "sandbox must be an object"},
		{"filesystem", map[string]interface{}{"sandbox": map[string]interface{}{"filesystem": "bad"}}, "sandbox.filesystem"},
		{"deny", map[string]interface{}{"permissions": map[string]interface{}{"deny": []interface{}{123}}}, "permissions.deny"},
		{"denyWrite", map[string]interface{}{"sandbox": map[string]interface{}{"filesystem": map[string]interface{}{"denyWrite": []interface{}{123}}}}, "denyWrite"},
		{"typed settings", map[string]interface{}{"permissions": map[string]interface{}{"defaultMode": 123, "disableBypassPermissionsMode": true}, "sandbox": map[string]interface{}{"enabled": "bad", "autoAllowBashIfSandboxed": false, "allowUnsandboxedCommands": false}}, "invalid type"},
		{"unknown default mode", map[string]interface{}{"permissions": map[string]interface{}{"defaultMode": "fixture-not-a-mode"}}, "not a recognized mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := isolatedDoctorHome(t)
			dir := filepath.Join(root, ".claude")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			mergeFuseHook(tc.settings)
			if err := writeJSONFile(filepath.Join(dir, "settings.json"), tc.settings); err != nil {
				t.Fatal(err)
			}
			got := checkClaudeSecurityPosture()
			if got.status != "WARN" || !strings.Contains(got.detail, tc.want) {
				t.Fatalf("unexpected diagnostic %+v", got)
			}
		})
	}
}

func TestDoctorPolicyRecommendationUsesSyntheticHistory(t *testing.T) {
	isolatedDoctorHome(t)
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	const command = "fixture-command --label \"long synthetic preference with spaces and a deliberately long value\""
	for range 3 {
		if err := database.LogEvent(&db.EventRecord{Command: command, Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)", Metadata: db.ApprovalActionMetadata("shell")}); err != nil {
			t.Fatal(err)
		}
		if err := database.LogEvent(&db.EventRecord{Command: command, Decision: "APPROVAL", Source: "hook", Agent: "claude"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := captureDoctorOutput(t, func() error { printPolicyRecommendations(); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "Policy Recommendations") || !strings.Contains(stdout, "Approved 3 times") || !strings.Contains(stdout, "action: \"allow\"") {
		t.Fatalf("recommendation missing: %s", stdout)
	}
}

func TestDoctorRecognizesSameExecutableViaSymlink(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := "fuse"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.Symlink(binary, filepath.Join(dir, name)); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	t.Setenv("PATH", dir)
	got := checkFuseInPath()
	if got.status != "PASS" || strings.Contains(got.detail, "unverified") {
		t.Fatalf("same executable not recognized: %+v", got)
	}
}

func TestDoctorMCPMediationReportsMalformedEntries(t *testing.T) {
	cases := []struct {
		name string
		raw  interface{}
		want string
	}{
		{"container", "fixture", "mcpServers must be an object"},
		{"server", map[string]interface{}{"fixture": false}, "must be an object"},
		{"args", map[string]interface{}{"fixture": map[string]interface{}{"command": "fuse", "args": 123}}, "invalid args"},
		{"missing name", map[string]interface{}{"fixture": map[string]interface{}{"command": "fuse", "args": []interface{}{"proxy", "mcp", "--downstream-name"}}}, "downstream-name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := isolatedDoctorHome(t)
			dir := filepath.Join(root, ".claude")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			settings := map[string]interface{}{"mcpServers": tc.raw}
			mergeFuseHook(settings)
			payload, err := json.Marshal(settings)
			if err != nil {
				t.Fatal(err)
			}
			writeInstallFixture(t, filepath.Join(dir, "settings.json"), string(payload))
			got := checkMCPMediationPosture()
			if got.status != "WARN" || !strings.Contains(got.detail, tc.want) {
				t.Fatalf("unexpected diagnostic %+v", got)
			}
		})
	}
}

func TestDoctorFallbackDoesNotMaskMalformedEnabledNativeHooks(t *testing.T) {
	for _, body := range []string{"{bad JSON", `{"hooks":"invalid"}`} {
		t.Run(body, func(t *testing.T) {
			dir := isolatedCodexInstall(t, false)
			writeInstallFixture(t, filepath.Join(dir, "config.toml"), "[features]\ncodex_hooks = true\nshell_tool = false\n[mcp_servers.fuse-shell]\ncommand = \"fuse\"\nargs = [\"proxy\", \"codex-shell\"]\n")
			writeInstallFixture(t, filepath.Join(dir, "hooks.json"), body)
			got := checkCodexSecurityPosture()
			if got.status != "WARN" || !strings.Contains(got.detail, "expected Fuse Bash") {
				t.Fatalf("valid fallback masked malformed enabled native hooks: %+v", got)
			}
		})
	}
}
