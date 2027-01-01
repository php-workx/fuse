package cli

import (
	"context"
	"encoding/json"
	"os"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/monitor"
)

const maxHostInventoryBytes = 1 << 20

// Inspect only the bounded regular configuration files used by doctor. Never
// launch the host, modify settings, or return any raw parser error to the web.
func readWebInventory(ctx context.Context, claudePath, codexPath string, cfg *config.Config) monitor.IntegrationInventory {
	result := monitor.UnknownInventory()
	if ctx.Err() != nil {
		return result
	}
	result.Claude = readClaudeInventory(claudePath)
	if ctx.Err() != nil {
		return result
	}
	result.Codex = readCodexInventory(codexPath)
	if cfg == nil {
		result.MCP.State = "invalid"
	} else {
		result.MCP.ProxyCount = len(cfg.MCPProxies)
		result.MCP.State = "unconfigured"
		if result.MCP.ProxyCount > 0 {
			result.MCP.State = "configured"
		}
	}
	return result
}

func readInventoryFile(path string) ([]byte, string) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, "missing"
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, "unavailable"
	}
	data, _, _, err := config.ReadBoundedFile(path, maxHostInventoryBytes)
	if err != nil {
		return nil, "unavailable"
	}
	return data, ""
}

func readClaudeInventory(path string) monitor.ClaudeInventory {
	data, state := readInventoryFile(path)
	result := monitor.ClaudeInventory{State: state}
	if state != "" {
		return result
	}
	var settings map[string]interface{}
	if err := json.Unmarshal(data, &settings); err != nil || validateClaudeHookSettings(settings) != nil {
		result.State = "invalid"
		return result
	}
	if disabled, present := settings["disableAllHooks"]; present && disabled != false {
		result.State = "disabled"
		return result
	}
	matchers := configuredFuseMatchers(settings)
	result.Bash = matchers["Bash"]
	result.MCP = matchers["mcp__.*"]
	for _, matcher := range []string{"Read", "Write", "Edit", "MultiEdit"} {
		if matchers[matcher] {
			result.NativeFiles++
		}
	}
	result.SkillShell = hasOwnedSkillHook(settings)
	result.NativeSearch = matchers[claudeSearchMatcher]
	if result.Bash || result.MCP || result.NativeFiles > 0 || result.SkillShell || result.NativeSearch {
		result.State = "partial"
		result.FailureBlocking = claudeFailureBlockingConfigured(settings)
		if result.Bash && result.MCP && result.FailureBlocking {
			result.State = "configured"
		}
	} else {
		result.State = "unconfigured"
	}
	return result
}

func readCodexInventory(path string) monitor.CodexInventory {
	data, state := readInventoryFile(path)
	result := monitor.CodexInventory{State: state, Mode: "unknown"}
	if state != "" {
		return result
	}
	doc, err := parseCodexConfig(string(data))
	if err != nil {
		result.State = "invalid"
		return result
	}
	if codexNativeHooksEnabled(doc) {
		hooks, hookState := readInventoryFile(codexHooksPathFromConfig(path))
		if hookState == "" {
			var settings map[string]interface{}
			if json.Unmarshal(hooks, &settings) == nil && validateHookSettings(settings) == nil && len(codexNativeHookWarnings(hooks)) == 0 {
				return monitor.CodexInventory{State: "configured", Mode: "native"}
			}
		}
		result.State = "partial"
		result.Mode = "native"
	} else {
		result.State = "unconfigured"
	}
	if len(codexSecurityWarnings(doc)) == 0 {
		return monitor.CodexInventory{State: "configured", Mode: "fallback"}
	}
	return result
}
