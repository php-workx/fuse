package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/judge"
	"github.com/php-workx/fuse/internal/policy"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

const (
	checkNameDirStructure          = "Directory structure"
	checkNameLiveRawMode           = "Live terminal raw mode"
	checkNameConfiguration         = "Configuration (config.yaml)"
	checkNameClaudeCodeHook        = "Claude Code hook"
	checkNameClaudeSecurityPosture = "Claude security posture"
	checkNameSQLiteDatabase        = "SQLite database"
	checkNameMCPProxyConfig        = "MCP proxy configuration"
	checkNameCurrentProfile        = "Current profile"
	checkNameJudgeAvailability     = "Judge availability"
	checkNameCodexSecurityPosture  = "Codex security posture"
	checkNameApprovalTerminalTrust = "Approval terminal trust"
	checkNameLiveForegroundHandoff = "Live foreground process-group handoff"
	checkNameFuseInPath            = "fuse binary in PATH"
	checkNamePolicyYAML            = "Policy (policy.yaml)"
	checkNameMCPMediationPosture   = "MCP mediation posture"
	checkNameTagOverrides          = "Tag overrides"
)

var (
	doctorLive     bool
	doctorSecurity bool
)

var doctorCmd = &cobra.Command{
	Use:     "doctor",
	Short:   "Run diagnostic checks on fuse setup",
	Long:    "Checks configuration, directory structure, hook installation, and optionally runs a live test.",
	GroupID: groupObserve,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDoctor(doctorLive, doctorSecurity)
	},
}

var (
	doctorVerbose bool
	doctorFix     bool
)

func init() {
	doctorCmd.Flags().BoolVar(&doctorLive, "live", false, "Run a live classification test")
	doctorCmd.Flags().BoolVar(&doctorSecurity, "security", false, "Run additional security posture diagnostics")
	doctorCmd.Flags().BoolVar(&doctorVerbose, "verbose", false, "Show full detail for all checks")
	doctorCmd.Flags().BoolVar(&doctorFix, "fix", false, "Automatically fix warnings where possible")
	rootCmd.AddCommand(doctorCmd)
}

type checkResult struct {
	name    string
	status  string // "PASS", "FAIL", "WARN"
	detail  string
	fixHint string       // human-readable fix suggestion (e.g., "run: fuse install claude --secure")
	fixFunc func() error // auto-fix function; nil if not auto-fixable
}

func runDoctor(live, security bool) error {
	results := gatherDoctorChecks(live, security)

	fmt.Println("fuse doctor")
	fmt.Println("===========")
	fmt.Println()

	passes, warns, fails, fixed := printDoctorResults(results)

	fmt.Println()
	summary := fmt.Sprintf("Results: %d passed, %d warnings, %d failed", passes, warns, fails)
	if fixed > 0 {
		summary += fmt.Sprintf(", %d auto-fixed", fixed)
	}
	fmt.Println(summary)

	printPolicyRecommendations()

	if fails > 0 {
		return fmt.Errorf("%d check(s) failed", fails)
	}
	return nil
}

// gatherDoctorChecks collects all diagnostic check results.
func gatherDoctorChecks(live, security bool) []checkResult {
	var results []checkResult

	results = append(results, checkGoVersion())
	results = append(results, checkDirectoryStructure())
	results = append(results, checkConfigYAML())
	results = append(results, checkCurrentProfile())
	results = append(results, checkMediationMode())
	results = append(results, checkJudgeAvailability())
	results = append(results, checkPolicyYAML())
	results = append(results, checkClaudeSettings())
	results = append(results, checkSQLiteDB())
	results = append(results, checkMCPProxyConfiguration())
	results = append(results, checkFuseInPath())

	if security {
		results = append(results, checkClaudeSecurityPosture())
		results = append(results, checkCodexSecurityPosture())
		results = append(results, checkMCPMediationPosture())
		results = append(results, checkApprovalTerminalTrust())
		results = append(results, checkTagOverrides())
	}

	if live {
		results = append(results, checkLiveTTYAccess())
		results = append(results, checkLiveRawMode())
		results = append(results, checkLiveForegroundProcessGroup())
	}
	return results
}

// printDoctorResults prints each check result and applies auto-fixes.
// Returns (passes, warns, fails, fixed) counts.
func printDoctorResults(results []checkResult) (int, int, int, int) {
	var passes, fails, warns, fixed int

	for _, r := range results {
		icon := "[ PASS ]"
		switch r.status {
		case "FAIL":
			icon = "[ FAIL ]"
			fails++
		case "WARN":
			icon = "[ WARN ]"
			warns++
		default:
			passes++
		}
		fmt.Printf("  %s  %s\n", icon, r.name)
		printResultDetail(r)
		fixed += applyResultFix(r)
	}
	return passes, warns, fails, fixed
}

// printResultDetail prints the detail line for a check result, truncating if needed.
func printResultDetail(r checkResult) {
	if r.detail == "" {
		return
	}
	detail := r.detail
	if !doctorVerbose && len(detail) > 120 {
		items := strings.Count(detail, ";") + 1
		if items > 2 {
			first := strings.SplitN(detail, ";", 2)[0]
			detail = fmt.Sprintf("%s (and %d more — use --verbose for full list)", strings.TrimSpace(first), items-1)
		}
	}
	fmt.Printf("           %s\n", detail)
}

// applyResultFix attempts to auto-fix a warning if --fix is set. Returns 1 if fixed, 0 otherwise.
func applyResultFix(r checkResult) int {
	if r.fixHint == "" || r.status != "WARN" {
		return 0
	}
	if doctorFix && r.fixFunc != nil {
		fmt.Printf("           fixing: %s\n", r.fixHint)
		if err := r.fixFunc(); err != nil {
			fmt.Printf("           fix failed: %v\n", err)
		} else {
			fmt.Printf("           fixed.\n")
			return 1
		}
	} else if !doctorFix {
		fmt.Printf("           fix: %s\n", r.fixHint)
	}
	return 0
}

// printPolicyRecommendations queries the event database for frequently-approved
// commands and suggests policy rules.
func printPolicyRecommendations() {
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		return // best-effort
	}
	defer func() { _ = database.Close() }()

	recs, err := database.FrequentApprovals(3)
	if err != nil || len(recs) == 0 {
		return
	}

	fmt.Println()
	fmt.Println("Policy Recommendations")
	fmt.Println("----------------------")
	fmt.Printf("Based on your approval history, consider adding these rules to policy.yaml:\n\n")
	for _, r := range recs {
		regexVal := "^" + escapePattern(r.Command) + "$"
		comment := strings.NewReplacer("\n", `\n`, "\r", `\r`).Replace(r.Command)
		fmt.Printf("  # Approved %d times: %s\n", r.Count, truncateCmd(comment, 60))
		fmt.Printf("  - pattern: %s\n", strconv.Quote(regexVal))
		fmt.Printf("    action: %s\n", strconv.Quote("allow"))
		fmt.Printf("    reason: %s\n\n", strconv.Quote(fmt.Sprintf("approved %d times", r.Count)))
	}
}

func truncateCmd(cmd string, maxLen int) string {
	if len(cmd) <= maxLen {
		return cmd
	}
	return cmd[:maxLen-3] + "..."
}

func escapePattern(cmd string) string {
	// Escape regex metacharacters for use in a pattern.
	replacer := strings.NewReplacer(
		`\`, `\\`, `.`, `\.`, `*`, `\*`, `+`, `\+`,
		`?`, `\?`, `(`, `\(`, `)`, `\)`, `[`, `\[`,
		`]`, `\]`, `{`, `\{`, `}`, `\}`, `^`, `\^`,
		`$`, `\$`, `|`, `\|`, `-`, `\-`,
	)
	return replacer.Replace(cmd)
}

// checkGoVersion checks that Go is available and reports the version.
func checkGoVersion() checkResult {
	goVersion := runtime.Version()
	return checkResult{
		name:   "Go runtime",
		status: "PASS",
		detail: goVersion,
	}
}

// checkDirectoryStructure checks that ~/.fuse/ and subdirectories exist
// with correct permissions.
func checkDirectoryStructure() checkResult {
	baseDir := config.BaseDir()

	dirs := []struct {
		path string
		perm os.FileMode
	}{
		{baseDir, 0},
		{config.ConfigDir(), 0o755},
		{config.StateDir(), 0o700},
	}

	for _, d := range dirs {
		info, err := os.Stat(d.path)
		if err != nil {
			if os.IsNotExist(err) {
				return checkResult{
					name:   checkNameDirStructure,
					status: "WARN",
					detail: fmt.Sprintf("%s does not exist (will be created on first use)", d.path),
				}
			}
			return checkResult{
				name:   checkNameDirStructure,
				status: "FAIL",
				detail: fmt.Sprintf("cannot stat %s: %v", d.path, err),
			}
		}
		if !info.IsDir() {
			return checkResult{
				name:   checkNameDirStructure,
				status: "FAIL",
				detail: fmt.Sprintf("%s exists but is not a directory", d.path),
			}
		}
		if d.perm != 0 {
			actual := info.Mode().Perm()
			if actual != d.perm {
				return checkResult{
					name:   checkNameDirStructure,
					status: "WARN",
					detail: fmt.Sprintf("%s has permissions %o (expected %o)", d.path, actual, d.perm),
				}
			}
		}
	}

	return checkResult{
		name:   checkNameDirStructure,
		status: "PASS",
		detail: baseDir,
	}
}

// checkConfigYAML checks that config.yaml is readable (or missing = OK with defaults).
func checkConfigYAML() checkResult {
	cfgPath := config.ConfigPath()

	_, err := config.LoadConfig(cfgPath)
	if err != nil {
		return checkResult{
			name:   checkNameConfiguration,
			status: "FAIL",
			detail: fmt.Sprintf("error loading config: %v", err),
		}
	}

	if _, statErr := os.Stat(cfgPath); os.IsNotExist(statErr) {
		return checkResult{
			name:   checkNameConfiguration,
			status: "PASS",
			detail: "not present (using defaults)",
		}
	}

	return checkResult{
		name:   checkNameConfiguration,
		status: "PASS",
		detail: cfgPath,
	}
}

// checkCurrentProfile reports the resolved active profile.
func checkCurrentProfile() checkResult {
	cfg, err := config.LoadConfig(config.ConfigPath())
	if err != nil {
		return checkResult{
			name:   checkNameCurrentProfile,
			status: "FAIL",
			detail: fmt.Sprintf("error loading config: %v", err),
		}
	}

	profile := strings.TrimSpace(cfg.Profile)
	if profile == "" {
		profile = config.ProfileRelaxed
	}

	return checkResult{
		name:   checkNameCurrentProfile,
		status: "PASS",
		detail: fmt.Sprintf("%s; unknown commands: %s; caution fallback: %s; incomplete analysis always requires approval or block",
			profile, cfg.UnknownCommandPolicy, cfg.CautionFallback),
	}
}

// checkJudgeAvailability reports whether a judge provider can be detected
// for the active configuration, and warns when balanced/strict profiles
// expect a provider that is unavailable.
func checkJudgeAvailability() checkResult {
	cfg, err := config.LoadConfig(config.ConfigPath())
	if err != nil {
		return checkResult{
			name:   checkNameJudgeAvailability,
			status: "FAIL",
			detail: fmt.Sprintf("error loading config: %v", err),
		}
	}

	profile := strings.TrimSpace(cfg.Profile)
	if profile == "" {
		profile = config.ProfileRelaxed
	}

	if strings.EqualFold(strings.TrimSpace(cfg.LLMJudge.Mode), "off") {
		return checkResult{
			name:   checkNameJudgeAvailability,
			status: "PASS",
			detail: "judge disabled; no provider required",
		}
	}

	readiness := judge.ProbeProviderReadiness(cfg.LLMJudge.Provider, cfg.LLMJudge.Model)
	if !readiness.Detected {
		detail := "no judge provider detected"
		if readiness.DetectionError != "" {
			detail += ": " + readiness.DetectionError
		}
		return checkResult{
			name:   checkNameJudgeAvailability,
			status: "WARN",
			detail: detail + fmt.Sprintf(" (profile: %s)", profile),
		}
	}

	detail := fmt.Sprintf("provider detected: %s", readiness.ProviderName)
	if readiness.AuthConfigured {
		detail += fmt.Sprintf("; auth configured via %s", readiness.AuthSource)
		return checkResult{
			name:   checkNameJudgeAvailability,
			status: "PASS",
			detail: detail,
		}
	}

	if len(readiness.CheckedAuthSources) > 0 {
		detail += fmt.Sprintf("; auth not detected (checked %s)", strings.Join(readiness.CheckedAuthSources, ", "))
	} else {
		detail += "; auth not detected"
	}

	return checkResult{
		name:   checkNameJudgeAvailability,
		status: "WARN",
		detail: detail,
	}
}

// checkPolicyYAML checks that policy.yaml is valid if present. Uses LKG fallback
// and reports when the fallback is active (ECO-009: loud LKG warning).
func checkPolicyYAML() checkResult {
	if _, err := runtimepolicy.LoadMode(); err != nil {
		return checkResult{name: checkNamePolicyYAML, status: "FAIL", detail: err.Error()}
	}
	snapshot, err := runtimepolicy.Load(false)
	if err != nil {
		return checkResult{name: checkNamePolicyYAML, status: "FAIL", detail: err.Error(), fixHint: "Repair the configuration or policy and rerun fuse doctor"}
	}
	pol := snapshot.Policy
	path := config.PolicyPath()
	switch pol.State {
	case policy.StateDefault:
		return checkResult{
			name: checkNamePolicyYAML, status: "PASS",
			detail: fmt.Sprintf("default: %s not present (using built-in rules only; hash %s)", path, pol.Revision[:12]),
		}
	case policy.StateLKG:
		return checkResult{
			name: checkNamePolicyYAML, status: "WARN",
			detail:  fmt.Sprintf("last_known_good: %s, age %s, %d rules, hash %s", path, pol.Age.Truncate(time.Second), len(pol.Policy.Rules), pol.Revision[:12]),
			fixHint: "Repair the primary policy before its LKG expires",
		}
	default:
		return checkResult{
			name: checkNamePolicyYAML, status: "PASS",
			detail: fmt.Sprintf("primary: %s, %d rules loaded (version: %s, hash: %s)", path, len(pol.Policy.Rules), pol.Policy.Version, pol.Revision[:12]),
		}
	}
}

func checkClaudeSettings() checkResult {
	settingsPath := claudeSettingsPath()

	settings, err := readJSONFile(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{
				name:   checkNameClaudeCodeHook,
				status: "WARN",
				detail: fmt.Sprintf("%s not found (run 'fuse install claude')", settingsPath),
			}
		}
		return checkResult{
			name:   checkNameClaudeCodeHook,
			status: "FAIL",
			detail: fmt.Sprintf("error reading settings: %v", err),
		}
	}

	if err := validateClaudeHookSettings(settings); err != nil {
		return checkResult{name: checkNameClaudeCodeHook, status: "WARN", detail: fmt.Sprintf("invalid Claude hook configuration: %v", err)}
	}
	if disabled, present := settings["disableAllHooks"]; present && disabled != false {
		return checkResult{name: checkNameClaudeCodeHook, status: "WARN", detail: "disableAllHooks is enabled or invalid; Fuse hook delivery is not assured"}
	}
	if hasFuseHook(settings) {
		if !claudeFailureBlockingConfigured(settings) {
			return checkResult{
				name: checkNameClaudeCodeHook, status: "WARN",
				detail: "host failure blocking missing, asynchronous or conditional; requires Claude Code >=2.1.295 and fuse install claude",
			}
		}
		return checkResult{
			name:   checkNameClaudeCodeHook,
			status: "PASS",
			detail: "fuse hook found in PreToolUse; host failure blocking configured (Claude Code >=2.1.295; live unverified); " + installedFuseMatcherSummary(settings),
		}
	}

	return checkResult{
		name:   checkNameClaudeCodeHook,
		status: "WARN",
		detail: fmt.Sprintf("required fuse hooks missing in %s (run 'fuse install claude'); %s", settingsPath, installedFuseMatcherSummary(settings)),
	}
}

func checkTagOverrides() checkResult {
	policyPath := config.PolicyPath()
	if _, statErr := os.Stat(policyPath); os.IsNotExist(statErr) {
		return checkResult{
			name:   checkNameTagOverrides,
			status: "PASS",
			detail: "no policy file (no tag overrides configured)",
		}
	}
	policyCfg, err := policy.LoadPolicy(policyPath)
	if err != nil {
		return checkResult{
			name:   checkNameTagOverrides,
			status: "FAIL",
			detail: fmt.Sprintf("cannot load policy.yaml: %v", err),
		}
	}

	overrides, parseErr := policy.ParseTagOverrides(policyCfg)
	if parseErr != nil {
		return checkResult{
			name:   checkNameTagOverrides,
			status: "FAIL",
			detail: fmt.Sprintf("invalid tag_overrides in policy.yaml: %v", parseErr),
		}
	}

	if len(overrides) == 0 {
		return checkResult{
			name:   checkNameTagOverrides,
			status: "PASS",
			detail: "no tag overrides configured (all rules follow global mode)",
		}
	}

	var details []string
	for tag, mode := range policyCfg.TagOverrides {
		details = append(details, fmt.Sprintf("%s=%s", tag, mode))
	}
	sort.Strings(details)
	return checkResult{
		name:   checkNameTagOverrides,
		status: "PASS",
		detail: fmt.Sprintf("%d tag override(s): %s", len(details), strings.Join(details, ", ")),
	}
}

func checkClaudeSecurityPosture() checkResult {
	settingsPath := claudeSettingsPath()
	settings, err := readJSONFile(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{
				name:   checkNameClaudeSecurityPosture,
				status: "WARN",
				detail: "Claude settings not found; security posture not evaluated",
			}
		}
		return checkResult{
			name:   checkNameClaudeSecurityPosture,
			status: "WARN",
			detail: fmt.Sprintf("cannot inspect Claude settings: %v", err),
		}
	}

	if !hasFuseHook(settings) {
		return checkResult{
			name:   checkNameClaudeSecurityPosture,
			status: "WARN",
			detail: "fuse hook missing; secure Claude settings not evaluated",
		}
	}

	warnings, err := claudeSecurityWarnings(settings)
	if err != nil {
		return checkResult{
			name:   checkNameClaudeSecurityPosture,
			status: "WARN",
			detail: fmt.Sprintf("cannot validate secure Claude settings safely: %v", err),
		}
	}
	if len(warnings) > 0 {
		return checkResult{
			name:    checkNameClaudeSecurityPosture,
			status:  "WARN",
			detail:  "missing or weaker secure settings: " + strings.Join(warnings, "; "),
			fixHint: "fuse install claude --secure",
			fixFunc: func() error { return installClaude(true) },
		}
	}
	return checkResult{
		name:   checkNameClaudeSecurityPosture,
		status: "PASS",
		detail: "secure Claude settings present",
	}
}

// Check the settings only; this does not establish support in the installed host.
func claudeFailureBlockingConfigured(settings map[string]interface{}) bool {
	hooksObj, _ := settings["hooks"].(map[string]interface{})
	for _, event := range []string{"PreToolUse", claudeSkillEvent} {
		entries, _ := hooksObj[event].([]interface{})
		for _, raw := range entries {
			entry, _ := raw.(map[string]interface{})
			if !claudeEntryBlocksOnFailure(entry) {
				return false
			}
		}
	}
	return true
}

func claudeEntryBlocksOnFailure(entry map[string]interface{}) bool {
	hooks, _ := entry["hooks"].([]interface{})
	for _, rawHook := range hooks {
		hook, _ := rawHook.(map[string]interface{})
		if hook["command"] != fuseHookCommand {
			continue
		}
		if !claudeHookBlocksOnFailure(hook) {
			return false
		}
	}
	return true
}

func claudeHookBlocksOnFailure(hook map[string]interface{}) bool {
	if hook["onFailure"] != "block" || !isExpectedHookDef(hook, fuseHookCommand) {
		return false
	}
	for _, key := range []string{"async", "asyncRewake"} {
		if value, present := hook[key]; present && value != false {
			return false
		}
	}
	_, conditional := hook["if"]
	_, execForm := hook["args"]
	return !conditional && !execForm
}

// hasFuseHook checks if the settings map contains a fuse hook entry.
func hasFuseHook(settings map[string]interface{}) bool {
	matchers := configuredFuseMatchers(settings)
	return matchers["Bash"] && matchers["mcp__.*"]
}

func configuredFuseMatchers(settings map[string]interface{}) map[string]bool {
	matchers := make(map[string]bool)
	hooksObj, _ := settings["hooks"].(map[string]interface{})
	preToolUse, _ := hooksObj["PreToolUse"].([]interface{})
	for _, entry := range preToolUse {
		entryMap, ok := entry.(map[string]interface{})
		if !ok || !hasExpectedHookInEntry(entryMap, fuseHookCommand) {
			continue
		}
		matcher, _ := entryMap["matcher"].(string)
		matchers[matcher] = true
	}
	return matchers
}

func installedFuseMatcherSummary(settings map[string]interface{}) string {
	matchers := configuredFuseMatchers(settings)
	native := 0
	for _, matcher := range []string{"Read", "Write", "Edit", "MultiEdit"} {
		if matchers[matcher] {
			native++
		}
	}
	present := func(ok bool) string {
		if ok {
			return "yes"
		}
		return "no"
	}
	skill := "not configured (opt-in --skill-hooks; Claude Code >=2.1.332)"
	if hasOwnedSkillHook(settings) {
		skill = "configured (Claude Code >=2.1.332; PowerShell blocked; live unverified)"
	}
	search := "not configured (opt-in --search-hooks)"
	if matchers[claudeSearchMatcher] {
		search = "configured (bounded directory checks; live unverified)"
	}
	return fmt.Sprintf("Bash: %s; MCP: %s; native file: %d/4 (configured); skill shell: %s; native search: %s",
		present(matchers["Bash"]), present(matchers["mcp__.*"]), native, skill, search)
}

// hasExpectedHookInEntry checks the expected command, type, and timeout
// of a registered Fuse hook for the receiving agent.
func hasExpectedHookInEntry(entryMap map[string]interface{}, expectedCommand string) bool {
	hooks, ok := entryMap["hooks"].([]interface{})
	if !ok {
		return false
	}
	for _, h := range hooks {
		if isExpectedHookDef(h, expectedCommand) {
			return true
		}
	}
	return false
}

func isExpectedHookDef(h interface{}, expectedCommand string) bool {
	hMap, ok := h.(map[string]interface{})
	if !ok {
		return false
	}
	hookType, _ := hMap["type"].(string)
	cmd, _ := hMap["command"].(string)
	timeout, _ := hMap["timeout"].(float64)
	return cmd == expectedCommand && hookType == "command" && (timeout == 30 || timeout == 300)
}

// checkSQLiteDB checks that the SQLite database is accessible if it exists.
func checkSQLiteDB() checkResult {
	dbPath := config.DBPath()

	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return checkResult{
			name:   checkNameSQLiteDatabase,
			status: "PASS",
			detail: "not yet created (will be created on first use)",
		}
	}

	database, err := db.OpenDB(dbPath)
	if err != nil {
		return checkResult{
			name:   checkNameSQLiteDatabase,
			status: "FAIL",
			detail: fmt.Sprintf("error opening database: %v", err),
		}
	}
	defer func() { _ = database.Close() }()
	version, err := database.SchemaVersion()
	if err != nil {
		return checkResult{name: checkNameSQLiteDatabase, status: "FAIL", detail: "could not inspect schema version"}
	}
	versionDetail := fmt.Sprintf("schema %s, approval envelope v%d", version, approve.SignatureVersion())
	stale, err := database.LegacyApprovalCount()
	if err != nil {
		return checkResult{name: checkNameSQLiteDatabase, status: "FAIL", detail: "could not inspect approval schema"}
	}
	if stale > 0 {
		return checkResult{
			name: checkNameSQLiteDatabase, status: "WARN",
			detail:  fmt.Sprintf("%d legacy approvals are stale after security migration (%s)", stale, versionDetail),
			fixHint: "Re-request approval; legacy grants cannot be automatically re-signed",
		}
	}

	return checkResult{
		name:   checkNameSQLiteDatabase,
		status: "PASS",
		detail: dbPath + " (" + versionDetail + ")",
	}
}

// checkFuseInPath checks that the fuse binary is in PATH and, when possible,
// verifies that the hook-resolved binary matches the current build. Hooks
// invoke `fuse` from PATH; if the PATH binary is older than the running build
// (e.g. the user rebuilt from source but did not reinstall) the hook will
// apply stale policy. This check reports WARN in that case so users see a
// concrete reinstall instruction instead of silently stale behavior.
func checkFuseInPath() checkResult {
	status, err := resolveHookBinaryStatus()
	if err != nil {
		// Also check if the current binary name is in PATH.
		selfPath, selfErr := os.Executable()
		if selfErr == nil {
			base := filepath.Base(selfPath)
			if foundPath, lookErr := exec.LookPath(base); lookErr == nil {
				return checkResult{
					name:   checkNameFuseInPath,
					status: "PASS",
					detail: foundPath,
				}
			}
		}
		return checkResult{
			name:   checkNameFuseInPath,
			status: "WARN",
			detail: "fuse not found in PATH (hooks may not work)",
		}
	}

	desc := describeFuseBinary(status.HookPath)

	// Same on-disk binary as the running process — trivially matches.
	if status.PathsMatch {
		return checkResult{
			name:   checkNameFuseInPath,
			status: "PASS",
			detail: desc,
		}
	}

	// Different files but version strings match — still effectively current.
	if status.VersionsMatch {
		return checkResult{
			name:   checkNameFuseInPath,
			status: "PASS",
			detail: desc + "; matches current build",
		}
	}

	// Without meaningful build metadata (e.g. `go install` without ldflags)
	// we cannot determine whether the hook binary is stale. Stay silent
	// about mismatch to avoid false positives in dev installs; callers
	// running from a release binary will have metadata and hit the branch
	// below when the hook is actually stale.
	if !status.VersionKnown {
		return checkResult{
			name:   checkNameFuseInPath,
			status: "PASS",
			detail: desc + " (current build metadata unavailable; unable to verify hook binary is current)",
		}
	}

	return checkResult{
		name:   checkNameFuseInPath,
		status: "WARN",
		detail: fmt.Sprintf("hook binary appears stale or mismatched: %s; current build: %s", desc, status.SelfVersion),
		fixHint: "reinstall fuse (e.g. `go install ./cmd/fuse` or download the latest release) " +
			"so the hook uses the current build",
	}
}

// hookBinaryStatus describes whether the fuse binary hooks resolve from PATH
// matches the currently running binary and/or the current build metadata.
type hookBinaryStatus struct {
	HookPath      string
	HookVersion   string
	SelfPath      string
	SelfVersion   string
	PathsMatch    bool
	VersionsMatch bool
	VersionKnown  bool
}

// resolveHookBinaryStatus compares the PATH-resolved fuse binary against the
// running binary and the build-time version metadata. Hooks invoke the PATH
// binary; when it differs from the current build, fuse's classification
// policy may be out of date.
func resolveHookBinaryStatus() (hookBinaryStatus, error) {
	var status hookBinaryStatus

	hookPath, err := exec.LookPath("fuse")
	if err != nil {
		return status, err
	}
	status.HookPath = hookPath
	status.HookVersion = fuseBinaryVersion(hookPath)

	if selfPath, selfErr := os.Executable(); selfErr == nil {
		status.SelfPath = selfPath
		status.PathsMatch = canonicalPath(hookPath) == canonicalPath(selfPath)
	}

	status.SelfVersion = currentBuildVersionString()
	status.VersionKnown = Version != "dev" || GitCommit != "unknown" || BuildDate != "unknown"
	status.VersionsMatch = status.HookVersion != "" && status.HookVersion == status.SelfVersion

	return status, nil
}

// canonicalPath returns an absolute, symlink-resolved form of p so path
// comparisons are not fooled by /usr/local/bin -> /opt/homebrew style links.
// If a component cannot be resolved, it falls back to the best available form
// rather than returning an error — path comparison is best-effort.
func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return resolved
}

// currentBuildVersionString renders the running binary's version in the same
// format `fuse version` prints, so hook-binary output and in-process metadata
// can be compared as strings.
func currentBuildVersionString() string {
	return fmt.Sprintf("fuse %s (%s) built %s", Version, GitCommit, BuildDate)
}

func describeFuseBinary(path string) string {
	return fmt.Sprintf("path: %s; version: %s", path, fuseBinaryVersion(path))
}

// fuseBinaryVersion returns a human-readable identifier for the fuse binary
// at path. It never executes an untrusted PATH binary: if the binary can be
// proven to be the same on-disk artifact as the currently running process
// (canonical paths match, or file contents hash identically) the current
// build's version metadata is reported; otherwise only static file metadata
// (path + sha256 prefix + size) is emitted and no subprocess is spawned.
//
// Running `fuse version` on an arbitrary PATH hit would let a stale or
// malicious binary influence doctor output (and worse, side-effect the
// host); see ticket fus-tkf0.
func fuseBinaryVersion(path string) string {
	if isTrustedSelfBinary(path) {
		return currentBuildVersionString()
	}
	return staticFuseBinaryDescription(path)
}

// isTrustedSelfBinary reports whether the file at path is the same on-disk
// binary as the currently running process. Trust is established when the
// canonical path matches os.Executable() (handles symlinks, hardlinks, and
// shadowed bin dirs) or when the two files have identical SHA-256 digests.
// Any other result — including failure to read either file — is treated as
// untrusted.
func isTrustedSelfBinary(path string) bool {
	selfPath, err := os.Executable()
	if err != nil {
		return false
	}
	if canonicalPath(path) == canonicalPath(selfPath) {
		return true
	}
	selfHash, selfErr := fuseBinaryFileHash(selfPath)
	if selfErr != nil {
		return false
	}
	pathHash, pathErr := fuseBinaryFileHash(path)
	if pathErr != nil {
		return false
	}
	return selfHash == pathHash
}

// staticFuseBinaryDescription renders an identifier for an untrusted fuse
// binary on disk without executing it. Callers use this to surface what
// was found in PATH while making it explicit that the binary was not run.
func staticFuseBinaryDescription(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Sprintf("unverified (cannot stat: %v; not executed)", err)
	}
	hash, err := fuseBinaryFileHash(path)
	if err != nil {
		return fmt.Sprintf("unverified (cannot hash: %v; not executed)", err)
	}
	prefix := hash
	if len(prefix) > 16 {
		prefix = prefix[:16]
	}
	return fmt.Sprintf("unverified (sha256:%s, size: %d bytes; not executed)", prefix, info.Size())
}

// fuseBinaryFileHash returns the hex-encoded SHA-256 digest of the file at
// path. The file is read as bytes only; no subprocess is spawned.
func fuseBinaryFileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// checkLiveClassification runs a test classification to verify the pipeline.
func checkMCPProxyConfiguration() checkResult {
	cfg, err := config.LoadConfig(config.ConfigPath())
	if err != nil {
		return checkResult{
			name:   checkNameMCPProxyConfig,
			status: "FAIL",
			detail: fmt.Sprintf("error loading config: %v", err),
		}
	}
	if cfg == nil || len(cfg.MCPProxies) == 0 {
		return checkResult{
			name:   checkNameMCPProxyConfig,
			status: "PASS",
			detail: "no MCP proxies configured",
		}
	}

	var missing []string
	for _, proxy := range cfg.MCPProxies {
		if _, err := exec.LookPath(proxy.Command); err != nil {
			missing = append(missing, fmt.Sprintf("%s (%s)", proxy.Name, proxy.Command))
		}
	}
	if len(missing) > 0 {
		return checkResult{
			name:   checkNameMCPProxyConfig,
			status: "FAIL",
			detail: "downstream command not found: " + strings.Join(missing, ", "),
		}
	}
	return checkResult{
		name:   checkNameMCPProxyConfig,
		status: "PASS",
		detail: fmt.Sprintf("%d proxy command(s) available", len(cfg.MCPProxies)),
	}
}

func checkCodexSecurityPosture() checkResult {
	configPath := codexConfigPath()
	if _, err := installFileMode(configPath); err != nil {
		return checkResult{name: checkNameCodexSecurityPosture, status: "WARN", detail: fmt.Sprintf("cannot inspect Codex config: %v", err)}
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{
				name:   checkNameCodexSecurityPosture,
				status: "WARN",
				detail: "Codex config not found; skipping Codex security checks",
			}
		}
		return checkResult{
			name:   checkNameCodexSecurityPosture,
			status: "WARN",
			detail: fmt.Sprintf("cannot inspect Codex config: %v", err),
		}
	}

	doc, parseErr := parseCodexConfig(string(data))
	if parseErr != nil {
		return checkResult{name: checkNameCodexSecurityPosture, status: "WARN", detail: parseErr.Error()}
	}
	hooksPath := codexHooksPathFromConfig(configPath)
	if _, err := installFileMode(hooksPath); err != nil {
		return checkResult{name: checkNameCodexSecurityPosture, status: "WARN", detail: fmt.Sprintf("cannot inspect Codex hooks: %v", err)}
	}
	hooksData, hooksErr := os.ReadFile(hooksPath)
	if hooksErr != nil && !os.IsNotExist(hooksErr) {
		return checkResult{
			name:   checkNameCodexSecurityPosture,
			status: "WARN",
			detail: fmt.Sprintf("cannot inspect Codex hooks: %v", hooksErr),
		}
	}

	var nativeWarnings []string
	if codexNativeHooksEnabled(doc) {
		if hooksErr == nil {
			var settings map[string]interface{}
			if err := json.Unmarshal(hooksData, &settings); err != nil {
				return checkResult{name: checkNameCodexSecurityPosture, status: "WARN", detail: fmt.Sprintf("cannot verify expected Fuse Bash hook: %v", err)}
			}
			if err := validateHookSettings(settings); err != nil {
				return checkResult{name: checkNameCodexSecurityPosture, status: "WARN", detail: fmt.Sprintf("cannot verify expected Fuse Bash hook: %v", err)}
			}
		}
		nativeWarnings = codexNativeHookWarnings(hooksData)
		if len(nativeWarnings) == 0 {
			return checkResult{
				name:   checkNameCodexSecurityPosture,
				status: "PASS",
				detail: fmt.Sprintf("Codex native hook configured in %s; review /hooks trust where required; live unverified", hooksPath),
			}
		}
	}

	warnings := codexSecurityWarnings(doc)
	if len(warnings) > 0 {
		if codexManagedHooksOnly(doc) {
			warnings = append(warnings, "Codex allows managed hooks only; local native hook cannot be relied on")
		}
		warnings = append(nativeWarnings, warnings...)
	}
	if len(warnings) > 0 {
		return checkResult{
			name:    checkNameCodexSecurityPosture,
			status:  "WARN",
			detail:  strings.Join(warnings, "; "),
			fixHint: "fuse install codex",
			fixFunc: installCodex,
		}
	}
	return checkResult{
		name:   checkNameCodexSecurityPosture,
		status: "PASS",
		detail: fmt.Sprintf("Codex shell mediation looks correct in %s", configPath),
	}
}

func checkMCPMediationPosture() checkResult {
	cfg, err := config.LoadConfig(config.ConfigPath())
	if err != nil {
		return checkResult{
			name:   checkNameMCPMediationPosture,
			status: "WARN",
			detail: fmt.Sprintf("cannot assess MCP mediation safely: %v", err),
		}
	}

	settings, err := readJSONFile(claudeSettingsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{
				name:   checkNameMCPMediationPosture,
				status: "WARN",
				detail: "no Claude fuse hook detected; MCP mediation risk not assessed",
			}
		}
		return checkResult{
			name:   checkNameMCPMediationPosture,
			status: "WARN",
			detail: fmt.Sprintf("cannot assess MCP mediation posture safely because Claude settings could not be read: %v", err),
		}
	}

	hookInstalled := hasFuseHook(settings)
	configuredProxies := configuredMCPProxyNames(cfg)
	claudeMCPWarnings, mediatedServers := claudeMCPServerWarnings(settings, configuredProxies)
	var warnings []string
	warnings = append(warnings, claudeMCPWarnings...)

	if (hookInstalled || mediatedServers > 0) && (cfg == nil || len(cfg.MCPProxies) == 0) {
		warnings = append(warnings, "no MCP proxies configured while fuse-mediated Claude MCP paths are active; direct MCP servers may bypass fuse proxy mediation")
	}
	if len(warnings) > 0 {
		return checkResult{
			name:   checkNameMCPMediationPosture,
			status: "WARN",
			detail: strings.Join(warnings, "; "),
		}
	}

	if !hookInstalled && mediatedServers == 0 {
		return checkResult{
			name:   checkNameMCPMediationPosture,
			status: "WARN",
			detail: "no Claude fuse hook detected; MCP mediation risk not assessed",
		}
	}

	if mediatedServers > 0 {
		return checkResult{
			name:   checkNameMCPMediationPosture,
			status: "PASS",
			detail: fmt.Sprintf("%d Claude MCP server(s) looks mediated through fuse; %d MCP proxy configuration(s) present", mediatedServers, len(cfg.MCPProxies)),
		}
	}
	return checkResult{
		name:   checkNameMCPMediationPosture,
		status: "PASS",
		detail: fmt.Sprintf("%d MCP proxy configuration(s) present", len(cfg.MCPProxies)),
	}
}

func configuredMCPProxyNames(cfg *config.Config) map[string]struct{} {
	if cfg == nil {
		return map[string]struct{}{}
	}
	names := make(map[string]struct{}, len(cfg.MCPProxies))
	for _, proxy := range cfg.MCPProxies {
		if proxy.Name == "" {
			continue
		}
		names[proxy.Name] = struct{}{}
	}
	return names
}

func checkApprovalTerminalTrust() checkResult {
	switch {
	case os.Getenv("CI") == "true":
		return checkResult{
			name:   checkNameApprovalTerminalTrust,
			status: "WARN",
			detail: "CI environment detected; terminal-based approval trust is lower in non-interactive sessions",
		}
	case os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "":
		return checkResult{
			name:   checkNameApprovalTerminalTrust,
			status: "WARN",
			detail: "remote SSH terminal detected; verify approval prompts are trusted in this session",
		}
	case os.Getenv("TERM") == "dumb":
		return checkResult{
			name:   checkNameApprovalTerminalTrust,
			status: "WARN",
			detail: "TERM=dumb; approval prompt rendering or trust may be degraded",
		}
	default:
		return checkResult{
			name:   checkNameApprovalTerminalTrust,
			status: "PASS",
			detail: "no obvious terminal trust warnings detected",
		}
	}
}

func checkMediationMode() checkResult {
	const name = "Mediation mode"
	mode, err := runtimepolicy.LoadMode()
	if err != nil {
		return checkResult{name: name, status: "FAIL", detail: err.Error(), fixHint: "Repair Fuse mode markers"}
	}
	switch mode {
	case config.ModeEnabled:
		return checkResult{name: name, status: "PASS", detail: "enabled; use fuse doctor --security to inspect installed hook coverage"}
	case config.ModeDryRun:
		return checkResult{name: name, status: "WARN", detail: "dry run; ordinary structural decisions are not enforced", fixHint: "Use fuse enable to enforce"}
	default:
		return checkResult{name: name, status: "WARN", detail: "disabled; requests are not mediated", fixHint: "Use fuse enable to enforce"}
	}
}
