package core

import (
	"slices"
	"testing"
)

func TestUnclosedHeredocsDoNotBecomeComplete(t *testing.T) {
	for _, tc := range []struct{ name, command string }{
		{"no body", "cat <<EOF"},
		{"quoted body", "cat <<'EOF'\nhello\n"},
		{"python body", "python - <<'PY'\nprint('hello')\n"},
		{"tab stripped", "cat <<-'EOF'\n\thello\n"},
		{"second of two", "cat <<A <<B\nfoo\nA\nbar\n"},
		{"backquote ended", "echo `cat <<'EOF'\nhello\n`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if parts, err := SplitCompoundCommand(tc.command); err == nil {
				t.Errorf("split silently repaired an unclosed heredoc: %q", parts)
			}
			if _, complete := extractHeredocBody(tc.command); complete {
				t.Error("heredoc extractor marked unclosed input complete")
			}
			if _, complete := extractCommandSubstitutions(tc.command); complete {
				t.Error("substitution extractor marked unclosed input complete")
			}
			result, err := Classify(ShellRequest{RawCommand: tc.command, Cwd: t.TempDir(), Source: "test"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if result.AnalysisFloor() != DecisionApproval || !result.FailClosed || !result.RequiresScopedApproval() || !slices.Contains(result.Evidence.Codes, EvidenceParseError) {
				t.Errorf("unclosed input did not preserve mandatory scoped approval: %+v", result)
			}
		})
	}
}

func TestClosedHeredocsAndLiteralMarkersRemainComplete(t *testing.T) {
	for _, tc := range []struct{ name, command string }{
		{"closing word without final newline", "cat <<'EOF'\nhello\nEOF"},
		{"empty body", "cat <<EOF\nEOF"},
		{"tab stripped", "cat <<-'EOF'\n\thello\n\tEOF"},
		{"two closed", "cat <<A <<B\nfoo\nA\nbar\nB"},
		{"literal marker", "echo '<<EOF'"},
		{"here string", "cat <<<'hello'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := SplitCompoundCommand(tc.command); err != nil {
				t.Fatalf("complete input was rejected: %v", err)
			}
			if _, complete := extractHeredocBody(tc.command); !complete {
				t.Error("complete input marked incomplete")
			}
			if _, complete := extractCommandSubstitutions(tc.command); !complete {
				t.Error("complete substitution input marked incomplete")
			}
		})
	}
}
