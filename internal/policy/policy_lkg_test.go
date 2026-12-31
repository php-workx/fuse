package policy

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestLoadPolicyWithLKG_Success(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.yaml")

	// Write a valid policy.
	err := os.WriteFile(policyPath, []byte(`
version: "1"
rules:
  - pattern: "^rm -rf /"
    action: "block"
    reason: "dangerous"
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadPolicyWithLKG(policyPath, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Rules) != 1 {
		t.Fatalf("expected 1 rule, got %d", len(cfg.Rules))
	}

	// Verify LKG was created.
	lkgPath := policyPath + lkgSuffix
	if _, statErr := os.Stat(lkgPath); statErr != nil {
		t.Fatalf("LKG file not created: %v", statErr)
	}
}

func TestLoadPolicyWithLKG_ParseError_FallsBack(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.yaml")
	lkgPath := policyPath + lkgSuffix

	// Write a valid LKG first.
	err := writeLKGBytes([]byte(`version: "1"
rules:
  - pattern: "^rm -rf /"
    action: "block"
    reason: "from LKG"
`), policyPath, lkgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Write a broken policy.
	err = os.WriteFile(policyPath, []byte(`{invalid yaml content`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadPolicyWithLKG(policyPath, 0)
	if err != nil {
		t.Fatalf("expected LKG fallback, got error: %v", err)
	}
	if len(cfg.Rules) != 1 {
		t.Fatalf("expected 1 rule from LKG, got %d", len(cfg.Rules))
	}
	if cfg.Rules[0].Reason != "from LKG" {
		t.Errorf("expected reason 'from LKG', got %q", cfg.Rules[0].Reason)
	}
}

func TestLoadPolicyWithLKG_NoLKG_Fails(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.yaml")

	// Write a broken policy, no LKG exists.
	err := os.WriteFile(policyPath, []byte(`{invalid yaml`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = LoadPolicyWithLKG(policyPath, 0)
	if err == nil {
		t.Fatal("expected error when both policy and LKG are unavailable")
	}
}

func TestLoadPolicyWithLKG_StaleLKG(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.yaml")
	lkgPath := policyPath + lkgSuffix

	// Write LKG.
	err := writeLKGBytes([]byte(`version: "1"
rules: []
`), policyPath, lkgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Set LKG modification time to 8 days ago.
	staleTime := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(lkgPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	// Write broken policy.
	err = os.WriteFile(policyPath, []byte(`{broken`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = LoadPolicyWithLKG(policyPath, 7*24*time.Hour)
	if err == nil {
		t.Fatal("expected error for stale LKG")
	}
}

func TestPolicyIntegrityMissingPrimaryPreservesLKG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte("rules: [{pattern: echo, action: block}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPolicyWithLKG(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadPolicyWithLKG(path, time.Hour)
	if err != nil || cfg == nil || len(cfg.Rules) != 1 {
		t.Fatalf("missing primary lost previous policy: cfg=%v err=%v", cfg, err)
	}
}

func TestPolicyIntegrityRejectsTamperedLKG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte("rules: [{pattern: echo, action: block}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPolicyWithLKG(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(path + lkgSuffix)
	if err != nil {
		t.Fatal(err)
	}
	snapshot = append(snapshot, []byte("# modified body\n")...)
	if err := os.WriteFile(path+lkgSuffix, snapshot, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPolicyWithLKG(path, time.Hour); err == nil {
		t.Fatal("accepted modified LKG body")
	}
}

func TestPolicyIntegrityConcurrentLKGRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte("rules: [{pattern: echo, action: block}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snap, err := LoadSnapshot(path, true, time.Hour, true)
			if err != nil || snap.State != StatePrimary || snap.Warning != "" {
				t.Errorf("refresh: %+v %v", snap, err)
			}
		}()
	}
	wg.Wait()
	cfg, err := LoadLKG(path+lkgSuffix, time.Hour)
	if err != nil || cfg == nil || len(cfg.Rules) != 1 {
		t.Fatalf("final snapshot: %v %v", cfg, err)
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".policy-lkg-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("temporary files: %v %v", leftovers, err)
	}
}

func TestPolicyIntegrityFutureTimestampRejects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := writeLKGBytes([]byte("rules: []\n"), path, path+lkgSuffix); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path+lkgSuffix, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLKG(path+lkgSuffix, time.Hour); err == nil {
		t.Fatal("future LKG accepted")
	}
}

func TestPolicyIntegrityUnknownOrMultipleDocumentsRejected(t *testing.T) {
	for _, body := range []string{"rulse: []", "rules: []\n---\nrules: []", "rules: [{pattern: '[', action: block}]", "rules: [{pattern: echo, action: unknown}]", "tag_overrides: {typo: enabled}", "null"} {
		t.Run(body, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "policy.yaml")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if snap, err := LoadSnapshot(path, true, time.Hour, true); err == nil || snap.State != StateInvalid {
				t.Fatalf("accepted invalid data: %+v", snap)
			}
		})
	}
}

func TestPolicyIntegrityStaleReaderCannotReplaceNewLKG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	old := []byte("rules: [{pattern: echo, action: allow}]\n")
	newer := []byte("rules: [{pattern: echo, action: block}]\n")
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	stale, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	primary, err := LoadSnapshot(path, true, time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveLKGBytes(stale, path, path+lkgSuffix); err == nil {
		t.Fatal("stale reader overwrote newer LKG")
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback, err := LoadSnapshot(path, true, time.Hour, true)
	if err != nil || fallback.Revision != primary.Revision || fallback.Policy.Rules[0].Action != "block" {
		t.Fatalf("fallback lost restrictive revision: %+v %v", fallback, err)
	}
}

func TestPolicyIntegrityBusyRefreshLockPreservesPreviousLKG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte("rules: [{pattern: echo, action: block}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	primary, err := LoadSnapshot(path, true, time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquireLKGRefreshLock(path + lkgSuffix + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := os.WriteFile(path, []byte("rules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	active, err := LoadSnapshot(path, true, time.Hour, true)
	if err != nil || active.State != StatePrimary || active.Warning == "" {
		t.Fatalf("valid primary not available when refresh locked: %+v %v", active, err)
	}
	previous, err := loadLKGSnapshot(path+lkgSuffix, time.Hour)
	if err != nil || previous.Revision != primary.Revision {
		t.Fatalf("previous LKG overwritten: %+v %v", previous, err)
	}
}

func TestPolicyIntegrityDualDeletionRetainsEvidenceOfPriorPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if snap, err := LoadSnapshot(path, true, time.Hour, true); err != nil || snap.State != StateDefault {
		t.Fatalf("fresh state: %+v %v", snap, err)
	}
	if err := os.WriteFile(path, []byte("rules: [{pattern: echo, action: block}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSnapshot(path, true, time.Hour, true); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + lkgSuffix} {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	if snap, err := LoadSnapshot(path, true, time.Hour, true); err == nil || snap.State != StateInvalid {
		t.Fatalf("deleted policy unexpectedly reset to defaults: %+v %v", snap, err)
	}
	if err := os.WriteFile(path, []byte("rules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if snap, err := LoadSnapshot(path, true, time.Hour, true); err != nil || snap.State != StatePrimary || len(snap.Policy.Rules) != 0 {
		t.Fatalf("explicit reset: %+v %v", snap, err)
	}
}
