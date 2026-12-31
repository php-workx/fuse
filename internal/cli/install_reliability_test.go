package cli

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
)

func isolatedCodexInstall(t *testing.T, native bool) string {
	t.Helper()
	root := t.TempDir()
	codexHome := filepath.Join(root, "codex")
	if err := os.Mkdir(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("FUSE_HOME", filepath.Join(root, "fuse"))
	t.Setenv("PATH", t.TempDir())
	previous := detectCodexNativeHooksSupport
	detectCodexNativeHooksSupport = func() bool { return native }
	t.Cleanup(func() { detectCodexNativeHooksSupport = previous })
	return codexHome
}

func writeInstallFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertInstallFixture(t *testing.T, path, want string) {
	t.Helper()
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != want {
		t.Fatalf("%s changed: %q, err=%v; want %q", filepath.Base(path), actual, err, want)
	}
}

func TestInstallCodexMalformedHooksLeavesConfigUntouched(t *testing.T) {
	for _, native := range []bool{true, false} {
		name := "fallback"
		if native {
			name = "native"
		}
		t.Run(name, func(t *testing.T) {
			dir := isolatedCodexInstall(t, native)
			configPath := filepath.Join(dir, "config.toml")
			hooksPath := filepath.Join(dir, "hooks.json")
			existing := "[features]\ncustom_feature = true\n"
			malformed := "{bad json"
			writeInstallFixture(t, configPath, existing)
			writeInstallFixture(t, hooksPath, malformed)
			if err := installCodexWithProfile(""); err == nil {
				t.Fatal("invalid hooks should abort installation")
			}
			assertInstallFixture(t, configPath, existing)
			assertInstallFixture(t, hooksPath, malformed)
		})
	}
}

func TestUninstallCodexMalformedHooksLeavesConfigUntouched(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	configPath := filepath.Join(dir, "config.toml")
	hooksPath := filepath.Join(dir, "hooks.json")
	existing := mergeCodexConfig("[features]\nother_feature = true\n")
	malformed := "{bad json"
	writeInstallFixture(t, configPath, existing)
	writeInstallFixture(t, hooksPath, malformed)
	if err := uninstallCodex(); err == nil {
		t.Fatal("invalid hooks should abort uninstallation")
	}
	assertInstallFixture(t, configPath, existing)
	assertInstallFixture(t, hooksPath, malformed)
}

func TestRemoveFuseHooksPreservesUnrelatedCommandText(t *testing.T) {
	quoted := `printf '%s' 'fuse hook evaluate'`
	unrelated := map[string]interface{}{"type": "command", "command": quoted}
	fuse := map[string]interface{}{"type": "command", "command": codexFuseHookCommand}
	kept, removed := filterFuseHooks([]interface{}{unrelated, fuse})
	if !removed || len(kept) != 1 || kept[0].(map[string]interface{})["command"] != quoted {
		t.Fatalf("unrelated hook discarded: %+v", kept)
	}
}

func TestRemoveCodexIntegrationPreservesUnownedFeatures(t *testing.T) {
	unowned := "[features]\nshell_tool = false\nother_feature = true\n\n[other]\nkey = \"value\"\n\n"
	if got := removeCodexIntegration(unowned); got != unowned {
		t.Fatalf("unowned settings changed: %q", got)
	}
	owned := mergeCodexConfig("[other]\nshell_tool = false\n")
	got := removeCodexIntegration(owned)
	if !strings.Contains(got, "[other]\nshell_tool = false") {
		t.Fatalf("unrelated section setting removed: %q", got)
	}
}

func TestInstallClaudeStateFailureLeavesSettingsUntouched(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("FUSE_HOME", filepath.Join(root, "fuse"))
	if err := os.MkdirAll(config.ConfigPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(root, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	const existing = `{"fixture":"keep"}`
	writeInstallFixture(t, settings, existing)
	if err := installClaude(false); err == nil {
		t.Fatal("invalid Fuse configuration root should abort install")
	}
	assertInstallFixture(t, settings, existing)
}

func TestInstallCodexNativeInitializesStateDB(t *testing.T) {
	isolatedCodexInstall(t, true)
	if err := installCodexWithProfile(""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config.DBPath()); err != nil {
		t.Fatalf("fresh native install has no state DB: %v", err)
	}
}

func TestWriteJSONFileReplacesNotTruncatesOpenFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("open-file identity is Unix-specific; Windows locks require separate native proof")
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	const existing = `{"fixture":"keep"}`
	writeInstallFixture(t, path, existing)
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := writeJSONFile(path, map[string]interface{}{"fixture": "new"}); err != nil {
		t.Fatal(err)
	}
	old, err := io.ReadAll(reader)
	if err != nil || string(old) != existing {
		t.Fatalf("already open file saw partial/changed data: %q, err=%v", old, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("existing mode changed to %v", info.Mode().Perm())
	}
}

func TestInstallCodexMalformedHookShapeLeavesExistingFiles(t *testing.T) {
	for _, invalid := range []string{`null`, `{"hooks":"not an object"}`, `{"hooks":{"PreToolUse":"not an array"}}`, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":"not an array"}]}}`} {
		t.Run(invalid, func(t *testing.T) {
			dir := isolatedCodexInstall(t, true)
			configPath := filepath.Join(dir, "config.toml")
			hooksPath := filepath.Join(dir, "hooks.json")
			const existing = "[features]\ncustom_feature = true\n"
			writeInstallFixture(t, configPath, existing)
			writeInstallFixture(t, hooksPath, invalid)
			if err := installCodexWithProfile(""); err == nil {
				t.Fatal("invalid hook structure should abort installation")
			}
			assertInstallFixture(t, configPath, existing)
			assertInstallFixture(t, hooksPath, invalid)
		})
	}
}

func TestInstallClaudeMalformedHookShapeLeavesSettingsUntouched(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("FUSE_HOME", filepath.Join(root, "fuse"))
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(root, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	const existing = `{"hooks":{"PreToolUse":"not an array"}}`
	writeInstallFixture(t, settings, existing)
	if err := installClaude(false); err == nil {
		t.Fatal("invalid hook structure should abort installation")
	}
	assertInstallFixture(t, settings, existing)
}

func TestInstallCodexRejectsSymlinkBeforeChangingOtherFile(t *testing.T) {
	t.Run("hooks", func(t *testing.T) {
		dir := isolatedCodexInstall(t, false)
		configPath := filepath.Join(dir, "config.toml")
		hooksPath := filepath.Join(dir, "hooks.json")
		target := filepath.Join(t.TempDir(), "other-hooks.json")
		const existing = "[features]\ncustom_feature = true\n"
		const hooks = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate"}]}]}}`
		writeInstallFixture(t, configPath, existing)
		writeInstallFixture(t, target, hooks)
		if err := os.Symlink(target, hooksPath); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		if err := installCodexWithProfile(""); err == nil {
			t.Fatal("symlinked hooks file should abort install")
		}
		assertInstallFixture(t, configPath, existing)
		assertInstallFixture(t, target, hooks)
	})
	t.Run("config", func(t *testing.T) {
		dir := isolatedCodexInstall(t, true)
		configPath := filepath.Join(dir, "config.toml")
		hooksPath := filepath.Join(dir, "hooks.json")
		target := filepath.Join(t.TempDir(), "other-config.toml")
		const existing = "[features]\ncustom_feature = true\n"
		writeInstallFixture(t, target, existing)
		if err := os.Symlink(target, configPath); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		if err := installCodexWithProfile(""); err == nil {
			t.Fatal("symlinked config file should abort install")
		}
		assertInstallFixture(t, target, existing)
		if _, err := os.Stat(hooksPath); !os.IsNotExist(err) {
			t.Fatalf("unrelated hooks file created before rejection: %v", err)
		}
	})
}

func TestUninstallPurgePreservesStateWhenHookCleanupFails(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	fuseHome := filepath.Join(root, "fuse")
	t.Setenv("FUSE_HOME", fuseHome)
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(fuseHome, 0o700); err != nil {
		t.Fatal(err)
	}
	writeInstallFixture(t, filepath.Join(root, ".claude", "settings.json"), "{malformed")
	marker := filepath.Join(fuseHome, "fixture-state")
	writeInstallFixture(t, marker, "keep")
	previous := uninstallPurge
	uninstallPurge = true
	t.Cleanup(func() { uninstallPurge = previous })
	if err := uninstallCmd.RunE(uninstallCmd, nil); err == nil {
		t.Error("partial uninstall should report an error")
	}
	assertInstallFixture(t, marker, "keep")
}

func TestInstallCodexMalformedTOMLPreservesBothFiles(t *testing.T) {
	for _, native := range []bool{false, true} {
		name := "fallback"
		if native {
			name = "native"
		}
		t.Run(name, func(t *testing.T) {
			dir := isolatedCodexInstall(t, native)
			path := filepath.Join(dir, "config.toml")
			hooksPath := filepath.Join(dir, "hooks.json")
			const malformed = "[features\nfixture = true\n"
			const hooks = `{"hooks":{"PreToolUse":[]}}`
			writeInstallFixture(t, path, malformed)
			writeInstallFixture(t, hooksPath, hooks)
			if err := installCodexWithProfile(""); err == nil {
				t.Fatal("malformed TOML accepted")
			}
			assertInstallFixture(t, path, malformed)
			assertInstallFixture(t, hooksPath, hooks)
		})
	}
}

func TestInstallCodexCRLFAndIndentedFeatures(t *testing.T) {
	for _, native := range []bool{false, true} {
		name := "fallback"
		if native {
			name = "native"
		}
		t.Run(name, func(t *testing.T) {
			dir := isolatedCodexInstall(t, native)
			path := filepath.Join(dir, "config.toml")
			const existing = "# preserve header\r\n[features] # preserve section\r\n  shell_tool = true\r\n  codex_hooks = false\r\n  fixture = true # keep\r\n\r\n[other]\r\nvalue = \"keep\"\r\n"
			writeInstallFixture(t, path, existing)
			if err := installCodexWithProfile(""); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got := string(data)
			requested := "shell_tool = false"
			if native {
				requested = "codex_hooks = true"
			}
			for _, want := range []string{requested, "# preserve header", "[features] # preserve section", "fixture = true # keep", "value = \"keep\""} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in %s", want, got)
				}
			}
			if strings.Count(got, "[features]") != 1 {
				t.Fatalf("duplicate features section: %s", got)
			}
			doc, err := parseCodexConfig(got)
			if err != nil {
				t.Fatalf("installed TOML is invalid: %v", err)
			}
			features := doc["features"].(map[string]interface{})
			if (native && features["codex_hooks"] != true) || (!native && features["shell_tool"] != false) || features["fixture"] != true {
				t.Fatalf("unexpected parsed feature values: %+v", features)
			}
		})
	}
}

func TestCodexOperationsPreserveUnownedServerName(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	path := filepath.Join(dir, "config.toml")
	const existing = "[features]\nshell_tool = false\n[mcp_servers.fuse-shell]\ncommand = \"fixture-other\"\nargs = [\"unrelated\"]\n"
	writeInstallFixture(t, path, existing)
	if err := uninstallCodex(); err != nil {
		t.Fatal(err)
	}
	assertInstallFixture(t, path, existing)
	if err := installCodexWithProfile(""); err == nil {
		t.Error("fallback overwrote an unrelated server with the same name")
	}
	assertInstallFixture(t, path, existing)
}

func TestCodexFallbackReinstallPreservesServerSettings(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	path := filepath.Join(dir, "config.toml")
	const existing = "[features]\nshell_tool = false\n[mcp_servers.fuse-shell]\ncommand = \"fuse\"\nargs = [\"proxy\", \"codex-shell\"]\nstartup_timeout_sec = 17 # keep\n"
	writeInstallFixture(t, path, existing)
	if err := installCodexWithProfile(""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "startup_timeout_sec = 17 # keep") {
		t.Fatalf("server customization discarded: %s", data)
	}
}

func TestCodexRealModeTransitionsPreserveOtherAgentSettings(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	configPath := filepath.Join(dir, "config.toml")
	hooksPath := filepath.Join(dir, "hooks.json")
	const existing = "[features]\nfixture = true\n[mcp_servers.other]\ncommand = \"fixture-only\"\n"
	const otherHook = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fixture-hook"}]}]}}`
	writeInstallFixture(t, configPath, existing)
	writeInstallFixture(t, hooksPath, otherHook)
	for _, native := range []bool{false, true, false, true} {
		detectCodexNativeHooksSupport = func() bool { return native }
		if err := installCodexWithProfile(""); err != nil {
			t.Fatalf("install native=%v: %v", native, err)
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := parseCodexConfig(string(data))
		if err != nil {
			t.Fatal(err)
		}
		present, owned := codexFallbackOwnership(doc)
		if present == native || owned == native {
			t.Fatalf("wrong fallback ownership native=%v: %v,%v", native, present, owned)
		}
		if other := doc["mcp_servers"].(map[string]interface{})["other"].(map[string]interface{})["command"]; other != "fixture-only" {
			t.Fatalf("unrelated server changed: %v", other)
		}
		hooks, err := os.ReadFile(hooksPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(hooks), "fixture-hook") || strings.Contains(string(hooks), codexFuseHookCommand) != native {
			t.Fatalf("wrong native hook state native=%v: %s", native, hooks)
		}
		if got := checkCodexSecurityPosture(); got.status != "PASS" {
			t.Fatalf("doctor rejected mode transition native=%v: %+v", native, got)
		}
		features := doc["features"].(map[string]interface{})
		if features["fixture"] != true || (native && features["codex_hooks"] != true) || (!native && features["shell_tool"] != false) {
			t.Fatalf("wrong feature state: %+v", features)
		}
	}
	if err := uninstallCodex(); err != nil {
		t.Fatal(err)
	}
	hooks, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(hooks), codexFuseHookCommand) || !strings.Contains(string(hooks), "fixture-hook") {
		t.Fatalf("uninstall removed wrong hook: %s", hooks)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "fixture = true") || !strings.Contains(string(data), `command = "fixture-only"`) {
		t.Fatalf("uninstall removed unrelated TOML: %s", data)
	}
}

func TestCodexSemanticPreflightRejectsUneditableSettings(t *testing.T) {
	cases := []struct {
		name, text string
		native     bool
	}{
		{"fallback features scalar", `features = "fixture"`, false},
		{"native features scalar", `features = "fixture"`, true},
		{"fallback servers scalar", `mcp_servers = "fixture"`, false},
		{"unowned non-table server", `[mcp_servers]
fuse-shell = "fixture"`, false},
		{"multiline text resembling section", `[meta]
message = """
[features]
shell_tool = true
"""
[features]
shell_tool = true
`, false},
		{"dotted existing features", `features.shell_tool = true`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolatedCodexInstall(t, tc.native)
			path := filepath.Join(dir, "config.toml")
			hooksPath := filepath.Join(dir, "hooks.json")
			const existingHooks = `{"hooks":{"PreToolUse":[]}}`
			writeInstallFixture(t, path, tc.text)
			writeInstallFixture(t, hooksPath, existingHooks)
			if err := installCodexWithProfile(""); err == nil {
				t.Fatal("unsupported update accepted")
			}
			assertInstallFixture(t, path, tc.text)
			assertInstallFixture(t, hooksPath, existingHooks)
		})
	}
}

func TestUninstallCodexMalformedConfigPreservesNativeHook(t *testing.T) {
	dir := isolatedCodexInstall(t, true)
	path := filepath.Join(dir, "config.toml")
	hooksPath := filepath.Join(dir, "hooks.json")
	const malformed = "[features\nfixture = true"
	const nativeHook = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"FUSE_HOOK_AGENT=codex fuse hook evaluate"}]}]}}`
	writeInstallFixture(t, path, malformed)
	writeInstallFixture(t, hooksPath, nativeHook)
	if err := uninstallCodex(); err == nil {
		t.Fatal("malformed TOML uninstall accepted")
	}
	assertInstallFixture(t, path, malformed)
	assertInstallFixture(t, hooksPath, nativeHook)
}

func TestInvalidInstallerLockPreservesExistingConfig(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	path := filepath.Join(dir, "config.toml")
	const existing = "[features]\nfixture = true\n"
	writeInstallFixture(t, path, existing)
	if err := os.Mkdir(filepath.Join(dir, ".fuse-install.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := installCodexWithProfile(""); err == nil {
		t.Fatal("invalid lock was accepted")
	}
	assertInstallFixture(t, path, existing)
	if err := uninstallCodex(); err == nil {
		t.Fatal("invalid lock was accepted on uninstall")
	}
	assertInstallFixture(t, path, existing)
}

func TestInvalidFuseHomePreservesClaudeSettings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("PATH", t.TempDir())
	fuseHome := filepath.Join(root, "fuse")
	writeInstallFixture(t, fuseHome, "not a directory")
	t.Setenv("FUSE_HOME", fuseHome)
	dir := filepath.Join(root, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "settings.json")
	const existing = `{"fixture":"keep"}`
	writeInstallFixture(t, path, existing)
	if err := installClaude(false); err == nil {
		t.Fatal("invalid Fuse home accepted")
	}
	assertInstallFixture(t, path, existing)
}

func TestUninstallPurgeRejectsWrongShapedClaudeHooks(t *testing.T) {
	for _, invalid := range []string{`null`, `{"hooks":"not an object"}`, `{"hooks":{"PreToolUse":"not an array"}}`, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":"not an array"}]}}`} {
		t.Run(invalid, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			t.Setenv("USERPROFILE", root)
			t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
			fuseHome := filepath.Join(root, "fuse")
			t.Setenv("FUSE_HOME", fuseHome)
			if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(fuseHome, 0o700); err != nil {
				t.Fatal(err)
			}
			settings := filepath.Join(root, ".claude", "settings.json")
			writeInstallFixture(t, settings, invalid)
			marker := filepath.Join(fuseHome, "fixture-state")
			writeInstallFixture(t, marker, "keep")
			previous := uninstallPurge
			uninstallPurge = true
			t.Cleanup(func() { uninstallPurge = previous })
			if err := uninstallCmd.RunE(uninstallCmd, nil); err == nil {
				t.Error("unverified hook cleanup must fail")
			}
			assertInstallFixture(t, marker, "keep")
			assertInstallFixture(t, settings, invalid)
		})
	}
}

func TestUninstallClaudePreservesUnrelatedEmptyMatcher(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	dir := filepath.Join(root, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	const unrelatedOnly = `{"hooks":{"PreToolUse":[{"matcher":"Read","hooks":[],"metadata":"keep"}]}}`
	writeInstallFixture(t, settings, unrelatedOnly)
	if err := uninstallClaude(); err != nil {
		t.Fatal(err)
	}
	assertInstallFixture(t, settings, unrelatedOnly)
	const mixed = `{"hooks":{"PreToolUse":[{"matcher":"Read","hooks":[],"metadata":"keep"},{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate"}]}]}}`
	writeInstallFixture(t, settings, mixed)
	if err := uninstallClaude(); err != nil {
		t.Fatal(err)
	}
	got, err := readJSONFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	entries := got["hooks"].(map[string]interface{})["PreToolUse"].([]interface{})
	if len(entries) != 1 {
		t.Fatalf("unrelated empty matcher was lost: %+v", entries)
	}
	entry := entries[0].(map[string]interface{})
	if entry["matcher"] != "Read" || entry["metadata"] != "keep" || len(entry["hooks"].([]interface{})) != 0 {
		t.Fatalf("unrelated matcher changed: %+v", entry)
	}
}

func TestUninstallPurgeRefusesOperationLockAncestors(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("FUSE_HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	marker := filepath.Join(root, "fixture-state")
	writeInstallFixture(t, marker, "keep")
	previous := uninstallPurge
	uninstallPurge = true
	t.Cleanup(func() { uninstallPurge = previous })
	if err := uninstallCmd.RunE(uninstallCmd, nil); err == nil {
		t.Error("purge containing the persistent operation lock should fail")
	}
	assertInstallFixture(t, marker, "keep")
}

func TestPurgeGuardResolvesSymlinkBeforeParent(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	deep := filepath.Join(home, "deep")
	other := filepath.Join(root, "other")
	for _, dir := range []string{deep, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(other, "fixture-link")
	if err := os.Symlink(deep, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	// Join would erase the link-parent sequence before checking its target.
	base := link + string(os.PathSeparator) + ".."
	if err := validatePurgeOutsideOperationLock(base, home, filepath.Join(home, ".fuse-operation.lock")); err == nil {
		t.Fatal("symlink-parent path can contain the operation lock")
	}
}

func TestDoctorCodexUnderstandsInstalledCRLFSettings(t *testing.T) {
	for _, native := range []bool{false, true} {
		name := "fallback"
		if native {
			name = "native"
		}
		t.Run(name, func(t *testing.T) {
			dir := isolatedCodexInstall(t, native)
			path := filepath.Join(dir, "config.toml")
			const existing = "# fixture\r\n[features] # retained comment\r\n  shell_tool = true\r\n  codex_hooks = false\r\n  fixture = true\r\n"
			writeInstallFixture(t, path, existing)
			if err := installCodexWithProfile(""); err != nil {
				t.Fatal(err)
			}
			got := checkCodexSecurityPosture()
			if got.status != "PASS" {
				t.Fatalf("valid installed settings reported %s: %s", got.status, got.detail)
			}
		})
	}
}

func TestDoctorCodexRejectsMalformedTOML(t *testing.T) {
	dir := isolatedCodexInstall(t, true)
	path := filepath.Join(dir, "config.toml")
	hooksPath := filepath.Join(dir, "hooks.json")
	const malformed = "[features]\ncodex_hooks = true\n[invalid\n"
	writeInstallFixture(t, path, malformed)
	hooks, err := mergeCodexHooksJSON(nil)
	if err != nil {
		t.Fatal(err)
	}
	writeInstallFixture(t, hooksPath, string(hooks))
	got := checkCodexSecurityPosture()
	if got.status == "PASS" || !strings.Contains(got.detail, "invalid Codex TOML") {
		t.Fatalf("malformed settings incorrectly accepted: %+v", got)
	}
}

func TestDoctorCodexRejectsInvalidNativeHook(t *testing.T) {
	for _, body := range []string{
		`{"type":"prompt","command":"FUSE_HOOK_AGENT=codex fuse hook evaluate","timeout":300}`,
		`{"type":"command","command":"FUSE_HOOK_AGENT=codex fuse hook evaluate","timeout":1}`,
		`{"type":"command","command":"fuse hook evaluate","timeout":300}`,
		`{"type":"command","command":"FUSE_HOOK_AGENT=codex fuse hook evaluate"}`,
	} {
		t.Run(body, func(t *testing.T) {
			dir := isolatedCodexInstall(t, true)
			writeInstallFixture(t, filepath.Join(dir, "config.toml"), "[features]\ncodex_hooks = true\n")
			writeInstallFixture(t, filepath.Join(dir, "hooks.json"), `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[`+body+`] }]}}`)
			got := checkCodexSecurityPosture()
			if got.status != "WARN" {
				t.Fatalf("invalid hook reported %s: %s", got.status, got.detail)
			}
		})
	}
}

func TestAtomicInstallFileRejectsInvalidTargetAndMissingParent(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "fixture-directory")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeInstallFile(directory, []byte("fixture")); err == nil {
		t.Fatal("directory replaced")
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		t.Fatalf("directory lost: %v", err)
	}
	missing := filepath.Join(root, "absent", "settings.json")
	if err := writeInstallFile(missing, []byte("fixture")); err == nil {
		t.Fatal("missing parent accepted")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("unexpected target: %v", err)
	}
}

func TestInstallerLockReportsUnavailablePaths(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "not-directory")
	writeInstallFixture(t, file, "keep")
	if lock, err := acquireInstallDirectoryLock(file, true); err == nil {
		_ = lock.Close()
		t.Fatal("lock created inside regular file")
	}
	missing := filepath.Join(root, "missing")
	if lock, err := acquireInstallDirectoryLock(missing, false); err == nil {
		_ = lock.Close()
		t.Fatal("noncreating lock accepted absent dir")
	}
	if lock, err := acquireInstallLockFile(filepath.Join(missing, ".fuse-install.lock")); err == nil {
		_ = lock.Close()
		t.Fatal("lock file created despite absent parent")
	}
	t.Setenv("HOME", missing)
	t.Setenv("USERPROFILE", missing)
	if lock, err := acquireInstallOperationLock(""); err == nil {
		_ = lock.Close()
		t.Fatal("operation lock accepted absent user home")
	}
	assertInstallFixture(t, file, "keep")
}

func TestPurgeGuardRefusesUnresolvableSymlink(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "loop")
	if err := os.Symlink(link, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if err := validatePurgeOutsideOperationLock(link, root, filepath.Join(root, ".fuse-operation.lock")); err == nil {
		t.Fatal("unresolvable purge path accepted")
	}
}

func TestInstallCodexStateDBFailurePreservesBothFiles(t *testing.T) {
	for _, native := range []bool{false, true} {
		name := "fallback"
		if native {
			name = "native"
		}
		t.Run(name, func(t *testing.T) {
			dir := isolatedCodexInstall(t, native)
			path := filepath.Join(dir, "config.toml")
			hooksPath := filepath.Join(dir, "hooks.json")
			const existing = "[features]\nfixture = true\n"
			const hooks = `{"hooks":{"PreToolUse":[]}}`
			writeInstallFixture(t, path, existing)
			writeInstallFixture(t, hooksPath, hooks)
			if err := os.MkdirAll(config.DBPath(), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := installCodexWithProfile(""); err == nil {
				t.Fatal("unusable state DB accepted")
			}
			assertInstallFixture(t, path, existing)
			assertInstallFixture(t, hooksPath, hooks)
		})
	}
}

func TestUninstallPurgePreservesStateOnCodexCleanupFailure(t *testing.T) {
	dir := isolatedCodexInstall(t, true)
	path := filepath.Join(dir, "config.toml")
	const malformed = "[features\nfixture = true\n"
	writeInstallFixture(t, path, malformed)
	if err := os.MkdirAll(config.BaseDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(config.BaseDir(), "fixture-state")
	writeInstallFixture(t, marker, "keep")
	if err := runUninstall(true); err == nil || !strings.Contains(err.Error(), "Codex") {
		t.Fatalf("expected cleanup failure: %v", err)
	}
	assertInstallFixture(t, path, malformed)
	assertInstallFixture(t, marker, "keep")
}

func TestUninstallCodexRejectsMalformedHookContainer(t *testing.T) {
	dir := isolatedCodexInstall(t, true)
	path := filepath.Join(dir, "config.toml")
	hooksPath := filepath.Join(dir, "hooks.json")
	const existing = "[features]\ncodex_hooks = true\n"
	const malformed = `{"hooks":{"PreToolUse":"fixture"}}`
	writeInstallFixture(t, path, existing)
	writeInstallFixture(t, hooksPath, malformed)
	if err := uninstallCodex(); err == nil {
		t.Fatal("malformed hook structure accepted")
	}
	assertInstallFixture(t, path, existing)
	assertInstallFixture(t, hooksPath, malformed)
}

func TestUninstallCodexRejectsUneditableOwnedDottedServer(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	path := filepath.Join(dir, "config.toml")
	const existing = "features.shell_tool = false\nmcp_servers.fuse-shell.command = \"fuse\"\nmcp_servers.fuse-shell.args = [\"proxy\", \"codex-shell\"]\n"
	writeInstallFixture(t, path, existing)
	if err := uninstallCodex(); err == nil {
		t.Fatal("uneditable representation accepted without removing owned server")
	}
	assertInstallFixture(t, path, existing)
}

func TestUninstallClaudeRejectsSymlinkedSettings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	dir := filepath.Join(root, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "target.json")
	const original = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate"}]}]}}`
	writeInstallFixture(t, target, original)
	if err := os.Symlink(target, filepath.Join(dir, "settings.json")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if err := uninstallClaude(); err == nil {
		t.Fatal("symlinked settings accepted")
	}
	assertInstallFixture(t, target, original)
}

func TestCodexOperationsPreserveUnrelatedNaN(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	path := filepath.Join(dir, "config.toml")
	const existing = "[meta]\nscore = nan\nvalues = [nan, 1.0]\n[[meta.items]]\nscore = nan\n"
	writeInstallFixture(t, path, existing)
	if err := uninstallCodex(); err != nil {
		t.Fatalf("unchanged valid TOML rejected: %v", err)
	}
	assertInstallFixture(t, path, existing)
	if err := installCodexWithProfile(""); err != nil {
		t.Fatalf("valid unrelated NaN prevented install: %v", err)
	}
	if err := installCodexWithProfile(""); err != nil {
		t.Fatalf("valid unrelated NaN prevented reinstall: %v", err)
	}
	if err := uninstallCodex(); err != nil {
		t.Fatalf("valid unrelated NaN prevented uninstall: %v", err)
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(actual), "values = [nan, 1.0]") {
		t.Fatalf("unrelated data lost: %s", actual)
	}
	if err := validateCodexConfigUpdate(existing, strings.Replace(existing, "score = nan", "score = 1.0", 1), codexConfigRemove); err == nil {
		t.Fatal("real change to unrelated NaN accepted")
	}
}

func TestCodexInstallReusesSameStateDirectoryLock(t *testing.T) {
	for _, linked := range []bool{false, true} {
		name := "same directory"
		if linked {
			name = "symlink alias"
		}
		t.Run(name, func(t *testing.T) {
			isolatedCodexInstall(t, false)
			if err := config.EnsureDirectories(); err != nil {
				t.Fatal(err)
			}
			dir := config.ConfigDir()
			if linked {
				alias := filepath.Join(t.TempDir(), "codex")
				if err := os.Symlink(dir, alias); err != nil {
					t.Skipf("symlink creation unavailable: %v", err)
				}
				dir = alias
			}
			t.Setenv("CODEX_HOME", dir)
			if err := installCodexWithProfile(""); err != nil {
				t.Fatalf("same directory lock deadlocked: %v", err)
			}
			if _, err := os.Stat(filepath.Join(config.ConfigDir(), "config.toml")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(config.DBPath()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCodexFallbackRejectsUnusableOwnedServer(t *testing.T) {
	for _, tc := range []struct{ setting, want string }{
		{"enabled = false", "enabled"},
		{`enabled = "invalid"`, "enabled"},
		{`enabled_tools = "run_command"`, "enabled_tools"},
		{`disabled_tools = [1]`, "disabled_tools"},
		{"enabled_tools = []", "enabled_tools"},
		{`enabled_tools = ["fixture-other"]`, "enabled_tools"},
		{`disabled_tools = ["run_command"]`, "disabled_tools"},
		{`enabled_tools = ["run_command"]\ndisabled_tools = ["run_command"]`, "disabled_tools"},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			dir := isolatedCodexInstall(t, false)
			path := filepath.Join(dir, "config.toml")
			hooksPath := filepath.Join(dir, "hooks.json")
			existing := "[features]\nshell_tool = true\n[mcp_servers.fuse-shell]\ncommand = \"fuse\"\nargs = [\"proxy\", \"codex-shell\"]\n" + strings.ReplaceAll(tc.setting, `\n`, "\n") + "\n"
			const hooks = `{"hooks":{"PreToolUse":[]}}`
			writeInstallFixture(t, path, existing)
			writeInstallFixture(t, hooksPath, hooks)
			if err := installCodexWithProfile(""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("unusable fallback not rejected: %v", err)
			}
			assertInstallFixture(t, path, existing)
			assertInstallFixture(t, hooksPath, hooks)
			writeInstallFixture(t, path, strings.Replace(existing, "shell_tool = true", "shell_tool = false", 1))
			got := checkCodexSecurityPosture()
			if got.status != "WARN" || !strings.Contains(got.detail, tc.want) {
				t.Fatalf("unusable registered fallback not warned: %+v", got)
			}
		})
	}
}

func TestCodexFallbackPreservesUsableFilters(t *testing.T) {
	dir := isolatedCodexInstall(t, false)
	path := filepath.Join(dir, "config.toml")
	const existing = "[features]\nshell_tool = true\n[mcp_servers.fuse-shell]\ncommand = \"fuse\"\nargs = [\"proxy\", \"codex-shell\"]\nenabled = true\nenabled_tools = [\"run_command\"]\ndisabled_tools = [\"fixture-other\"]\n"
	writeInstallFixture(t, path, existing)
	if err := installCodexWithProfile(""); err != nil {
		t.Fatal(err)
	}
	got := checkCodexSecurityPosture()
	if got.status != "PASS" {
		t.Fatalf("usable filtered server incorrectly rejected: %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`enabled_tools = ["run_command"]`, `disabled_tools = ["fixture-other"]`, `enabled = true`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("unrelated filter changed: %s", data)
		}
	}
}
