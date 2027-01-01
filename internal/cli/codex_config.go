package cli

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

type codexConfigAction int

const (
	codexConfigNative codexConfigAction = iota
	codexConfigFallback
	codexConfigRemove
)

const codexFallbackServerName = "fuse-shell"

type codexConfigDocument map[string]interface{}

func parseCodexConfig(text string) (codexConfigDocument, error) {
	doc := make(codexConfigDocument)
	if _, err := toml.Decode(text, &doc); err != nil {
		return nil, fmt.Errorf("invalid Codex TOML: %w", err)
	}
	return doc, nil
}

// Only the installer-generated command and argument vector establish
// ownership. A user-configured server that happens to be named fuse-shell
// must not be overwritten or removed.
func codexFallbackOwnership(doc codexConfigDocument) (present, owned bool) {
	servers, _ := doc["mcp_servers"].(map[string]interface{})
	raw, present := servers[codexFallbackServerName]
	if !present {
		return false, false
	}
	entry, ok := raw.(map[string]interface{})
	if !ok {
		return true, false
	}
	return true, entry["command"] == "fuse" && codexFallbackArgsExpected(entry["args"])
}

func codexFallbackArgsExpected(value interface{}) bool {
	args, ok := value.([]interface{})
	return ok && reflect.DeepEqual(args, []interface{}{"proxy", "codex-shell"})
}

func codexConfigTable(doc codexConfigDocument, name string) (map[string]interface{}, error) {
	if raw, present := doc[name]; present {
		table, ok := raw.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("invalid Codex %s: expected a table", name)
		}
		return table, nil
	}
	table := make(map[string]interface{})
	doc[name] = table
	return table, nil
}

func expectedCodexConfig(doc codexConfigDocument, action codexConfigAction) error {
	present, owned := codexFallbackOwnership(doc)
	if action == codexConfigFallback {
		if present && !owned {
			return fmt.Errorf("existing Codex MCP server fuse-shell is not managed by Fuse")
		}
		servers, err := codexConfigTable(doc, "mcp_servers")
		if err != nil {
			return err
		}
		if owned {
			server := servers[codexFallbackServerName].(map[string]interface{})
			if warnings := codexFallbackAvailabilityWarnings(server); len(warnings) > 0 {
				return fmt.Errorf("existing Codex fallback cannot expose run_command: %s", strings.Join(warnings, "; "))
			}
		}
		if !present {
			servers[codexFallbackServerName] = map[string]interface{}{"command": "fuse", "args": []interface{}{"proxy", "codex-shell"}}
		}
		features, err := codexConfigTable(doc, "features")
		if err != nil {
			return err
		}
		features["shell_tool"] = false
		return nil
	}
	if owned {
		servers := doc["mcp_servers"].(map[string]interface{})
		delete(servers, codexFallbackServerName)
		if features, ok := doc["features"].(map[string]interface{}); ok && features["shell_tool"] == false {
			delete(features, "shell_tool")
		}
	}
	if action == codexConfigNative {
		if codexManagedHooksOnly(doc) {
			return fmt.Errorf("codex allows managed hooks only; local native hook cannot be relied on")
		}
		features, err := codexConfigTable(doc, "features")
		if err != nil {
			return err
		}
		if _, canonical := features["hooks"]; canonical {
			features["hooks"] = true
		}
		features["codex_hooks"] = true
	}
	return nil
}

// Compare parsed semantic documents rather than trusting our narrow textual
// edits. This keeps unrelated values (including multiline strings, dotted
// keys and nested tables) intact. A representation the editor cannot safely
// update is rejected before either agent file is written.
func validateCodexConfigUpdate(existing, updated string, action codexConfigAction) error {
	expected, err := parseCodexConfig(existing)
	if err != nil {
		return err
	}
	_, owned := codexFallbackOwnership(expected)
	if expectationErr := expectedCodexConfig(expected, action); expectationErr != nil {
		return expectationErr
	}
	actual, err := parseCodexConfig(updated)
	if err != nil {
		return err
	}
	if owned && action != codexConfigFallback {
		// Removing the last implicitly created server table can leave its
		// parent either absent or explicitly empty, depending on original text.
		normalizeRemovedServerTable(expected)
		normalizeRemovedServerTable(actual)
	}
	if !cmp.Equal(expected, actual, cmpopts.EquateNaNs(), cmp.Comparer(func(a, b time.Time) bool { return reflect.DeepEqual(a, b) })) {
		return fmt.Errorf("proposed Codex TOML update would change unrelated settings; edit the integration manually")
	}
	return nil
}

func normalizeRemovedServerTable(doc codexConfigDocument) {
	if table, ok := doc["mcp_servers"].(map[string]interface{}); ok && len(table) == 0 {
		delete(doc, "mcp_servers")
	}
}

// The fallback must expose its sole mediation tool before the built-in shell is disabled.
func codexFallbackAvailabilityWarnings(server map[string]interface{}) []string {
	var warnings []string
	if enabled, exists := server["enabled"]; exists && enabled != true {
		warnings = append(warnings, "mcp_servers.fuse-shell.enabled should be true")
	}
	for _, setting := range []struct {
		key     string
		want    bool
		message string
	}{
		{"enabled_tools", true, "must include run_command"},
		{"disabled_tools", false, "must not include run_command"},
	} {
		if raw, exists := server[setting.key]; exists {
			contains, valid := codexFallbackToolList(raw)
			if !valid || contains != setting.want {
				warnings = append(warnings, "mcp_servers.fuse-shell."+setting.key+" "+setting.message)
			}
		}
	}
	return warnings
}

func codexFallbackToolList(raw interface{}) (contains, valid bool) {
	list, ok := raw.([]interface{})
	if !ok {
		return false, false
	}
	for _, item := range list {
		name, ok := item.(string)
		if !ok {
			return false, false
		}
		contains = contains || name == "run_command"
	}
	return contains, true
}
