package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/config"
)

const (
	codexConfigDir  = ".codex"
	codexConfigFile = "config.toml"

	// fuseHookCommand is the command string used in PreToolUse hook entries.
	fuseHookCommand = "fuse hook evaluate"

	codexFuseHookCommand = "FUSE_HOOK_AGENT=codex " + fuseHookCommand
	claudeSkillEvent     = "PreSkillShellCommand"
	claudeSkillMatcher   = "Bash|PowerShell"
	claudeSearchMatcher  = "Grep|Glob"
)

var detectCodexNativeHooksSupport = defaultDetectCodexNativeHooksSupport

var installCmd = &cobra.Command{
	Use:     "install [claude|codex]",
	Short:   "Install fuse as a hook for an AI coding agent",
	GroupID: groupSetup,
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		target := args[0]
		if installClaudeSecure && target != "claude" {
			return fmt.Errorf("--secure is only supported for the 'claude' target")
		}
		if installClaudeSkillHooks && target != "claude" {
			return fmt.Errorf("--skill-hooks is only supported for the 'claude' target")
		}
		if installClaudeSearchHooks && target != "claude" {
			return fmt.Errorf("--search-hooks is only supported for the 'claude' target")
		}
		return runInstallWithSelectedProfile(cmd, target, claudeInstallOptions{
			secure: installClaudeSecure, skillHooks: installClaudeSkillHooks, searchHooks: installClaudeSearchHooks,
		})
	},
}

var (
	installClaudeSecure      bool
	installClaudeSkillHooks  bool
	installClaudeSearchHooks bool
)

func init() {
	installCmd.Flags().BoolVar(&installClaudeSecure, "secure", false, "merge recommended secure Claude settings during install")
	installCmd.Flags().BoolVar(&installClaudeSkillHooks, "skill-hooks", false,
		"opt in to injected skill command checks (Claude Code >=2.1.332; PowerShell blocked)")
	installCmd.Flags().BoolVar(&installClaudeSearchHooks, "search-hooks", false,
		"opt in to bounded native Grep/Glob checks (broad searches need one-use approval)")
	rootCmd.AddCommand(installCmd)
}

// fuseHookEntry is the hook configuration entry for a single matcher.
type fuseHookEntry struct {
	Type          string `json:"type"`
	Command       string `json:"command"`
	Timeout       int    `json:"timeout"`
	StatusMessage string `json:"statusMessage,omitempty"`
	OnFailure     string `json:"onFailure,omitempty"`
}

// fuseMatcherEntry is a PreToolUse matcher entry.
type fuseMatcherEntry struct {
	Matcher string          `json:"matcher"`
	Hooks   []fuseHookEntry `json:"hooks"`
}

// claudeSettingsPath returns the path to ~/.claude/settings.json.
func claudeSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), ".claude", "settings.json")
	}
	return filepath.Join(home, ".claude", "settings.json")
}

func rejectSymlinkedClaudeSettingsPath(settingsPath string) error {
	// Walk ancestors from settingsPath up to (but not including) the user's
	// home directory. System-level symlinks (e.g., /var -> /private/var on
	// macOS) are normal and should not be flagged.
	homeDir, _ := os.UserHomeDir()
	cleanHome := filepath.Clean(homeDir)
	for candidate := filepath.Clean(settingsPath); ; {
		// Stop at home directory — system paths above it may have normal symlinks.
		if homeDir != "" && candidate == cleanHome {
			break
		}
		next, err := checkAncestorSymlink(candidate)
		if err != nil {
			return err
		}
		if next == "" {
			break
		}
		candidate = next
	}
	return nil
}

// checkAncestorSymlink checks whether a path component is a symlink.
// Returns the parent path to continue walking, or "" to stop.
func checkAncestorSymlink(candidate string) (string, error) {
	info, err := os.Lstat(candidate)
	if err != nil {
		if os.IsNotExist(err) {
			parent := filepath.Dir(candidate)
			if parent == candidate {
				return "", nil
			}
			return parent, nil
		}
		return "", fmt.Errorf("inspect %s: %w", candidate, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing to use symlinked Claude settings path %s", candidate)
	}
	parent := filepath.Dir(candidate)
	if parent == candidate {
		return "", nil
	}
	return parent, nil
}

// installClaude installs fuse as a Claude Code PreToolUse hook.
func installClaude(secure bool) error {
	return installClaudeWithProfile(secure, "")
}

func installClaudeWithProfile(secure bool, profile string) error {
	return installClaudeWithOptions(claudeInstallOptions{secure: secure}, profile)
}

type claudeInstallOptions struct {
	secure, skillHooks, searchHooks bool
}

func installClaudeWithOptions(opts claudeInstallOptions, profile string) error {
	settingsPath := claudeSettingsPath()
	if err := rejectSymlinkedClaudeSettingsPath(settingsPath); err != nil {
		return err
	}

	operationLock, err := acquireInstallOperationLock("")
	if err != nil {
		return err
	}
	defer func() { _ = operationLock.Close() }()
	lock, err := acquireInstallDirectoryLock(filepath.Dir(settingsPath), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	if _, validationErr := installFileMode(settingsPath); validationErr != nil {
		return validationErr
	}
	// Read existing settings or start with empty object.
	settings, err := readJSONFile(settingsPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading %s: %w", settingsPath, err)
	}
	if os.IsNotExist(err) {
		settings = make(map[string]interface{})
	}
	if err := validateClaudeHookSettings(settings); err != nil {
		return fmt.Errorf("invalid %s: %w", settingsPath, err)
	}

	if opts.secure {
		if err := mergeClaudeSecureSettings(settings); err != nil {
			return fmt.Errorf("merge secure Claude settings: %w", err)
		}
	}

	// Merge the fuse hook into settings.
	mergeFuseHook(settings)
	if opts.secure {
		mergeFuseSecureNativeFileHooks(settings)
	}
	opts.skillHooks = opts.skillHooks || hasOwnedSkillHook(settings)
	if opts.skillHooks {
		mergeFuseHookEventMatchers(settings, claudeSkillEvent, []string{claudeSkillMatcher})
	}

	opts.searchHooks = opts.searchHooks || hasOwnedClaudeMatcher(settings, "PreToolUse", claudeSearchMatcher)
	if opts.searchHooks {
		mergeFuseHookMatchers(settings, []string{claudeSearchMatcher})
	}

	if err := prepareFuseInstallState(profile, filepath.Dir(settingsPath)); err != nil {
		return err
	}
	if err := writeJSONFile(settingsPath, settings); err != nil {
		return fmt.Errorf("writing %s: %w", settingsPath, err)
	}

	fmt.Printf("fuse hook installed in %s\n", settingsPath)
	printHookBinaryInfo()
	fmt.Println("Claude Code will now use fuse for command safety checks.")
	fmt.Println("Host failure blocking requires Claude Code v2.1.295 or newer; verify your host version.")
	if opts.skillHooks {
		fmt.Println("Injected skill command hooks require Claude Code v2.1.332 or newer; PowerShell and approval-required skill commands are blocked.")
	}
	if opts.searchHooks {
		fmt.Println("Native search hooks enabled; broad searches require one-use approval or are blocked when scope cannot be verified.")
	}
	return nil
}

// mergeFuseHook adds or updates the fuse hook entries in the settings map.
// It preserves all existing settings and non-fuse hooks.
func mergeFuseHook(settings map[string]interface{}) {
	mergeFuseHookMatchers(settings, []string{"Bash", "mcp__.*"})
}

func mergeFuseSecureNativeFileHooks(settings map[string]interface{}) {
	mergeFuseHookMatchers(settings, []string{"Read", "Write", "Edit", "MultiEdit"})
}

func mergeFuseHookMatchers(settings map[string]interface{}, matchers []string) {
	mergeFuseHookEventMatchers(settings, "PreToolUse", matchers)
}

func mergeFuseHookEventMatchers(settings map[string]interface{}, event string, matchers []string) {
	// Ensure hooks object exists.
	hooksObj, _ := settings["hooks"].(map[string]interface{})
	if hooksObj == nil {
		hooksObj = make(map[string]interface{})
		settings["hooks"] = hooksObj
	}

	// Get or create the PreToolUse array.
	var preToolUse []interface{}
	if existing, ok := hooksObj[event]; ok {
		if arr, ok := existing.([]interface{}); ok {
			preToolUse = arr
		}
	}

	wantedMatchers := make([]fuseMatcherEntry, 0, len(matchers))
	for _, matcher := range matchers {
		wantedMatchers = append(wantedMatchers, fuseMatcherEntry{
			Matcher: matcher,
			Hooks: []fuseHookEntry{
				{Type: "command", Command: fuseHookCommand, Timeout: 300, OnFailure: "block"},
			},
		})
	}

	for _, wanted := range wantedMatchers {
		preToolUse = upsertMatcherEntry(preToolUse, wanted)
	}

	hooksObj[event] = preToolUse
}

// upsertMatcherEntry updates an existing matcher entry or appends a new one.
func upsertMatcherEntry(preToolUse []interface{}, wanted fuseMatcherEntry) []interface{} {
	first := -1
	repaired := false
	for i, entry := range preToolUse {
		entryMap, ok := entry.(map[string]interface{})
		if !ok || entryMap["matcher"] != wanted.Matcher {
			continue
		}
		if first < 0 {
			first = i
		}
		if hasOwnedClaudeHook(entryMap) {
			preToolUse[i] = ensureFuseHookInEntry(entryMap)
			repaired = true
		}
	}
	if repaired {
		return preToolUse
	}
	if first >= 0 {
		preToolUse[first] = ensureFuseHookInEntry(preToolUse[first].(map[string]interface{}))
		return preToolUse
	}
	return append(preToolUse, map[string]interface{}{
		"matcher": wanted.Matcher,
		"hooks":   fuseHooksToInterface(wanted.Hooks),
	})
}

func hasOwnedClaudeHook(entry map[string]interface{}) bool {
	hooks, _ := entry["hooks"].([]interface{})
	for _, raw := range hooks {
		hook, _ := raw.(map[string]interface{})
		if hook["command"] == fuseHookCommand {
			return true
		}
	}
	return false
}

func hasOwnedSkillHook(settings map[string]interface{}) bool {
	return hasOwnedClaudeMatcher(settings, claudeSkillEvent, claudeSkillMatcher)
}

func hasOwnedClaudeMatcher(settings map[string]interface{}, event, matcher string) bool {
	hooks, _ := settings["hooks"].(map[string]interface{})
	entries, _ := hooks[event].([]interface{})
	for _, raw := range entries {
		entry, _ := raw.(map[string]interface{})
		if entry["matcher"] == matcher && hasOwnedClaudeHook(entry) {
			return true
		}
	}
	return false
}

// ensureFuseHookInEntry ensures the "fuse hook evaluate" command is present
// in the hooks array of a matcher entry. Returns the updated entry.
func ensureFuseHookInEntry(entry map[string]interface{}) map[string]interface{} {
	// Settings were validated before merging; a missing hooks field is empty.
	hooks, _ := entry["hooks"].([]interface{})

	// Check if fuse hook already exists.
	found := false
	for _, h := range hooks {
		hMap, ok := h.(map[string]interface{})
		if !ok {
			continue
		}
		cmd, _ := hMap["command"].(string)
		if cmd == fuseHookCommand {
			// Repair failure behavior of the Fuse-owned hook.
			hMap["type"] = "command"
			hMap["timeout"] = float64(300)
			hMap["onFailure"] = "block"
			delete(hMap, "async")
			delete(hMap, "asyncRewake")
			delete(hMap, "if")
			delete(hMap, "args")
			found = true
		}
	}

	if found {
		return entry
	}

	// Not present, add it.
	fuseHook := map[string]interface{}{
		"type":      "command",
		"command":   fuseHookCommand,
		"timeout":   float64(300),
		"onFailure": "block",
	}
	hooks = append(hooks, fuseHook)
	entry["hooks"] = hooks
	return entry
}

// fuseHooksToInterface converts typed hook entries to generic interface slices
// for JSON marshalling.
func fuseHooksToInterface(hooks []fuseHookEntry) []interface{} {
	result := make([]interface{}, len(hooks))
	for i, h := range hooks {
		entry := map[string]interface{}{
			"type":    h.Type,
			"command": h.Command,
			"timeout": float64(h.Timeout),
		}
		if h.OnFailure != "" {
			entry["onFailure"] = h.OnFailure
		}
		if h.StatusMessage != "" {
			entry["statusMessage"] = h.StatusMessage
		}
		result[i] = entry
	}
	return result
}

// readJSONFile reads and parses a JSON file into a map.
func readJSONFile(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var result map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("parsing JSON: %w", err)
	}
	return result, nil
}

// writeJSONFile writes a map as indented JSON to a file.
func writeJSONFile(path string, data map[string]interface{}) error {
	out, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("marshalling JSON: %w", err)
	}
	out = append(out, '\n')
	return writeInstallFile(path, out)
}

func codexConfigPath() string {
	if cwd, err := os.Getwd(); err == nil {
		localPath := filepath.Join(cwd, codexConfigDir, codexConfigFile)
		if _, statErr := os.Stat(localPath); statErr == nil {
			return localPath
		}
	}
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return filepath.Join(home, codexConfigFile)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), codexConfigDir, codexConfigFile)
	}
	return filepath.Join(home, codexConfigDir, codexConfigFile)
}

func rejectSymlinkedCodexConfigPath(configPath string) error {
	absPath, err := filepath.Abs(configPath)
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	cwd, cwdErr := os.Getwd()
	if cwdErr != nil {
		return nil //nolint:nilerr // non-critical: can't determine cwd, skip symlink check
	}
	absCwd, absCwdErr := filepath.Abs(cwd)
	if absCwdErr != nil {
		return nil //nolint:nilerr // non-critical: can't resolve cwd, skip symlink check
	}
	rel, relErr := filepath.Rel(absCwd, absPath)
	if relErr != nil || strings.HasPrefix(rel, "..") {
		return nil //nolint:nilerr // relErr means path resolution failed, skip check gracefully
	}

	for _, candidate := range []string{filepath.Join(absCwd, codexConfigDir), absPath} {
		info, err := os.Lstat(candidate)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("inspect %s: %w", candidate, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to use symlinked Codex config path %s", candidate)
		}
	}
	return nil
}

func installCodex() error {
	return installCodexWithProfile("")
}

func installCodexWithProfile(profile string) error {
	configPath := codexConfigPath()
	if err := rejectSymlinkedCodexConfigPath(configPath); err != nil {
		return err
	}
	operationLock, err := acquireInstallOperationLock("")
	if err != nil {
		return err
	}
	defer func() { _ = operationLock.Close() }()
	lock, err := acquireInstallDirectoryLock(filepath.Dir(configPath), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if validationErr := validateCodexInstallFiles(configPath); validationErr != nil {
		return validationErr
	}
	existing, err := os.ReadFile(configPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading %s: %w", configPath, err)
	}

	if detectCodexNativeHooksSupport() {
		return installCodexNative(configPath, string(existing), profile)
	}
	return installCodexFallback(configPath, string(existing), profile)
}

func installCodexNative(configPath, existing, profile string) error {
	updated := mergeCodexNativeHooksConfig(existing)
	if err := validateCodexConfigUpdate(existing, updated, codexConfigNative); err != nil {
		return err
	}
	hooksPath := codexHooksPathFromConfig(configPath)
	hooksExisting, err := os.ReadFile(hooksPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading %s: %w", hooksPath, err)
	}
	mergedHooks, err := mergeCodexHooksJSON(hooksExisting)
	if err != nil {
		return fmt.Errorf("merging %s: %w", hooksPath, err)
	}
	if err := prepareFuseInstallState(profile, filepath.Dir(configPath)); err != nil {
		return err
	}
	// Prepare the actual hook before enabling native hook execution.
	if err := writeInstallFile(hooksPath, mergedHooks); err != nil {
		return fmt.Errorf("writing %s: %w", hooksPath, err)
	}
	if err := writeInstallFile(configPath, []byte(updated)); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	fmt.Printf("fuse Codex native hook installed in %s\n", hooksPath)
	fmt.Println("Review and trust the exact Fuse hook in Codex /hooks where required; configuration alone does not verify delivery.")
	printHookBinaryInfo()
	return nil
}

func installCodexFallback(configPath, existing, profile string) error {
	updated := mergeCodexConfig(existing)
	if err := validateCodexConfigUpdate(existing, updated, codexConfigFallback); err != nil {
		return err
	}
	hooksPath := codexHooksPathFromConfig(configPath)
	cleaned, modified, err := prepareCodexHookRemoval(hooksPath)
	if err != nil {
		return err
	}
	if err := prepareFuseInstallState(profile, filepath.Dir(configPath)); err != nil {
		return err
	}
	// Activate fallback before removing the old native hook.
	if err := writeInstallFile(configPath, []byte(updated)); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	if modified {
		if err := writeInstallFile(hooksPath, cleaned); err != nil {
			return err
		}
	}
	fmt.Printf("fuse Codex MCP server installed in %s\n", configPath)
	printHookBinaryInfo()
	return nil
}

func prepareFuseInstallState(profile, heldDirectory string) error {
	if err := config.EnsureDirectories(); err != nil {
		return err
	}
	heldInfo, err := os.Stat(heldDirectory)
	if err != nil {
		return err
	}
	stateInfo, err := os.Stat(config.ConfigDir())
	if err != nil {
		return err
	}
	// A symlink alias can refer to the same locked directory.
	if !os.SameFile(heldInfo, stateInfo) {
		lock, err := acquireInstallDirectoryLock(config.ConfigDir(), false)
		if err != nil {
			return err
		}
		defer func() { _ = lock.Close() }()
	}
	if err := ensureFuseConfigScaffold(profile); err != nil {
		return err
	}
	return ensureFuseStateDB()
}

func printHookBinaryInfo() {
	status, err := resolveHookBinaryStatus()
	if err != nil {
		fmt.Println("Hook binary: fuse (not found in PATH; run `go install .` or install a release, then rerun `fuse doctor`)")
		return
	}
	fmt.Println("Hook binary:", describeFuseBinary(status.HookPath))

	// Same file or same version: hooks will run the current build. Nothing
	// more to report.
	if status.PathsMatch || status.VersionsMatch {
		return
	}
	// Without build metadata we cannot claim a mismatch; a `go install`
	// without ldflags also leaves Version="dev" on the installed binary,
	// so a version-string comparison would produce false positives.
	if !status.VersionKnown {
		return
	}
	fmt.Printf("WARNING: hook binary appears stale or mismatched with current build (%s).\n", status.SelfVersion)
	fmt.Println("Reinstall fuse (e.g. `go install ./cmd/fuse` or download the latest release) so the hook uses the current build.")
}

func defaultDetectCodexNativeHooksSupport() bool {
	if runtime.GOOS == "windows" {
		return false
	}
	codexPath, err := exec.LookPath("codex")
	if err != nil {
		return false
	}
	output, err := exec.Command(codexPath, "--version").CombinedOutput()
	if err != nil {
		return false
	}
	return codexVersionSupportsNativeHooks(runtime.GOOS, string(output))
}

func codexVersionSupportsNativeHooks(goos, output string) bool {
	if goos == "windows" {
		return false
	}
	versionRe := regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)\b`)
	matches := versionRe.FindStringSubmatch(output)
	if matches == nil {
		return false
	}
	major, _ := strconv.Atoi(matches[1])
	minor, _ := strconv.Atoi(matches[2])
	patch, _ := strconv.Atoi(matches[3])
	if major != 0 {
		return major > 0
	}
	if minor != 115 {
		return minor > 115
	}
	return patch >= 0
}

func codexHooksPathFromConfig(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "hooks.json")
}

const (
	codexFeaturesHeader  = `(?m)^[ \t]*\[features\][ \t]*(?:#[^\r\n]*)?\r?$`
	codexFeaturesSection = "[features]\n"
)

func mergeCodexConfig(existing string) string {
	result := strings.TrimSpace(existing)
	result = upsertTOMLAssignment(result, codexFeaturesHeader, codexFeaturesSection, "shell_tool = false")
	doc, _ := parseCodexConfig(existing)
	if _, owned := codexFallbackOwnership(doc); !owned {
		result += "\n\n[mcp_servers.fuse-shell]\n" + `command = "fuse"` + "\n" + `args = ["proxy", "codex-shell"]`
	}
	if !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result
}

func mergeCodexNativeHooksConfig(existing string) string {
	result := strings.TrimSpace(removeCodexIntegration(existing))
	doc, _ := parseCodexConfig(existing)
	features, _ := doc["features"].(map[string]interface{})
	if _, canonical := features["hooks"]; canonical {
		result = upsertTOMLAssignment(result, codexFeaturesHeader, codexFeaturesSection, "hooks = true")
	}
	result = upsertTOMLAssignment(result, codexFeaturesHeader, codexFeaturesSection, "codex_hooks = true")
	if !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result
}

func mergeCodexHooksJSON(existing []byte) ([]byte, error) {
	var settings map[string]interface{}
	if strings.TrimSpace(string(existing)) == "" {
		settings = make(map[string]interface{})
	} else if err := json.Unmarshal(existing, &settings); err != nil {
		return nil, err
	}

	if err := validateHookSettings(settings); err != nil {
		return nil, err
	}
	hooksObj, _ := settings["hooks"].(map[string]interface{})
	if hooksObj == nil {
		hooksObj = make(map[string]interface{})
		settings["hooks"] = hooksObj
	}

	preToolUse, _ := extractPreToolUse(hooksObj)
	hooksObj["PreToolUse"] = upsertCodexFuseHook(preToolUse)

	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func upsertCodexFuseHook(preToolUse []interface{}) []interface{} {
	wanted := map[string]interface{}{
		"type":          "command",
		"command":       codexFuseHookCommand,
		"timeout":       float64(300),
		"statusMessage": "Fuse checking command",
	}
	for i, raw := range preToolUse {
		entry, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		matcher, _ := entry["matcher"].(string)
		if matcher != "Bash" {
			continue
		}
		hooks, _ := extractHooksArray(entry)
		filtered, _ := filterFuseHooks(hooks)
		entry["hooks"] = append(filtered, wanted)
		preToolUse[i] = entry
		return preToolUse
	}
	return append(preToolUse, map[string]interface{}{
		"matcher": "Bash",
		"hooks":   []interface{}{wanted},
	})
}

func upsertTOMLAssignment(existing, sectionPattern, sectionHeader, assignment string) string {
	sectionRe := regexp.MustCompile(sectionPattern)
	loc := sectionRe.FindStringIndex(existing)
	if loc == nil {
		if existing != "" {
			existing += "\n\n"
		}
		return existing + sectionHeader + assignment + "\n"
	}

	start := loc[0]
	sectionEnd := nextTOMLSectionBoundary(existing, loc[1])
	section := existing[start:sectionEnd]
	key := strings.TrimSpace(strings.SplitN(assignment, "=", 2)[0])
	assignRe := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(key) + `[ \t]*=[^\r\n]*\r?$`)
	if assignRe.MatchString(section) {
		section = assignRe.ReplaceAllStringFunc(section, func(line string) string {
			prefix := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			ending := ""
			if strings.HasSuffix(line, "\r") {
				ending = "\r"
			}
			return prefix + assignment + booleanTOMLComment(line) + ending
		})
	} else {
		section = strings.TrimRight(section, "\n") + "\n" + assignment + "\n"
	}
	return existing[:start] + section + existing[sectionEnd:]
}

// Feature assignments are booleans. Preserve attached comments on the
// existing boolean without interpreting a hash inside a non-boolean value.
func booleanTOMLComment(line string) string {
	line = strings.TrimSuffix(line, "\r")
	hash := strings.IndexByte(line, '#')
	if hash < 0 {
		return ""
	}
	before := line[:hash]
	_, value, ok := strings.Cut(before, "=")
	value = strings.TrimSpace(value)
	if !ok || (value != "true" && value != "false") {
		return ""
	}
	return line[len(strings.TrimRight(before, " \t")):]
}

func nextTOMLSectionBoundary(s string, from int) int {
	if from >= len(s) {
		return len(s)
	}
	re := regexp.MustCompile(`(?m)^[ \t]*\[`)
	if loc := re.FindStringIndex(s[from:]); loc != nil {
		return from + loc[0]
	}
	return len(s)
}
