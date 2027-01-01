//go:build windows

package webui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func platformBrowserCommand(origin string) (*exec.Cmd, error) {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	windowsDir, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(systemDir) || !filepath.IsAbs(windowsDir) {
		return nil, errors.New("system browser launcher path is not absolute")
	}
	command := exec.Command(filepath.Join(systemDir, "rundll32.exe"), filepath.Join(systemDir, "url.dll")+",FileProtocolHandler", origin)
	command.Dir = systemDir
	command.Env = append(launchEnvironment(os.Environ(), systemDir+";"+windowsDir), "SYSTEMROOT="+windowsDir, "WINDIR="+windowsDir)
	return command, nil
}
