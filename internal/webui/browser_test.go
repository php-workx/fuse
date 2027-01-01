package webui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBrowserLauncherRejectsNonlocalAndUntrustedEnvironment(t *testing.T) {
	t.Setenv("PATH", filepath.Join(t.TempDir(), "attacker"))
	t.Setenv("FUSE_BROWSER_SECRET_FIXTURE", "private")
	t.Setenv("BROWSER", "untrusted-executable")
	t.Setenv("LD_PRELOAD", "untrusted-library")
	for _, address := range []string{"http://example.invalid:1234", "http://127.0.0.1:1234/?token=private", "http://127.0.0.1:1234#fragment", "http://a@127.0.0.1:1234", "https://127.0.0.1:1234", "http://127.0.0.1:01234"} {
		if _, err := browserCommand(address); err == nil {
			t.Fatalf("invalid launcher target accepted %s", address)
		}
	}
	origin, err := localOrigin("127.0.0.1:12345")
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := browserCommand(origin)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(cmd.Path) || cmd.Args[len(cmd.Args)-1] != origin {
		t.Fatalf("launcher path or argument not exact: %v", cmd.Args)
	}
	if runtime.GOOS == "linux" && cmd.Path != "/usr/bin/xdg-open" {
		t.Fatalf("unexpected Linux launcher %s", cmd.Path)
	}
	for _, e := range cmd.Env {
		key, _, _ := strings.Cut(e, "=")
		switch strings.ToUpper(key) {
		case "PATH":
			if strings.Contains(e, "attacker") {
				t.Fatal("inherited untrusted PATH")
			}
		case "FUSE_BROWSER_SECRET_FIXTURE", "BROWSER", "LD_PRELOAD":
			t.Fatalf("untrusted environment passed: %s", key)
		}
	}
	if cmd.Dir == "" || cmd.Dir == os.Getenv("PWD") {
		t.Fatal("inherited project working directory")
	}
}
