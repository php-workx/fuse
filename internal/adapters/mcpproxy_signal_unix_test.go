//go:build unix

package adapters

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
)

// Run a real proxy in a separate process so signal delivery can be tested safely.
func TestRunMCPProxy_SignalCleanup(t *testing.T) {
	if os.Getenv("FUSE_TEST_SIGNAL_PROXY") == "1" {
		t.Setenv("FUSE_HOME", os.Getenv("FUSE_TEST_SIGNAL_HOME"))
		if err := RunMCPProxy("sleepy", os.Stdin, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("FUSE_HOME", dir)
			if err := os.MkdirAll(filepath.Dir(config.ConfigPath()), 0o755); err != nil {
				t.Fatal(err)
			}
			ready := filepath.Join(dir, "ready")
			script := `echo "$$" > "$1"; exec sleep 30`
			yaml := fmt.Sprintf("mcp_proxies:\n  - name: sleepy\n    command: /bin/sh\n    args:\n      - -c\n      - %q\n      - sh\n      - %q\n    env: {}\n", script, ready)
			if err := os.WriteFile(config.ConfigPath(), []byte(yaml), 0o644); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(os.Args[0], "-test.run=^TestRunMCPProxy_SignalCleanup$")
			cmd.Env = append(os.Environ(), "FUSE_TEST_SIGNAL_PROXY=1", "FUSE_TEST_SIGNAL_HOME="+dir)
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			deadline := time.Now().Add(5 * time.Second)
			var downstreamPID int
			for time.Now().Before(deadline) {
				if data, err := os.ReadFile(ready); err == nil {
					downstreamPID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
					if downstreamPID != 0 {
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			if downstreamPID == 0 {
				t.Fatal("proxy did not start downstream")
			}
			t.Cleanup(func() {
				if downstreamPID != 0 {
					_ = syscall.Kill(downstreamPID, syscall.SIGKILL)
				}
			})
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("proxy failed after signal: %v: %s", err, output.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("proxy did not stop after signal")
			}
			if err := syscall.Kill(downstreamPID, 0); err == nil {
				t.Fatal("downstream survived proxy signal")
			}
			downstreamPID = 0
		})
	}
}
