package adapters

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

// resolveExecutionCwd returns the actual directory used for classification and execution.
func resolveExecutionCwd(cwd string) (string, error) {
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	resolved, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("working directory is not a directory")
	}
	return resolved, nil
}

// A hook cannot infer the caller's working directory from its own process.
// Keep the incoming display context, but only bind grants to a resolvable absolute path.
func bindHookScopedApproval(result *core.ClassifyResult, req HookRequest, raw, source string) {
	if !result.RequiresScopedApproval() {
		return
	}
	result.ApprovalKey = ""
	if !filepath.IsAbs(req.Cwd) || req.SessionID == "" {
		return
	}
	cwd, err := resolveExecutionCwd(req.Cwd)
	if err != nil {
		return
	}
	result.ApprovalKey = core.ScopedApprovalKey(result.DecisionKey, raw, cwd, source, req.SessionID)
}

// authorizationContext is computed from the actual mediated request, never
// from the display-normalized command or the pending prompt.
type authorizationContext struct {
	key       string
	checkKey  string
	target    string
	kind      string
	cwd       string
	workspace string
}

func (a authorizationContext) request(raw, reason, session, source string) approve.ApprovalRequest {
	if a.target != "" {
		reason += " [resolved target: " + a.target + "]"
	}
	return approve.ApprovalRequest{
		DecisionKey: a.key, ActionKind: a.kind, Cwd: a.cwd, WorkspaceRoot: a.workspace,
		Command: raw, Reason: reason, SessionID: session, Source: source,
	}
}

func knownHookCwd(cwd string) string {
	if !filepath.IsAbs(cwd) {
		return ""
	}
	resolved, err := resolveExecutionCwd(cwd)
	if err != nil {
		return ""
	}
	return resolved
}

// A process-only key allows safe requests to revalidate even if approval state
// is unavailable. It is never used to look up or persist approval records.
var transientAuthorizationSecret = sync.OnceValue(func() []byte {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	return secret
})

type authorizationSigner struct {
	secret     []byte
	persistent bool
}

func loadAuthorizationSigner(create bool) authorizationSigner {
	if secret, err := os.ReadFile(config.SecretPath()); err == nil && len(secret) == 32 {
		return authorizationSigner{secret: secret, persistent: true}
	} else if create && os.IsNotExist(err) {
		// Check existing signed state before creating an installation key.
		database, secret, openErr := openDBAndSecret()
		if openErr == nil {
			_ = database.Close()
			return authorizationSigner{secret: secret, persistent: true}
		}
	}
	return authorizationSigner{secret: transientAuthorizationSecret()}
}

func (s authorizationSigner) grantKey(checkKey string) string {
	if s.persistent {
		return checkKey
	}
	return ""
}

// Reusable approvals share between run and Codex (same local shell executor).
// A hook reports Bash but cannot prove it executes through our sanitized shell.
func shellAuthorization(snapshot runtimepolicy.Snapshot, req core.ShellRequest, result *core.ClassifyResult) authorizationContext {
	signer := loadAuthorizationSigner(true)
	cwd := req.Cwd
	execution := "inline:" + runtime.GOOS + ":" + environmentDigest(signer.secret, BuildChildEnv(os.Environ()))
	if runtime.GOOS == "windows" {
		execution += core.DetectShellType(req.RawCommand).String()
	}
	if req.Source == "hook" {
		cwd = knownHookCwd(cwd)
		execution = "hook:" + hookAgent() + ":Bash:" + runtime.GOOS + ":" + environmentDigest(signer.secret, os.Environ())
	}
	once := result.RequiresScopedApproval() || cwd == ""
	unavailable := result.RequiresScopedApproval() && result.ApprovalDecisionKey() == ""
	session := ""
	if once {
		session = req.SessionID
	}
	workspace := cwd
	key := core.AuthorizationKeyV2(signer.secret, once, "shell", req.RawCommand, result.DecisionKey, cwd, workspace, execution,
		snapshot.Fingerprint(), string(result.Decision), string(result.Evidence.Status), string(result.AnalysisFloor()), session)
	a := authorizationContext{key: signer.grantKey(key), checkKey: key, kind: "shell", cwd: cwd, workspace: workspace}
	if unavailable {
		a.key = ""
	}
	return a
}

func mcpAuthorization(snapshot runtimepolicy.Snapshot, server, name string, params any, result *core.ClassifyResult, session string) authorizationContext {
	signer := loadAuthorizationSigner(true)
	data, err := json.Marshal(params)
	if err != nil {
		return authorizationContext{kind: "mcp_tool"}
	}
	once := result.RequiresScopedApproval() || strings.HasPrefix(server, "hook:")
	if !once {
		session = ""
	}
	key := core.AuthorizationKeyV2(signer.secret, once, "mcp_tool", server, name, string(data), result.DecisionKey,
		snapshot.Fingerprint(), string(result.Decision), string(result.Evidence.Status), string(result.AnalysisFloor()), session)
	a := authorizationContext{key: signer.grantKey(key), checkKey: key, kind: "mcp_tool", cwd: server}
	if server == "" {
		a.key = ""
	}
	return a
}

func nativeAuthorization(snapshot runtimepolicy.Snapshot, req HookRequest, paths []string, result *core.ClassifyResult) authorizationContext {
	signer := loadAuthorizationSigner(true)
	cwd := knownHookCwd(req.Cwd)
	once := cwd == ""
	fields := []string{"native_file", req.ToolName, string(req.ToolInput), cwd, snapshot.Fingerprint(), result.DecisionKey, string(result.Decision)}
	var targets []string
	for _, path := range paths {
		info := nativeFilePathInfo(path, cwd)
		if !filepath.IsAbs(info.abs) {
			once = true
		}
		fields = append(fields, info.abs)
		targets = append(targets, info.abs)
	}
	if once {
		fields = append(fields, req.SessionID)
	}
	key := core.AuthorizationKeyV2(signer.secret, once, fields...)
	return authorizationContext{key: signer.grantKey(key), checkKey: key, kind: "native_file", cwd: cwd, workspace: cwd, target: strings.Join(targets, ", ")}
}

func revalidateSnapshot(ctx context.Context, expectedMode config.FuseMode) (runtimepolicy.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return runtimepolicy.Snapshot{}, err
	}
	mode, err := runtimepolicy.LoadMode()
	if err != nil {
		return runtimepolicy.Snapshot{}, err
	}
	if mode != expectedMode {
		return runtimepolicy.Snapshot{}, fmt.Errorf("enforcement mode changed; fresh classification required")
	}
	return runtimepolicy.Load(false)
}

func verifyAuthorization(expected, actual authorizationContext, fresh *core.ClassifyResult) error {
	if fresh.Decision == core.DecisionBlocked || fresh.AnalysisFloor() == core.DecisionBlocked || expected.checkKey == "" || expected.checkKey != actual.checkKey {
		return fmt.Errorf("operation or policy changed after classification; fresh approval required")
	}
	return nil
}

func revalidateShell(ctx context.Context, mode config.FuseMode, req core.ShellRequest, expected authorizationContext) error {
	snapshot, err := revalidateSnapshot(ctx, mode)
	if err != nil {
		return err
	}
	if req.Source != "hook" {
		cwd, cwdErr := resolveExecutionCwd(req.Cwd)
		if cwdErr != nil {
			return cwdErr
		}
		if cwd != req.Cwd {
			return fmt.Errorf("execution working directory changed")
		}
	} else {
		req.Cwd = knownHookCwd(req.Cwd)
	}
	req.URLPolicy = snapshot.URLs
	result, err := core.ClassifyContext(ctx, req, snapshot.Evaluator)
	if err != nil {
		return err
	}
	return verifyAuthorization(expected, shellAuthorization(snapshot, req, result), result)
}

func environmentDigest(secret []byte, env []string) string {
	// The final value of duplicate entries is the child environment value.
	values := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			if runtime.GOOS == "windows" {
				key = strings.ToUpper(key)
			}
			values[key] = value
		}
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fields := []string{"environment"}
	for _, key := range keys {
		fields = append(fields, key, values[key])
	}
	return core.AuthorizationKeyV2(secret, false, fields...)
}
