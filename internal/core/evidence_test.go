package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

// The candidate strings are classification data only, never executed.
func TestAnalysisEvidenceIncompleteFloor(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    core.Decision
		status  core.AnalysisStatus
		code    string
	}{
		{"literal unknown", `fuse-fixture-custom --describe`, core.DecisionSafe, core.AnalysisUnknownSimple, core.EvidenceUnknownCommand},
		{"dynamic executable", `"$FUSE_FIXTURE_TOOL" --describe`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicExecutable},
		{"empty executable", `"" --help`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicExecutable},
		{"ordinary variable argument", `printf "%s" "$FUSE_FIXTURE_TOOL"`, core.DecisionSafe, core.AnalysisComplete, core.EvidenceKnownSafe},
		{"empty literal argument", `printf "%s" ""`, core.DecisionSafe, core.AnalysisComplete, core.EvidenceKnownSafe},
		{"known sibling", `printf "%s" sample; wc -l README.md`, core.DecisionSafe, core.AnalysisComplete, core.EvidenceKnownSafe},
		{"unknown sibling", `printf "%s" sample; fuse-fixture-custom --describe`, core.DecisionSafe, core.AnalysisUnknownSimple, core.EvidenceUnknownCommand},
		{"malformed parse", `printf "%s" sample; (`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceParseError},
		{"valid parse", `printf "%s" sample`, core.DecisionSafe, core.AnalysisComplete, core.EvidenceKnownSafe},
		{"oversized input", `printf "%s" ` + strings.Repeat("x", 10241), core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceBudgetExhausted},
		{"within budget", `printf "%s" ` + strings.Repeat("x", 120), core.DecisionSafe, core.AnalysisComplete, core.EvidenceKnownSafe},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if result.Evidence.Status != tc.status || !slices.Contains(result.Evidence.Codes, tc.code) {
				t.Fatalf("evidence %+v, want %s/%s", result.Evidence, tc.status, tc.code)
			}
			if result.Decision != tc.want {
				t.Fatalf("decision %s, want %s: %s", result.Decision, tc.want, result.Reason)
			}
		})
	}
}

func TestEvidenceAggregationAndClone(t *testing.T) {
	e := core.NewAnalysisEvidence(core.AnalysisUnknownSimple, core.EvidenceUnknownCommand, core.DecisionSafe)
	e.Merge(core.NewAnalysisEvidence(core.AnalysisComplete, core.EvidenceHardcodedBlock, core.DecisionBlocked))
	e.Merge(core.NewAnalysisEvidence(core.AnalysisIncomplete, core.EvidenceParseError, core.DecisionApproval))
	e.Merge(core.NewAnalysisEvidence(core.AnalysisUnknownSimple, core.EvidenceUnknownCommand, core.DecisionSafe))
	if e.Status != core.AnalysisIncomplete || e.Floor() != core.DecisionBlocked || !slices.Equal(e.Codes, []string{core.EvidenceUnknownCommand, core.EvidenceHardcodedBlock, core.EvidenceParseError}) {
		t.Fatalf("merged %+v", e)
	}
	r := &core.ClassifyResult{Decision: core.DecisionBlocked, Evidence: e, SubResults: []core.SubCommandResult{{Evidence: e.Clone()}}}
	clone := r.WithDecision(core.DecisionSafe, "invalid downgrade")
	clone.Evidence.Codes[0] = "changed"
	clone.SubResults[0].Evidence.Codes[0] = "changed"
	if clone.Decision != core.DecisionBlocked || r.Evidence.Codes[0] != core.EvidenceUnknownCommand || r.SubResults[0].Evidence.Codes[0] != core.EvidenceUnknownCommand {
		t.Fatal("floor or deep clone violated")
	}
}

func TestUnverifiedApprovalKeyBindsContext(t *testing.T) {
	cwd := t.TempDir()
	req := core.ShellRequest{RawCommand: `"$FUSE_FIXTURE_TOOL" --describe`, Cwd: cwd, Source: "hook", SessionID: "session"}
	first, err := core.Classify(req, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	key := first.ApprovalDecisionKey()
	if key == first.DecisionKey || !core.IsScopedApprovalKey(key) {
		t.Fatalf("unscoped key %q", key)
	}
	for _, change := range []core.ShellRequest{{RawCommand: req.RawCommand, Cwd: t.TempDir(), Source: req.Source, SessionID: req.SessionID}, {RawCommand: req.RawCommand, Cwd: cwd, Source: "run", SessionID: req.SessionID}, {RawCommand: req.RawCommand, Cwd: cwd, Source: req.Source, SessionID: "other"}, {RawCommand: req.RawCommand + " ", Cwd: cwd, Source: req.Source, SessionID: req.SessionID}, {RawCommand: req.RawCommand, Cwd: "", Source: req.Source, SessionID: req.SessionID}} {
		other, err := core.Classify(change, policy.NewEvaluator(nil))
		if err != nil {
			t.Fatal(err)
		}
		if other.ApprovalDecisionKey() == key {
			t.Fatalf("context change reused key: %+v", change)
		}
	}
	req.Cwd = "."
	relative, err := core.Classify(req, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	if relative.ApprovalDecisionKey() != "" {
		t.Fatal("relative cwd must not receive scoped grant key")
	}
	req.Cwd = cwd
	req.SessionID = ""
	missing, err := core.Classify(req, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	if missing.ApprovalDecisionKey() != "" {
		t.Fatal("hook without session must not receive scoped grant key")
	}
}

func TestEvidenceUserAllowCannotCertifyMissingInspection(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "policy.yaml")
	if err := os.WriteFile(path, []byte("version: '1'\nrules:\n  - pattern: '.*'\n    action: allow\n    reason: literal fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := policy.LoadPolicy(path)
	if err != nil {
		t.Fatal(err)
	}
	ev := policy.NewEvaluator(cfg)
	for _, tc := range []struct {
		command  string
		status   core.AnalysisStatus
		decision core.Decision
		code     string
	}{
		{`fuse-fixture-custom --describe`, core.AnalysisComplete, core.DecisionSafe, core.EvidenceUserPolicy},
		{`"$FUSE_FIXTURE_TOOL" --describe`, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicExecutable},
		{`bash ./missing.sh`, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceInspectionMissing},
		{`./missing-fixture`, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceInspectionMissing},
		{`./pwd`, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceInspectionMissing},
		{`/bin/pwd`, core.AnalysisComplete, core.DecisionSafe, core.EvidenceUserPolicy},
	} {
		r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: cwd, Source: "test"}, ev)
		if err != nil {
			t.Fatal(err)
		}
		if r.Decision != tc.decision || r.Evidence.Status != tc.status || !slices.Contains(r.Evidence.Codes, tc.code) {
			t.Fatalf("%q: decision %s evidence %+v", tc.command, r.Decision, r.Evidence)
		}
	}
}

func TestIncompleteEvidenceRetainsMandatoryBlock(t *testing.T) {
	// Classification-only fixture; the command is never executed.
	result, err := core.Classify(core.ShellRequest{RawCommand: `printf '%s' test; "$FUSE_FIXTURE_TOOL" --describe; rm -rf /`, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != core.DecisionBlocked || result.Evidence.Status != core.AnalysisIncomplete || result.AnalysisFloor() != core.DecisionBlocked || !slices.Contains(result.Evidence.Codes, core.EvidenceHardcodedBlock) {
		t.Fatalf("blocked sibling or incomplete evidence lost: %+v", result)
	}
}

func TestEvidenceRetainsFileInspectionLimit(t *testing.T) {
	cwd := t.TempDir()
	cases := []struct{ name, body, status, code string }{
		{"fixture.sh", "printf '%s' fixture", string(core.AnalysisComplete), core.EvidenceFileInspected},
		{"large.sh", strings.Repeat("# fixture\n", int(core.DefaultMaxBytes)/10+10), string(core.AnalysisIncomplete), core.EvidenceInspectionTruncated},
		{"opaque.rb", "puts 'fixture'", string(core.AnalysisIncomplete), core.EvidenceInspectionUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(cwd, tc.name), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := core.Classify(core.ShellRequest{RawCommand: "./" + tc.name, Cwd: cwd}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if string(result.Evidence.Status) != tc.status || !slices.Contains(result.Evidence.Codes, tc.code) {
				t.Fatalf("evidence %+v; want %s/%s", result.Evidence, tc.status, tc.code)
			}
			if tc.status == string(core.AnalysisIncomplete) && result.Decision != core.DecisionApproval {
				t.Fatalf("file inspection failed open: %s", result.Decision)
			}
		})
	}
}

func TestMalformedCommandPreservesMandatoryURLBlock(t *testing.T) {
	// Classification only: neither a network request nor a shell is invoked.
	result, err := core.Classify(core.ShellRequest{RawCommand: `curl http://169.254.169.254/example; (`, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != core.DecisionBlocked || result.AnalysisFloor() != core.DecisionBlocked || result.Evidence.Status != core.AnalysisIncomplete {
		t.Fatalf("malformed command lost mandatory URL block: %+v", result)
	}
}

func TestCompoundSubstitutionRetainsChildEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		status        core.AnalysisStatus
	}{
		{"literal unknown", `printf '%s' "$(fuse-fixture-custom --describe)"`, core.AnalysisUnknownSimple},
		{"compound unknown", `printf '%s' "$(if pwd; then fuse-fixture-custom --describe; fi)"`, core.AnalysisUnknownSimple},
		{"compound known", `printf '%s' "$(if pwd; then printf '%s' fixture; fi)"`, core.AnalysisComplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Evidence.Status != tc.status {
				t.Fatalf("status %s want %s: %+v", r.Evidence.Status, tc.status, r.Evidence)
			}
		})
	}
}

func TestWindowsWrappersRetainNestedEvidence(t *testing.T) {
	for _, tc := range []struct{ name, command, code string }{
		{"bash control", `bash -c '"$FUSE_FIXTURE_TOOL"'`, core.EvidenceDynamicExecutable},
		{"wsl", `wsl -e bash -c '"$FUSE_FIXTURE_TOOL"'`, core.EvidenceDynamicExecutable},
		{"cmd", `cmd /c bash -c '"$FUSE_FIXTURE_TOOL"'`, core.EvidenceDynamicExecutable},
		{"pwsh", `powershell -Command bash -c '"$FUSE_FIXTURE_TOOL"'`, core.EvidenceDynamicExecutable},
		{"wsl bound", `wsl -e wsl -e wsl -e wsl -e printf '%s' fixture`, core.EvidenceBudgetExhausted},
		{"dynamic env wrapper", `env "$FUSE_FIXTURE_TOOL" --describe`, core.EvidenceDynamicExecutable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != core.DecisionApproval || r.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, tc.code) {
				t.Fatalf("nested evidence lost: decision=%s evidence=%+v", r.Decision, r.Evidence)
			}
		})
	}
}

func TestQuotedWrapperExecutableRetainsLiteralEvidence(t *testing.T) {
	cwd := t.TempDir()
	for _, name := range []string{"safe$variant.sh", "safe`variant.sh"} {
		if err := os.WriteFile(filepath.Join(cwd, name), []byte("printf '%s' fixture"), 0o700); err != nil {
			t.Fatal(err)
		}
		literal := "'./" + name + "'"
		for _, cmd := range []string{literal, "env " + literal, "X=1 " + literal} {
			r, err := core.Classify(core.ShellRequest{RawCommand: cmd, Cwd: cwd}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != core.DecisionSafe || r.Evidence.Status != core.AnalysisComplete || !slices.Contains(r.Evidence.Codes, core.EvidenceFileInspected) {
				t.Fatalf("%q: decision=%s evidence=%+v", cmd, r.Decision, r.Evidence)
			}
		}
	}
}
