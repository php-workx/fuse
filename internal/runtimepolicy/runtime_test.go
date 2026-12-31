package runtimepolicy

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

func setupRuntime(t *testing.T) {
	t.Helper()
	t.Setenv("FUSE_HOME", t.TempDir())
	if err := config.EnsureDirectories(); err != nil {
		t.Fatal(err)
	}
}

func writeRuntimeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeSnapshotPolicySettings(t *testing.T) {
	setupRuntime(t)
	if snap, err := Load(true); err != nil || snap.Policy.State != policy.StateDefault || snap.Policy.Code != "policy_default" {
		t.Fatalf("default state: %+v %v", snap.Policy, err)
	}
	writeRuntimeFile(t, config.ConfigPath(), "policy_lkg: {enabled: false}\n")
	writeRuntimeFile(t, config.PolicyPath(), "rules: [{pattern: echo, action: block}]\n")
	if snap, err := Load(true); err != nil || snap.Policy.State != policy.StatePrimary {
		t.Fatalf("primary state: %+v %v", snap.Policy, err)
	}
	for _, suffix := range []string{".lkg", ".lkg.lock"} {
		if _, err := os.Stat(config.PolicyPath() + suffix); !os.IsNotExist(err) {
			t.Fatalf("disabled LKG created %s: %v", suffix, err)
		}
	}
	writeRuntimeFile(t, config.ConfigPath(), "policy_lkg: {max_age_days: 1}\n")
	primary, err := Load(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(config.PolicyPath()); err != nil {
		t.Fatal(err)
	}
	fallback, err := Load(true)
	if err != nil || fallback.Policy.State != policy.StateLKG || fallback.Policy.Revision != primary.Policy.Revision || fallback.Policy.Warning == "" {
		t.Fatalf("fallback: %+v %v", fallback.Policy, err)
	}
	writeRuntimeFile(t, config.ConfigPath(), "policy_lkg: {enabled: false}\n")
	if _, err := Load(true); err == nil || !strings.Contains(err.Error(), PolicyInvalid) {
		t.Fatalf("disabled fallback accepted: %v", err)
	}
	writeRuntimeFile(t, config.ConfigPath(), "policy_lkg: {max_age_days: 1}\n")
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(config.PolicyPath()+".lkg", old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(true); err == nil || !strings.Contains(err.Error(), PolicyInvalid) {
		t.Fatalf("stale fallback accepted: %v", err)
	}
	writeRuntimeFile(t, config.PolicyPath(), "rules: []\n")
	if snap, err := Load(true); err != nil || snap.Policy.State != policy.StatePrimary || len(snap.Policy.Policy.Rules) != 0 {
		t.Fatalf("repair: %+v %v", snap.Policy, err)
	}
}

func TestRuntimeSnapshotURLTrustIsolated(t *testing.T) {
	setupRuntime(t)
	writeRuntimeFile(t, config.ConfigPath(), "url_trust_policy: {trusted_domains: [example.org]}\n")
	trusted, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	writeRuntimeFile(t, config.ConfigPath(), "url_trust_policy: {block_schemes: [https]}\n")
	blocked, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		for _, tc := range []struct {
			snap Snapshot
			want core.Decision
		}{{trusted, core.DecisionSafe}, {blocked, core.DecisionBlocked}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				result, err := core.Classify(core.ShellRequest{RawCommand: "curl https://example.org", URLPolicy: tc.snap.URLs}, tc.snap.Evaluator)
				if err != nil || result.Decision != tc.want {
					t.Errorf("decision %v, err=%v: want %v", result, err, tc.want)
				}
			}()
		}
	}
	wg.Wait()
}

func TestRuntimeIntegrityErrorCodes(t *testing.T) {
	setupRuntime(t)
	writeRuntimeFile(t, config.ConfigPath(), "llm_judge: {mode: typo}\n")
	if _, err := Load(true); err == nil || !strings.Contains(err.Error(), ConfigInvalid) {
		t.Errorf("invalid config accepted: %v", err)
	}
	if err := os.Mkdir(config.EnabledMarkerPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMode(); err == nil || !strings.Contains(err.Error(), ModeInvalid) {
		t.Errorf("invalid mode accepted: %v", err)
	}
}

func TestAuthorizationFingerprintIsSemanticAndIgnoresObservationSettings(t *testing.T) {
	setupRuntime(t)
	writeRuntimeFile(t, config.PolicyPath(), "rules: [{pattern: echo, action: approval}]\n")
	first, err := Load(true)
	if err != nil {
		t.Fatal(err)
	}
	writeRuntimeFile(t, config.ConfigPath(), "log_level: debug\nmax_event_log_rows: 1234\n")
	same, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint() != same.Fingerprint() {
		t.Fatal("observation-only settings changed authorization")
	}
	writeRuntimeFile(t, config.PolicyPath(), "# same semantic policy\nrules:\n - pattern: echo\n   action: approval\n")
	equivalent, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	if same.Fingerprint() != equivalent.Fingerprint() {
		t.Fatal("equivalent YAML changed authorization")
	}
	writeRuntimeFile(t, config.ConfigPath(), "profile: strict\nllm_judge: {mode: off}\n")
	strict, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	if strict.Fingerprint() == equivalent.Fingerprint() {
		t.Fatal("security profile did not change authorization")
	}
	writeRuntimeFile(t, config.PolicyPath(), "rules: [{pattern: echo, action: block}]\n")
	blocked, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	if blocked.Fingerprint() == strict.Fingerprint() {
		t.Fatal("changed policy did not change authorization")
	}
}
