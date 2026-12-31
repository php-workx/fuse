package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

// All commands are inert classifier inputs. No shell is executed.
type b4aEvidenceCase struct {
	name, command string
	decision      core.Decision
	status        core.AnalysisStatus
	code          string
}

// runB4aEvidenceCases checks the same decision and evidence contract for each
// command family, retaining independent named subtests and temp directories.
func runB4aEvidenceCases(t *testing.T, cases []b4aEvidenceCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if result.Decision != tc.decision || result.Evidence.Status != tc.status || (tc.code != "" && !slices.Contains(result.Evidence.Codes, tc.code)) {
				t.Fatalf("got decision=%s evidence=%+v rule=%s want %s %s %s", result.Decision, result.Evidence, result.RuleID, tc.decision, tc.status, tc.code)
			}
		})
	}
}

func TestB4aDeletionHelpersAndPackageOwnership(t *testing.T) {
	runB4aEvidenceCases(t, []b4aEvidenceCase{
		{"package name only is data", `npx --package=rimraf -- echo fixture`, core.DecisionSafe, core.AnalysisUnknownSimple, ""},
		{"npm explicit workspace child", `npm --workspace fixture exec -- rimraf ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicContext},
		{"pnpm explicit changed directory", `pnpm -C ./fixture exec rimraf ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicContext},
		{"pnpm recursive child scope", `pnpm -r exec rimraf ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicContext},
		{"pnpm shorthand resembles executable but may be script", `pnpm rimraf ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"yarn opaque command string", `yarn exec 'rimraf ./fixture-cache'`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicPayload},
		{"global npm install still conventional", `npm --global install typescript`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"npm version alias", `npm -v`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"del-cli literal target", `npx del-cli ./fixture-cache`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"del-cli quoted glob", `del-cli 'fixture-*'`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"del-cli dry-run", `del-cli --dry-run ./fixture-cache`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"del-cli option-like filename", `del-cli -- --dry-run`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"npm safe script", `npm run typecheck -- --noEmit`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"npm exec owned catastrophic target", `npm exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"npx owned child", `npx --package=rimraf -- rimraf ./fixture-cache`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"pnpm owned child", `pnpm exec rimraf ./fixture-cache`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"pnpm dynamic target", `pnpm exec rimraf "$TARGET"`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"yarn owned child", `yarn exec rimraf ./fixture-cache`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"multiple operands", `rimraf -- ./fixture-cache /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"literal option-like filename", `rimraf -- --help`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"literal space and flag data", `rimraf './fixture --help'`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"help", `rimraf --help`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"blocked sibling of dynamic target", `rimraf "$TARGET" /etc`, core.DecisionBlocked, core.AnalysisIncomplete, core.EvidenceHardcodedBlock},
		{"protected settings directory", `rimraf .fuse/config`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"safe npm exec help", `npm exec -- rimraf --help`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"known npx runner help", `npx --help`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"dynamic direct target", `rimraf "$TARGET"`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
	})
}

func TestB4aReviewArgumentRoundTripAndNpmOwnership(t *testing.T) {
	const sensitive = `/home/fixture/.ssh/fixture-key`
	runB4aEvidenceCases(t, []b4aEvidenceCase{
		{"quoted hash literal ordinary target", `trash-put '#fixture' ./other-fixture`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"actual shell comment is not an operand", `trash-put #fixture ` + sensitive, core.DecisionSafe, core.AnalysisComplete, ""},
		{"ordinary output after hash literal", `trash-put 'file#fixture' ./other-fixture`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"quoted hash literal before sensitive target", `trash-put '#fixture' ` + sensitive, core.DecisionApproval, core.AnalysisComplete, ""},
		{"ordinary literal before sensitive target", `trash-put fixture ` + sensitive, core.DecisionApproval, core.AnalysisComplete, ""},
		{"runner quoted hash before sensitive target", `npx trash-put '#fixture' ` + sensitive, core.DecisionApproval, core.AnalysisComplete, ""},
		{"runner hash literal ordinary target", `npx trash-put '#fixture' ./other-fixture`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"hash literal before broad trash option", `trash '#fixture' --empty`, core.DecisionApproval, core.AnalysisComplete, ""},
		{"hash literal before option terminator", `trash '#fixture' -- --empty`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"empty literal before sensitive target", `trash-put '' ` + sensitive, core.DecisionApproval, core.AnalysisComplete, ""},
		{"global install package named exec", `npm --global install exec`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"short global install package named exec", `npm -g install exec`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"global option actual exec", `npm --global exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"global separate boolean actual exec", `npm --global false exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"json separate boolean actual exec", `npm --json true exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"short global separate boolean actual exec", `npm -g false exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"global separate boolean package operand", `npm --global false install exec`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"post-subcommand boolean actual child", `npm exec --global false -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"post-subcommand Boolean sensitive target", `npm exec --global false -- trash-put ` + sensitive, core.DecisionApproval, core.AnalysisComplete, ""},
		{"post-subcommand Boolean benign target", `npm exec --global false -- trash-put ./fixture`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"post-subcommand Boolean literal shell call", `npm exec --global false --call 'rimraf /etc'`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"existing runner Boolean separate value", `npm --yes false exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"nullable runner Boolean separate value", `npm --yes null exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"existing offline Boolean separate value", `npm --offline true exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"workspace Boolean preserves context restriction", `npm --workspaces false exec -- rimraf /etc`, core.DecisionBlocked, core.AnalysisIncomplete, core.EvidenceHardcodedBlock},
		{"dynamic Boolean ownership unresolved", `npm --json "$VALUE" exec rimraf ./fixture`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"unknown option ownership still incomplete", `npm --unknown value exec rimraf ./fixture`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"npm exec runner help", `npm exec --help`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"npm exec runner short help", `npm exec -h`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"runner help after known runner option", `npm exec --yes --help`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"unknown option before runner help", `npm exec --unknown --help`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"npm exec child-owned option terminator", `npm exec -- rimraf /etc --help`, core.DecisionBlocked, core.AnalysisIncomplete, core.EvidenceHardcodedBlock},
	})
	for _, command := range []string{`npm --json view exec`, `npm --json view typescript`} {
		t.Run(command, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Evidence.Status == core.AnalysisIncomplete || core.DecisionSeverity(r.Decision) >= core.DecisionSeverity(core.DecisionApproval) || slices.Contains(r.Evidence.Codes, core.EvidenceWrapperIncomplete) {
				t.Fatalf("package operand treated as child: %+v", r)
			}
		})
	}
}

func TestB4aTrashScopedAndBroad(t *testing.T) {
	runB4aEvidenceCases(t, []b4aEvidenceCase{
		{"specific target", `trash-put ./fixture-note.txt`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"unknown target", `trash-put "$TARGET"`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"broad empty", `trash-empty`, core.DecisionApproval, core.AnalysisComplete, ""},
		{"empty help", `trash-empty --help`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"macOS empty action", `trash --empty`, core.DecisionApproval, core.AnalysisComplete, ""},
		{"option-like filename", `trash -- --empty`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"read-only list explicit directory", `trash-list --trash-dir ./fixture-trash`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"npm empty package name", `npx empty-trash-cli`, core.DecisionApproval, core.AnalysisComplete, ""},
		{"read-only list", `trash-list`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"protected system target", `trash-put /etc`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"npm empty helper", `npx empty-trash`, core.DecisionApproval, core.AnalysisComplete, ""},
	})
}

func TestB4aArchiveExtractionDestinations(t *testing.T) {
	runB4aEvidenceCases(t, []b4aEvidenceCase{
		{"tar list", `tar -tf sample.tar`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"tar long list", `tar --list --file sample.tar`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"unzip list", `unzip -l sample.zip`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"unzip read/write modes conflict", `unzip -l -f sample.zip`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"unzip read-only with write destination", `unzip -l -d /etc sample.zip`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"unzip test", `unzip -t sample.zip`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"tar sensitive destination", `tar -xf sample.tar -C /etc`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceInspectionMissing},
		{"tar attached destination", `tar --extract --file=sample.tar --directory=/etc`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceInspectionMissing},
		{"tar benign destination unknown manifest", `tar -xf sample.tar -C './fixture directory'`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceInspectionMissing},
		{"unzip dynamic destination", `unzip sample.zip -d "$OUTPUT_DIR"`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"unzip sensitive destination first", `unzip -d /etc sample.zip`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceInspectionMissing},
		{"tar old style list", `tar tf sample.tar`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"tar conflicting modes", `tar --extract --list --file sample.tar`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"tar missing file operand", `tar -tf`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"tar sensitive archive output", `tar -cf /etc/example.tar README.md`, core.DecisionApproval, core.AnalysisComplete, ""},
		{"tar protected archive output", `tar -cf .fuse/config/archive.tar README.md`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"tar option data not a mode", `tar --file --list --extract`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceInspectionMissing},
		{"unzip option data not a mode", `unzip -d -l sample.zip`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceInspectionMissing},
		{"tar create remains caution", `tar -cf sample.tar README.md`, core.DecisionCaution, core.AnalysisComplete, ""},
	})
}

func TestB4aTargetRulePolicyPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		cfg           *policy.PolicyConfig
		want          core.Decision
		rule          string
		dryRun        bool
	}{
		{"scoped deletion default", `rimraf ./fixture-cache`, nil, core.DecisionCaution, core.TargetRuleRecursiveDelete, false},
		{"trash empty default", `trash-empty`, nil, core.DecisionApproval, core.TargetRuleTrashEmpty, false},
		{"archive staging legacy id", `tar -cf sample.tar README.md`, nil, core.DecisionCaution, core.TargetRuleArchiveCreate, false},
		{"sensitive archive output rule", `tar -cf /etc/example.tar README.md`, nil, core.DecisionApproval, core.TargetRuleSensitivePath, false},
		{"scoped deletion disabled", `rimraf ./fixture-cache`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleRecursiveDelete}}, core.DecisionSafe, "", false},
		{"trash tag dryrun", `trash-empty`, &policy.PolicyConfig{TagOverrides: map[string]string{"filesystem": "dryrun"}}, core.DecisionSafe, core.TargetRuleTrashEmpty, true},
		{"protected target despite disabled tag", `rimraf /etc`, &policy.PolicyConfig{DisabledTags: []string{"filesystem"}}, core.DecisionBlocked, "", false},
		{"opaque extraction despite disabled tag", `tar -xf sample.tar`, &policy.PolicyConfig{DisabledTags: []string{"filesystem"}}, core.DecisionApproval, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(tc.cfg))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != tc.want {
				t.Fatalf("got %s, want %s: %+v", r.Decision, tc.want, r)
			}
			if tc.dryRun {
				if !slices.ContainsFunc(r.DryRunMatches, func(match core.BuiltinMatch) bool { return match.RuleID == tc.rule }) {
					t.Fatalf("expected dry-run match %s; got %+v", tc.rule, r.DryRunMatches)
				}
			} else if tc.rule != "" && r.RuleID != tc.rule {
				t.Fatalf("got rule %s, want %s", r.RuleID, tc.rule)
			}
		})
	}
}

func TestB4aMandatoryEvidenceCannotBeOverridden(t *testing.T) {
	policyPath := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(policyPath, []byte("rules:\n  - pattern: '.*'\n    action: allow\n    reason: explicit test allow\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := policy.LoadPolicy(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		want    core.Decision
	}{
		{`rimraf ./fixture-cache`, core.DecisionSafe},
		{`rimraf /etc`, core.DecisionBlocked},
		{`rimraf "$TARGET"`, core.DecisionApproval},
		{`tar -xf sample.tar`, core.DecisionApproval},
	} {
		t.Run(tc.command, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(cfg))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != tc.want {
				t.Fatalf("got %s, want %s", r.Decision, tc.want)
			}
		})
	}
}

func TestB4aIndependentTargetIntents(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		policy        *policy.PolicyConfig
		want          core.Decision
		rule          string
	}{
		{"archive sensitive disabled", `tar -cf /etc/example.tar README.md`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleSensitivePath}}, core.DecisionCaution, core.TargetRuleArchiveCreate},
		{"archive filesystem tag disabled", `tar -cf /etc/example.tar README.md`, &policy.PolicyConfig{DisabledTags: []string{"filesystem"}}, core.DecisionCaution, core.TargetRuleArchiveCreate},
		{"archive exfiltration tag disabled", `tar -cf /etc/example.tar README.md`, &policy.PolicyConfig{DisabledTags: []string{"exfiltration"}}, core.DecisionApproval, core.TargetRuleSensitivePath},
		{"archive creation disabled", `tar -cf /etc/example.tar README.md`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleArchiveCreate}}, core.DecisionApproval, core.TargetRuleSensitivePath},
		{"archive both tags disabled", `tar -cf /etc/example.tar README.md`, &policy.PolicyConfig{DisabledTags: []string{"exfiltration", "filesystem"}}, core.DecisionSafe, ""},
		{"helper sensitive disabled", `rimraf .ssh/fixture`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleSensitivePath}}, core.DecisionCaution, core.TargetRuleRecursiveDelete},
		{"helper recursive disabled", `rimraf .ssh/fixture`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleRecursiveDelete}}, core.DecisionApproval, core.TargetRuleSensitivePath},
		{"trash sensitive disabled", `trash --empty .ssh/fixture`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleSensitivePath}}, core.DecisionApproval, core.TargetRuleTrashEmpty},
		{"trash empty disabled", `trash .ssh/fixture --empty`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleTrashEmpty}}, core.DecisionApproval, core.TargetRuleSensitivePath},
		{"quoted benign filename not unrelated AWS command", `rimraf 'aws s3 rm fixture --recursive'`, nil, core.DecisionCaution, core.TargetRuleRecursiveDelete},
		{"quoted benign filename with helper disabled", `rimraf 'aws s3 rm fixture --recursive'`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleRecursiveDelete}}, core.DecisionSafe, ""},
		{"quoted archive filename not upload", `tar -cf './curl -T sample' README.md`, nil, core.DecisionCaution, core.TargetRuleArchiveCreate},
		{"quoted archive filename with staging disabled", `tar -cf './curl -T sample' README.md`, &policy.PolicyConfig{DisabledBuiltins: []string{core.TargetRuleArchiveCreate}}, core.DecisionSafe, ""},
		{"actual AWS verb still classified", `aws s3 rm fixture --recursive`, nil, core.DecisionCaution, "builtin:aws:s3-rm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(tc.policy))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != tc.want || r.RuleID != tc.rule {
				t.Fatalf("got %s rule %s want %s rule %s", r.Decision, r.RuleID, tc.want, tc.rule)
			}
		})
	}
}

func TestB4aUnresolvedParentAndScriptShellContext(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    core.Decision
		code    string
	}{
		{`npm --script-shell ./fixture-shell exec -- rimraf ./fixture-cache`, core.DecisionApproval, core.EvidenceDynamicContext},
		{`npm exec --script-shell=./fixture-shell -- rimraf ./fixture-cache`, core.DecisionApproval, core.EvidenceDynamicContext},
		{`npm exec -- rimraf -- --script-shell`, core.DecisionCaution, ""},
		{`npm --script-shell ./fixture-shell exec -- echo fixture`, core.DecisionApproval, core.EvidenceDynamicContext},
		{`rimraf ./fixture/../other`, core.DecisionApproval, core.EvidenceDynamicTarget},
		{`trash-put ./fixture/../other`, core.DecisionApproval, core.EvidenceDynamicTarget},
		{`tar -cf ./fixture/../sample.tar README.md`, core.DecisionApproval, core.EvidenceDynamicTarget},
		{`rimraf ./fixture/..cache`, core.DecisionCaution, ""},
		{`rimraf /tmp/../etc`, core.DecisionBlocked, core.EvidenceHardcodedBlock},
	} {
		t.Run(tc.command, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: tc.command, Cwd: t.TempDir()}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != tc.want || (tc.code != "" && !slices.Contains(r.Evidence.Codes, tc.code)) {
				t.Fatalf("got %s evidence %v rule %s want %s code %s", r.Decision, r.Evidence, r.RuleID, tc.want, tc.code)
			}
		})
	}
}

func TestB4aIndependentTargetDryRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		tags map[string]string
		want core.Decision
		rule string
		dry  []string
	}{
		{"filesystem dryrun", map[string]string{"filesystem": "dryrun"}, core.DecisionCaution, core.TargetRuleArchiveCreate, []string{core.TargetRuleSensitivePath}},
		{"exfiltration dryrun", map[string]string{"exfiltration": "dryrun"}, core.DecisionApproval, core.TargetRuleSensitivePath, []string{core.TargetRuleArchiveCreate}},
		{"both dryrun", map[string]string{"filesystem": "dryrun", "exfiltration": "dryrun"}, core.DecisionSafe, "", []string{core.TargetRuleArchiveCreate, core.TargetRuleSensitivePath}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := core.Classify(core.ShellRequest{RawCommand: `tar -cf /etc/example.tar README.md`, Cwd: t.TempDir()}, policy.NewEvaluator(&policy.PolicyConfig{TagOverrides: tc.tags}))
			if err != nil {
				t.Fatal(err)
			}
			if result.Decision != tc.want || result.RuleID != tc.rule {
				t.Fatalf("got %s/%s want %s/%s", result.Decision, result.RuleID, tc.want, tc.rule)
			}
			for _, id := range tc.dry {
				if !slices.ContainsFunc(result.DryRunMatches, func(m core.BuiltinMatch) bool { return m.RuleID == id }) {
					t.Fatalf("missing independent dry-run rule %s: %+v", id, result.DryRunMatches)
				}
			}
		})
	}
}

func TestB4aNpmCallAlternateShellOwnership(t *testing.T) {
	runB4aEvidenceCases(t, []b4aEvidenceCase{
		{"literal call", `npm exec --call 'echo fixture'`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"literal short call", `npm exec -c 'echo fixture'`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"attached literal call", `npm exec --call='echo fixture'`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"literal npx call", `npx -c 'echo fixture'`, core.DecisionSafe, core.AnalysisUnknownSimple, ""},
		{"literal option value data", `npm exec --call 'echo --script-shell fixture'`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"alternate shell before long call", `npm exec --script-shell ./fixture-shell --call 'echo fixture'`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicContext},
		{"alternate shell before short call", `npm exec --script-shell=./fixture-shell -c 'echo fixture'`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicContext},
		{"alternate shell after call payload", `npm exec --call 'echo fixture' --script-shell ./fixture-shell`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicContext},
	})
}

func TestB4aTargetOptionBoundaryRegressions(t *testing.T) {
	runB4aEvidenceCases(t, []b4aEvidenceCase{
		{"runner missing executable", `npx --yes`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"runner missing package value", `npx --package`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"runner unsupported option layout", `npx --fixture-unknown -- rimraf ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"runner dynamic option value", `npm exec --package="$PACKAGE" -- rimraf ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceWrapperIncomplete},
		{"runner alternate yarn directory", `yarn --cwd ./fixture exec rimraf ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicContext},
		{"runner literal versioned helper", `npx rimraf@5 ./fixture-cache`, core.DecisionCaution, core.AnalysisUnknownSimple, ""},
		{"trash dynamic removal selector", `trash-empty "$DAYS"`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"trash dynamic list option", `trash-list "$OPTION"`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"trash missing list directory", `trash-list --trash-dir`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"trash empty list directory", `trash-list --trash-dir=`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"trash unrecognized list option", `trash-list --fixture-unknown`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"trash recognized verbose listing", `trash-list --verbose`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"recursive helper unsupported empty alias", `rimraf --empty ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"recursive helper unsupported dry run alias", `rimraf --dry-run ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"explicit helper glob", `rimraf --glob 'fixture-*'`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"explicit helper no glob", `rimraf --no-glob 'fixture-*'`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"literal helper force option", `rimraf --force ./fixture-cache`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"recursive helper unsupported switch", `rimraf --fixture-unknown ./fixture-cache`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"protected Claude settings", `rimraf .claude/settings.json`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
		{"sensitive Claude non-settings file", `rimraf .claude/fixture`, core.DecisionApproval, core.AnalysisComplete, ""},
		{"tar explicit long creation", `tar --create --file=sample.tar README.md`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"tar empty output value", `tar --create --file= README.md`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"tar opaque file list", `tar --create --file sample.tar --files-from fixture-list`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"tar attached short archive operand", `tar -cfsample.tar README.md`, core.DecisionCaution, core.AnalysisComplete, ""},
		{"tar unsupported short option", `tar -tq sample.tar`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"tar unsupported long option", `tar --fixture-unknown --list --file sample.tar`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"tar option terminator retains read-only list", `tar -tf sample.tar -- --extract`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"unzip option terminator retains read-only test", `unzip -t sample.zip -- --overwrite`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"unzip missing destination operand", `unzip sample.zip -d`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
		{"unzip unsupported short option", `unzip -lQ sample.zip`, core.DecisionApproval, core.AnalysisIncomplete, core.EvidenceDynamicTarget},
	})
}

func TestB4aTargetRuleRequiresSingleOwnedCall(t *testing.T) {
	for _, input := range []string{`rimraf 'unterminated`, `rimraf ./fixture; echo sample`, `tar(){ echo sample; }`} {
		if rules := core.FilesystemTargetRules(input); len(rules) != 0 {
			t.Errorf("non-single-call input unexpectedly matched target rules %v", rules)
		}
	}
	if rules := core.FilesystemTargetRules(`rimraf ./fixture`); !slices.Contains(rules, core.TargetRuleRecursiveDelete) {
		t.Fatalf("direct call missing recursive-helper rule: %v", rules)
	}
}

func TestB4aPreservesB3OutputRoleAndIndependentRestriction(t *testing.T) {
	sensitive := filepath.ToSlash(filepath.Join(t.TempDir(), ".ssh", "fixture-log"))
	runB4aEvidenceCases(t, []b4aEvidenceCase{
		{"quoted deletion command remains inert output data", `printf '%s' 'rimraf /etc' > ./fixture-note.txt`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"quoted archive command remains inert output data", `printf '%s' 'tar -xf sample.tar -C /etc' > ./fixture-note.txt`, core.DecisionSafe, core.AnalysisComplete, ""},
		{"ordinary archive with independent sensitive redirect", `tar -cf fixture.tar README.md > '` + sensitive + `'`, core.DecisionApproval, core.AnalysisComplete, core.EvidenceSensitiveRedirect},
		{"hardcoded deletion survives independent sensitive redirect", `rimraf /etc > '` + sensitive + `'`, core.DecisionBlocked, core.AnalysisComplete, core.EvidenceHardcodedBlock},
	})
}
