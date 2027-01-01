package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
)

func TestWebInventoryConfiguredWithoutCertificationOrPrivateData(t *testing.T) {
	dir := t.TempDir()
	claude := filepath.Join(dir, "settings.json")
	codex := filepath.Join(dir, "config.toml")
	hooks := codexHooksPathFromConfig(codex)
	// Fixture is a configured pair of supported synchronous tools, no host execution.
	data := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate","timeout":30,"onFailure":"block"}]},{"matcher":"mcp__.*","hooks":[{"type":"command","command":"fuse hook evaluate","timeout":30,"onFailure":"block"}]}]},"env":{"TOKEN":"PRIVATE_FIXTURE"}}`
	if err := os.WriteFile(claude, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex, []byte("[features]\nhooks = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	native := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"FUSE_HOOK_AGENT=codex fuse hook evaluate","timeout":30}]}]}}`
	if err := os.WriteFile(hooks, []byte(native), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.MCPProxies = []config.MCPProxy{{Name: "PRIVATE_PROXY", Command: "PRIVATE_COMMAND", Env: map[string]string{"TOKEN": "PRIVATE_FIXTURE"}}}
	inventory := readWebInventory(context.Background(), claude, codex, cfg)
	if inventory.Claude.State != "configured" || !inventory.Claude.Bash || !inventory.Claude.MCP || !inventory.Claude.FailureBlocking {
		t.Fatalf("unexpected Claude posture: %+v", inventory.Claude)
	}
	if inventory.Codex.State != "configured" || inventory.Codex.Mode != "native" {
		t.Fatalf("unexpected Codex posture: %+v", inventory.Codex)
	}
	if inventory.MCP.State != "configured" || inventory.MCP.ProxyCount != 1 {
		t.Fatalf("unexpected MCP posture: %+v", inventory.MCP)
	}
	body, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "PRIVATE") || strings.Contains(string(body), dir) {
		t.Fatalf("private value escaped: %s", body)
	}
	if inventory.LiveCertification != "unverified" {
		t.Fatalf("configuration misrepresented: %+v", inventory)
	}
}

func TestWebInventoryMissingMalformedAndOversized(t *testing.T) {
	dir := t.TempDir()
	claude := filepath.Join(dir, "settings.json")
	codex := filepath.Join(dir, "config.toml")
	inventory := readWebInventory(context.Background(), claude, codex, nil)
	if inventory.Claude.State != "missing" || inventory.Codex.State != "missing" || inventory.MCP.State != "invalid" {
		t.Fatalf("unexpected missing: %+v", inventory)
	}
	if err := os.WriteFile(claude, []byte(`{"hooks":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex, []byte(strings.Repeat("x", maxHostInventoryBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	inventory = readWebInventory(context.Background(), claude, codex, config.DefaultConfig())
	if inventory.Claude.State != "invalid" || inventory.Codex.State != "unavailable" || inventory.MCP.State != "unconfigured" {
		t.Fatalf("unexpected invalid: %+v", inventory)
	}
}

func TestWebInventoryCodexFallbackAndDisabledClaude(t *testing.T) {
	dir := t.TempDir()
	claude := filepath.Join(dir, "settings.json")
	codex := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(claude, []byte(`{"disableAllHooks":true,"hooks":{"PreToolUse":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback := "[features]\nshell_tool=false\n[mcp_servers.fuse-shell]\ncommand=\"fuse\"\nargs=[\"proxy\",\"codex-shell\"]\n"
	if err := os.WriteFile(codex, []byte(fallback), 0o600); err != nil {
		t.Fatal(err)
	}
	inventory := readWebInventory(context.Background(), claude, codex, config.DefaultConfig())
	if inventory.Claude.State != "disabled" || inventory.Codex.State != "configured" || inventory.Codex.Mode != "fallback" {
		t.Fatalf("unexpected posture: %+v", inventory)
	}
}

func TestWebInventoryPartialAndUnconfiguredDoNotClaimProtection(t *testing.T) {
	dir := t.TempDir()
	claude := filepath.Join(dir, "settings.json")
	codex := filepath.Join(dir, "config.toml")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(claude, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate","timeout":30}]}]}}`)
	write(codex, "[features]\nhooks=true\n")
	cfg := config.DefaultConfig()
	inventory := readWebInventory(context.Background(), claude, codex, cfg)
	if inventory.Claude.State != "partial" || !inventory.Claude.Bash || inventory.Claude.FailureBlocking || inventory.Codex.State != "partial" || inventory.Codex.Mode != "native" {
		t.Fatalf("misrepresented partial: %+v", inventory)
	}
	write(claude, `{"hooks":{"PreToolUse":[]}}`)
	write(codex, "[features]\nhooks=false\n")
	inventory = readWebInventory(context.Background(), claude, codex, cfg)
	if inventory.Claude.State != "unconfigured" || inventory.Codex.State != "unconfigured" {
		t.Fatalf("misrepresented unconfigured: %+v", inventory)
	}
	write(codex, "[features\n")
	inventory = readWebInventory(context.Background(), dir, codex, cfg)
	if inventory.Claude.State != "unavailable" || inventory.Codex.State != "invalid" {
		t.Fatalf("invalid state %+v", inventory)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if inventory = readWebInventory(ctx, claude, codex, cfg); inventory.Claude.State != "unavailable" || inventory.Codex.State != "unavailable" {
		t.Fatalf("canceled still inspected: %+v", inventory)
	}
}
