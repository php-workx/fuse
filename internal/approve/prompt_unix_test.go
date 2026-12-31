//go:build !windows

package approve

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func promptSocketPair(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	terminal, peer := os.NewFile(uintptr(pair[0]), "prompt"), os.NewFile(uintptr(pair[1]), "peer")
	t.Cleanup(func() { _ = terminal.Close(); _ = peer.Close() })
	return terminal, peer
}

func TestUnixApprovalScopeChoicesAndExplicitDenial(t *testing.T) {
	for _, tc := range []struct {
		input     string
		wantScope string
		approved  bool
	}{
		{"ao", "once", true},
		{"ac", "command", true},
		{"as", "session", true},
		{"af", "forever", true},
		{"a\x03", "", false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			terminal, peer := promptSocketPair(t)
			if _, err := peer.WriteString(tc.input); err != nil {
				t.Fatal(err)
			}
			approved, scope, err := readApprovalDecision(context.Background(), terminal, time.Now().Add(time.Minute), nil, false)
			if err != nil || approved != tc.approved || scope != tc.wantScope {
				t.Fatalf("scope input %q: approved=%v scope=%q err=%v", tc.input, approved, scope, err)
			}
		})
	}
}

func TestUnixApprovalScopeReadFailureIsNotAnExplicitDenial(t *testing.T) {
	terminal, peer := promptSocketPair(t)
	if _, err := peer.WriteString("a"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Shutdown(int(peer.Fd()), unix.SHUT_WR); err != nil {
		t.Fatal(err)
	}
	approved, scope, err := readApprovalDecision(context.Background(), terminal, time.Now().Add(time.Minute), nil, false)
	if approved || scope != "" || !errors.Is(err, io.EOF) {
		t.Fatalf("interrupted scope read became a user decision: %v %q %v", approved, scope, err)
	}
}

func TestUnixScopeCancellationSignalAndTimeoutAreErrors(t *testing.T) {
	t.Run("context", func(t *testing.T) {
		terminal, _ := promptSocketPair(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		scope, _, err := readScope(ctx, terminal, time.Now().Add(time.Minute), nil)
		if scope != "" || !errors.Is(err, context.Canceled) {
			t.Fatalf("scope cancellation: %q %v", scope, err)
		}
	})
	t.Run("signal", func(t *testing.T) {
		terminal, _ := promptSocketPair(t)
		signals := make(chan os.Signal, 1)
		signals <- os.Interrupt
		scope, _, err := readScope(context.Background(), terminal, time.Now().Add(time.Minute), signals)
		if scope != "" || err == nil || !strings.Contains(err.Error(), "signal") {
			t.Fatalf("scope signal: %q %v", scope, err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		terminal, _ := promptSocketPair(t)
		scope, _, err := readScope(context.Background(), terminal, time.Now().Add(-time.Second), nil)
		if scope != "" || !errors.Is(err, errPromptTimeout) {
			t.Fatalf("scope timeout: %q %v", scope, err)
		}
	})
}
