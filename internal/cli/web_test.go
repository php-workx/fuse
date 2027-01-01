package cli

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/config"
)

func TestWebCLIReadOnlyHelpAndNonInteractive(t *testing.T) {
	help := captureHelp(t, "web", "--help")
	for _, flag := range []string{"--listen-port", "--no-open", "--read-only"} {
		if !strings.Contains(help, flag) {
			t.Fatalf("missing flag %s", flag)
		}
	}
	t.Setenv("FUSE_HOME", t.TempDir())
	if !shouldSkipProfileMigrationNotice(&cobra.Command{Use: "web"}) {
		t.Fatal("web startup may mutate profile marker")
	}
	if !isTerminal(int(os.Stdin.Fd())) || !isTerminal(int(os.Stdout.Fd())) {
		if err := runWeb(webOptions{readOnly: true, noOpen: true}); err == nil || !strings.Contains(err.Error(), "interactive terminal") {
			t.Fatalf("non-tty startup: %v", err)
		}
		if _, err := os.Stat(config.StateDir()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("non-tty startup created state")
		}
	}
}
