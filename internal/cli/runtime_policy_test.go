package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
)

func TestDiagnosticsRejectInvalidRuntime(t *testing.T) {
	for _, kind := range []string{"config", "policy"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("FUSE_HOME", t.TempDir())
			if err := config.EnsureDirectories(); err != nil {
				t.Fatal(err)
			}
			path := config.ConfigPath()
			if kind == "policy" {
				path = config.PolicyPath()
			}
			if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := runTestClassify("echo hello"); err == nil || !strings.Contains(err.Error(), kind+"_invalid") {
				t.Errorf("classification returned %v", err)
			}
			if err := runReplayEvents(&replayEventsOptions{}); err == nil || !strings.Contains(err.Error(), kind+"_invalid") {
				t.Errorf("replay returned %v", err)
			}
			if got := checkPolicyYAML(); got.status != "FAIL" {
				t.Errorf("doctor reported %+v", got)
			}
		})
	}
}
