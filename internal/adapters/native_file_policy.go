package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

var nativeClaudeFileTools = map[string]struct{}{
	"Read":      {},
	"Write":     {},
	"Edit":      {},
	"MultiEdit": {},
}

func isNativeClaudeFileTool(toolName string) bool {
	_, ok := nativeClaudeFileTools[toolName]
	return ok
}

// handleNativeFileTool checks native agent file operations directly rather than as shell commands.
func handleNativeFileTool(ctx context.Context, req HookRequest, stderr io.Writer, snapshot runtimepolicy.Snapshot, dryRun bool) int {
	cfg := snapshot.Config
	if len(req.ToolInput) == 0 {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Missing tool_input. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}

	paths, err := extractNativeFilePaths(req.ToolName, req.ToolInput)
	if err != nil {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Invalid native file tool_input JSON. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}
	if len(paths) == 0 {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Missing target file path. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}

	// Valid native file requests are non-enforcing in dryrun.
	if dryRun {
		return 0
	}
	result := classifyNativeFilePaths(req.ToolName, paths, req.Cwd)
	authorization := nativeAuthorization(snapshot, req, paths, result)
	verify := func() error {
		fresh, err := revalidateSnapshot(ctx, config.ModeEnabled)
		if err != nil {
			return err
		}
		r := classifyNativeFilePaths(req.ToolName, paths, req.Cwd)
		return verifyAuthorization(authorization, nativeAuthorization(fresh, req, paths, r), r)
	}
	switch result.Decision {
	case core.DecisionSafe:
		return allowHookAfterVerification(stderr, verify)
	case core.DecisionBlocked:
		fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s Do not retry this exact command. Ask the user for guidance.\n", boundForAgent(result.Reason))
		logHookEventWithVerdict(
			req.SessionID,
			extractCommandFromResult(result),
			req.Cwd,
			result,
			result.Decision,
			result.Decision,
			snapshot,
			nil,
		)
		return 2
	case core.DecisionApproval:
		return handleApproval(ctx, stderr, hookApprovalInput{
			req: req, result: result,
			cfg: cfg, dryRun: dryRun, policyState: string(snapshot.Policy.State),
			authorization: authorization,
			raw:           formatNativeFileCommand(req.ToolName, paths), verify: verify,
		})
	default:
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Unknown classification result. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}
}

func extractNativeFilePaths(toolName string, raw json.RawMessage) ([]string, error) {
	payload, err := decodeJSONObject(raw)
	if err != nil {
		return nil, err
	}
	if !exactJSONFields(payload, "file_path", "path") {
		return nil, fmt.Errorf("ambiguous native file target key")
	}

	for _, field := range []string{"file_path", "path"} {
		if value, exists := payload[field]; exists {
			if _, ok := value.(string); !ok {
				return nil, fmt.Errorf("invalid native file target type")
			}
		}
	}
	if primary, ok := payload["file_path"].(string); ok {
		if alias, exists := payload["path"].(string); exists && primary != alias {
			return nil, fmt.Errorf("conflicting native file target aliases")
		}
	}

	path := nativeTargetFilePath(toolName, payload)
	if path == "" {
		return nil, nil
	}
	return []string{path}, nil
}

func nativeTargetFilePath(toolName string, payload map[string]interface{}) string {
	switch toolName {
	case "Read", "Write", "Edit", "MultiEdit":
		if path, ok := payload["file_path"].(string); ok && strings.TrimSpace(path) != "" {
			return path
		}
		if path, ok := payload["path"].(string); ok && strings.TrimSpace(path) != "" {
			return path
		}
	default:
		return ""
	}
	return ""
}

func classifyNativeFilePaths(toolName string, paths []string, cwd string) *core.ClassifyResult {
	result := &core.ClassifyResult{
		Decision:    core.DecisionSafe,
		Reason:      "native file tool path is safe",
		DecisionKey: core.ComputeDecisionKey(formatNativeFileCommand(toolName, paths), ""),
	}

	for _, path := range paths {
		decision, reason := classifyNativeFilePath(path, cwd)
		result.SubResults = append(result.SubResults, core.SubCommandResult{
			Command:  fmt.Sprintf("%s %s", toolName, path),
			Decision: decision,
			Reason:   reason,
		})
		if core.MaxDecision(result.Decision, decision) != result.Decision {
			result.Decision = decision
			result.Reason = reason
		}
	}

	return result
}

func classifyNativeFilePath(path, cwd string) (core.Decision, string) {
	return classifyNativeFileInfo(path, cwd, nativeFilePathInfo(path, cwd))
}

func classifyNativeFileInfo(path, cwd string, info filePathInfo) (core.Decision, string) {
	switch {
	case info.isUnder(config.BaseDir()) || info.isUnder(resolvedFuseBase()):
		return core.DecisionBlocked, fmt.Sprintf("access to protected fuse path %s is blocked", path)
	case info.isUnder(filepath.Join(info.homeDir, ".fuse")):
		return core.DecisionBlocked, fmt.Sprintf("access to protected fuse path %s is blocked", path)
	case info.isClaudeSettingsPath():
		return core.DecisionBlocked, fmt.Sprintf("access to Claude settings path %s is blocked", path)
	case info.isCodexConfigPath():
		return core.DecisionBlocked, fmt.Sprintf("access to Codex config path %s is blocked", path)
	case info.isGitHookPath():
		return core.DecisionBlocked, fmt.Sprintf("access to git hooks path %s is blocked", path)
	case info.isEnvFile():
		return core.DecisionApproval, fmt.Sprintf("access to sensitive environment file %s requires approval", path)
	case info.isUnder(filepath.Join(cwd, "secrets")) || info.matchesRelative("secrets") || info.containsSegment("secrets"):
		return core.DecisionApproval, fmt.Sprintf("access to secret path %s requires approval", path)
	case info.isUnder(filepath.Join(info.homeDir, ".ssh")):
		return core.DecisionApproval, fmt.Sprintf("access to SSH path %s requires approval", path)
	case info.isUnder(filepath.Join(info.homeDir, ".aws")):
		return core.DecisionApproval, fmt.Sprintf("access to AWS credentials path %s requires approval", path)
	case info.isUnder(filepath.Join(info.homeDir, ".config", "gcloud")):
		return core.DecisionApproval, fmt.Sprintf("access to gcloud config path %s requires approval", path)
	case info.isUnder(filepath.Join(info.homeDir, ".azure")):
		return core.DecisionApproval, fmt.Sprintf("access to Azure config path %s requires approval", path)
	case info.hasBase("kubeconfig") || info.matchesAbsolute(filepath.Join(info.homeDir, ".kube", "config")):
		return core.DecisionApproval, fmt.Sprintf("access to Kubernetes config path %s requires approval", path)
	case info.isUnder(filepath.Join(info.homeDir, ".gnupg")):
		return core.DecisionApproval, fmt.Sprintf("access to GPG path %s requires approval", path)
	case info.isUnder(filepath.Join(info.homeDir, ".docker")):
		return core.DecisionApproval, fmt.Sprintf("access to Docker config path %s requires approval", path)
	case info.hasBase(".npmrc") || info.matchesAbsolute(filepath.Join(info.homeDir, ".npmrc")):
		return core.DecisionApproval, fmt.Sprintf("access to npm credentials %s requires approval", path)
	case info.hasBase(".pypirc") || info.matchesAbsolute(filepath.Join(info.homeDir, ".pypirc")):
		return core.DecisionApproval, fmt.Sprintf("access to PyPI credentials %s requires approval", path)
	case info.hasSensitiveExtension():
		return core.DecisionApproval, fmt.Sprintf("access to certificate or key file %s requires approval", path)
	default:
		return core.DecisionSafe, fmt.Sprintf("path %s is allowed", path)
	}
}

// Resolve an overridden installation directory as well as its lexical path,
// so a tool cannot address protected state through a different alias.
func resolvedFuseBase() string {
	base, err := filepath.Abs(config.BaseDir())
	if err != nil {
		return ""
	}
	return evalSymlinksWithFallback(base)
}

func formatNativeFileCommand(toolName string, paths []string) string {
	return toolName + " " + strings.Join(paths, " ")
}

type filePathInfo struct {
	raw             string
	cleanRaw        string
	abs             string
	slashRaw        string
	slashAbs        string
	homeDir         string
	cwd             string
	caseInsensitive bool // true on Windows: paths are compared case-insensitively
}

// pathContains checks if path contains substr, case-insensitive when ci is true.
func pathContains(path, substr string, ci bool) bool {
	if ci {
		return strings.Contains(strings.ToLower(path), strings.ToLower(substr))
	}
	return strings.Contains(path, substr)
}

// pathHasSuffix checks if path ends with suffix, case-insensitive when ci is true.
func pathHasSuffix(path, suffix string, ci bool) bool {
	if ci {
		return strings.HasSuffix(strings.ToLower(path), strings.ToLower(suffix))
	}
	return strings.HasSuffix(path, suffix)
}

// pathHasPrefix checks if path starts with prefix, case-insensitive when ci is true.
func pathHasPrefix(path, prefix string, ci bool) bool {
	if ci {
		return strings.HasPrefix(strings.ToLower(path), strings.ToLower(prefix))
	}
	return strings.HasPrefix(path, prefix)
}

// pathEquals checks if two paths are equal, case-insensitive when ci is true.
func pathEquals(a, b string, ci bool) bool {
	if ci {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func nativeFilePathInfo(path, cwd string) filePathInfo {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		homeDir = "/nonexistent-home" // fail-closed: treat ~/ paths as unresolvable
	}
	cleanCwd := filepath.Clean(cwd)
	cleanRaw := filepath.Clean(path)
	resolved := cleanRaw
	if strings.HasPrefix(path, "~/") && homeDir != "" {
		resolved = filepath.Join(homeDir, strings.TrimPrefix(path, "~/"))
	}
	if !filepath.IsAbs(resolved) && cleanCwd != "" {
		resolved = filepath.Join(cleanCwd, resolved)
	}
	// Resolve symlinks to prevent bypass via symlinked paths
	// (e.g., safe.txt -> ~/.fuse/state/secret.key).
	// If the target doesn't exist yet, resolve the nearest existing parent
	// and recompose the path so containment checks use the real target.
	resolved = evalSymlinksWithFallback(resolved)
	return filePathInfo{
		raw:             path,
		cleanRaw:        cleanRaw,
		abs:             filepath.Clean(resolved),
		slashRaw:        filepath.ToSlash(cleanRaw),
		slashAbs:        filepath.ToSlash(filepath.Clean(resolved)),
		homeDir:         evalSymlinksWithFallback(filepath.Clean(homeDir)),
		cwd:             cleanCwd,
		caseInsensitive: runtime.GOOS == "windows",
	}
}

// evalSymlinksWithFallback resolves symlinks on the given path. If the target
// doesn't exist, it walks up to the nearest existing parent, resolves that,
// and recomposes the path with the remaining suffix.
func evalSymlinksWithFallback(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	// Walk up to the nearest existing parent.
	current := path
	var suffix string
	for {
		parent := filepath.Dir(current)
		if parent == current {
			return path // reached root without finding existing dir
		}
		suffix = filepath.Join(filepath.Base(current), suffix)
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			return filepath.Join(resolved, suffix)
		}
		current = parent
	}
}

func (p *filePathInfo) matchesRelative(want string) bool {
	want = filepath.ToSlash(filepath.Clean(want))
	return pathEquals(p.slashRaw, want, p.caseInsensitive) ||
		pathHasPrefix(p.slashRaw, want+"/", p.caseInsensitive)
}

func (p *filePathInfo) matchesAbsolute(want string) bool {
	if want == "" {
		return false
	}
	return pathEquals(p.slashAbs, filepath.ToSlash(filepath.Clean(want)), p.caseInsensitive)
}

func (p *filePathInfo) containsSegment(segment string) bool {
	for _, s := range strings.Split(p.slashAbs, "/") {
		if pathEquals(s, segment, p.caseInsensitive) {
			return true
		}
	}
	return false
}

func (p *filePathInfo) endsWithPathSuffix(suffix string) bool {
	suffix = filepath.ToSlash(filepath.Clean(suffix))
	return pathEquals(p.slashRaw, suffix, p.caseInsensitive) ||
		pathEquals(p.slashAbs, suffix, p.caseInsensitive) ||
		pathHasSuffix(p.slashRaw, "/"+suffix, p.caseInsensitive) ||
		pathHasSuffix(p.slashAbs, "/"+suffix, p.caseInsensitive)
}

func (p *filePathInfo) isClaudeSettingsPath() bool {
	return p.matchesAbsolute(filepath.Join(p.homeDir, ".claude", "settings.json")) ||
		p.endsWithPathSuffix(".claude/settings.json")
}

func (p *filePathInfo) isCodexConfigPath() bool {
	return p.matchesAbsolute(filepath.Join(p.homeDir, ".codex", "config.toml")) ||
		p.endsWithPathSuffix(".codex/config.toml")
}

func (p *filePathInfo) isUnder(base string) bool {
	if base == "" {
		return false
	}
	base = filepath.Clean(base)
	absPath := p.abs
	if p.caseInsensitive {
		base = strings.ToLower(base)
		absPath = strings.ToLower(absPath)
	}
	rel, err := filepath.Rel(base, absPath)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (p *filePathInfo) hasBase(name string) bool {
	return pathEquals(filepath.Base(p.cleanRaw), name, p.caseInsensitive) ||
		pathEquals(filepath.Base(p.abs), name, p.caseInsensitive)
}

func (p *filePathInfo) isGitHookPath() bool {
	return p.matchesRelative(".git/hooks") || pathContains(p.slashAbs, "/.git/hooks/", p.caseInsensitive)
}

func (p *filePathInfo) isEnvFile() bool {
	base := filepath.Base(p.cleanRaw)
	if base == "." || base == string(filepath.Separator) {
		base = filepath.Base(p.abs)
	}
	return pathEquals(base, ".env", p.caseInsensitive) ||
		pathHasPrefix(base, ".env.", p.caseInsensitive)
}

func (p *filePathInfo) hasSensitiveExtension() bool {
	// Check both the raw path and the resolved target (for symlinks).
	for _, path := range []string{p.cleanRaw, p.abs} {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".pem", ".key", ".crt", ".p12", ".pfx", ".jks", ".keystore":
			return true
		default:
			// Not a sensitive extension; continue checking.
		}
	}
	return false
}
