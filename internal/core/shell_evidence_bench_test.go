package core_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

func BenchmarkTrackB2CommonClassification(b *testing.B) {
	cwd := b.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "fixture.sh"), []byte("printf '%s' fixture"), 0o600); err != nil {
		b.Fatal(err)
	}
	f, err := os.Create(filepath.Join(cwd, "large-fixture.sh"))
	if err != nil {
		b.Fatal(err)
	}
	if err = f.Truncate(33 * 1024 * 1024); err != nil {
		_ = f.Close()
		b.Fatal(err)
	}
	if err = f.Close(); err != nil {
		b.Fatal(err)
	}
	cases := []struct{ name, command string }{
		{"known_simple", "ls -la"},
		{"known_compound", `git status --short; printf '%s' sample`},
		{"literal_shell_payload", `bash -c 'printf "%s" sample'`},
		{"small_script_digest", "bash ./fixture.sh"},
		{"node_budget", strings.Repeat("pwd; ", 300)},
		{"oversized_script_digest", "bash ./large-fixture.sh"},
	}
	ev := policy.NewEvaluator(nil)
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			req := core.ShellRequest{RawCommand: tc.command, Cwd: cwd}
			if _, err := core.Classify(req, ev); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := core.Classify(req, ev); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkTrackB2CancelledClassification(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := core.ShellRequest{RawCommand: "bash ./fixture.sh", Cwd: b.TempDir(), Context: ctx}
	ev := policy.NewEvaluator(nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := core.Classify(req, ev); err != nil {
			b.Fatal(err)
		}
	}
}
