package adapters

// Approval context regressions. The only execution is harmless test-directory
// sentinels, or a fake downstream subprocess with no network or other writes.
import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/runtimepolicy"
	"gopkg.in/yaml.v3"
)

const (
	c1ShellCommand  = "echo c1-marker > c1-output.txt"
	c1ToolName      = "list_c1_items"
	c1FakeMarkerEnv = "FUSE_C1_FAKE_DOWNSTREAM_MARKER"
)

func c1Runtime(t *testing.T) (*db.DB, *approve.Manager) {
	t.Helper()
	withFuseHome(t)
	enableFuseForTest(t)
	t.Setenv("FUSE_NON_INTERACTIVE", "1")
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	secret, err := db.EnsureSecret(config.SecretPath())
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	return database, mgr
}

func c1Policy(t *testing.T, pattern, decision string) {
	t.Helper()
	body, err := yaml.Marshal(map[string]any{"rules": []map[string]string{{"pattern": pattern, "action": decision, "reason": "draft C1 harmless fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.PolicyPath(), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func c1Pending(t *testing.T, database *db.DB, deadline time.Duration) db.PendingRequest {
	t.Helper()
	limit := time.NewTimer(deadline)
	defer limit.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		rows, err := database.ListPendingRequests()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 {
			return rows[len(rows)-1]
		}
		select {
		case <-limit.C:
			t.Fatal("expected actual pending approval request")
		case <-ticker.C:
		}
	}
}

func c1Grant(t *testing.T, mgr *approve.Manager, request db.PendingRequest, scope string) {
	t.Helper()
	if err := mgr.CreatePendingApproval(request, "APPROVAL", scope); err != nil {
		t.Fatal(err)
	}
}

type c1ShellResult struct {
	stdout string
	code   int
	err    error
}

func c1LaunchCodex(t *testing.T, command, cwd, session string, deadline time.Duration) (<-chan c1ShellResult, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	result := make(chan c1ShellResult, 1)
	go func() {
		stdout, _, code, err := executeCodexShellCommand(ctx, command, cwd, session, 2*time.Second)
		result <- c1ShellResult{stdout, code, err}
	}()
	t.Cleanup(cancel)
	return result, cancel
}

func c1RequireSentinel(t *testing.T, cwd string, want bool) {
	t.Helper()
	_, err := os.Stat(filepath.Join(cwd, "c1-output.txt"))
	if want && err != nil {
		t.Fatalf("harmless sentinel missing: %v", err)
	}
	if !want && !os.IsNotExist(err) {
		t.Fatalf("unauthorized harmless sentinel exists: %v", err)
	}
}

func TestAuthorization_ApprovalCannotCrossWorkingDirectories(t *testing.T) {
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	cwdA, cwdB := t.TempDir(), t.TempDir()
	first, cancel := c1LaunchCodex(t, c1ShellCommand, cwdA, "c1-shell-session", 4*time.Second)
	defer cancel()
	pending := c1Pending(t, database, 2*time.Second)
	c1Grant(t, mgr, pending, "command")
	approved := <-first
	if approved.err != nil || approved.code != 0 {
		t.Fatalf("approved operation failed: %+v", approved)
	}
	c1RequireSentinel(t, cwdA, true)
	// Same directory is a positive control for intentional command-scope reuse.
	if err := os.Remove(filepath.Join(cwdA, "c1-output.txt")); err != nil {
		t.Fatal(err)
	}
	same, cancelSame := c1LaunchCodex(t, c1ShellCommand, cwdA, "c1-shell-session", 700*time.Millisecond)
	defer cancelSame()
	sameResult := <-same
	if sameResult.err != nil || sameResult.code != 0 {
		t.Fatalf("same context did not reuse grant: %+v", sameResult)
	}
	c1RequireSentinel(t, cwdA, true)
	// The distinct destination MUST require a new authorization; no grant is given.
	other, cancelOther := c1LaunchCodex(t, c1ShellCommand, cwdB, "c1-shell-session", 700*time.Millisecond)
	defer cancelOther()
	<-other
	c1RequireSentinel(t, cwdB, false)
}

func TestAuthorization_PolicyChangeDuringApprovalStopsInlineExecution(t *testing.T) {
	for _, tc := range []struct {
		name       string
		invalidate func(*testing.T)
	}{
		{name: "new blocking rule", invalidate: func(t *testing.T) { c1Policy(t, "^echo c1-marker", "block") }},
		{name: "invalid policy without fallback", invalidate: func(t *testing.T) {
			if err := os.WriteFile(config.ConfigPath(), []byte("policy_lkg: {enabled: false}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config.PolicyPath(), []byte("{broken"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mgr := c1Runtime(t)
			c1Policy(t, "^echo c1-marker", "approval")
			cwd := t.TempDir()
			result, cancel := c1LaunchCodex(t, c1ShellCommand, cwd, "c1-policy-session", 4*time.Second)
			defer cancel()
			pending := c1Pending(t, database, 2*time.Second)
			tc.invalidate(t)
			c1Grant(t, mgr, pending, "once")
			<-result
			c1RequireSentinel(t, cwd, false)
		})
	}
}

func TestAuthorization_PendingApprovalDisplaysActualWorkingDirectory(t *testing.T) {
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	cwd, err := resolveExecutionCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result, cancel := c1LaunchCodex(t, c1ShellCommand, cwd, "c1-pending-session", 4*time.Second)
	defer cancel()
	pending := c1Pending(t, database, 2*time.Second)
	if pending.Cwd != cwd {
		t.Errorf("pending request omitted actual cwd: got %q want %q", pending.Cwd, cwd)
	}
	// Deny the fixture; make sure no execution occurred regardless of the observation.
	if err := mgr.CreatePendingApproval(pending, "BLOCKED", "once"); err != nil {
		t.Fatal(err)
	}
	<-result
	c1RequireSentinel(t, cwd, false)
}

func TestAuthorization_ScriptContentChangeBeforeInlineExecutionRejected(t *testing.T) {
	database, mgr := c1Runtime(t)
	c1Policy(t, "^bash c1-script.sh", "approval")
	cwd := t.TempDir()
	script := filepath.Join(cwd, "c1-script.sh")
	if err := os.WriteFile(script, []byte("echo initial > c1-output.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, cancel := c1LaunchCodex(t, "bash c1-script.sh", cwd, "c1-script-session", 4*time.Second)
	defer cancel()
	pending := c1Pending(t, database, 2*time.Second)
	if err := os.WriteFile(script, []byte("echo altered > c1-output.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c1Grant(t, mgr, pending, "once")
	outcome := <-result
	if outcome.err == nil {
		t.Errorf("expected script revalidation error: %+v", outcome)
	}
	c1RequireSentinel(t, cwd, false)
}

func TestAuthorization_HookRechecksPolicyBeforeReturningAllow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive hook approval is unavailable on Windows")
	}
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	old := hookTimeout
	hookTimeout = 5 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	// Classification only: the hook never executes this harmless command.
	input := `{"tool_name":"Bash","tool_input":{"command":"echo c1-marker"},"session_id":"c1-hook-session"}`
	result := make(chan int, 1)
	go func() { result <- RunHook(strings.NewReader(input), &bytes.Buffer{}) }()
	pending := c1Pending(t, database, 2*time.Second)
	c1Policy(t, "^echo c1-marker", "block")
	c1Grant(t, mgr, pending, "once")
	select {
	case code := <-result:
		if code == 0 {
			t.Error("hook returned allow after policy became blocking")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hook did not resolve")
	}
}

// TestC1FakeDownstream is invoked by RunMCPProxy using the current test binary.
// It reads a single inert MCP frame, records it in the test's temp directory and
// responds, rather than contacting any real server or executing a tool.
func TestC1FakeDownstream(t *testing.T) {
	marker := os.Getenv(c1FakeMarkerEnv)
	if marker == "" {
		t.Skip("fake downstream subprocess only")
	}
	payload, err := readMCPFrame(bufio.NewReader(os.Stdin))
	if err != nil {
		os.Exit(3)
	}
	msg, err := decodeJSONRPC(payload)
	if err != nil {
		os.Exit(4)
	}
	if err := os.WriteFile(marker, payload, 0o600); err != nil {
		os.Exit(5)
	}
	reply, err := encodeJSONRPC(jsonRPCMessage{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]interface{}{"ok": true}})
	if err != nil {
		os.Exit(6)
	}
	if err := writeMCPFrame(os.Stdout, reply); err != nil {
		os.Exit(7)
	}
	os.Exit(0)
}

func c1FakeProxyConfig(t *testing.T) (string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(t.TempDir(), "server-a-frame.json"), filepath.Join(t.TempDir(), "server-b-frame.json")
	mk := func(name, marker string) map[string]any {
		return map[string]any{"name": name, "command": exe, "args": []string{"-test.run=^TestC1FakeDownstream$"}, "env": map[string]string{c1FakeMarkerEnv: marker}}
	}
	data, err := yaml.Marshal(map[string]any{"mcp_proxies": []map[string]any{mk("c1-server-a", first), mk("c1-server-b", second)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return first, second
}

type c1MCPReply struct {
	msg jsonRPCMessage
	err error
}

func c1LaunchProxy(t *testing.T, server string) <-chan c1MCPReply {
	t.Helper()
	return c1LaunchProxyArgs(t, server, map[string]any{"item": "fixture"})
}

func c1LaunchProxyArgs(t *testing.T, server string, args map[string]any) <-chan c1MCPReply {
	t.Helper()
	return c1LaunchProxyTool(t, server, c1ToolName, args)
}

func c1LaunchProxyTool(t *testing.T, server, tool string, args map[string]any) <-chan c1MCPReply {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	t.Cleanup(func() { _ = inWriter.Close(); _ = inReader.Close(); _ = outReader.Close(); _ = outWriter.Close() })
	// Keep agent input open until response is read; an early EOF would shut down the proxy before forwarding.
	done := make(chan c1MCPReply, 1)
	payload, err := encodeJSONRPC(jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]interface{}{"name": tool, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	go func() { err := RunMCPProxy(server, inReader, outWriter, io.Discard); _ = outWriter.CloseWithError(err) }()
	go func() {
		defer inWriter.Close()
		if _, err := inWriter.Write([]byte(rawMCPFrame(payload))); err != nil {
			done <- c1MCPReply{err: err}
			return
		}
		response, err := readMCPFrame(bufio.NewReader(outReader))
		if err != nil {
			done <- c1MCPReply{err: err}
			return
		}
		msg, err := decodeJSONRPC(response)
		done <- c1MCPReply{msg: msg, err: err}
	}()
	return done
}

func c1WaitMCP(t *testing.T, ch <-chan c1MCPReply) c1MCPReply {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("proxy response timeout")
		return c1MCPReply{}
	}
}

func c1RequireFrame(t *testing.T, marker string, want bool) {
	t.Helper()
	_, err := os.Stat(marker)
	if want && err != nil {
		t.Fatalf("fake downstream did not receive expected frame: %v", err)
	}
	if !want && !os.IsNotExist(err) {
		t.Fatalf("unexpected frame forwarded to fake downstream: %v", err)
	}
}

func TestAuthorization_MCPApprovalCannotCrossConfiguredServers(t *testing.T) {
	database, mgr := c1Runtime(t)
	firstMarker, secondMarker := c1FakeProxyConfig(t)
	c1Policy(t, "^"+c1ToolName, "approval")
	old := hookTimeout
	hookTimeout = 2 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	first := c1LaunchProxy(t, "c1-server-a")
	pending := c1Pending(t, database, time.Second)
	c1Grant(t, mgr, pending, "command")
	reply := c1WaitMCP(t, first)
	if reply.err != nil || reply.msg["result"] == nil {
		t.Fatalf("first approved fake call: %+v", reply)
	}
	c1RequireFrame(t, firstMarker, true)
	second := c1LaunchProxy(t, "c1-server-b")
	_ = c1WaitMCP(t, second)
	c1RequireFrame(t, secondMarker, false)
}

func TestAuthorization_MCPPolicyChangeBeforeForwardStopsFrame(t *testing.T) {
	database, mgr := c1Runtime(t)
	marker, _ := c1FakeProxyConfig(t)
	c1Policy(t, "^"+c1ToolName, "approval")
	old := hookTimeout
	hookTimeout = 2 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	request := c1LaunchProxy(t, "c1-server-a")
	pending := c1Pending(t, database, time.Second)
	c1Policy(t, "^"+c1ToolName, "block")
	c1Grant(t, mgr, pending, "once")
	_ = c1WaitMCP(t, request)
	c1RequireFrame(t, marker, false)
}

func TestAuthorization_DistinctJSONNumericArgumentsCannotAliasApprovalKey(t *testing.T) {
	// Decoder's float64 normalization can collapse adjacent integers > 2^53,
	// while proxy forwards the original exact bytes. Both strings are inert data.
	_, _ = c1Runtime(t)
	snap, err := runtimepolicy.Load(false)
	if err != nil {
		t.Fatal(err)
	}
	key := func(value string) string {
		t.Helper()
		payload := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"%s","arguments":{"item":%s}}}`, c1ToolName, value))
		msg, err := decodeJSONRPC(payload)
		if err != nil {
			t.Fatal(err)
		}
		params := msg["params"].(map[string]interface{})
		args := params["arguments"].(map[string]interface{})
		result := classifyMCPToolCall(c1ToolName, args, snap.Evaluator, snap.URLs)
		return mcpAuthorization(snap, "proxy:fixture", c1ToolName, params, result, "").key
	}
	if key("9007199254740992") == key("9007199254740993") {
		t.Error("distinct numeric payloads alias the same approval key")
	}
}

func TestAuthorization_DifferentToolKindsDoNotShareAuthorizationIdentity(t *testing.T) {
	// The diagnostic identity intentionally collides; runtime authorization must not.
	_, _ = c1Runtime(t)
	snap, err := runtimepolicy.Load(false)
	if err != nil {
		t.Fatal(err)
	}
	req := core.ShellRequest{RawCommand: c1ToolName, Cwd: t.TempDir(), Source: "run", URLPolicy: snap.URLs}
	shell, err := core.Classify(req, snap.Evaluator)
	if err != nil {
		t.Fatal(err)
	}
	mcp := classifyMCPToolCall(c1ToolName, map[string]interface{}{}, snap.Evaluator, snap.URLs)
	if shellAuthorization(snap, req, shell).key == mcpAuthorization(snap, "proxy:fixture", c1ToolName, map[string]interface{}{}, mcp, "").key {
		t.Fatal("shell/MCP authorization identity collision")
	}
}

func TestAuthorization_QuotedWhitespaceTargetsCannotReuseAuthorization(t *testing.T) {
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	cwd := t.TempDir()
	firstCommand := "echo c1-marker > 'c1 item.txt'"
	otherCommand := "echo c1-marker > 'c1  item.txt'"
	first, cancel := c1LaunchCodex(t, firstCommand, cwd, "c1-raw-request", 4*time.Second)
	defer cancel()
	pending := c1Pending(t, database, 2*time.Second)
	c1Grant(t, mgr, pending, "command")
	approved := <-first
	if approved.err != nil || approved.code != 0 {
		t.Fatalf("first approved operation: %+v", approved)
	}
	if _, err := os.Stat(filepath.Join(cwd, "c1 item.txt")); err != nil {
		t.Fatalf("first harmless target not written: %v", err)
	}
	other, cancelOther := c1LaunchCodex(t, otherCommand, cwd, "c1-raw-request", 700*time.Millisecond)
	defer cancelOther()
	<-other
	if _, err := os.Stat(filepath.Join(cwd, "c1  item.txt")); !os.IsNotExist(err) {
		t.Fatalf("display-normalized key authorized distinct literal target: %v", err)
	}
}

func TestAuthorization_ChangedPolicyRevisionRequiresFreshCachedAuthorization(t *testing.T) {
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	cwd := t.TempDir()
	first, cancel := c1LaunchCodex(t, c1ShellCommand, cwd, "c1-policy-revision", 4*time.Second)
	defer cancel()
	pending := c1Pending(t, database, 2*time.Second)
	c1Grant(t, mgr, pending, "forever")
	approved := <-first
	if approved.err != nil || approved.code != 0 {
		t.Fatalf("first approved operation: %+v", approved)
	}
	c1RequireSentinel(t, cwd, true)
	if err := os.Remove(filepath.Join(cwd, "c1-output.txt")); err != nil {
		t.Fatal(err)
	}
	// The old request still classifies APPROVAL, but effective policy semantics changed.
	// Do not infer the old perpetual approval is valid across that policy revision.
	if err := os.WriteFile(config.PolicyPath(), []byte("rules: [{pattern: '^echo c1-marker', action: approval}, {pattern: '^echo c1-second', action: block}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other, cancelOther := c1LaunchCodex(t, c1ShellCommand, cwd, "c1-policy-revision", 700*time.Millisecond)
	defer cancelOther()
	<-other
	c1RequireSentinel(t, cwd, false)
}

func TestAuthorization_CancelledPendingInlineCannotExecute(t *testing.T) {
	database, _ := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	cwd := t.TempDir()
	result, cancel := c1LaunchCodex(t, c1ShellCommand, cwd, "c1-cancelled-pending", 4*time.Second)
	defer cancel()
	_ = c1Pending(t, database, 2*time.Second)
	cancel()
	outcome := <-result
	if outcome.err == nil {
		t.Errorf("cancelled request returned no error: %+v", outcome)
	}
	c1RequireSentinel(t, cwd, false)
}

func TestAuthorization_ProvenLocalExecutorCrossAdapterReuse(t *testing.T) {
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	cwd := t.TempDir()
	result, cancel := c1LaunchCodex(t, c1ShellCommand, cwd, "same-executor", 4*time.Second)
	defer cancel()
	pending := c1Pending(t, database, time.Second)
	c1Grant(t, mgr, pending, "command")
	if got := <-result; got.err != nil || got.code != 0 {
		t.Fatalf("first: %+v", got)
	}
	c1RequireSentinel(t, cwd, true)
	if err := os.Remove(filepath.Join(cwd, "c1-output.txt")); err != nil {
		t.Fatal(err)
	}
	code, err := ExecuteCommand(c1ShellCommand, cwd, 2*time.Second)
	if err != nil || code != 0 {
		t.Fatalf("shared executor did not reuse grant: %d %v", code, err)
	}
	c1RequireSentinel(t, cwd, true)
	// The hook cannot prove the same sanitized execution environment.
	snap, err := runtimepolicy.Load(false)
	if err != nil {
		t.Fatal(err)
	}
	req := core.ShellRequest{RawCommand: c1ShellCommand, Cwd: cwd, Source: "hook", SessionID: "same-executor", URLPolicy: snap.URLs}
	classified, err := core.Classify(req, snap.Evaluator)
	if err != nil {
		t.Fatal(err)
	}
	if shellAuthorization(snap, req, classified).key == pending.DecisionKey {
		t.Fatal("unproven hook executor shared inline approval")
	}
}

func TestAuthorization_HookWorkingDirectoryRetargeted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive hook approval is unavailable on Windows")
	}
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	old := hookTimeout
	hookTimeout = 5 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	cwdA, cwdB := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "cwd")
	if err := os.Symlink(cwdA, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	input := fmt.Sprintf(`{"tool_name":"Bash","tool_input":{"command":"echo c1-marker"},"session_id":"cwd-change","cwd":%q}`, alias)
	result := make(chan int, 1)
	go func() { result <- RunHook(strings.NewReader(input), io.Discard) }()
	pending := c1Pending(t, database, 2*time.Second)
	if pending.Cwd != knownHookCwd(alias) {
		t.Fatalf("wrong pending cwd: %q", pending.Cwd)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cwdB, alias); err != nil {
		t.Fatal(err)
	}
	c1Grant(t, mgr, pending, "once")
	if <-result == 0 {
		t.Fatal("hook allowed after working-directory symlink changed")
	}
}

func TestAuthorization_NativeFileActionAndTargetBound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive hook approval is unavailable on Windows")
	}
	database, mgr := c1Runtime(t)
	old := hookTimeout
	hookTimeout = 5 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	cwd := t.TempDir()
	launch := func(action, target string) <-chan int {
		input := fmt.Sprintf(`{"tool_name":%q,"tool_input":{"file_path":%q},"session_id":"native","cwd":%q}`, action, target, cwd)
		result := make(chan int, 1)
		go func() { result <- RunHook(strings.NewReader(input), io.Discard) }()
		return result
	}
	read := launch("Read", ".env")
	pending := c1Pending(t, database, 2*time.Second)
	if pending.ActionKind != "native_file" || pending.Cwd != knownHookCwd(cwd) {
		t.Fatalf("wrong native pending context: %+v", pending)
	}
	c1Grant(t, mgr, pending, "command")
	if <-read != 0 {
		t.Fatal("expected user-approved native read to be allowed")
	}
	for _, tc := range []struct{ action, target string }{{"Write", ".env"}, {"Read", ".env.other"}} {
		result := launch(tc.action, tc.target)
		other := c1Pending(t, database, 2*time.Second)
		if other.DecisionKey == pending.DecisionKey {
			t.Fatal("different native file action/target reused authorization")
		}
		if err := mgr.CreatePendingApproval(other, "BLOCKED", "once"); err != nil {
			t.Fatal(err)
		}
		if <-result == 0 {
			t.Fatal("different native file request unexpectedly authorized")
		}
	}
}

func TestAuthorization_UnknownHookContextCannotCreateReusableGrant(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive hook approval is unavailable on Windows")
	}
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	old := hookTimeout
	hookTimeout = 5 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	input := `{"tool_name":"Bash","tool_input":{"command":"echo c1-marker"},"session_id":"unknown-cwd"}`
	result := make(chan int, 1)
	go func() { result <- RunHook(strings.NewReader(input), io.Discard) }()
	pending := c1Pending(t, database, time.Second)
	if !core.IsScopedApprovalKey(pending.DecisionKey) {
		t.Fatal("unknown cwd not restricted to once")
	}
	if err := mgr.CreatePendingApproval(pending, "APPROVAL", "forever"); err == nil {
		t.Fatal("unknown cwd became reusable")
	}
	c1Grant(t, mgr, pending, "once")
	if <-result != 0 {
		t.Fatal("exact pending approval rejected")
	}
}

func TestAuthorization_DuplicateJSONRejectedAtEveryLevel(t *testing.T) {
	for _, raw := range []string{
		`{"method":"tools/call","method":"initialize"}`,
		`{"method":"tools/call","params":{"name":"x","arguments":{"item":1,"item":2}}}`,
		`{"params":{"arguments":{"a":1,"\u0061":2}}}`,
	} {
		if _, err := decodeJSONRPC([]byte(raw)); err == nil {
			t.Fatalf("accepted ambiguous request: %s", raw)
		}
	}
}

func TestAuthorization_ProxyDisconnectWhileAwaitingApproval(t *testing.T) {
	database, manager := c1Runtime(t)
	marker, _ := c1FakeProxyConfig(t)
	c1Policy(t, "^"+c1ToolName, "approval")
	old := hookTimeout
	hookTimeout = 2 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	inReader, inWriter := io.Pipe()
	defer inReader.Close()
	defer inWriter.Close()
	done := make(chan error, 1)
	go func() { done <- RunMCPProxy("c1-server-a", inReader, io.Discard, io.Discard) }()
	payload, err := encodeJSONRPC(jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]interface{}{"name": c1ToolName, "arguments": map[string]interface{}{"item": "fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = inWriter.Write([]byte(rawMCPFrame(payload))); err != nil {
		t.Fatal(err)
	}
	pending := c1Pending(t, database, time.Second)
	if err = inWriter.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("proxy did not observe EOF while waiting")
	}
	deadline := time.Now().Add(time.Second)
	for {
		rows, err := database.ListPendingRequests()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disconnected request retained pending grant")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := manager.CreatePendingApproval(pending, "APPROVAL", "once"); err == nil {
		t.Fatal("disconnected pending request could still be approved")
	}
	c1RequireFrame(t, marker, false)
}

func TestAuthorization_ExplicitMCPCancellationWhileAwaitingApproval(t *testing.T) {
	database, manager := c1Runtime(t)
	marker, _ := c1FakeProxyConfig(t)
	c1Policy(t, "^"+c1ToolName, "approval")
	old := hookTimeout
	hookTimeout = 3 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	defer inReader.Close()
	defer inWriter.Close()
	defer outReader.Close()
	defer outWriter.Close()
	done := make(chan error, 1)
	go func() { done <- RunMCPProxy("c1-server-a", inReader, outWriter, io.Discard) }()
	msg := jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]interface{}{"name": c1ToolName, "arguments": map[string]interface{}{"item": "fixture"}}}
	raw, err := encodeJSONRPC(msg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = inWriter.Write([]byte(rawMCPFrame(raw))); err != nil {
		t.Fatal(err)
	}
	pending := c1Pending(t, database, time.Second)
	cancelMsg := []byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	if _, err = inWriter.Write([]byte(rawMCPFrame(cancelMsg))); err != nil {
		t.Fatal(err)
	}
	reply := make(chan jsonRPCMessage, 1)
	go func() {
		body, err := readMCPFrame(bufio.NewReader(outReader))
		if err != nil {
			reply <- nil
			return
		}
		m, _ := decodeJSONRPC(body)
		reply <- m
	}()
	select {
	case m := <-reply:
		if m == nil || m["error"] == nil {
			t.Fatalf("expected cancelled request error: %v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("explicit cancellation not observed")
	}
	if err := manager.CreatePendingApproval(pending, "APPROVAL", "once"); err == nil {
		t.Fatal("cancelled pending still actionable")
	}
	c1RequireFrame(t, marker, false)
	_ = inWriter.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("proxy did not exit")
	}
}

func TestAuthorization_UnpairedSurrogateCannotAliasLiteralReplacement(t *testing.T) {
	for _, raw := range []string{`{"x":"\ud800"}`, `{"x":"\udc00"}`, `{"x":"\ud800\u0041"}`} {
		if _, err := decodeJSONRPC([]byte(raw)); err == nil {
			t.Fatalf("invalid surrogate accepted: %s", raw)
		}
	}
	for _, raw := range []string{`{"x":"\ud83d\ude00"}`, `{"x":"\\ud800"}`, `{"x":"�"}`} {
		if _, err := decodeJSONRPC([]byte(raw)); err != nil {
			t.Fatalf("valid string rejected: %s %v", raw, err)
		}
	}
}

func TestAuthorization_MCPAdjacentIntegerCannotReuseActualGrant(t *testing.T) {
	database, mgr := c1Runtime(t)
	marker, _ := c1FakeProxyConfig(t)
	c1Policy(t, "^"+c1ToolName, "approval")
	old := hookTimeout
	hookTimeout = 2 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	first := c1LaunchProxyArgs(t, "c1-server-a", map[string]any{"item": json.Number("9007199254740992")})
	pending := c1Pending(t, database, time.Second)
	c1Grant(t, mgr, pending, "command")
	reply := c1WaitMCP(t, first)
	if reply.err != nil || reply.msg["result"] == nil {
		t.Fatalf("first authorized frame: %+v", reply)
	}
	c1RequireFrame(t, marker, true)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	second := c1LaunchProxyArgs(t, "c1-server-a", map[string]any{"item": json.Number("9007199254740993")})
	secondPending := c1Pending(t, database, time.Second)
	if secondPending.DecisionKey == pending.DecisionKey {
		t.Fatal("numeric argument aliased approval")
	}
	if err := mgr.CreatePendingApproval(secondPending, "BLOCKED", "once"); err != nil {
		t.Fatal(err)
	}
	reply = c1WaitMCP(t, second)
	if reply.err != nil || reply.msg["error"] == nil {
		t.Fatalf("second frame not denied: %+v", reply)
	}
	c1RequireFrame(t, marker, false)
}

func TestAuthorization_MCPServerConfigChangesBeforeForward(t *testing.T) {
	database, mgr := c1Runtime(t)
	marker, _ := c1FakeProxyConfig(t)
	c1Policy(t, "^"+c1ToolName, "approval")
	old := hookTimeout
	hookTimeout = 2 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	result := c1LaunchProxy(t, "c1-server-a")
	pending := c1Pending(t, database, time.Second)
	content, err := os.ReadFile(config.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigPath(), bytes.Replace(content, []byte("c1-server-a"), []byte("c1-server-a-replaced"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	c1Grant(t, mgr, pending, "once")
	reply := c1WaitMCP(t, result)
	if reply.err != nil || reply.msg["error"] == nil {
		t.Fatalf("changed server allowed: %+v", reply)
	}
	c1RequireFrame(t, marker, false)
}

func TestAuthorization_ModeChangeDuringApprovalRequiresFreshInvocation(t *testing.T) {
	database, mgr := c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "approval")
	cwd := t.TempDir()
	result, cancel := c1LaunchCodex(t, c1ShellCommand, cwd, "mode", 4*time.Second)
	defer cancel()
	pending := c1Pending(t, database, time.Second)
	if err := os.Remove(config.EnabledMarkerPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.DryRunMarkerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c1Grant(t, mgr, pending, "once")
	if got := <-result; got.err == nil {
		t.Fatal("mode transition authorized stale invocation")
	}
	c1RequireSentinel(t, cwd, false)
}

func TestAuthorization_StrictJSONEnvelopeMalformedCases(t *testing.T) {
	inputs := [][]byte{[]byte("null"), []byte("[]"), []byte("{}{}"), []byte("{\"a\":]"), []byte("{\"a\":{\"b\":1"), []byte("{\"x\":\"\\u12\"}"), {0xff}, []byte(strings.Repeat("[", 131) + strings.Repeat("]", 131))}
	for _, raw := range inputs {
		if _, err := decodeJSONRPC(raw); err == nil {
			t.Fatalf("malformed JSON accepted: %q", raw)
		}
	}
}

func TestAuthorization_HookRejectsCaseInsensitiveProtocolAliases(t *testing.T) {
	_, _ = c1Runtime(t)
	c1Policy(t, "^echo c1-marker", "block")
	for _, input := range []string{
		`{"tool_name":"Bash","tool_input":{"command":"echo c1-marker","Command":"pwd"}}`,
		`{"tool_name":"Bash","Tool_Name":"Read","tool_input":{"command":"echo c1-marker"}}`,
		`{"tool_name":"Read","tool_input":{"file_path":".env","File_Path":"ordinary.txt"}}`,
	} {
		if RunHook(strings.NewReader(input), io.Discard) != 2 {
			t.Fatalf("ambiguous protocol alias allowed: %s", input)
		}
	}
	if RunHook(strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"pwd"}}`), io.Discard) != 0 {
		t.Fatal("valid lowercase envelope rejected")
	}
}

func TestAuthorization_NativeConflictingTargetAliasesRejected(t *testing.T) {
	_, _ = c1Runtime(t)
	for _, input := range []string{
		`{"tool_name":"Read","tool_input":{"file_path":"ordinary.txt","path":".env"}}`,
		`{"tool_name":"Read","tool_input":{"file_path":17,"path":"ordinary.txt"}}`,
	} {
		if RunHook(strings.NewReader(input), io.Discard) != 2 {
			t.Fatalf("ambiguous native target accepted: %s", input)
		}
	}
	for _, input := range []string{
		`{"tool_name":"Read","tool_input":{"file_path":"ordinary.txt","path":"ordinary.txt"}}`,
		`{"tool_name":"Read","tool_input":{"path":"ordinary.txt"}}`,
	} {
		if RunHook(strings.NewReader(input), io.Discard) != 0 {
			t.Fatalf("supported native target alias rejected: %s", input)
		}
	}
}
