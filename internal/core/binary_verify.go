package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// binaryEntry caches hash and stat metadata for a verified binary.
type binaryEntry struct {
	hash     string
	mtime    time.Time
	size     int64
	observed os.FileInfo
}

// BinaryTOFU implements Trust-on-First-Use verification for interpreter binaries.
// On first invocation, the resolved binary path is hashed and cached. On subsequent
// invocations, the hash is verified. If the hash changes mid-session, the command
// is BLOCKED (binary substitution attack).
type BinaryTOFU struct {
	mu            sync.Mutex
	entries       map[string]binaryEntry // resolved path → cached entry
	isInterpreter func(string) bool
}

// NewBinaryTOFU creates a new session-scoped TOFU verifier.
func NewBinaryTOFU() *BinaryTOFU {
	return NewBinaryTOFUWithInterpreter(IsInterpreter)
}

// NewBinaryTOFUWithInterpreter creates a TOFU verifier with a custom
// interpreter predicate, primarily for tests.
func NewBinaryTOFUWithInterpreter(isInterpreter func(string) bool) *BinaryTOFU {
	return &BinaryTOFU{
		entries:       make(map[string]binaryEntry),
		isInterpreter: isInterpreter,
	}
}

// interpreterBasenames are commands that execute arbitrary code and warrant
// binary identity verification.
var interpreterBasenames = map[string]bool{
	"python": true, "python3": true, "python2": true,
	"node": true, "nodejs": true,
	"bash": true, "sh": true, "zsh": true,
	"ruby": true, "perl": true,
}

// IsInterpreter returns true if the basename or path resolves to a tracked interpreter.
func IsInterpreter(command string) bool {
	return interpreterBasenames[filepath.Base(command)]
}

// Verify checks the binary identity for a resolved interpreter path.
// Returns (decision, reason). Empty decision means TOFU passed or not applicable.
// Uses stat-based caching: only re-hashes when mtime or size changes.
func (t *BinaryTOFU) Verify(resolvedPath string) (Decision, string) {
	return t.verifyWithBudget(context.Background(), resolvedPath, &analysisRun{}, os.Stat)
}

func (t *BinaryTOFU) verifyWithBudget(ctx context.Context, resolvedPath string, run *analysisRun, stat func(string) (os.FileInfo, error)) (Decision, string) {
	isInterpreter := t.isInterpreter
	if isInterpreter == nil {
		isInterpreter = IsInterpreter
	}
	if !isInterpreter(resolvedPath) {
		return "", ""
	}
	basename := filepath.Base(resolvedPath)
	for attempt := 0; attempt < maxBinaryVerifyAttempts; attempt++ {
		if !run.consumeRead(ctx) {
			return DecisionApproval, "binary identity analysis budget exhausted"
		}
		info, err := stat(resolvedPath)
		if err != nil {
			return DecisionApproval, fmt.Sprintf("cannot stat binary %s: %v", basename, err)
		}
		if !info.Mode().IsRegular() {
			return DecisionApproval, "binary identity is not a regular file"
		}
		if t.cachedAndUnchanged(resolvedPath, info) {
			return "", ""
		}
		if !run.canHashSize(ctx, info.Size(), maxAnalysisHashedBytes) {
			return DecisionApproval, "binary identity analysis budget exhausted"
		}
		_, currentHash, err := hashBoundedFile(ctx, resolvedPath, info, 0, run)
		if errors.Is(err, errAnalysisInputChanged) {
			continue
		}
		if err != nil {
			return DecisionApproval, fmt.Sprintf("cannot verify binary identity for %s: %v", basename, err)
		}
		latestInfo, err := stat(resolvedPath)
		if err != nil {
			return DecisionApproval, fmt.Sprintf("cannot stat binary %s: %v", basename, err)
		}
		if !sameObservedFile(info, latestInfo) {
			continue
		}
		return t.compareAndStore(resolvedPath, basename, currentHash, latestInfo)
	}
	return DecisionApproval, "binary changed repeatedly during identity verification"
}

func (t *BinaryTOFU) cachedAndUnchanged(path string, info os.FileInfo) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, exists := t.entries[path]
	return exists && entry.mtime.Equal(info.ModTime()) && entry.size == info.Size() && os.SameFile(entry.observed, info)
}

// compareAndStore checks the newly computed hash against any cached entry and
// stores the result. Returns (decision, reason).
func (t *BinaryTOFU) compareAndStore(path, basename, currentHash string, info os.FileInfo) (Decision, string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, exists := t.entries[path]
	if exists && entry.hash == currentHash && entry.mtime.Equal(info.ModTime()) && entry.size == info.Size() && os.SameFile(entry.observed, info) {
		return "", "" // Another goroutine updated while we were hashing.
	}
	if exists && entry.hash != currentHash {
		return DecisionBlocked, fmt.Sprintf(
			"binary identity changed for %s (%s): expected %s, got %s",
			basename, path, hashPrefix(entry.hash), hashPrefix(currentHash),
		)
	}

	t.entries[path] = binaryEntry{hash: currentHash, mtime: info.ModTime(), size: info.Size(), observed: info}
	return "", ""
}

func hashPrefix(hash string) string {
	if len(hash) <= 12 {
		return hash
	}
	return hash[:12]
}

// defaultTOFU is the session-scoped singleton used by the classification pipeline.
// Protected by defaultTOFUMu for safe Reset during tests.
var (
	defaultTOFU   = NewBinaryTOFU()
	defaultTOFUMu sync.Mutex
)

// VerifyBinaryIdentity checks the interpreter binary using the session-scoped TOFU.
func VerifyBinaryIdentity(resolvedPath string) (Decision, string) {
	return verifyBinaryIdentityWithBudget(context.Background(), resolvedPath, &analysisRun{})
}

func verifyBinaryIdentityWithBudget(ctx context.Context, resolvedPath string, run *analysisRun) (Decision, string) {
	defaultTOFUMu.Lock()
	t := defaultTOFU
	defaultTOFUMu.Unlock()
	return t.verifyWithBudget(ctx, resolvedPath, run, os.Stat)
}

// ResetBinaryTOFU clears the session cache. Safe for concurrent use.
func ResetBinaryTOFU() {
	defaultTOFUMu.Lock()
	defaultTOFU = NewBinaryTOFU()
	defaultTOFUMu.Unlock()
}
