//go:build !windows

package webui

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
)

func platformBrowserCommand(origin string) (*exec.Cmd, error) {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("/usr/bin/open", origin)
	case "linux":
		command = exec.Command("/usr/bin/xdg-open", origin)
	default:
		return nil, errors.New("browser launcher unsupported")
	}
	command.Dir = "/"
	command.Env = launchEnvironment(os.Environ(), "/usr/bin:/bin")
	return command, nil
}
