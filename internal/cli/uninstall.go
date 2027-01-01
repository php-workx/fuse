package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/config"
)

var uninstallPurge bool

var uninstallCmd = &cobra.Command{
	Use:     "uninstall",
	Short:   "Remove fuse hooks and optionally purge all data",
	GroupID: groupSetup,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runUninstall(uninstallPurge)
	},
}

func runUninstall(purge bool) error {
	var baseDir string
	if purge {
		baseDir = config.BaseDir()
	}
	operationLock, err := acquireInstallOperationLock(baseDir)
	if err != nil {
		return err
	}
	defer func() { _ = operationLock.Close() }()
	if err := uninstallAgentIntegrations(); err != nil {
		return err
	}
	if purge {
		if err := os.RemoveAll(baseDir); err != nil {
			return fmt.Errorf("removing %s: %w", baseDir, err)
		}
		fmt.Printf("Removed %s\n", baseDir)
	}
	fmt.Println("fuse has been uninstalled.")
	return nil
}

// Try both integrations, but do not claim a successful uninstall or purge the
// enforcement state while any agent hook may remain active.
func uninstallAgentIntegrations() error {
	var failures []error
	if err := uninstallClaude(); err != nil {
		failures = append(failures, fmt.Errorf("could not clean Claude Code settings: %w", err))
	}
	if err := uninstallCodex(); err != nil {
		failures = append(failures, fmt.Errorf("could not clean Codex config: %w", err))
	}
	return errors.Join(failures...)
}

func init() {
	uninstallCmd.Flags().BoolVar(&uninstallPurge, "purge", false, "Also remove ~/.fuse/ directory entirely")
	rootCmd.AddCommand(uninstallCmd)
}

// uninstallClaude removes fuse hook entries from Claude Code's settings.json.
func uninstallClaude() error {
	settingsPath := claudeSettingsPath()
	if err := rejectSymlinkedClaudeSettingsPath(settingsPath); err != nil {
		return err
	}
	lock, err := acquireInstallDirectoryLock(filepath.Dir(settingsPath), false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if _, validationErr := installFileMode(settingsPath); validationErr != nil {
		return validationErr
	}
	settings, err := readJSONFile(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Nothing to clean.
		}
		return fmt.Errorf("reading %s: %w", settingsPath, err)
	}

	if validationErr := validateClaudeHookSettings(settings); validationErr != nil {
		return fmt.Errorf("invalid %s: %w", settingsPath, validationErr)
	}
	modified := removeFuseHook(settings)
	if removeFuseHookEvent(settings, claudeSkillEvent) {
		modified = true
	}
	if modified {
		if err := writeJSONFile(settingsPath, settings); err != nil {
			return fmt.Errorf("writing %s: %w", settingsPath, err)
		}
		fmt.Printf("Removed fuse hook from %s\n", settingsPath)
	}

	return nil
}

// removeFuseHook removes fuse hook entries from a settings map.
// Returns true if any modifications were made.
func removeFuseHook(settings map[string]interface{}) bool {
	return removeFuseHookEvent(settings, "PreToolUse")
}

func removeFuseHookEvent(settings map[string]interface{}, event string) bool {
	hooksObj, ok := settings["hooks"].(map[string]interface{})
	if !ok {
		return false
	}

	preToolUse, ok := hooksObj[event].([]interface{})
	if !ok {
		return false
	}

	modified := false
	var cleaned []interface{}

	for _, entry := range preToolUse {
		kept, wasModified := cleanMatcherEntry(entry)
		if wasModified {
			modified = true
		}
		if kept != nil {
			cleaned = append(cleaned, kept)
		}
	}

	if modified {
		if len(cleaned) > 0 {
			hooksObj[event] = cleaned
		} else {
			delete(hooksObj, event)
		}
	}

	return modified
}

// extractPreToolUse retrieves the PreToolUse array from the hooks object.
func extractPreToolUse(hooksObj map[string]interface{}) ([]interface{}, bool) {
	preToolUseRaw, ok := hooksObj["PreToolUse"]
	if !ok {
		return nil, false
	}
	preToolUse, ok := preToolUseRaw.([]interface{})
	return preToolUse, ok
}

// cleanMatcherEntry processes a single PreToolUse matcher entry, removing
// fuse hooks. Returns the cleaned entry (nil if dropped) and whether it was modified.
func cleanMatcherEntry(entry interface{}) (interface{}, bool) {
	entryMap, ok := entry.(map[string]interface{})
	if !ok {
		return entry, false
	}

	hooks, ok := extractHooksArray(entryMap)
	if !ok {
		return entry, false
	}

	remainingHooks, removed := filterFuseHooks(hooks)
	if !removed {
		return entry, false
	}
	if len(remainingHooks) > 0 {
		entryMap["hooks"] = remainingHooks
		return entryMap, true
	}
	// Drop the entire matcher entry since it has no hooks left.
	return nil, true
}

// extractHooksArray retrieves the hooks array from a matcher entry map.
func extractHooksArray(entryMap map[string]interface{}) ([]interface{}, bool) {
	hooksRaw, ok := entryMap["hooks"]
	if !ok {
		return nil, false
	}
	hooks, ok := hooksRaw.([]interface{})
	return hooks, ok
}

// filterFuseHooks filters out fuse hook commands from a hooks array.
// Returns the remaining hooks and whether any were removed.
func filterFuseHooks(hooks []interface{}) ([]interface{}, bool) {
	var remaining []interface{}
	removed := false
	for _, h := range hooks {
		hMap, ok := h.(map[string]interface{})
		if !ok {
			remaining = append(remaining, h)
			continue
		}
		cmd, _ := hMap["command"].(string)
		if isFuseHookCommand(cmd) {
			removed = true
			continue
		}
		remaining = append(remaining, h)
	}
	return remaining, removed
}

func isFuseHookCommand(cmd string) bool {
	return cmd == fuseHookCommand || cmd == codexFuseHookCommand
}

func uninstallCodex() error {
	configPath := codexConfigPath()
	if err := rejectSymlinkedCodexConfigPath(configPath); err != nil {
		return err
	}
	lock, err := acquireInstallDirectoryLock(filepath.Dir(configPath), false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if validationErr := validateCodexInstallFiles(configPath); validationErr != nil {
		return validationErr
	}
	hooksPath := codexHooksPathFromConfig(configPath)
	cleanedHooks, modified, err := prepareCodexHookRemoval(hooksPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
	} else {
		cleaned := removeCodexIntegration(string(data))
		if validationErr := validateCodexConfigUpdate(string(data), cleaned, codexConfigRemove); validationErr != nil {
			return validationErr
		}
		if cleaned != string(data) {
			if err := writeInstallFile(configPath, []byte(cleaned)); err != nil {
				return err
			}
		}
	}
	if modified {
		return writeInstallFile(hooksPath, cleanedHooks)
	}
	return nil
}

func prepareCodexHookRemoval(hooksPath string) ([]byte, bool, error) {
	hooksData, err := os.ReadFile(hooksPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	cleanedHooks, modified, err := removeCodexHooksJSON(hooksData)
	if err != nil {
		return nil, false, fmt.Errorf("cleaning %s: %w", hooksPath, err)
	}
	return cleanedHooks, modified, nil
}

func removeCodexHooksJSON(existing []byte) ([]byte, bool, error) {
	var settings map[string]interface{}
	if err := json.Unmarshal(existing, &settings); err != nil {
		return nil, false, err
	}
	if err := validateHookSettings(settings); err != nil {
		return nil, false, err
	}
	modified := removeFuseHook(settings)
	if !modified {
		return existing, false, nil
	}
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

func removeCodexIntegration(existing string) string {
	doc, err := parseCodexConfig(existing)
	if err != nil {
		return existing
	}
	if _, owned := codexFallbackOwnership(doc); !owned {
		return existing
	}
	fuseShellSectionRe := regexp.MustCompile(`(?m)^[ \t]*\[mcp_servers\.fuse-shell(?:\]|\.)`)
	removed := false
	for {
		loc := fuseShellSectionRe.FindStringIndex(existing)
		if loc == nil {
			break
		}
		end := nextTOMLSectionBoundary(existing, loc[1])
		existing = existing[:loc[0]] + existing[end:]
		removed = true
	}
	// Do not remove a standalone shell_tool preference: only a Fuse fallback
	// registration is evidence that the installer owned this override.
	if !removed {
		return existing
	}
	if loc := regexp.MustCompile(codexFeaturesHeader).FindStringIndex(existing); loc != nil {
		end := nextTOMLSectionBoundary(existing, loc[1])
		assignment := regexp.MustCompile(`(?m)^[ \t]*shell_tool[ \t]*=[ \t]*false[ \t]*(?:#[^\r\n]*)?\r?$`)
		existing = existing[:loc[0]] + assignment.ReplaceAllString(existing[loc[0]:end], "") + existing[end:]
	}
	return existing
}
