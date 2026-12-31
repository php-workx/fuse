package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

func TestRelativeRedirectIndependentFloor(t *testing.T) {
	cwd := t.TempDir()
	const archive = `tar -cf fixture.tar README.md`
	const ordinary = archive + ` > ./archive.log`
	sensitive := filepath.ToSlash(filepath.Join(cwd, ".ssh", "fixture-log"))
	rows := []struct {
		name, command, cwd string
		decision           core.Decision
		status             core.AnalysisStatus
		floor              core.Decision
		code               string
	}{
		{"non-inert relative", archive + ` > .ssh/fixture-log`, cwd, core.DecisionApproval, core.AnalysisComplete, core.DecisionApproval, core.EvidenceSensitiveRedirect},
		{"append protected output", archive + ` >> .ssh/fixture-log`, cwd, core.DecisionApproval, core.AnalysisComplete, core.DecisionApproval, core.EvidenceSensitiveRedirect},
		{"both streams protected output", archive + ` &> .ssh/fixture-log`, cwd, core.DecisionApproval, core.AnalysisComplete, core.DecisionApproval, core.EvidenceSensitiveRedirect},
		{"filename not descriptor", archive + ` >&.ssh/fixture-log`, cwd, core.DecisionApproval, core.AnalysisComplete, core.DecisionApproval, core.EvidenceSensitiveRedirect},
		{"independent second redirect", archive + ` > ./archive.log 2> .ssh/fixture-log`, cwd, core.DecisionApproval, core.AnalysisComplete, core.DecisionApproval, core.EvidenceSensitiveRedirect},
		{"non-inert absolute", archive + ` > '` + sensitive + `'`, "", core.DecisionApproval, core.AnalysisComplete, core.DecisionApproval, core.EvidenceSensitiveRedirect},
		{"inert relative", `printf '%s' sample > .ssh/fixture-log`, cwd, core.DecisionApproval, core.AnalysisComplete, core.DecisionApproval, core.EvidenceKnownRisk},
		{"non-inert ordinary", ordinary, cwd, core.DecisionCaution, core.AnalysisComplete, core.DecisionSafe, ""},
		{"standard null device in pipeline", archive + ` 2>/dev/null | cat`, "", core.DecisionCaution, core.AnalysisComplete, core.DecisionSafe, ""},
		{"standard stdout device", archive + ` >/dev/stdout`, "", core.DecisionCaution, core.AnalysisComplete, core.DecisionSafe, ""},
		{"standard stderr device", archive + ` >/dev/stderr`, "", core.DecisionCaution, core.AnalysisComplete, core.DecisionSafe, ""},
		{"ordinary relative device-like filename in pipeline", archive + ` 2>dev/null | cat`, "", core.DecisionApproval, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicContext},
		{"duplicate descriptor is not path", archive + ` 2>&1`, "", core.DecisionCaution, core.AnalysisComplete, core.DecisionSafe, ""},
		{"closed descriptor is not path", archive + ` 2>&-`, "", core.DecisionCaution, core.AnalysisComplete, core.DecisionSafe, ""},
		{"moved descriptor is not path", archive + ` 2>&1-`, "", core.DecisionCaution, core.AnalysisComplete, core.DecisionSafe, ""},
		{"same spelling ordinary file needs context", archive + ` > 1-`, "", core.DecisionApproval, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicContext},
		{"compound unresolved cwd", `cd "$DEST"; ` + ordinary, cwd, core.DecisionApproval, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicContext},
		{"nested unresolved cwd", `bash -c '` + ordinary + `'`, cwd, core.DecisionApproval, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicContext},
		{"unknown cwd", ordinary, "", core.DecisionApproval, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicContext},
		{"relative cwd", ordinary, ".", core.DecisionApproval, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicContext},
		{"missing cwd", ordinary, filepath.Join(cwd, "absent"), core.DecisionApproval, core.AnalysisIncomplete, core.DecisionApproval, core.EvidenceDynamicContext},
		{"blocked floor", `rimraf /etc > .ssh/fixture-log`, cwd, core.DecisionBlocked, core.AnalysisComplete, core.DecisionBlocked, core.EvidenceHardcodedBlock},
		{"blocked with unknown cwd", `rimraf /etc > ./archive.log`, "", core.DecisionBlocked, core.AnalysisIncomplete, core.DecisionBlocked, core.EvidenceHardcodedBlock},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			r, err := core.Classify(core.ShellRequest{RawCommand: row.command, Cwd: row.cwd}, policy.NewEvaluator(nil))
			if err != nil {
				t.Fatal(err)
			}
			if r.Decision != row.decision || r.Evidence.Status != row.status || r.AnalysisFloor() != row.floor || (row.code != "" && !slices.Contains(r.Evidence.Codes, row.code)) {
				t.Fatalf("got decision=%s evidence=%+v; want decision=%s status=%s floor=%s code=%s", r.Decision, r.Evidence, row.decision, row.status, row.floor, row.code)
			}
		})
	}
}

func TestRelativeRedirectSymlinkContext(t *testing.T) {
	cwd := t.TempDir()
	protected := filepath.Join(cwd, ".ssh", "nested")
	if err := os.MkdirAll(protected, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(protected, filepath.Join(cwd, "alias")); err != nil {
		t.Skip(err)
	}
	r, err := core.Classify(core.ShellRequest{RawCommand: `tar -cf fixture.tar README.md > ./alias/../new.log`, Cwd: cwd}, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	if r.Decision != core.DecisionApproval || !slices.Contains(r.Evidence.Codes, core.EvidenceSensitiveRedirect) {
		t.Fatalf("symlink redirect got %+v", r)
	}
}
