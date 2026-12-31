package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

// These are classification-only fixtures; none of their commands is executed.
func TestDataRolePairs(t *testing.T) {
	cases := []struct {
		name, command string
		want          core.Decision
		status        core.AnalysisStatus
		minimum       bool
	}{
		{"quoted output", `printf "%s\n" "rm -r /etc"`, core.DecisionSafe, core.AnalysisComplete, false},
		{"quoted echo", `echo 'rm -rf /etc'`, core.DecisionSafe, core.AnalysisComplete, false},
		{"quoted printf force spelling", `printf "%s" "rm -rf /etc"`, core.DecisionSafe, core.AnalysisComplete, false},
		{"printf assign", `printf '%n' FIXTURE`, core.DecisionApproval, core.AnalysisIncomplete, true},
		{"printf positional assign", `printf -- '%2$10n' fixture FIXTURE`, core.DecisionApproval, core.AnalysisIncomplete, true},
		{"printf variable option", `printf -v FIXTURE '%s' sample`, core.DecisionApproval, core.AnalysisIncomplete, true},
		{"printf unrecognized conversion", `printf '%Z' fixture`, core.DecisionApproval, core.AnalysisIncomplete, true},
		{"printf explicit option literal", `printf -- '-v'`, core.DecisionSafe, core.AnalysisComplete, false},
		{"printf unknown format", `printf "$FORMAT" sample`, core.DecisionApproval, core.AnalysisIncomplete, true},
		{"printf literal percent", `printf '%%n'`, core.DecisionSafe, core.AnalysisComplete, false},
		{"printf data percent", `printf '%s' '%n'`, core.DecisionSafe, core.AnalysisComplete, false},
		{"printf normal conversion", `printf -- '%2$10.4s' a b`, core.DecisionSafe, core.AnalysisComplete, false},
		{"cat other descriptor", "cat 3<<'DOC'\nrm -r /etc\nDOC", core.DecisionApproval, "", true},
		{"cat zero padded stdin descriptor", "cat 00<<'DOC'\nrm -r /etc\nDOC", core.DecisionSafe, core.AnalysisComplete, false},
		{"cat zero padded output overrides stdin", "cat <<'DOC' 00>./fixture\nrm -r /etc\nDOC", core.DecisionApproval, "", true},
		{"named output descriptor", `printf '%s' sample {fixture}>./fixture`, core.DecisionApproval, core.AnalysisIncomplete, true},
		{"ordinary output descriptor", `printf '%s' sample 1>./fixture`, core.DecisionSafe, core.AnalysisComplete, false},
		{"cat named descriptor", "cat {fixture}<<'DOC'\nexample\nDOC", core.DecisionApproval, core.AnalysisIncomplete, true},
		{"cat stdin descriptor", "cat 0<<'DOC'\nrm -r /etc\nDOC", core.DecisionSafe, core.AnalysisComplete, false},
		{"cat output overrides stdin", "cat 0<<'DOC' 0>/tmp/fixture\nrm -r /etc\nDOC", core.DecisionApproval, "", true},
		{"cat stdin overridden", "cat <<'DOC' < /tmp/fixture\nrm -r /etc\nDOC", core.DecisionApproval, "", true},
		{"cat substitution other descriptor", "printf '%s' \"$(cat 3<<'DOC'\nrm -r /etc\nDOC\n)\"", core.DecisionApproval, "", true},
		{"python aliased module", "python - <<'PY'\nimport shutil as fixture\nfixture.rmtree('/tmp/fixture')\nPY", core.DecisionApproval, core.AnalysisComplete, true},
		{"python aliased comma import", "python - <<'PY'\nimport os, shutil as fixture\nfixture.rmtree('/tmp/fixture')\nPY", core.DecisionApproval, core.AnalysisComplete, true},
		{"python parenthesized import", "python - <<'PY'\nfrom shutil import (copy, rmtree as fixture)\nfixture('/tmp/fixture')\nPY", core.DecisionApproval, core.AnalysisComplete, true},
		{"python aliased function", "python - <<'PY'\nfrom shutil import rmtree as fixture\nfixture('/tmp/fixture')\nPY", core.DecisionApproval, core.AnalysisComplete, true},
		{"python literal recursive name", "python - <<'PY'\nprint('shutil.rmtree is a function')\nPY", core.DecisionCaution, core.AnalysisComplete, false},
		{"shell code argument", `bash -c 'rm -r /etc'`, core.DecisionBlocked, "", true},
		{"quoted data heredoc", "cat <<'DOC'\nrm -r /etc\nDOC", core.DecisionSafe, core.AnalysisComplete, false},
		{"shell heredoc", "bash <<'DOC'\nrm -r /etc\nDOC", core.DecisionBlocked, "", true},
		{"cat substitution sensitive write", `printf '%s' "$(cat > /etc/fuse-fixture.conf <<'DOC'
example
DOC
)"`, core.DecisionApproval, "", true},
		{"cat substitution quoted data", `git commit -m "$(cat <<'DOC'
example (quoted prose)
DOC
)"`, core.DecisionCaution, "", false},
		{"quoted expansion text", "cat <<'DOC'\n$BUILD_LABEL $(printf build)\nDOC", core.DecisionSafe, core.AnalysisComplete, false},
		{"unquoted executing heredoc", "cat <<DOC\n$(\"$TOOL\" build)\nDOC", core.DecisionApproval, core.AnalysisIncomplete, true},
		{"standard null output", `printf "%s" "rm -rf /etc" > /dev/null`, core.DecisionSafe, core.AnalysisComplete, false},
		{"protected config destination", `cat > ~/.fuse/config/policy.yaml <<'DOC'
fixture
DOC`, core.DecisionBlocked, "", true},
		{"quoted device destination", `printf "%s" fixture > "/dev/sda"`, core.DecisionBlocked, "", true},
		{"credential path in temp", `printf "%s" fixture > /tmp/fixture/.ssh/config`, core.DecisionApproval, "", true},
		{"ordinary destination", `printf "%s" example > ./local-notes.txt`, core.DecisionSafe, core.AnalysisComplete, false},
		{"sensitive destination", `printf "%s" example > /etc/fuse-fixture.conf`, core.DecisionApproval, "", true},
		{"quoted literal dangerous prose to sensitive target", `printf "%s" "rm -r /etc" > /etc/fuse-fixture.conf`, core.DecisionApproval, "", true},
		{"executable pipeline", `printf "%s\n" "rm -r /etc" | bash`, core.DecisionApproval, core.AnalysisIncomplete, true},
		{"unknown receiver", "fuse-fixture-receiver <<'DOC'\nrm -r /etc\nDOC", core.DecisionApproval, "", true},
		{"unknown wrapper", `fuse-fixture-wrapper printf "%s" "rm -rf /etc"`, core.DecisionBlocked, core.AnalysisComplete, true},
		{"markdown output", "cat > /tmp/review.md <<'EOF'\n# Review Note\nThis text is prose (not shell).\nEOF", core.DecisionSafe, core.AnalysisComplete, false},
		{"known dangerous sibling", `printf "%s" 'rm -r /etc'; rm -r /etc`, core.DecisionBlocked, "", true},
		{"credential URL preserved", `printf "%s" "http://169.254.169.254/latest/"`, core.DecisionBlocked, "", true},
		{"python unsupported startup option", "python -Xpresite=fixture - <<'PY'\nprint('example')\nPY", core.DecisionApproval, core.AnalysisIncomplete, true},
		{"shell wrapper sensitive write", `bash -c 'printf "%s" fixture > /etc/fuse-fixture.conf'`, core.DecisionApproval, "", true},
		{"python implicit stdin", "python <<'PY'\nprint('example')\nPY", core.DecisionCaution, core.AnalysisComplete, false},
		{"unknown python wrapper", "fuse-fixture-wrapper python - <<'PY'\nprint('example')\nPY", core.DecisionApproval, core.AnalysisIncomplete, true},
		{"opaque JavaScript interpreter", "node <<'JS'\nconsole.log('example')\nJS", core.DecisionApproval, core.AnalysisIncomplete, true},
		{"python static input", "python - <<'PY'\nprint('example')\nPY", core.DecisionCaution, core.AnalysisComplete, false},
		{"python destructive input", "python - <<'PY'\nimport shutil\nshutil.rmtree('/etc')\nPY", core.DecisionApproval, core.AnalysisComplete, true},
		{"ssh config context unavailable", `ssh -G git@example.invalid`, core.DecisionCaution, "", true},
		{"ssh execution opaque", `ssh example.invalid "$SCRIPT_BODY"`, core.DecisionApproval, core.AnalysisIncomplete, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if tc.minimum {
				if core.DecisionSeverity(r.Decision) < core.DecisionSeverity(tc.want) {
					t.Errorf("decision %s below %s: %s", r.Decision, tc.want, r.Reason)
				}
			} else if r.Decision != tc.want {
				t.Errorf("decision %s want %s: %s", r.Decision, tc.want, r.Reason)
			}
			if tc.status != "" && r.Evidence.Status != tc.status {
				t.Errorf("analysis %s want %s: %+v", r.Evidence.Status, tc.status, r.Evidence)
			}
		})
	}
}

func TestPythonHeredocLiteralRecursiveNameDoesNotClaimDestruction(t *testing.T) {
	for _, body := range []string{
		"print('shutil.rmtree is a function')",
		"print(\"shutil.rmtree is a function\")",
		"print(\"\"\"shutil.rmtree is a function\"\"\")",
		"# shutil.rmtree is a function\nprint('example')",
	} {
		r, err := core.Classify(core.ShellRequest{RawCommand: "python - <<'PY'\n" + body + "\nPY", Cwd: t.TempDir()}, policy.NewEvaluator(nil))
		if err != nil || r.Decision != core.DecisionCaution || strings.Contains(r.Reason, "destructive filesystem") {
			t.Errorf("literal Python output: %+v %v", r, err)
		}
	}
}

func TestDataRolePreservesExplicitRestrictivePolicy(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "policy.yaml")
	if err := os.WriteFile(path, []byte("rules: [{pattern: 'restricted fixture', action: block, reason: 'user restricted output'}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := policy.LoadPolicy(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{`echo 'restricted fixture'`, "cat <<'DOC'\nrestricted fixture\nDOC"} {
		r, err := core.Classify(core.ShellRequest{RawCommand: cmd, Cwd: cwd}, policy.NewEvaluator(cfg))
		if err != nil || r.Decision != core.DecisionBlocked {
			t.Fatalf("explicit restriction lost: %+v %v", r, err)
		}
	}
}

func TestInertOutputCannotVouchForUnresolvedSymlinkTarget(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Symlink("/etc/fuse-fixture-does-not-exist", filepath.Join(cwd, "alias")); err != nil {
		t.Skip(err)
	}
	r, err := core.Classify(core.ShellRequest{RawCommand: `printf "%s" fixture > ./alias`, Cwd: cwd}, policy.NewEvaluator(nil))
	if err != nil || core.DecisionSeverity(r.Decision) < core.DecisionSeverity(core.DecisionApproval) {
		t.Fatalf("unresolved symlink permitted: %+v %v", r, err)
	}
}

func TestInertOutputRequiresKnownRelativeTargetContext(t *testing.T) {
	cwd := t.TempDir()
	const relative = `printf "%s" example > ./local-notes.txt`
	absolute := `printf "%s" example > '` + filepath.ToSlash(filepath.Join(cwd, "local-notes.txt")) + `'`
	for _, tc := range []struct {
		name, command, cwd string
		want               core.Decision
		status             core.AnalysisStatus
	}{
		{"absent cwd", relative, "", core.DecisionApproval, core.AnalysisIncomplete},
		{"relative cwd", relative, ".", core.DecisionApproval, core.AnalysisIncomplete},
		{"missing cwd", relative, filepath.Join(cwd, "absent"), core.DecisionApproval, core.AnalysisIncomplete},
		{"known cwd", relative, cwd, core.DecisionSafe, core.AnalysisComplete},
		{"absolute output without cwd", absolute, "", core.DecisionSafe, core.AnalysisComplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: tc.cwd}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != tc.want || r.Evidence.Status != tc.status {
				t.Fatalf("decision %s / analysis %s; want %s / %s", r.Decision, r.Evidence.Status, tc.want, tc.status)
			}
		})
	}
}

func TestInertOutputPreservesSymlinkParentContext(t *testing.T) {
	cwd := t.TempDir()
	protected := filepath.Join(cwd, ".ssh", "nested")
	if err := os.MkdirAll(protected, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".ssh", "existing.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(protected, filepath.Join(cwd, "alias")); err != nil {
		t.Skip(err)
	}
	if err := os.MkdirAll(filepath.Join(cwd, "plain"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, target string
		want         core.Decision
	}{
		{"existing after symlink parent", "./alias/../existing.txt", core.DecisionApproval},
		{"new after symlink parent", "./alias/../new.txt", core.DecisionApproval},
		{"new subdirectory after symlink parent", "./alias/../new-parent/new.txt", core.DecisionApproval},
		{"absolute after symlink parent", filepath.ToSlash(cwd) + "/alias/../new.txt", core.DecisionApproval},
		{"ordinary parent", "./plain/../new.txt", core.DecisionSafe},
		{"ordinary missing subdirectory", "./plain/../new-parent/new.txt", core.DecisionSafe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// These commands are passed only to classification, never executed.
			r, err := core.Classify(core.ShellRequest{RawCommand: `printf "%s" example > '` + tc.target + `'`, Cwd: cwd}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != tc.want {
				t.Fatalf("decision %s; want %s", r.Decision, tc.want)
			}
		})
	}
}
