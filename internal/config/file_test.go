package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadBoundedFileIntegrity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.yaml")
	if _, _, missing, err := ReadBoundedFile(path, 4); !missing || err == nil {
		t.Fatalf("absent: missing=%v err=%v", missing, err)
	}
	if _, _, missing, err := ReadBoundedFile(dir, 4); missing || err == nil {
		t.Fatalf("directory: missing=%v err=%v", missing, err)
	}
	if err := os.WriteFile(path, []byte("abcde"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, missing, err := ReadBoundedFile(path, 4); missing || err == nil {
		t.Fatalf("oversize: missing=%v err=%v", missing, err)
	}
	if body, modified, missing, err := ReadBoundedFile(path, 5); string(body) != "abcde" || missing || err != nil || modified.IsZero() {
		t.Fatalf("valid file: %q %v %v %v", body, modified, missing, err)
	}
	broken := filepath.Join(dir, "broken")
	if err := os.Symlink(filepath.Join(dir, "absent"), broken); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, _, missing, err := ReadBoundedFile(broken, 5); missing || err == nil {
		t.Fatalf("dangling symlink treated as missing: %v %v", missing, err)
	}
}
