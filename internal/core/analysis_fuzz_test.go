package core_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

// Generate shell grammar from a fixed original corpus rather than interpreting
// arbitrary bytes as paths to host files. Inputs are never executed.
func FuzzClassificationEvidence(f *testing.F) {
	fragments := []string{"echo hello", "ls -la", "printf '%s' sample", `bash -c 'printf "%s" sample'`, "fuse-synthetic-unknown-b5", `"$FUSE_SYNTHETIC_EXECUTABLE"`, "(", ")", "{", "}", " ; ", " && ", " | ", "'", `"`, "\n", "\u202e", "\xff", "cat <<'EOF'\nsample\nEOF\n", "rm -rf /", "env ", "timeout 1 ", "bash -c ", "printf '\\x00'", " ", "$(", ")", "${", "}", "--"}
	for i := range fragments {
		f.Add([]byte{byte(i)})
	}
	f.Add([]byte{0, 10, 19})
	f.Add([]byte{20, 21, 3})
	f.Add([]byte{18, 10, 5})
	f.Add([]byte(strings.Repeat(string([]byte{0, 10}), 300)))
	f.Add([]byte{0, 255})
	cwd := f.TempDir()
	evaluator := policy.NewEvaluator(nil)
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			t.Skip()
		}
		var command strings.Builder
		for _, x := range data {
			if x == 255 {
				command.WriteString(strings.Repeat("sample", 12*1024))
			} else {
				command.WriteString(fragments[int(x)%len(fragments)])
			}
			if command.Len() > 96*1024 {
				break
			}
		}
		if strings.TrimSpace(command.String()) == "" {
			t.Skip()
		}
		req := core.ShellRequest{RawCommand: command.String(), Cwd: cwd, Source: "test", SessionID: "fuzz"}
		result, err := core.Classify(req, evaluator)
		if err != nil {
			t.Fatal(err)
		}
		repeat, err := core.Classify(req, evaluator)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(result, repeat) {
			t.Fatalf("classification changed for fixed snapshot: %s vs %s", result.Decision, repeat.Decision)
		}
		assertEvidenceInvariant(t, result)
		// Known blocked and incomplete cases remain restrictive even when combined
		// with an independently generated, bounded literal data operand.
		for _, prefix := range []struct {
			command string
			floor   core.Decision
		}{{"rm -rf /; ", core.DecisionBlocked}, {`"$FUSE_SYNTHETIC_EXECUTABLE"; `, core.DecisionApproval}} {
			req.RawCommand = prefix.command + "printf '%s' '" + strings.Repeat("x", len(data)%128) + "'"
			checked, err := core.Classify(req, evaluator)
			if err != nil {
				t.Fatal(err)
			}
			if core.DecisionSeverity(checked.Decision) < core.DecisionSeverity(prefix.floor) || core.DecisionSeverity(checked.AnalysisFloor()) < core.DecisionSeverity(prefix.floor) {
				t.Fatalf("lost known %s floor: %s, %v", prefix.floor, checked.Decision, checked.Evidence)
			}
			assertEvidenceInvariant(t, checked)
		}
	})
}

func assertEvidenceInvariant(t *testing.T, result *core.ClassifyResult) {
	t.Helper()
	if core.DecisionSeverity(result.Decision) < core.DecisionSeverity(result.AnalysisFloor()) {
		t.Fatalf("decision %s below floor %s", result.Decision, result.AnalysisFloor())
	}
	for i := range result.SubResults {
		sub := &result.SubResults[i]
		if sub.Evidence.Status == core.AnalysisIncomplete && !result.HasIncompleteAnalysis() {
			t.Fatal("lost incomplete subcommand evidence")
		}
		if core.DecisionSeverity(sub.Decision) > core.DecisionSeverity(result.Decision) {
			t.Fatalf("compound weakened %s to %s", sub.Decision, result.Decision)
		}
	}
}
