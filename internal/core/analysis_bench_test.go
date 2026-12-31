package core_test

import (
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

func BenchmarkClassifyEvidence(b *testing.B) {
	cases := []struct{ name, command string }{
		{"known_simple", "ls -la"},
		{"literal_unknown", "fuse-synthetic-unknown-b5"},
		{"compound", `git status --short; printf '%s' sample | grep sample`},
		{"nested_inline", `bash -c 'bash -c "printf sample"'`},
		{"malformed", `printf "unterminated`},
		{"budget_trip", strings.Repeat("pwd; ", 300)},
	}
	evaluator := policy.NewEvaluator(nil)
	cwd := b.TempDir()
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			req := core.ShellRequest{RawCommand: tc.command, Cwd: cwd, Source: "test"}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := core.Classify(req, evaluator); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
