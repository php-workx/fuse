package cli

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestClaudeSkillHookLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FUSE_HOME", filepath.Join(home, ".fuse"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	other := map[string]interface{}{"type": "command", "command": "other-hook", "timeout": float64(20)}
	settings := map[string]interface{}{"theme": "dark", "hooks": map[string]interface{}{
		"PreSkillShellCommand": []interface{}{map[string]interface{}{"matcher": "Bash|PowerShell", "hooks": []interface{}{other}}},
		"PostToolUse":          []interface{}{map[string]interface{}{"matcher": "Read", "hooks": []interface{}{other}}},
	}}
	writeJSONForTest(t, claudeSettingsPath(), settings)
	if err := installClaude(false); err != nil {
		t.Fatal(err)
	}
	got, err := readJSONFile(claudeSettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got["hooks"].(map[string]interface{})["PreSkillShellCommand"], settings["hooks"].(map[string]interface{})["PreSkillShellCommand"]) {
		t.Fatal("default install altered unrelated skill hook")
	}
	if err := installCmd.Flags().Set("skill-hooks", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = installCmd.Flags().Set("skill-hooks", "false") })
	if err := installCmd.RunE(installCmd, []string{"codex"}); err == nil || !strings.Contains(err.Error(), "--skill-hooks") {
		t.Fatalf("Codex accepted Claude-only skill flag: %v", err)
	}
	installCmd.SetIn(strings.NewReader("1\n"))
	t.Cleanup(func() { installCmd.SetIn(nil) })
	if err := installCmd.RunE(installCmd, []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	ownedSkillHook := func() map[string]interface{} {
		t.Helper()
		value, err := readJSONFile(claudeSettingsPath())
		if err != nil {
			t.Fatal(err)
		}
		entries := value["hooks"].(map[string]interface{})["PreSkillShellCommand"].([]interface{})
		if len(entries) != 1 {
			t.Fatalf("entries=%#v", entries)
		}
		hooks := entries[0].(map[string]interface{})["hooks"].([]interface{})
		if len(hooks) != 2 {
			t.Fatalf("hooks=%#v", hooks)
		}
		if !reflect.DeepEqual(hooks[0], other) {
			t.Fatalf("unrelated hook changed: %#v", hooks[0])
		}
		hook := hooks[1].(map[string]interface{})
		if hook["command"] != fuseHookCommand || hook["type"] != "command" || hook["onFailure"] != "block" || hook["async"] == true {
			t.Fatalf("invalid owned hook: %#v", hook)
		}
		return value
	}
	got = ownedSkillHook()
	if status := checkClaudeSettings(); status.status != "PASS" || !strings.Contains(status.detail, "skill shell: configured") || !strings.Contains(status.detail, "2.1.332") {
		t.Fatalf("doctor %s: %s", status.status, status.detail)
	}
	hook := got["hooks"].(map[string]interface{})["PreSkillShellCommand"].([]interface{})[0].(map[string]interface{})["hooks"].([]interface{})[1].(map[string]interface{})
	hook["async"] = true
	hook["onFailure"] = "continue"
	writeJSONForTest(t, claudeSettingsPath(), got)
	if status := checkClaudeSettings(); status.status != "WARN" {
		t.Fatalf("doctor accepted nonblocking skill hook: %#v", status)
	}
	// A later plain reinstall must repair rather than remove already-owned skill hooks.
	if err := installClaude(false); err != nil {
		t.Fatal(err)
	}
	ownedSkillHook()
	if err := uninstallClaude(); err != nil {
		t.Fatal(err)
	}
	got, err = readJSONFile(claudeSettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, settings) {
		t.Fatalf("uninstall changed unrelated settings: got %#v want %#v", got, settings)
	}
}

func TestClaudeSkillHookMalformedShapeUntouched(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FUSE_HOME", filepath.Join(home, ".fuse"))
	writeJSONForTest(t, claudeSettingsPath(), map[string]interface{}{"hooks": map[string]interface{}{"PreSkillShellCommand": "invalid"}})
	original, err := readJSONFile(claudeSettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if check := checkClaudeSettings(); check.status != "WARN" || !strings.Contains(check.detail, "invalid Claude hook configuration") {
		t.Fatalf("doctor did not warn about malformed event: %#v", check)
	}
	if err := installClaude(false); err == nil {
		t.Fatal("install accepted malformed event")
	}
	if err := uninstallClaude(); err == nil {
		t.Fatal("uninstall accepted malformed event")
	}
	got, err := readJSONFile(claudeSettingsPath())
	if err != nil || !reflect.DeepEqual(got, original) {
		t.Fatalf("malformed settings changed: %#v, %v", got, err)
	}
}

func TestClaudeOwnedHookConditionalAndAsyncRewake(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FUSE_HOME", filepath.Join(home, ".fuse"))
	settings := map[string]interface{}{}
	mergeFuseHook(settings)
	mergeFuseHookEventMatchers(settings, claudeSkillEvent, []string{claudeSkillMatcher})
	hook := settings["hooks"].(map[string]interface{})[claudeSkillEvent].([]interface{})[0].(map[string]interface{})["hooks"].([]interface{})[0].(map[string]interface{})
	for key, value := range map[string]interface{}{"if": "Bash(pwd)", "asyncRewake": true} {
		hook[key] = value
		writeJSONForTest(t, claudeSettingsPath(), settings)
		if got := checkClaudeSettings(); got.status != "WARN" {
			t.Errorf("doctor accepted restrictive/background %s: %s (%s)", key, got.status, got.detail)
		}
		delete(hook, key)
	}
	hook["if"] = "Bash(pwd)"
	hook["asyncRewake"] = true
	writeJSONForTest(t, claudeSettingsPath(), settings)
	if err := installClaude(false); err != nil {
		t.Fatal(err)
	}
	actual, err := readJSONFile(claudeSettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	got := actual["hooks"].(map[string]interface{})[claudeSkillEvent].([]interface{})[0].(map[string]interface{})["hooks"].([]interface{})[0].(map[string]interface{})
	if got["if"] != nil || got["asyncRewake"] != nil {
		t.Errorf("reinstall retained blocking-bypass fields: %#v", got)
	}
	actual["disableAllHooks"] = true
	writeJSONForTest(t, claudeSettingsPath(), actual)
	if got := checkClaudeSettings(); got.status != "WARN" || !strings.Contains(got.detail, "disableAllHooks") {
		t.Errorf("doctor accepted disabled hooks: %s (%s)", got.status, got.detail)
	}
}

func TestClaudeSkillHookEntryWithNoHooks(t *testing.T) {
	settings := map[string]interface{}{"hooks": map[string]interface{}{
		claudeSkillEvent: []interface{}{map[string]interface{}{"matcher": claudeSkillMatcher}},
	}}
	if err := validateClaudeHookSettings(settings); err != nil {
		t.Fatal(err)
	}
	mergeFuseHookEventMatchers(settings, claudeSkillEvent, []string{claudeSkillMatcher})
	if !hasOwnedSkillHook(settings) || !claudeFailureBlockingConfigured(settings) {
		t.Fatal("empty valid matcher was not populated")
	}
}
