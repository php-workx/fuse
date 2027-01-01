package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

const (
	maxNativeSearchPath    = 4096
	maxNativeSearchPattern = 8192
)

func isNativeSearchTool(tool string) bool { return tool == "Grep" || tool == "Glob" }

type nativeSearchObservation struct {
	result            *core.ClassifyResult
	root, cwd, digest string
	info              os.FileInfo
}

// Accept documented search fields only; new path selectors need deliberate support.
func decodeNativeSearch(req HookRequest) (string, error) {
	fields, err := decodeJSONObject(req.ToolInput)
	if err != nil {
		return "", fmt.Errorf("invalid native search input")
	}
	pattern, ok := fields["pattern"].(string)
	if !ok || pattern == "" || len(pattern) > maxNativeSearchPattern || strings.ContainsRune(pattern, 0) || strings.HasPrefix(pattern, "-") {
		return "", fmt.Errorf("invalid native search pattern")
	}
	if req.ToolName == "Glob" && !boundedRelativeGlob(pattern) {
		return "", fmt.Errorf("unverified glob pattern")
	}
	for name, value := range fields {
		if !validNativeSearchField(req.ToolName, name, value) {
			return "", fmt.Errorf("unsupported or malformed native search field")
		}
	}
	path := "."
	if supplied, exists := fields["path"]; exists {
		path, ok = supplied.(string)
		if !ok || !validSearchPath(path) {
			return "", fmt.Errorf("invalid native search path")
		}
	}
	return path, nil
}

func validNativeSearchField(tool, name string, value any) bool {
	switch name {
	case "pattern", "path":
		_, ok := value.(string)
		return ok
	}
	if tool != "Grep" {
		return false
	}
	switch name {
	case "glob":
		v, ok := value.(string)
		return ok && boundedRelativeGlob(v)
	case "type":
		v, ok := value.(string)
		return value == nil || (ok && v != "" && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "\x00\r\n"))
	case "output_mode":
		return value == nil || value == "content" || value == "files_with_matches" || value == "count"
	case "-i", "-n", "-o", "multiline":
		_, ok := value.(bool)
		return ok || value == nil
	case "-A", "-B", "-C", "context", "head_limit", "offset":
		if value == nil {
			return true
		}
		num, ok := value.(json.Number)
		if !ok {
			return false
		}
		n, err := num.Int64()
		return err == nil && n >= 0
	default:
		return false
	}
}

func validSearchPath(path string) bool {
	if strings.TrimSpace(path) == "" || len(path) > maxNativeSearchPath || strings.ContainsAny(path, "$%\x00\r\n") ||
		strings.HasPrefix(path, "~") || strings.HasPrefix(path, "-") {
		return false
	}
	volume := filepath.VolumeName(path)
	if strings.Contains(path[len(volume):], ":") || strings.HasPrefix(path, "\\") ||
		(!filepath.IsAbs(path) && strings.HasPrefix(filepath.ToSlash(path), "/")) {
		return false
	}
	// Reject drive-relative, device and network paths; a fully qualified local
	// filesystem path is required for a provable root.
	return volume == "" || (filepath.IsAbs(path) && !strings.HasPrefix(volume, `\\`))
}

// Do not interpret undocumented glob expansion syntax or paths outside the
// stated directory. Wildcards are allowed only as relative filter data.
func boundedRelativeGlob(pattern string) bool {
	if pattern == "" || len(pattern) > maxNativeSearchPattern || strings.HasPrefix(pattern, "/") ||
		strings.HasPrefix(pattern, "~") || strings.HasPrefix(pattern, "!") || strings.ContainsAny(pattern, "\\:{}[]()$%\x00\r\n") {
		return false
	}
	for _, segment := range strings.Split(pattern, "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

func observeNativeSearch(ctx context.Context, req HookRequest) (nativeSearchObservation, error) {
	path, err := decodeNativeSearch(req)
	if err != nil {
		return nativeSearchObservation{}, err
	}
	cwd := knownHookCwd(req.Cwd)
	if cwd == "" {
		return nativeSearchObservation{}, fmt.Errorf("native search working directory is unverified")
	}
	// Join without cleaning so EvalSymlinks sees the real symlink/parent order.
	raw := path
	if !filepath.IsAbs(raw) {
		raw = cwd + string(filepath.Separator) + raw
	}
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil || !filepath.IsAbs(resolved) {
		return nativeSearchObservation{}, fmt.Errorf("native search target is unverified")
	}
	info, err := os.Stat(resolved)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) || (req.ToolName == "Glob" && !info.IsDir()) {
		return nativeSearchObservation{}, fmt.Errorf("unsupported native search target")
	}
	obs := nativeSearchObservation{root: resolved, cwd: cwd, info: info}
	decision := core.MaxDecision(searchPathDecision(raw, cwd), searchPathDecision(resolved, cwd))
	obs.result = &core.ClassifyResult{
		Decision: decision, DecisionKey: core.ComputeDecisionKey(req.ToolName, ""), Reason: "verified native search file target",
		Evidence: core.NewAnalysisEvidence(core.AnalysisComplete, core.EvidenceKnownSafe, decision),
	}
	switch {
	case decision == core.DecisionBlocked:
		obs.result.Reason = "native search targets a protected path"
		obs.result.Evidence = core.NewAnalysisEvidence(core.AnalysisComplete, core.EvidenceHardcodedBlock, core.DecisionBlocked)
	case info.IsDir():
		obs.digest, obs.result = observeSearchDirectory(ctx, req.ToolName, resolved, cwd, info)
	case decision == core.DecisionApproval:
		obs.result.Reason = "native search of a sensitive file requires approval"
		obs.result.Evidence = core.NewAnalysisEvidence(core.AnalysisComplete, core.EvidenceKnownRisk, core.DecisionApproval)
	}
	if !info.IsDir() {
		obs.digest = searchInventoryDigest([]string{searchMetadata(resolved, info)})
	}
	return obs, nil
}

func searchPathDecision(path, cwd string) core.Decision {
	// Native file policy recognizes git-hook descendants; also recognize the
	// directory itself as a search root.
	info := nativeFilePathInfo(path, cwd)
	if info.endsWithPathSuffix(".git/hooks") {
		return core.DecisionBlocked
	}
	decision, _ := classifyNativeFileInfo(path, cwd, info)
	return decision
}

func nativeSearchAuthorization(snapshot runtimepolicy.Snapshot, req HookRequest, obs nativeSearchObservation) authorizationContext {
	signer := loadAuthorizationSigner(true)
	key := core.AuthorizationKeyV2(signer.secret, true, "native_search", hookAgent(), req.HookEventName, req.ToolName, string(req.ToolInput),
		obs.root, obs.cwd, obs.digest, req.SessionID, req.ToolUseID, snapshot.Fingerprint(), string(obs.result.Decision), string(obs.result.AnalysisFloor()))
	auth := authorizationContext{checkKey: key, key: signer.grantKey(key), kind: "native_file", cwd: obs.cwd, workspace: obs.cwd, target: obs.root}
	if strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(req.ToolUseID) == "" || obs.digest == "" || obs.result.Decision == core.DecisionBlocked {
		auth.key = ""
	}
	return auth
}

func handleNativeSearch(ctx context.Context, req HookRequest, stderr io.Writer, snapshot runtimepolicy.Snapshot, dryRun bool) int {
	obs, err := observeNativeSearch(ctx, req)
	if err != nil {
		fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s.\n", err)
		return 2
	}
	result := obs.result
	// Do not retain the regex or candidate inventory in ordinary classification logs.
	display := req.ToolName + " " + obs.root
	if dryRun || result.Decision == core.DecisionBlocked {
		logHookEventWithVerdict(req.SessionID, display, req.Cwd, result, result.Decision, result.Decision, snapshot, nil)
		if dryRun {
			return 0
		}
		fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s. Narrow the search.\n", result.Reason)
		return 2
	}
	auth := nativeSearchAuthorization(snapshot, req, obs)
	verify := func() error {
		fresh, err := revalidateSnapshot(ctx, config.ModeEnabled)
		if err != nil {
			return err
		}
		r, err := observeNativeSearch(ctx, req)
		if err != nil || !os.SameFile(obs.info, r.info) {
			return fmt.Errorf("native search scope changed; request fresh authorization")
		}
		return verifyAuthorization(auth, nativeSearchAuthorization(fresh, req, r), r.result)
	}
	if result.Decision == core.DecisionSafe {
		code := allowHookAfterVerification(stderr, verify)
		if code == 0 {
			logHookEventWithVerdict(req.SessionID, display, req.Cwd, result, result.Decision, result.Decision, snapshot, nil)
		}
		return code
	}
	if auth.key == "" {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Native search approval requires verified request identity.")
		return 2
	}
	return handleApproval(ctx, stderr, hookApprovalInput{
		req: req, result: result, cfg: snapshot.Config, policyState: string(snapshot.Policy.State),
		authorization: auth, raw: req.ToolName + " " + string(req.ToolInput), logCommand: display, verify: verify,
	})
}
