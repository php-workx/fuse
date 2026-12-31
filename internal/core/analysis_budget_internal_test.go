package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestBinaryTOFUBoundedIdentityChangeAttempts(t *testing.T) {
	dir := t.TempDir()
	original, replacement := filepath.Join(dir, "original"), filepath.Join(dir, "replacement")
	for _, path := range []string{original, replacement} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tofu := NewBinaryTOFUWithInterpreter(func(string) bool { return true })
	attempts := 0
	decision, _ := tofu.verifyWithBudget(t.Context(), original, &analysisRun{}, func(string) (os.FileInfo, error) {
		attempts++
		// A different real inode simulates a path replaced between stat and open.
		return os.Stat(replacement)
	})
	if decision != DecisionApproval || attempts != maxBinaryVerifyAttempts {
		t.Fatalf("unstable identity was not bounded: decision=%s stat attempts=%d", decision, attempts)
	}
	if d, _ := tofu.Verify(original); d != "" {
		t.Fatalf("incomplete verification polluted identity cache: %s", d)
	}
}

func TestFullDigestRetainedAndAggregateHashBudgetEnforced(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "fixture.sh")
	data := []byte("# fixture\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	run := &analysisRun{hashBytes: maxAnalysisHashedBytes - int64(len(data))*2 + 1}
	inspection, err := inspectFileWithBudget(t.Context(), path, 4, run)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	if inspection.Hash != hex.EncodeToString(digest[:]) || !inspection.Truncated || run.hashBytes != maxAnalysisHashedBytes-int64(len(data))+1 {
		t.Fatalf("complete digest or aggregate byte accounting incorrect: %+v", inspection)
	}
	second, err := inspectFileWithBudget(t.Context(), path, 4, run)
	if err != nil {
		t.Fatal(err)
	}
	if second.Hash != "" || second.Evidence.Status != AnalysisIncomplete || second.Evidence.Floor() != DecisionApproval || !run.exhausted(t.Context()) {
		t.Fatalf("aggregate hash budget did not stop subsequent full digest: %+v", second)
	}
}

func TestHashReaderCancellationBetweenReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(path, []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := &analysisRun{}
	reader := budgetHashReader{reader: &io.LimitedReader{R: file, N: 6}, run: run}
	buf := make([]byte, 3)
	if n, err := reader.read(ctx, buf); n != 3 || err != nil {
		t.Fatalf("first read: %d %v", n, err)
	}
	cancel()
	if n, err := reader.read(ctx, buf); n != 0 || !errors.Is(err, errAnalysisBudget) || run.hashBytes != 3 {
		t.Fatalf("read proceeded after cancellation: bytes=%d error=%v total=%d", n, err, run.hashBytes)
	}
}

func TestBinaryTOFUCacheRetainsUnchangedInode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	tofu := NewBinaryTOFUWithInterpreter(func(string) bool { return true })
	if d, _ := tofu.Verify(path); d != "" {
		t.Fatalf("first verification: %s", d)
	}
	run := &analysisRun{}
	if d, _ := tofu.verifyWithBudget(t.Context(), path, run, os.Stat); d != "" {
		t.Fatalf("cached verification: %s", d)
	}
	if run.hashBytes != 0 {
		t.Fatalf("unchanged inode was unnecessarily rehashed: %d bytes", run.hashBytes)
	}
}
