package adapters

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

func TestExecutionIdentityPreservesEnvironmentBytes(t *testing.T) {
	key := []byte("01234567890123456789012345678901")
	if environmentDigest(key, []string{"V=\xff"}) == environmentDigest(key, []string{"V=\xfe"}) {
		t.Fatal("distinct environment byte values shared an execution digest")
	}
	if environmentDigest(key, []string{"Z=1", "A=old", "A=new"}) != environmentDigest(key, []string{"A=new", "Z=1"}) {
		t.Fatal("equivalent effective environments produced different digests")
	}
}

func TestProxyExecutionIdentityPreservesPathBytes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-UTF-8 paths are Unix test fixtures")
	}
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	identities := make([]string, 0, 2)
	for _, basename := range []string{"\xff", "\xfe"} {
		dir := filepath.Join(root, basename)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Skipf("filesystem does not support byte path fixtures: %v", err)
		}
		cmd := &exec.Cmd{Path: exe, Args: []string{exe}, Dir: dir, Env: []string{"X=1"}}
		identities = append(identities, proxyExecutionDigest([]byte("01234567890123456789012345678901"), cmd))
	}
	if identities[0] == "" || identities[1] == "" || identities[0] == identities[1] {
		t.Fatal("distinct proxy paths did not bind distinct contexts")
	}
}

func TestJSONRPCIDKeyExactNumericEquivalence(t *testing.T) {
	for _, tc := range [][2]string{{"1e0", "1"}, {"1.0", "1"}, {"1.5e2", "150"}, {"900719925474099300e-2", "9007199254740993"}, {"-0", "0"}} {
		if jsonRPCIDKey(json.Number(tc[0])) != jsonRPCIDKey(json.Number(tc[1])) {
			t.Errorf("equivalent IDs %v did not match", tc)
		}
	}
	if jsonRPCIDKey(json.Number("9007199254740993")) == jsonRPCIDKey(json.Number("9007199254740992")) {
		t.Fatal("distinct large IDs aliased")
	}
	if jsonRPCIDKey(json.Number("1")) == jsonRPCIDKey("1") {
		t.Fatal("string and numeric ID aliased")
	}
}

func TestAuthorization_MissingSecretCannotMintApproval(t *testing.T) {
	_, mgr := c1Runtime(t)
	if err := mgr.CreateApproval("fixture-key", "BLOCKED", "forever", "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(config.SecretPath()); err != nil {
		t.Fatal(err)
	}
	snap, err := runtimepolicy.Load(false)
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := resolveExecutionCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req := core.ShellRequest{RawCommand: "echo harmless", Cwd: cwd, Source: "run", URLPolicy: snap.URLs}
	result, err := core.Classify(req, snap.Evaluator)
	if err != nil {
		t.Fatal(err)
	}
	a := shellAuthorization(snap, req, result)
	if a.key != "" || a.checkKey == "" {
		t.Fatalf("unavailable secret gave approval or blocked safe verification: %+v", a)
	}
	if err := revalidateShell(context.Background(), config.ModeEnabled, req, a); err != nil {
		t.Fatalf("safe operation revalidation failed: %v", err)
	}
	if _, err := os.Stat(config.SecretPath()); !os.IsNotExist(err) {
		t.Fatalf("lost signing key regenerated: %v", err)
	}
}
