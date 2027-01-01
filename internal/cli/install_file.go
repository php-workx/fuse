package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Stage a replacement alongside the target so readers never see a partially
// written agent configuration. Keep a private mode for new files and preserve
// the existing file's permissions. Do not follow configuration symlinks.
func writeInstallFile(path string, data []byte) error {
	mode, err := installFileMode(path)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".fuse-install-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() { _ = os.Remove(name) }()
	if err = file.Chmod(mode); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replaceInstallFile(name, path)
}

func installFileMode(path string) (os.FileMode, error) {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return 0, fmt.Errorf("refusing to replace non-regular file %s", path)
		}
		return info.Mode().Perm(), nil
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	return 0o600, nil
}

// Validate both Codex files before committing either side of the integration.
func validateCodexInstallFiles(configPath string) error {
	for _, path := range []string{configPath, codexHooksPathFromConfig(configPath)} {
		if _, err := installFileMode(path); err != nil {
			return err
		}
	}
	return nil
}

// Validate the containers we edit before merging. Existing unrelated matcher
// entries and their metadata stay untouched; malformed containers are errors.
func validateHookSettings(settings map[string]interface{}) error {
	return validateHookEventSettings(settings, "PreToolUse")
}

func validateClaudeHookSettings(settings map[string]interface{}) error {
	if err := validateHookSettings(settings); err != nil {
		return err
	}
	return validateHookEventSettings(settings, claudeSkillEvent)
}

func validateHookEventSettings(settings map[string]interface{}, event string) error {
	if settings == nil {
		return fmt.Errorf("expected a settings object")
	}
	raw, present := settings["hooks"]
	if !present {
		return nil
	}
	hooks, ok := raw.(map[string]interface{})
	if !ok {
		return fmt.Errorf("hooks must be an object")
	}
	raw, present = hooks[event]
	if !present {
		return nil
	}
	entries, ok := raw.([]interface{})
	if !ok {
		return fmt.Errorf("hooks.%s must be an array", event)
	}
	for _, raw := range entries {
		entry, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		if rawHooks, present := entry["hooks"]; present {
			if _, ok := rawHooks.([]interface{}); !ok {
				return fmt.Errorf("%s matcher hooks must be an array", event)
			}
		}
	}
	return nil
}

// Use a persistent OS-backed lock, as the LKG writer does. Closing the
// handle (including on process exit) releases it; never unlink a live lock.
func acquireInstallDirectoryLock(dir string, create bool) (*os.File, error) {
	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	} else if _, err := os.Stat(dir); err != nil {
		return nil, err
	}
	return acquireInstallLockFile(filepath.Join(dir, ".fuse-install.lock"))
}

// A distinct per-user lock covers the whole operation, including the gap
// between removing agent hooks and purging state. Normal FUSE_HOME is below
// the home directory, so the persistent lock survives a purge.
func acquireInstallOperationLock(purgeBase string) (*os.File, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve installer home: %w", err)
	}
	resolvedHome, err := resolvedExistingPath(home)
	if err != nil {
		return nil, err
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(resolvedHome, ".fuse-operation.lock")
	if purgeBase != "" {
		if err := validatePurgeOutsideOperationLock(purgeBase, home, path); err != nil {
			return nil, err
		}
	}
	return acquireInstallLockFile(path)
}

func validatePurgeOutsideOperationLock(base, home, lockPath string) error {
	absolute, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	if pathContains(absolute, filepath.Join(home, ".fuse-operation.lock")) || pathContains(absolute, lockPath) {
		return fmt.Errorf("refusing to purge a path containing the installer operation lock: %s", base)
	}
	if resolved, err := resolvedExistingPath(base); err == nil {
		if pathContains(resolved, lockPath) {
			return fmt.Errorf("refusing to purge a path containing the installer operation lock: %s", base)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Resolve the original component order: Abs cleans parent components, which
// could otherwise erase the effect of a symlink before filesystem resolution.
func resolvedExistingPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

func pathContains(parent, path string) bool {
	relative, err := filepath.Rel(parent, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func acquireInstallLockFile(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid installer lock %s", path)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		acquired, err := tryInstallLock(file)
		if acquired {
			return file, nil
		}
		if err != nil || time.Now().After(deadline) {
			_ = file.Close()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("installer lock busy in %s; retry when the other installation finishes", filepath.Dir(path))
		}
		time.Sleep(5 * time.Millisecond)
	}
}
