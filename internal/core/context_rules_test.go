package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

// Candidates are classification data only; no command is executed.
func TestProcessSelectorRoles(t *testing.T) {
	runPeerCases(t, policy.NewEvaluator(nil), []peerCase{
		{"pkill -TERM fixture-worker", core.DecisionApproval},
		{"killall fixture-worker", core.DecisionApproval},
		{"kill -- -42", core.DecisionApproval},
		{"kill -TERM 0", core.DecisionApproval},
		{"kill -TERM 42", core.DecisionSafe},
		{"kill -0 42", core.DecisionSafe},
		{"pkill -0 --signal TERM fixture-worker", core.DecisionApproval},
		{"killall -s 0 -s TERM fixture-worker", core.DecisionApproval},
		{"pkill -0 fixture-worker", core.DecisionSafe},
		{"kill -l", core.DecisionSafe},
		{"kill -l TERM", core.DecisionSafe},
		{"pkill --help", core.DecisionSafe},
		{"killall --help", core.DecisionSafe},
		{"pgrep fixture-worker", core.DecisionSafe},
		{"printf '%s' 'pkill fixture-worker'", core.DecisionSafe},
	})
}

func TestShellStartupAssignmentRoles(t *testing.T) {
	runPeerCases(t, policy.NewEvaluator(nil), []peerCase{
		{"BASH_ENV=./fixture bash -c 'printf fixture'", core.DecisionApproval},
		{"env BASH_ENV=./fixture bash -c 'printf fixture'", core.DecisionApproval},
		{"ENV=./fixture sh -o errexit -ic 'printf fixture'", core.DecisionApproval},
		{"ENV=./fixture bash --posix --rcfile fixture -ic 'printf fixture'", core.DecisionApproval},
		{"ENV=./fixture sh -ic 'printf fixture'", core.DecisionApproval},
		{"ENV=./fixture bash -c 'printf fixture'", core.DecisionCaution},
		{"ENV=./fixture sh -c 'printf fixture'", core.DecisionCaution},
		{"BASH_ENV=./fixture printf fixture", core.DecisionSafe},
		{"printf '%s' BASH_ENV=./fixture", core.DecisionSafe},
		{"BASH_ENV= bash -c 'printf fixture'", core.DecisionCaution},
		{"BASH_ENV=./fixture env -i bash -c 'printf fixture'", core.DecisionCaution},
	})
}

func TestCloudGlobalOptionRoles(t *testing.T) {
	runPeerCases(t, policy.NewEvaluator(nil), []peerCase{
		{"aws --no-cli-pager s3 ls", core.DecisionSafe},
		{"aws --profile fixture ec2 describe-instances", core.DecisionSafe},
		{"aws --profile=fixture ec2 stop-instances --instance-ids i-fixture", core.DecisionCaution},
		{"gcloud --quiet --project fixture compute instances list", core.DecisionSafe},
		{"gcloud --project=fixture compute instances delete dummy", core.DecisionCaution},
		{"gcloud compute instances delete --format list", core.DecisionCaution},
		{"az --only-show-errors group list", core.DecisionSafe},
		{"az --subscription=fixture group delete --name dummy", core.DecisionCaution},
		{"az group delete --name list", core.DecisionCaution},
		{"az --unmodeled list group delete --name dummy", core.DecisionApproval},
	})
}

func TestGitEffectiveDirectoryChain(t *testing.T) {
	cwd := t.TempDir()
	inner := filepath.Join(cwd, "fixture dir", "inner")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	evaluator := policy.NewEvaluator(nil)
	cases := []peerCase{
		{"git -C 'fixture dir' -C inner status", core.DecisionSafe},
		{"git -C '' status", core.DecisionSafe},
		{"git -C 'fixture dir' -C inner reset --hard", core.DecisionCaution},
		{"git -C missing status", core.DecisionApproval},
		{"git -C \"$FIXTURE_DIR\" status", core.DecisionApproval},
		{"git -C", core.DecisionApproval},
		{"git -c user.name=list status", core.DecisionSafe},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			got, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: cwd}, evaluator)
			if err != nil || got.Decision != tc.want {
				t.Fatalf("got %+v, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestFindPredicateRoles(t *testing.T) {
	runPeerCases(t, policy.NewEvaluator(nil), []peerCase{
		{"find . -name '-delete' -print", core.DecisionSafe},
		{"find . -name '-exec' -print", core.DecisionSafe},
		{`find . -exec rm fixture.txt \;`, core.DecisionCaution},
		{"find . -name 'file -delete' -print", core.DecisionSafe},
		{"find . -printf '%p\\n'", core.DecisionSafe},
		{"find . -name '*.fixture' -delete", core.DecisionCaution},
		{"find . -fprint fixture-list.txt", core.DecisionCaution},
		{"find . -fprintf fixture-list.txt '-delete'", core.DecisionCaution},
		{"find . -fls fixture-list.txt", core.DecisionCaution},
		{"find . -fprint \"$FIXTURE_DEST\"", core.DecisionApproval},
	})
}

func TestGitContextIdentityBindsResolvedDirectory(t *testing.T) {
	cwd := t.TempDir()
	first := filepath.Join(cwd, "first")
	second := filepath.Join(cwd, "second")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	evaluator := policy.NewEvaluator(nil)
	var keys []string
	for _, dir := range []string{first, second} {
		result, err := core.Classify(core.ShellRequest{RawCommand: "git -C . status", Cwd: dir}, evaluator)
		if err != nil || result.Decision != core.DecisionSafe || len(result.ContextDigests) != 1 {
			t.Fatalf("unexpected result %+v, %v", result, err)
		}
		keys = append(keys, result.DecisionKey)
	}
	if keys[0] == keys[1] {
		t.Fatal("different effective repository directories share a decision key")
	}
}

func TestProcessAndFindTagOverrides(t *testing.T) {
	for _, tt := range []struct {
		command string
		tag     string
		rule    string
	}{
		{"pkill fixture-worker", "process", "builtin:sys:pkill-force"},
		{"find . -fprint report.txt", "filesystem", "builtin:fs:find-output"},
	} {
		t.Run(tt.rule, func(t *testing.T) {
			dry := classifyOne(t, policy.NewEvaluator(&policy.PolicyConfig{TagOverrides: map[string]string{tt.tag: "dryrun"}}), tt.command)
			if len(dry.DryRunMatches) != 1 || dry.DryRunMatches[0].RuleID != tt.rule || dry.TagOverrideEnforced {
				t.Fatalf("expected dry-run match, got %+v", dry)
			}
			on := classifyOne(t, policy.NewEvaluator(&policy.PolicyConfig{TagOverrides: map[string]string{tt.tag: "enabled"}}), tt.command)
			if on.RuleID != tt.rule || !on.TagOverrideEnforced {
				t.Fatalf("expected enabled match, got %+v", on)
			}
		})
	}
}

func TestFindOutputDestinationContext(t *testing.T) {
	cwd := t.TempDir()
	evaluator := policy.NewEvaluator(nil)
	for _, tc := range []struct {
		command, cwd string
		want         core.Decision
	}{
		{"find . -fprint /etc/fixture-report", cwd, core.DecisionApproval},
		{"find . -fprintf /etc/fixture-report '%p'", cwd, core.DecisionApproval},
		{"find . -fprint fixture-report", cwd, core.DecisionCaution},
		{"find . -fprint fixture-report", "", core.DecisionApproval},
		{"find . -fprint fixture-report", filepath.Join(cwd, "missing"), core.DecisionApproval},
		{"find . -name '/etc/fixture-report' -print", cwd, core.DecisionSafe},
	} {
		result, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: tc.cwd}, evaluator)
		if err != nil || result.Decision != tc.want {
			t.Errorf("%q in %q: got %+v, %v; want %s", tc.command, tc.cwd, result, err, tc.want)
		}
	}
}

func TestGitContextIdentityFollowsSymlinkBeforeParent(t *testing.T) {
	cwd := t.TempDir()
	first := filepath.Join(cwd, "first", "deep")
	second := filepath.Join(cwd, "second", "deep")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(cwd, "fixture-link")
	evaluator := policy.NewEvaluator(nil)
	var keys []string
	for _, target := range []string{first, second} {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		result, err := core.Classify(core.ShellRequest{RawCommand: "git -C fixture-link/.. status", Cwd: cwd}, evaluator)
		if err != nil || result.Decision != core.DecisionSafe || len(result.ContextDigests) != 1 {
			t.Fatalf("unexpected result %+v, %v", result, err)
		}
		keys = append(keys, result.DecisionKey)
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
	if keys[0] == keys[1] {
		t.Fatal("symlink target change did not change Git effective directory identity")
	}
}

// All candidates are inert classifier inputs, never executed.
func TestUnresolvedCommandRoleEvidence(t *testing.T) {
	cases := []struct {
		command string
		want    core.Decision
		status  core.AnalysisStatus
	}{
		{`find . "$FIXTURE_PREDICATE"`, core.DecisionApproval, core.AnalysisIncomplete},
		{`find . -name "$FIXTURE_NAME" -print`, core.DecisionSafe, core.AnalysisComplete},
		{`find . -name $FIXTURE_NAME -print`, core.DecisionApproval, core.AnalysisIncomplete},
		{`find . -printf "$FIXTURE_FORMAT"`, core.DecisionSafe, core.AnalysisComplete},
		{`find . -printf $FIXTURE_FORMAT`, core.DecisionApproval, core.AnalysisIncomplete},
		{`aws "$FIXTURE_SERVICE" describe-fixture`, core.DecisionApproval, core.AnalysisIncomplete},
		{`aws fixture "$FIXTURE_ACTION"`, core.DecisionApproval, core.AnalysisIncomplete},
		{`gcloud compute instances "$FIXTURE_ACTION"`, core.DecisionApproval, core.AnalysisIncomplete},
		{`gcloud compute "$FIXTURE_GROUP" list`, core.DecisionApproval, core.AnalysisIncomplete},
		{`az group "$FIXTURE_ACTION"`, core.DecisionApproval, core.AnalysisIncomplete},
		{`az "$FIXTURE_GROUP" list`, core.DecisionApproval, core.AnalysisIncomplete},
		{`aws ec2 describe-instances --filters "$FIXTURE_FILTER"`, core.DecisionSafe, core.AnalysisComplete},
		{`gcloud compute instances list --filter "$FIXTURE_FILTER"`, core.DecisionSafe, core.AnalysisComplete},
		{`az group list --tag "$FIXTURE_TAG"`, core.DecisionSafe, core.AnalysisComplete},
		{`aws --profile fixture ec2 describe-instances`, core.DecisionSafe, core.AnalysisComplete},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			got := classifyOne(t, policy.NewEvaluator(nil), tc.command)
			if got.Decision != tc.want || got.Evidence.Status != tc.status {
				t.Fatalf("got %s/%s, want %s/%s: %+v", got.Decision, got.Evidence.Status, tc.want, tc.status, got.Evidence)
			}
			if tc.status == core.AnalysisIncomplete && core.DecisionSeverity(got.AnalysisFloor()) < core.DecisionSeverity(core.DecisionApproval) {
				t.Fatalf("incomplete command role lacks mandatory floor: %+v", got.Evidence)
			}
		})
	}
}

func TestDashStartupAssignmentRole(t *testing.T) {
	evaluator := policy.NewEvaluator(nil)
	got := classifyOne(t, evaluator, `ENV=./fixture dash -ic 'printf fixture'`)
	if got.Decision != core.DecisionApproval || got.Evidence.Status != core.AnalysisIncomplete || !slices.Contains(got.Evidence.Codes, core.EvidenceDynamicPayload) {
		t.Fatalf("interactive dash startup unverified: %+v", got)
	}
	for _, command := range []string{`ENV=./fixture dash -c 'printf fixture'`, `printf '%s' ENV=./fixture`} {
		got = classifyOne(t, evaluator, command)
		if core.DecisionSeverity(got.Decision) >= core.DecisionSeverity(core.DecisionApproval) || slices.Contains(got.Evidence.Codes, core.EvidenceDynamicPayload) {
			t.Fatalf("nonreceiving or noninteractive control escalated: %s: %+v", command, got)
		}
	}
}

func TestFindOutputPreservesHardcodedDestinationFloor(t *testing.T) {
	cwd := t.TempDir()
	evaluator := policy.NewEvaluator(nil)
	for _, command := range []string{`find . -fprint ./.fuse/config/fixture.yaml`, `find . -fls /dev/sda`, `find . -fprintf ./.claude/settings.json '%p'`} {
		got, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: cwd}, evaluator)
		if err != nil || got.Decision != core.DecisionBlocked || got.AnalysisFloor() != core.DecisionBlocked || !slices.Contains(got.Evidence.Codes, core.EvidenceHardcodedBlock) {
			t.Fatalf("protected destination floor: %s: %+v, %v", command, got, err)
		}
	}
	for _, tc := range []peerCase{{`find . -fprint /dev/null`, core.DecisionCaution}, {`find . -fprint fixture-list.txt`, core.DecisionCaution}, {`find . -name './.fuse/config/fixture.yaml' -print`, core.DecisionSafe}} {
		got, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: cwd}, evaluator)
		if err != nil || got.Decision != tc.want || slices.Contains(got.Evidence.Codes, core.EvidenceHardcodedBlock) {
			t.Fatalf("ordinary destination/data control %s: %+v,%v", tc.command, got, err)
		}
	}
}

func TestInteractiveStartupModeConsumesOptionValues(t *testing.T) {
	evaluator := policy.NewEvaluator(nil)
	for _, command := range []string{`ENV=./fixture sh -o errexit -ic 'printf fixture'`, `ENV=./fixture dash -o errexit -ic 'printf fixture'`, `ENV=./fixture bash --posix --rcfile fixture -ic 'printf fixture'`} {
		got := classifyOne(t, evaluator, command)
		if got.Decision != core.DecisionApproval || !slices.Contains(got.Evidence.Codes, core.EvidenceDynamicPayload) {
			t.Fatalf("receiver startup role not established for %s: %+v", command, got)
		}
	}
	for _, command := range []string{`ENV=./fixture sh -o errexit -c 'printf fixture'`, `ENV=./fixture dash -o errexit -c 'printf fixture'`} {
		got := classifyOne(t, evaluator, command)
		if slices.Contains(got.Evidence.Codes, core.EvidenceDynamicPayload) {
			t.Fatalf("noninteractive startup incorrectly recognized for %s: %+v", command, got)
		}
	}
}

func TestInteractiveStartupModeKeepsOptionsBeforeCommandOperand(t *testing.T) {
	evaluator := policy.NewEvaluator(nil)
	for _, command := range []string{
		`ENV=./fixture sh -c -i 'printf fixture'`,
		`ENV=./fixture dash -c -i 'printf fixture'`,
		`ENV=./fixture bash --posix -c -i 'printf fixture'`,
		`ENV=./fixture sh -c -o errexit -i 'printf fixture'`,
	} {
		got := classifyOne(t, evaluator, command)
		if got.Decision != core.DecisionApproval || !slices.Contains(got.Evidence.Codes, core.EvidenceDynamicPayload) {
			t.Fatalf("interactive startup role not established for %s: %+v", command, got)
		}
	}
	for _, command := range []string{
		`ENV=./fixture sh -c 'printf fixture' -i`,
		`ENV=./fixture dash -c 'printf fixture' -i`,
		`ENV=./fixture bash --posix -c 'printf fixture' -i`,
		`BASH_ENV=./fixture bash -c -i 'printf fixture'`,
	} {
		got := classifyOne(t, evaluator, command)
		if slices.Contains(got.Evidence.Codes, core.EvidenceDynamicPayload) {
			t.Fatalf("unconsumed option or unaffected assignment incorrectly recognized for %s: %+v", command, got)
		}
	}
}
