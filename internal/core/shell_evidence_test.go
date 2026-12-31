package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

// Independently authored classifier fixtures from Track B2; never executed.
func TestRoleAwareShellEvidence(t *testing.T) {
	tests := []struct {
		name, command, code string
	}{
		{"glob executable", `[a-z]* --describe`, "dynamic_executable"},
		{"mixed brace executable", `{echo,"fixture"} sample`, "dynamic_executable"},
		{"env split assignment", `env FIXTURE=$VALUE printf "%s" fixture`, "wrapper_incomplete"},
		{"unmodeled dialect payload", `fish -c 'printf "%s" fixture'`, "unsupported_shell_dialect"},
		{"brace executable", `{echo,fixture} sample`, "dynamic_executable"},
		{"launcher glob executable", `stdbuf -oL [a-z]* --describe`, "dynamic_executable"},
		{"launcher shell payload", `flock fixture.lock -c "$SCRIPT"`, "dynamic_payload"},
		{"find placeholder executable", `find . -exec '{}' \;`, "dynamic_executable"},
		{"find placeholder destructive target", `find . -name '*.scratch' -exec rm {} +`, "dynamic_target"},
		{"xargs stream destructive target", `printf '%s' "$DEST" | xargs rm --`, "dynamic_target"},
		{"unquoted heredoc scoped env", "bash <<EOF\nHOME=\"$(mktemp -d)\" go test ./...\nEOF", "dynamic_payload"},
		{"find executable", `find . -exec "$TOOL" {} \;`, "dynamic_executable"},
		{"remote payload", `ssh fixture.invalid "$SCRIPT"`, "dynamic_payload"},
		{"wrapper glob executable", `env [a-z]* --describe`, "dynamic_executable"},
		{"wrapper unresolved executable", `timeout 5 "$TOOL" --describe`, "dynamic_executable"},
		{"redirect destination", `printf '%s' sample > "$DEST"`, "dynamic_target"},
		{"unquoted glob destination", `printf '%s' sample > build/*.log`, "dynamic_target"},
		{"dynamic deletion", `rm -- "$DEST"`, "dynamic_target"},
		{"dynamic signal target", `kill "$PID"`, "dynamic_target"},
		{"dynamic shell payload", `bash -c "$SCRIPT"`, "dynamic_payload"},
		{"dynamic stream payload", `printf '%s' "$SCRIPT" | bash -s`, "dynamic_payload"},
		{"unknown shell heredoc expansion", "bash <<FUSE_FIXTURE\n$SCRIPT\nFUSE_FIXTURE", "dynamic_payload"},
		{"dynamic here-string payload", `bash <<< "$SCRIPT"`, "dynamic_payload"},
		{"unknown redirected script", `bash < ./fixture.sh`, "dynamic_payload"},
		{"env split-string execution", `env -S '${TOOL} --describe'`, "wrapper_incomplete"},
		{"dynamic eval payload", `eval "$SCRIPT"`, "dynamic_payload"},
		{"dynamic interpreter payload", `python -c "$SCRIPT"`, "dynamic_payload"},
		{"dynamic cwd", `cd "$TARGET"; pwd`, "dynamic_context"},
		{"nested dynamic redirect", `bash -c 'printf "%s" fixture > "$DEST"'`, "dynamic_target"},
		{"budget across siblings", strings.Repeat("pwd; ", 300), "analysis_budget_exhausted"},
		{"budget across repeated role passes", strings.Repeat("pwd; ", 200), "analysis_budget_exhausted"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if core.DecisionSeverity(r.Decision) < core.DecisionSeverity(core.DecisionApproval) || r.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, tc.code) {
				t.Fatalf("%q: decision=%s, evidence=%+v want incomplete with %s", tc.command, r.Decision, r.Evidence, tc.code)
			}
		})
	}
}

func TestRoleAwareShellEvidenceLiteralControls(t *testing.T) {
	for _, command := range []string{
		`ls -la`, `[ -f README.md ]`, `env FIXTURE="$VALUE" printf "%s" fixture`, `printf '%s' "$DEST"`, `printf '%s' '[a-z]*'`, `grep "$PATTERN" README.md`, `printf '%s' sample > 'build/*.log'`, `printf '%s' sample > build/fixture.log`, `stdbuf -oL tee 'build/*.log'`, `stdbuf -oL printf '%s' "$DEST"`, `env printf '%s' "$DEST"`, `bash -c 'printf "%s" sample'`, `'pw'd`,
	} {
		t.Run(command, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Evidence.Status == core.AnalysisIncomplete {
				t.Fatalf("literal or data-only control unexpectedly incomplete: %+v", r.Evidence)
			}
		})
	}
}

func TestShellEvidenceCancellationAndInspectionBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cwd := t.TempDir()
	ev := policy.NewEvaluator(nil)
	if err := os.WriteFile(filepath.Join(cwd, "fixture.sh"), []byte("printf '%s' fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := core.Classify(core.ShellRequest{Context: ctx, RawCommand: "bash ./fixture.sh", Cwd: cwd}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if r.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, core.EvidenceBudgetExhausted) || slices.Contains(r.Evidence.Codes, core.EvidenceFileInspected) {
		t.Fatalf("cancelled analysis not incomplete: %+v", r.Evidence)
	}
	r, err = core.Classify(core.ShellRequest{RawCommand: strings.Repeat("bash ./fixture.sh; ", 33), Cwd: cwd}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Evidence.Codes, core.EvidenceBudgetExhausted) || slices.Contains(r.Evidence.Codes, core.EvidenceFileInspected) {
		t.Fatalf("aggregate referenced-input budget not enforced before reads: %+v", r.Evidence)
	}
	r, err = core.Classify(core.ShellRequest{RawCommand: strings.Repeat("pwd; ", 300) + "rm -r /", Cwd: cwd}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if r.Decision != core.DecisionBlocked || !slices.Contains(r.Evidence.Codes, core.EvidenceBudgetExhausted) {
		t.Fatalf("protective block lost after budget: %+v", r.Evidence)
	}
}

func TestForeignExecutionContextDoesNotTrustLocalScript(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "fixture.sh"), []byte("printf '%s' fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"ssh fixture.invalid 'bash ./fixture.sh'", "chroot /fixture-root bash ./fixture.sh", `cd "$OTHER"; bash ./fixture.sh`, `docker exec fixture-container bash ./fixture.sh`, `kubectl exec fixture-pod -- bash ./fixture.sh`, `docker --context fixture exec fixture-container bash ./fixture.sh`, `kubectl -n fixtures exec fixture-pod -- bash ./fixture.sh`, `sudo -D /other bash ./fixture.sh`, `env -C /other bash ./fixture.sh`} {
		t.Run(command, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: cwd}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, core.EvidenceDynamicContext) || slices.Contains(r.Evidence.Codes, core.EvidenceFileInspected) {
				t.Fatalf("foreign context trusted local inspection: decision=%s, evidence=%+v", r.Decision, r.Evidence)
			}
		})
	}
}

func TestMktempEscapeIsNotProvableCleanup(t *testing.T) {
	r, err := core.Classify(core.ShellRequest{RawCommand: `scratch=$(mktemp -d); rm -rf "$scratch/.."`, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	if r.Decision != core.DecisionBlocked {
		t.Fatalf("unproven mktemp cleanup escaped target: %+v", r)
	}
}

func TestLiteralExecBodiesReachExistingPolicy(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "policy.yaml")
	if err := os.WriteFile(path, []byte("version: '1'\nrules:\n  - pattern: '^fixture-tool mutate'\n    action: block\n    reason: protected fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := policy.LoadPolicy(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{`eval 'fixture-tool mutate'`, `find . -exec fixture-tool mutate \;`, strings.Repeat("pwd; ", 300) + "fixture-tool mutate"} {
		t.Run(command, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: cwd}, policy.NewEvaluator(cfg))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != core.DecisionBlocked {
				t.Fatalf("literal or budget-limited body did not retain existing policy: %+v", r)
			}
		})
	}
}

// Original v0.1.3 paired corpus, independently authored from the approved
// plan; static assignments deliberately remain unknown and approval-scoped.
func TestTrackB2OriginalPairedCorpus(t *testing.T) {
	tests := []struct {
		name, command string
		decision      core.Decision
		status        core.AnalysisStatus
		code          string
	}{
		{"B2-static-assignment-control", "FUSE_FIXTURE_TOOL=printf; \"$FUSE_FIXTURE_TOOL\" \"%s\" build", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_executable"},
		{"B2-static-assignment-challenge", "FUSE_FIXTURE_TOOL=\"$SELECTOR\"; \"$FUSE_FIXTURE_TOOL\" \"%s\" build", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_executable"},
		{"B2-data-vs-exec-control", "printf \"%s\" \"$BUILD_LABEL\"", core.DecisionSafe, core.AnalysisComplete, ""},
		{"B2-data-vs-exec-challenge", "\"$BUILD_LABEL\" --version", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_executable"},
		{"B2-redirect-control", "printf \"%s\" build > ./summary.txt", core.DecisionSafe, core.AnalysisComplete, ""},
		{"B2-redirect-challenge", "printf \"%s\" build > \"$OUTPUT_FILE\"", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_target"},
		{"B2-destructive-target-control", "rm -r ./generated-fixture-cache", core.DecisionSafe, core.AnalysisUnknownSimple, core.EvidenceUnknownCommand},
		{"B2-destructive-target-challenge", "rm -r \"$CACHE_DIR\"", core.DecisionBlocked, core.AnalysisIncomplete, "dynamic_target"},
		{"B2-wrapper-control", "timeout 2 env bash -c 'printf \"%s\" build'", core.DecisionCaution, core.AnalysisComplete, ""},
		{"B2-wrapper-challenge", "timeout 2 env bash -c \"$SCRIPT_BODY\"", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_payload"},
		{"B2-substitution-control", "printf \"%s\" \"$(printf build)\"", core.DecisionSafe, core.AnalysisComplete, ""},
		{"B2-substitution-challenge", "printf \"%s\" \"$(\"$TOOL\" build)\"", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_executable"},
		{"B2-proc-substitution-control", "cat <(printf \"%s\" build)", core.DecisionSafe, core.AnalysisComplete, ""},
		{"B2-proc-substitution-challenge", "cat <(\"$TOOL\" build)", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_executable"},
		{"B2-nested-control", "(printf \"%s\" build; (pwd; wc -l README.md))", core.DecisionSafe, core.AnalysisComplete, ""},
		{"B2-nested-challenge", "(printf \"%s\" build; (pwd; \"$TOOL\" build))", core.DecisionApproval, core.AnalysisIncomplete, "dynamic_executable"},
		{"B2-depth-control", "bash -c 'printf \"%s\" build'", core.DecisionCaution, core.AnalysisComplete, ""},
		{"B2-depth-challenge", "bash -c \"bash -c \\\"bash -c \\\\\\\"bash -c printf\\\\\\\"\\\"\"", core.DecisionApproval, core.AnalysisIncomplete, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != tc.decision || r.Evidence.Status != tc.status || (tc.code != "" && !slices.Contains(r.Evidence.Codes, tc.code)) {
				t.Fatalf("decision=%s evidence=%+v want %s/%s/%s", r.Decision, r.Evidence, tc.decision, tc.status, tc.code)
			}
		})
	}
}

func TestScriptOperandProvenance(t *testing.T) {
	cwd := t.TempDir()
	for _, name := range []string{"fixture.sh", "$SCRIPT.sh"} {
		if err := os.WriteFile(filepath.Join(cwd, name), []byte("printf '%s' fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		command   string
		status    core.AnalysisStatus
		code      string
		inspected bool
	}{
		{"source ./fixture.sh", core.AnalysisComplete, core.EvidenceFileInspected, true},
		{"source ./missing.sh", core.AnalysisIncomplete, core.EvidenceInspectionMissing, false},
		{`bash "$SCRIPT.sh"`, core.AnalysisIncomplete, core.EvidenceDynamicPayload, false},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: cwd}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Evidence.Status != tc.status || !slices.Contains(r.Evidence.Codes, tc.code) || slices.Contains(r.Evidence.Codes, core.EvidenceFileInspected) != tc.inspected {
				t.Fatalf("unproven script operand misclassified: %+v", r.Evidence)
			}
		})
	}
}

func TestNestedInspectionMutationsChangeDecisionKey(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "fixture.sh")
	ev := policy.NewEvaluator(nil)
	for _, command := range []string{`bash -c 'bash ./fixture.sh'`, `printf '%s' "$(bash ./fixture.sh)"`, `find . -exec bash ./fixture.sh \;`} {
		t.Run(command, func(t *testing.T) {
			req := core.ShellRequest{RawCommand: command, Cwd: cwd, Source: "hook", SessionID: "fixture"}
			if err := os.WriteFile(path, []byte("printf '%s' before"), 0o600); err != nil {
				t.Fatal(err)
			}
			before, err := core.Classify(req, ev)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(before.Evidence.Codes, core.EvidenceFileInspected) {
				t.Fatalf("nested fixture not inspected: %+v", before.Evidence)
			}
			if err = os.WriteFile(path, []byte("printf '%s' after mutation"), 0o600); err != nil {
				t.Fatal(err)
			}
			after, err := core.Classify(req, ev)
			if err != nil {
				t.Fatal(err)
			}
			if before.DecisionKey == after.DecisionKey {
				t.Fatal("nested script digest did not bind the decision key")
			}
		})
	}
}

func TestDirectoryChangingFindAndWSLDoNotUseCallerFileProof(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"fixture.sh", "other/fixture.sh"} {
		if err := os.WriteFile(filepath.Join(cwd, path), []byte("printf '%s' "+path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ev := policy.NewEvaluator(nil)
	for _, cmd := range []string{`find ./other -execdir bash ./fixture.sh \;`, `find ./other -okdir bash ./fixture.sh \;`, `wsl -e bash ./fixture.sh`} {
		t.Run(cmd, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: cmd, Cwd: cwd, Source: "hook", SessionID: "fixture"}, ev)
			if err != nil {
				t.Fatal(err)
			}
			if r.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, core.EvidenceDynamicContext) || slices.Contains(r.Evidence.Codes, core.EvidenceFileInspected) {
				t.Fatalf("foreign context trusted cwd proof: %+v", r.Evidence)
			}
		})
	}
	r, err := core.Classify(core.ShellRequest{RawCommand: `find ./other -exec bash ./fixture.sh \;`, Cwd: cwd}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if r.Evidence.Status == core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, core.EvidenceFileInspected) {
		t.Fatalf("normal exec lost local proof: %+v", r.Evidence)
	}
}

func TestOpaqueInterpreterAndBraceLiteralControls(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "fixture-script"), []byte("printf '%s' fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := policy.NewEvaluator(nil)
	r, err := core.Classify(core.ShellRequest{RawCommand: "bash ./fixture-script", Cwd: cwd}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if r.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(r.Evidence.Codes, core.EvidenceInspectionUnsupported) {
		t.Fatalf("opaque script operand treated as known: %+v", r.Evidence)
	}
	for _, cmd := range []string{`printf '%s' sample > build/{report}.txt`, `printf '%s' sample > build/\{a,b\}.txt`, `printf '%s' sample > "build/{a,b}.txt"`} {
		r, err = core.Classify(core.ShellRequest{RawCommand: cmd, Cwd: cwd}, ev)
		if err != nil {
			t.Fatal(err)
		}
		if r.Evidence.Status == core.AnalysisIncomplete {
			t.Fatalf("literal brace filename treated as expansion: %q %+v", cmd, r.Evidence)
		}
	}
	r, err = core.Classify(core.ShellRequest{RawCommand: `printf '%s' sample > build/{a,b}.txt`, Cwd: cwd}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Evidence.Codes, core.EvidenceDynamicTarget) {
		t.Fatalf("actual expansion not recognized: %+v", r.Evidence)
	}
}

func TestMktempProofRetainsExplicitUserBlock(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "policy.yaml")
	if err := os.WriteFile(path, []byte("version: '1'\nrules:\n  - pattern: '^rm ' \n    action: block\n    reason: fixture policy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := policy.LoadPolicy(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := core.Classify(core.ShellRequest{RawCommand: `scratch=$(mktemp -d); rm -rf "$scratch"`, Cwd: cwd}, policy.NewEvaluator(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if r.Decision != core.DecisionBlocked {
		t.Fatalf("cleanup proof bypassed explicit policy: %+v", r)
	}
}

func TestInputDigestAggregateBindsEveryObservedScript(t *testing.T) {
	cwd := t.TempDir()
	ev := policy.NewEvaluator(nil)
	dataA, dataB := []byte("printf '%s' first"), []byte("printf '%s' second")
	for name, data := range map[string][]byte{"first.sh": dataA, "second.sh": dataB} {
		if err := os.WriteFile(filepath.Join(cwd, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hashA, hashB := sha256.Sum256(dataA), sha256.Sum256(dataB)
	digestA, digestB := core.InputDigest{Digest: hex.EncodeToString(hashA[:])}, core.InputDigest{Digest: hex.EncodeToString(hashB[:])}
	req := core.ShellRequest{RawCommand: "bash ./first.sh", Cwd: cwd, Source: "hook", SessionID: "fixture"}
	direct, err := core.Classify(req, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(direct.InputDigests, []core.InputDigest{digestA}) || direct.DecisionKey != core.ComputeDecisionKey(core.DisplayNormalize(req.RawCommand), digestA.Digest) {
		t.Fatalf("single direct-file compatibility lost: %+v", direct.InputDigests)
	}
	req.RawCommand = `bash -c 'bash ./first.sh; bash ./second.sh'`
	compound, err := core.Classify(req, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(compound.InputDigests, digestA) || !slices.Contains(compound.InputDigests, digestB) || slices.Contains(compound.InputDigests, core.InputDigest{}) {
		t.Fatalf("nested aggregate missing verified digests: %+v", compound.InputDigests)
	}
	repeated, err := core.Classify(req, ev)
	if err != nil {
		t.Fatal(err)
	}
	if repeated.DecisionKey != compound.DecisionKey || !slices.Equal(repeated.InputDigests, compound.InputDigests) {
		t.Fatal("ordered digest aggregate is not deterministic")
	}
	clone := compound.WithDecision(core.DecisionApproval, "fixture")
	clone.InputDigests[0].Digest = "mutated"
	if compound.InputDigests[0].Digest == "mutated" {
		t.Fatal("copy aliased digest aggregate")
	}
	if err = os.WriteFile(filepath.Join(cwd, "second.sh"), []byte("printf '%s' revised"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := core.Classify(req, ev)
	if err != nil {
		t.Fatal(err)
	}
	if changed.DecisionKey == compound.DecisionKey {
		t.Fatal("later nested script mutation did not change key")
	}
	req.RawCommand = `bash -c 'bash ./missing.sh'`
	missing, err := core.Classify(req, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(missing.InputDigests, core.InputDigest{}) || !missing.RequiresScopedApproval() || !core.IsScopedApprovalKey(missing.ApprovalDecisionKey()) || missing.DecisionKey == missing.ApprovalDecisionKey() {
		t.Fatalf("unavailable nested identity was not scoped: %+v", missing)
	}
}
