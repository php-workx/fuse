//go:build unix

package adapters

import (
	"os/exec"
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
