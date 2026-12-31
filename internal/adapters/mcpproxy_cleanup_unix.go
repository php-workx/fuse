//go:build unix

package adapters

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// configureProxyChild gives the downstream its own process group before launch.
func configureProxyChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// Kill the dedicated downstream process group so grandchildren cannot keep
// its output pipes open after the agent disconnects.
func proxyChildCleanup(cmd *exec.Cmd) func() {
	return func() {
		if cmd.Process != nil {
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
				_ = cmd.Process.Kill()
			}
		}
	}
}

// proxySignalContext lets the proxy reap the downstream on termination signals.
func proxySignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}
