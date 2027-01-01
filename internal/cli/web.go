package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/monitor"
	"github.com/php-workx/fuse/internal/webui"
)

type webOptions struct {
	listenPort       int
	noOpen, readOnly bool
}

var webCmd = func() *cobra.Command {
	opts := webOptions{readOnly: true}
	cmd := &cobra.Command{
		Use: "web", Short: "Open the local web console",
		Long:    "Serve the read-only local web console on 127.0.0.1. Pair from an interactive terminal; press Ctrl-C to stop.",
		GroupID: groupObserve, Args: cobra.NoArgs, RunE: func(_ *cobra.Command, _ []string) error { return runWeb(opts) },
	}
	cmd.Flags().IntVar(&opts.listenPort, "listen-port", 0, "Loopback TCP port (0 selects an available port)")
	cmd.Flags().BoolVar(&opts.noOpen, "no-open", false, "Print the local URL without opening a browser")
	cmd.Flags().BoolVar(&opts.readOnly, "read-only", true, "Disable approval mutations (required in this preview)")
	return cmd
}()

func init() { rootCmd.AddCommand(webCmd) }

func runWeb(opts webOptions) error {
	if !opts.readOnly {
		return errors.New("web approvals are unavailable in this read-only preview")
	}
	if !isTerminal(int(os.Stdin.Fd())) || !isTerminal(int(os.Stdout.Fd())) {
		return errors.New("fuse web requires an interactive terminal for private pairing; redirected output is not supported")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	reader := monitor.NewReader(config.DBPath(), config.SecretPath()).WithInventory(func(ctx context.Context, cfg *config.Config) monitor.IntegrationInventory {
		return readWebInventory(ctx, claudeSettingsPath(), codexConfigPath(), cfg)
	})
	return webui.Run(ctx, webui.Options{
		Port: opts.listenPort, ReadOnly: true, NoOpen: opts.noOpen,
		Input: os.Stdin, Output: os.Stdout, Reader: reader,
	})
}
