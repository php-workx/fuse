package webui

import (
	"errors"
	"net"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
)

// A literal validated loopback origin is intentional: it is local-only, cannot
// be redirected to a remote host, and is treated as trustworthy by modern browsers.
func localOrigin(host string) (string, error) {
	ip, port, err := net.SplitHostPort(host)
	n, parseErr := strconv.Atoi(port)
	if err != nil || parseErr != nil || ip != "127.0.0.1" || n < 1 || n > 65535 || host != net.JoinHostPort(ip, strconv.Itoa(n)) {
		return "", errors.New("invalid local console address")
	}
	origin := url.URL{Scheme: "http", Host: host}
	return origin.String(), nil
}

func browserCommand(origin string) (*exec.Cmd, error) {
	parsed, err := url.Parse(origin)
	if err != nil {
		return nil, err
	}
	expected, err := localOrigin(parsed.Host)
	if err != nil || origin != expected {
		return nil, errors.New("browser launcher requires the exact local origin")
	}
	return platformBrowserCommand(expected)
}

// Only the internally constructed loopback URL is opened, with a fixed OS launcher.
func launchLocalBrowser(origin string) error {
	command, err := browserCommand(origin)
	if err != nil {
		return err
	}
	if startErr := command.Start(); startErr != nil {
		return startErr
	}
	go func() { _ = command.Wait() }()
	return nil
}

// Keep only variables needed to locate the operator's graphical desktop and
// home configuration. The launcher never receives arbitrary project secrets,
// loader overrides, a user-supplied executable, or an inherited search path.
func launchEnvironment(environ []string, safePath string) []string {
	out := []string{"PATH=" + safePath}
	for _, entry := range environ {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(key) {
		case "HOME", "USER", "LOGNAME", "LANG", "LANGUAGE", "DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE",
			"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_DATA_DIRS", "DBUS_SESSION_BUS_ADDRESS", "DESKTOP_SESSION", "TMPDIR",
			"USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOMEDRIVE", "HOMEPATH", "USERNAME", "USERDOMAIN", "TEMP", "TMP":
			out = append(out, entry)
		default:
			if strings.HasPrefix(key, "LC_") {
				out = append(out, entry)
			}
		}
	}
	return out
}
