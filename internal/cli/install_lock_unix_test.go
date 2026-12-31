//go:build !windows

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestInstallAndUninstallRespectHeldIntegrationLock(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("FUSE_HOME", filepath.Join(root, "fuse"))
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(root, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	const existing = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate","timeout":300}]}]},"fixture":"keep"}`
	writeInstallFixture(t, settings, existing)
	held, err := os.OpenFile(filepath.Join(dir, ".fuse-install.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := installClaude(false); err == nil {
		t.Error("held lock did not prevent concurrent install")
	}
	assertInstallFixture(t, settings, existing)
	if err := uninstallClaude(); err == nil {
		t.Error("held lock did not prevent concurrent uninstall")
	}
	assertInstallFixture(t, settings, existing)
	if err := unix.Flock(int(held.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := installClaude(false); err != nil {
		t.Fatalf("install should recover after release: %v", err)
	}
	if err := uninstallClaude(); err != nil {
		t.Fatalf("uninstall should recover after release: %v", err)
	}
}

func TestOperationLockBlocksInstallAndPurge(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("PATH", t.TempDir())
	fuseHome := filepath.Join(root, "fuse")
	t.Setenv("FUSE_HOME", fuseHome)
	if err := os.Mkdir(fuseHome, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(fuseHome, "fixture-state")
	writeInstallFixture(t, marker, "keep")
	dir := filepath.Join(root, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	const existing = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate"}]}]},"fixture":"keep"}`
	writeInstallFixture(t, settings, existing)
	lock, err := os.OpenFile(filepath.Join(root, ".fuse-operation.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := installClaude(false); err == nil {
		t.Error("concurrent install ignored operation lock")
	}
	if err := installCodexWithProfile(""); err == nil {
		t.Error("concurrent Codex install ignored operation lock")
	}
	if _, err := os.Stat(filepath.Join(root, "codex", "config.toml")); !os.IsNotExist(err) {
		t.Errorf("Codex settings created despite held operation lock: %v", err)
	}
	previous := uninstallPurge
	uninstallPurge = true
	t.Cleanup(func() { uninstallPurge = previous })
	if err := uninstallCmd.RunE(uninstallCmd, nil); err == nil {
		t.Error("concurrent purge ignored operation lock")
	}
	assertInstallFixture(t, settings, existing)
	assertInstallFixture(t, marker, "keep")
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := uninstallCmd.RunE(uninstallCmd, nil); err != nil {
		t.Fatalf("purge after release: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("successful purge did not remove fixture state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".fuse-operation.lock")); err != nil {
		t.Fatalf("purge removed persistent operation lock: %v", err)
	}
	if err := installClaude(false); err != nil {
		t.Fatalf("reinstall after purge: %v", err)
	}
}

func TestClaudeFIFOSettingsRejectedWithoutBlocking(t *testing.T) {
	for _, operation := range []string{"install", "uninstall"} {
		t.Run(operation, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			t.Setenv("FUSE_HOME", filepath.Join(root, "fuse"))
			t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
			t.Setenv("PATH", t.TempDir())
			dir := filepath.Join(root, ".claude")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			settings := filepath.Join(dir, "settings.json")
			if err := unix.Mkfifo(settings, 0o600); err != nil {
				t.Fatal(err)
			}
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-test.run=^TestClaudeFIFOOperationHelper$")
			cmd.Env = append(os.Environ(), "FUSE_TEST_FIFO_OPERATION="+operation, "GORACE=atexit_sleep_ms=0")
			output, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("%s blocked trying to read the FIFO", operation)
			}
			if err != nil {
				t.Fatalf("%s did not reject nonregular settings: %v\n%s", operation, err, output)
			}
			info, err := os.Lstat(settings)
			if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
				t.Fatalf("FIFO changed: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "fuse")); !os.IsNotExist(err) {
				t.Fatalf("state created before rejecting FIFO: %v", err)
			}
		})
	}
}

func TestClaudeFIFOOperationHelper(t *testing.T) {
	var err error
	switch os.Getenv("FUSE_TEST_FIFO_OPERATION") {
	case "install":
		err = installClaude(false)
	case "uninstall":
		err = uninstallClaude()
	default:
		t.Skip("subprocess helper")
	}
	if err == nil || !strings.Contains(err.Error(), "non-regular file") {
		t.Fatalf("expected nonregular settings rejection, got %v", err)
	}
}

func TestPurgeHoldsOperationLockAcrossAgentCleanup(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", t.TempDir())
	codex := filepath.Join(root, "codex")
	fuseHome := filepath.Join(root, "fuse")
	claude := filepath.Join(root, ".claude")
	t.Setenv("CODEX_HOME", codex)
	t.Setenv("FUSE_HOME", fuseHome)
	for _, dir := range []string{codex, fuseHome, claude} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	settings := filepath.Join(claude, "settings.json")
	marker := filepath.Join(fuseHome, "fixture-state")
	writeInstallFixture(t, settings, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fuse hook evaluate"}]}]}}`)
	writeInstallFixture(t, marker, "keep")
	// Hold the second integration's lock: the purge will clean Claude, but
	// cannot progress past Codex until the test releases this handle.
	codexLock, err := os.OpenFile(filepath.Join(codex, ".fuse-install.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer codexLock.Close()
	if err := unix.Flock(int(codexLock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runUninstall(true) }()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	observed := false
	for !observed {
		select {
		case err := <-done:
			t.Fatalf("purge completed instead of waiting for second integration: %v", err)
		case <-deadline.C:
			_ = unix.Flock(int(codexLock.Fd()), unix.LOCK_UN)
			<-done
			t.Fatal("first integration cleanup was not observed")
		case <-ticker.C:
			data, err := os.ReadFile(settings)
			observed = err == nil && !strings.Contains(string(data), fuseHookCommand)
		}
	}
	// A second installer would otherwise be able to re-register Claude while
	// the purge is between integrations. The whole-operation lock must still
	// exclude it, even though the Claude directory lock has been released.
	globalPath := filepath.Join(root, ".fuse-operation.lock")
	globalLock, openErr := os.OpenFile(globalPath, os.O_CREATE|os.O_RDWR, 0o600)
	var lockErr error
	if openErr == nil {
		lockErr = unix.Flock(int(globalLock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		_ = globalLock.Close()
	}
	_, markerErr := os.Stat(marker)
	if err := unix.Flock(int(codexLock.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("purge did not finish after releasing Codex lock: %v", err)
	}
	if openErr != nil || (!errors.Is(lockErr, unix.EWOULDBLOCK) && !errors.Is(lockErr, unix.EAGAIN)) {
		t.Fatalf("operation lock not held across cleanup: open=%v, lock=%v", openErr, lockErr)
	}
	if markerErr != nil {
		t.Fatalf("purge removed state before other agent cleanup: %v", markerErr)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("completed purge retained fixture state: %v", err)
	}
	if err := installClaude(false); err != nil {
		t.Fatalf("reinstall after completed purge: %v", err)
	}
}
