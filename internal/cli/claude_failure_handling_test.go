package cli

import (
	"path/filepath"
	"testing"
)

func TestClaudeInstallConfiguresHostFailureBlocking(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FUSE_HOME", filepath.Join(home, ".fuse"))
	settings := map[string]interface{}{
		"hooks": map[string]interface{}{
			"PreToolUse": []interface{}{
				map[string]interface{}{"matcher": "Bash", "hooks": []interface{}{
					map[string]interface{}{"type": "command", "command": fuseHookCommand, "timeout": float64(30), "onFailure": "continue", "async": true},
					map[string]interface{}{"type": "command", "command": "other-hook", "timeout": float64(30), "async": true},
				}},
			},
		},
	}
	writeJSONForTest(t, claudeSettingsPath(), settings)
	if err := installClaude(true); err != nil {
		t.Fatal(err)
	}
	if err := installClaude(true); err != nil {
		t.Fatal(err)
	}
	actual, err := readJSONFile(claudeSettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	all := actual["hooks"].(map[string]interface{})["PreToolUse"].([]interface{})
	var owned, other int
	for _, raw := range all {
		entry := raw.(map[string]interface{})
		for _, hook := range entry["hooks"].([]interface{}) {
			h := hook.(map[string]interface{})
			switch h["command"] {
			case fuseHookCommand:
				owned++
				if h["onFailure"] != "block" || h["async"] == true {
					t.Errorf("%s: expected synchronous host failure blocking, got %#v", entry["matcher"], h)
				}
			case "other-hook":
				other++
				if h["async"] != true || h["timeout"] != float64(30) || h["onFailure"] != nil {
					t.Errorf("unrelated hook changed: %#v", h)
				}
			}
		}
	}
	if owned != 6 || other != 1 {
		t.Fatalf("owned=%d other=%d, want 6 and 1", owned, other)
	}
}

func TestClaudeDoctorWarnsOnMissingHostFailureBlocking(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FUSE_HOME", filepath.Join(home, ".fuse"))
	settings := mustClaudeSettings(t, defaultFuseHookEntries())
	writeJSONForTest(t, claudeSettingsPath(), settings)
	if got := checkClaudeSettings(); got.status != "WARN" {
		t.Fatalf("legacy failure behavior: got %s (%s), want WARN", got.status, got.detail)
	}
	mergeFuseHook(settings)
	writeJSONForTest(t, claudeSettingsPath(), settings)
	if got := checkClaudeSettings(); got.status != "PASS" {
		t.Fatalf("configured failure blocking: got %s (%s), want PASS", got.status, got.detail)
	}
}

func TestClaudeDoctorWarnsOnAsyncBlockingHook(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FUSE_HOME", filepath.Join(home, ".fuse"))
	settings := mustClaudeSettings(t, defaultFuseHookEntries())
	mergeFuseHook(settings)
	entries := settings["hooks"].(map[string]interface{})["PreToolUse"].([]interface{})
	entry := entries[0].(map[string]interface{})
	entry["hooks"].([]interface{})[0].(map[string]interface{})["async"] = true
	writeJSONForTest(t, claudeSettingsPath(), settings)
	if got := checkClaudeSettings(); got.status != "WARN" {
		t.Fatalf("async hook: got %s (%s), want WARN", got.status, got.detail)
	}
}
