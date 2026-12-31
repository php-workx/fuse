package adapters

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/php-workx/fuse/internal/core"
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
