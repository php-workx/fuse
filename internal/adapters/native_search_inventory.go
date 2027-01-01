package adapters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/php-workx/fuse/internal/core"
)

const (
	maxNativeSearchEntries = 1024
	maxNativeSearchDepth   = 32
	nativeSearchBudget     = 100 * time.Millisecond
)

func searchMetadata(path string, info os.FileInfo) string {
	// Metadata only, never file contents. JSON delimiters preserve boundaries.
	raw, _ := json.Marshal([]string{path, info.Mode().String(), fmt.Sprint(info.Size()), info.ModTime().UTC().Format(time.RFC3339Nano)})
	return string(raw)
}

func searchInventoryDigest(entries []string) string {
	sort.Strings(entries)
	h := sha256.New()
	for _, entry := range entries {
		_, _ = h.Write([]byte(entry))
		_, _ = h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

type searchDirectoryEntry struct {
	path  string
	info  os.FileInfo
	depth int
}

type searchInventory struct {
	cwd     string
	entries []string
	count   int
}

// Inventory every possible descendant rather than rely on best-effort host
// ignore/filter semantics. A conservative veto is required if the scope
// cannot be bounded, includes a protected path, or contains a symlink.
func observeSearchDirectory(ctx context.Context, tool, root, cwd string, info os.FileInfo) (string, *core.ClassifyResult) {
	bounded, cancel := context.WithTimeout(ctx, nativeSearchBudget)
	defer cancel()
	inventory := searchInventory{cwd: cwd}
	err := inventory.scan(bounded, searchDirectoryEntry{path: root, info: info})
	result := &core.ClassifyResult{
		Decision: core.DecisionApproval, DecisionKey: core.ComputeDecisionKey(tool, ""),
		Reason:   "directory search requires one-use approval; matched descendants are not proven",
		Evidence: core.NewAnalysisEvidence(core.AnalysisIncomplete, core.EvidenceDynamicTarget, core.DecisionApproval),
	}
	if err != nil {
		result.Decision = core.DecisionBlocked
		result.Reason = err.Error()
		result.Evidence = core.NewAnalysisEvidence(core.AnalysisIncomplete, core.EvidenceInspectionUnavailable, core.DecisionBlocked)
		return "", result
	}
	return searchInventoryDigest(inventory.entries), result
}

func (inv *searchInventory) scan(ctx context.Context, dir searchDirectoryEntry) error {
	if ctx.Err() != nil || dir.depth > maxNativeSearchDepth {
		return fmt.Errorf("native search exceeds bounded inventory")
	}
	f, err := os.Open(dir.path)
	if err != nil {
		return fmt.Errorf("native search directory cannot be verified")
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !actual.IsDir() || !os.SameFile(dir.info, actual) {
		return fmt.Errorf("native search directory changed")
	}
	inv.entries = append(inv.entries, searchMetadata(dir.path, actual))
	for {
		entries, readErr := f.ReadDir(32)
		for _, entry := range entries {
			if err := inv.visit(ctx, dir, entry); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			if ctx.Err() != nil {
				return fmt.Errorf("native search exceeds bounded inventory")
			}
			after, statErr := f.Stat()
			if statErr != nil || !os.SameFile(actual, after) || !actual.ModTime().Equal(after.ModTime()) {
				return fmt.Errorf("native search directory changed")
			}
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("native search directory cannot be verified")
		}
	}
}

func (inv *searchInventory) visit(ctx context.Context, dir searchDirectoryEntry, entry os.DirEntry) error {
	inv.count++
	if ctx.Err() != nil || inv.count > maxNativeSearchEntries {
		return fmt.Errorf("native search exceeds bounded inventory")
	}
	path := filepath.Join(dir.path, entry.Name())
	// DirEntry.Info can return cached metadata on Windows. The current
	// path must still exist and be a supported entry at observation time.
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("native search target cannot be verified")
	}
	if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
		return fmt.Errorf("native search scope contains a symlink or unsupported entry")
	}
	if searchPathDecision(path, inv.cwd) == core.DecisionBlocked {
		return fmt.Errorf("native search scope contains a protected path")
	}
	if info.IsDir() {
		return inv.scan(ctx, searchDirectoryEntry{path: path, info: info, depth: dir.depth + 1})
	}
	inv.entries = append(inv.entries, searchMetadata(path, info))
	return nil
}
