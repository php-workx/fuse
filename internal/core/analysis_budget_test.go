package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

// A sparse disposable file exercises hash limits without generating large data.
func TestClassifierDoesNotClaimOversizedFullHash(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "large-fixture.sh")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(33 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := core.Classify(core.ShellRequest{RawCommand: "bash ./large-fixture.sh", Cwd: cwd}, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	if r.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, core.EvidenceBudgetExhausted) {
		t.Fatalf("unbounded file hash: %+v", r.Evidence)
	}
	for _, sub := range r.SubResults {
		if sub.FileHash != "" {
			t.Fatal("oversized file received a full-content hash")
		}
	}
}

func TestBinaryTOFUDeniesOversizedIdentityHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic-interpreter")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(257 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	tofu := core.NewBinaryTOFUWithInterpreter(func(string) bool { return true })
	decision, _ := tofu.Verify(path)
	if decision != core.DecisionApproval {
		t.Fatalf("oversized binary identity unexpectedly accepted: %s", decision)
	}
}

func TestBinaryTOFURehashesReplacementWithSameMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture-interpreter")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	tofu := core.NewBinaryTOFUWithInterpreter(func(string) bool { return true })
	if d, _ := tofu.Verify(path); d != "" {
		t.Fatalf("first inspection: %s", d)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(dir, "replacement")
	if err = os.WriteFile(replacement, []byte("modified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if d, _ := tofu.Verify(path); d != core.DecisionBlocked {
		t.Fatalf("replacement binary with matching size/time not detected: %s", d)
	}
}
