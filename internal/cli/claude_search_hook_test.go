package cli

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestClaudeSearchHooksOptInLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FUSE_HOME", filepath.Join(home, ".fuse"))
	other := map[string]interface{}{"type": "command", "command": "other-search", "timeout": float64(20)}
	settings := map[string]interface{}{"theme": "dark", "hooks": map[string]interface{}{
		"PreToolUse": []interface{}{map[string]interface{}{"matcher": "Grep|Glob", "hooks": []interface{}{other}}},
	}}
	writeJSONForTest(t, claudeSettingsPath(), settings)
	if err := installClaude(false); err != nil {
		t.Fatal(err)
	}
	got, err := readJSONFile(claudeSettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(installedFuseMatcherSummary(got), "native search: not configured") {
		t.Fatal("default install enabled search")
	}
	if err := installCmd.Flags().Set("search-hooks", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = installCmd.Flags().Set("search-hooks", "false") })
	if err := installCmd.RunE(installCmd, []string{"codex"}); err == nil || !strings.Contains(err.Error(), "--search-hooks") {
		t.Fatalf("Codex accepted Claude-only flag: %v", err)
	}
	installCmd.SetIn(strings.NewReader("1\n"))
	t.Cleanup(func() { installCmd.SetIn(nil) })
	if err := installCmd.RunE(installCmd, []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	readConfigured := func() map[string]interface{} {
		t.Helper()
		value, err := readJSONFile(claudeSettingsPath())
		if err != nil {
			t.Fatal(err)
		}
		entries := value["hooks"].(map[string]interface{})["PreToolUse"].([]interface{})
		for _, raw := range entries {
			e := raw.(map[string]interface{})
			if e["matcher"] != "Grep|Glob" {
				continue
			}
			hooks := e["hooks"].([]interface{})
			if len(hooks) != 2 || !reflect.DeepEqual(hooks[0], other) {
				t.Fatalf("unrelated search handler changed: %#v", hooks)
			}
			hook := hooks[1].(map[string]interface{})
			if hook["command"] != fuseHookCommand || !claudeHookBlocksOnFailure(hook) {
				t.Fatalf("invalid search registration: %#v", hook)
			}
			return value
		}
		t.Fatal("search matcher absent")
		return nil
	}
	got = readConfigured()
	if check := checkClaudeSettings(); check.status != "PASS" || !strings.Contains(check.detail, "native search: configured") {
		t.Fatalf("doctor %s: %s", check.status, check.detail)
	}
	entry := got["hooks"].(map[string]interface{})["PreToolUse"].([]interface{})[0].(map[string]interface{})
	entry["hooks"].([]interface{})[1].(map[string]interface{})["onFailure"] = "continue"
	writeJSONForTest(t, claudeSettingsPath(), got)
	if check := checkClaudeSettings(); check.status != "WARN" {
		t.Fatal("doctor accepted non-blocking search hook")
	}
	if err := installClaude(false); err != nil {
		t.Fatal(err)
	}
	readConfigured()
	if err := uninstallClaude(); err != nil {
		t.Fatal(err)
	}
	got, err = readJSONFile(claudeSettingsPath())
	if err != nil || !reflect.DeepEqual(got, settings) {
		t.Fatalf("uninstall changed unrelated settings: %#v, %v", got, err)
	}
}
