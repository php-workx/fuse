package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMode_Disabled(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FUSE_HOME", dir)
	if err := os.MkdirAll(StateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if m := Mode(); m != ModeDisabled {
		t.Errorf("Mode() = %d, want ModeDisabled (%d)", m, ModeDisabled)
	}
}

func TestMode_Enabled(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FUSE_HOME", dir)
	if err := os.MkdirAll(StateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(EnabledMarkerPath(), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := Mode(); m != ModeEnabled {
		t.Errorf("Mode() = %d, want ModeEnabled (%d)", m, ModeEnabled)
	}
}

func TestMode_DryRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FUSE_HOME", dir)
	if err := os.MkdirAll(StateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(DryRunMarkerPath(), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := Mode(); m != ModeDryRun {
		t.Errorf("Mode() = %d, want ModeDryRun (%d)", m, ModeDryRun)
	}
}

func TestMode_EnabledTakesPrecedence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FUSE_HOME", dir)
	if err := os.MkdirAll(StateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	// Both markers — enabled wins.
	_ = os.WriteFile(EnabledMarkerPath(), []byte("1"), 0o600)
	_ = os.WriteFile(DryRunMarkerPath(), []byte("1"), 0o600)
	if m := Mode(); m != ModeEnabled {
		t.Errorf("Mode() = %d, want ModeEnabled when both markers exist", m)
	}
}

func TestDryRunMarkerPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FUSE_HOME", dir)
	want := filepath.Join(dir, "state", "dryrun")
	if got := DryRunMarkerPath(); got != want {
		t.Errorf("DryRunMarkerPath() = %q, want %q", got, want)
	}
}

func TestReleaseDirectoryLayout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FUSE_HOME", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := filepath.Join(home, ".fuse")
	if got := BaseDir(); got != root {
		t.Fatalf("default BaseDir() = %q, want %q", got, root)
	}
	root = filepath.Join(home, "isolated-install")
	t.Setenv("FUSE_HOME", root)
	if err := EnsureDirectories(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{ConfigDir(), StateDir(), CacheDir()} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("expected directory %q: %v", dir, err)
		}
	}
	for _, entry := range []struct{ got, want string }{
		{ConfigPath(), filepath.Join(root, "config", "config.yaml")},
		{PolicyPath(), filepath.Join(root, "config", "policy.yaml")},
		{DBPath(), filepath.Join(root, "state", "fuse.db")},
		{SecretPath(), filepath.Join(root, "state", "secret.key")},
		{CacheDir(), filepath.Join(root, "cache")},
	} {
		if entry.got != entry.want {
			t.Errorf("path = %q, want %q", entry.got, entry.want)
		}
	}
	if !IsDisabled() {
		t.Fatal("new installation must start disabled")
	}
	if err := EnsureDirectories(); err != nil {
		t.Fatalf("repeated setup: %v", err)
	}
	blocked := filepath.Join(home, "not-a-directory")
	if err := os.WriteFile(blocked, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUSE_HOME", blocked)
	if err := EnsureDirectories(); err == nil {
		t.Fatal("setup accepted a file as install directory")
	}
}
