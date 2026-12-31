package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

// maxAgentDirectiveBytes is the upper bound the tests hold agent-visible
// messages to. A deny reason is replayed into the agent's context on every
// later turn (DCG v0.13.0), so it must not grow with attacker-controlled input.
const maxAgentDirectiveBytes = 1024

// hookInput builds the same JSON envelope parsed by the real hook.
func hookInput(t *testing.T, toolName string, toolInput map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"tool_name":  toolName,
		"tool_input": toolInput,
		"session_id": "test",
		"cwd":        "/tmp/project",
	})
	if err != nil {
		t.Fatalf("marshal hook input: %v", err)
	}
	return string(b)
}

func TestRunHook_NativeFileBlockedMessageIsBounded(t *testing.T) {
	enableHookForTest(t)
	t.Setenv("HOME", t.TempDir())

	longPath := "/tmp/project/" + strings.Repeat("dir/", 500) + ".git/hooks/pre-commit"
	stderr := &bytes.Buffer{}

	exitCode := RunHook(strings.NewReader(hookInput(t, "Write", map[string]any{
		"file_path": longPath,
		"content":   "x",
	})), stderr)

	if exitCode != 2 {
		t.Fatalf("expected exit code 2, got %d (stderr %.200q)", exitCode, stderr.String())
	}
	if !strings.Contains(stderr.String(), "fuse:POLICY_BLOCK") {
		t.Fatalf("expected policy block directive, got %.200q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "git hooks path") {
		t.Fatalf("expected the rule's reason to survive truncation, got %.200q", stderr.String())
	}
	if stderr.Len() > maxAgentDirectiveBytes {
		t.Fatalf("agent-visible message is %d bytes, want <= %d", stderr.Len(), maxAgentDirectiveBytes)
	}
}

func TestRunHook_MCPCautionMessageIsBounded(t *testing.T) {
	enableHookForTest(t)

	toolName := "mcp__srv__" + strings.Repeat("delete_", 7000) + "everything"
	stderr := &bytes.Buffer{}

	exitCode := RunHook(strings.NewReader(hookInput(t, toolName, map[string]any{"path": "/"})), stderr)

	if exitCode != 0 {
		t.Fatalf("expected exit code 0 for CAUTION, got %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "[fuse] CAUTION") {
		t.Fatalf("expected caution line, got %.200q", stderr.String())
	}
	if stderr.Len() > maxAgentDirectiveBytes {
		t.Fatalf("agent-visible message is %d bytes, want <= %d", stderr.Len(), maxAgentDirectiveBytes)
	}
}

func TestInterceptToolCall_BlockedMessageIsBounded(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(config.PolicyPath()), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	writeTestPolicy(t, config.PolicyPath(), `
version: "1"
rules:
  - pattern: '^delete_'
    action: block
    reason: deletes are blocked
`)
	msg := jsonRPCMessage{
		"jsonrpc": "2.0",
		"id":      float64(1),
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      strings.Repeat("delete_", 7000) + "everything",
			"arguments": map[string]interface{}{},
		},
	}

	forward, response, err := interceptToolCall(context.Background(), msg, false)
	if err != nil {
		t.Fatalf("interceptToolCall: %v", err)
	}
	if forward {
		t.Fatal("expected blocked MCP tool not to be forwarded")
	}
	errObj, _ := response["error"].(map[string]interface{})
	message, _ := errObj["message"].(string)
	if !strings.Contains(message, "deletes are blocked") {
		t.Fatalf("expected policy reason to survive truncation, got %.200q", message)
	}
	if len(message) > maxAgentDirectiveBytes {
		t.Fatalf("agent-visible message is %d bytes, want <= %d", len(message), maxAgentDirectiveBytes)
	}
}

func TestBoundForAgent_CutsOnRuneBoundary(t *testing.T) {
	// 300 three-byte runes: any byte cut that ignores rune starts yields invalid UTF-8.
	got := boundForAgent(strings.Repeat("€", 300))

	if !utf8.ValidString(got) {
		t.Fatalf("truncated text is not valid UTF-8: %q", got)
	}
	if len(got) > 256 {
		t.Fatalf("truncated text is %d bytes, want <= 256", len(got))
	}
	if !strings.HasSuffix(got, "…[truncated]") {
		t.Fatalf("expected truncation marker, got %q", got)
	}
	if short := "access denied"; boundForAgent(short) != short {
		t.Fatalf("short text changed: %q", boundForAgent(short))
	}
}

// Dry-run must log and allow a caution while still bounding agent-facing text.
func TestRunHook_DryRunCautionMessageIsBounded(t *testing.T) {
	withFuseHome(t)
	enableDryRunForTest(t)
	writeProfileConfigForBehaviorTest(t, profileConfigContents(config.ProfileRelaxed, "10s"))
	writeTestPolicy(t, config.PolicyPath(), "version: \"1\"\nrules:\n  - pattern: '^git status$'\n    action: caution\n    reason: "+strings.Repeat("x", 7000))
	stderr := &bytes.Buffer{}
	exitCode := RunHook(strings.NewReader(hookInput(t, "Bash", map[string]any{"command": "git status"})), stderr)
	if exitCode != 0 || !strings.Contains(stderr.String(), "[fuse] CAUTION") {
		t.Fatalf("expected CAUTION pass-through, got %d: %.200q", exitCode, stderr.String())
	}
	if stderr.Len() > maxAgentDirectiveBytes {
		t.Fatalf("agent-visible message is %d bytes, want <= %d", stderr.Len(), maxAgentDirectiveBytes)
	}
}

// A real cached denial exercises the MCP approval branch without showing a
// terminal prompt or invoking the downstream tool.
func TestInterceptToolCall_CachedDenialMessageIsBounded(t *testing.T) {
	withFuseHome(t)
	name := "read_" + strings.Repeat("x", 7000)
	args := map[string]interface{}{"query": "DROP TABLE example"}
	database, secret, err := openDBAndSecret()
	if err != nil {
		t.Fatalf("open DB: %v", err)
	}
	defer database.Close()
	manager, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	params := map[string]interface{}{"name": name, "arguments": args}
	msg := jsonRPCMessage{"jsonrpc": "2.0", "id": float64(1), "method": "tools/call", "params": params}
	writeProfileConfigForBehaviorTest(t, "mcp_proxies: [{name: fixture, command: fixture}]\n")
	snap, err := runtimepolicy.Load(true)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := findMCPProxy(snap.Config, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	identity := proxyAuthorization{name: "fixture", digest: proxyConfigDigest(secret, proxy), execution: "inert-test-server", secret: secret}
	result := classifyMCPToolCall(name, args, snap.Evaluator, snap.URLs)
	key := mcpAuthorization(snap, identity.key(), name, params, result, "").key
	if err := manager.CreateApproval(key, string(core.DecisionBlocked), "once", ""); err != nil {
		t.Fatal(err)
	}
	forward, response, err := interceptToolCall(context.Background(), msg, false, identity)

	if err != nil || forward {
		t.Fatalf("cached denial must not be forwarded: %t, %v", forward, err)
	}
	errObj, _ := response["error"].(map[string]interface{})
	message, _ := errObj["message"].(string)
	if !strings.Contains(message, "fuse denied MCP tool") || len(message) > maxAgentDirectiveBytes {
		t.Fatalf("expected bounded cached denial, got %d bytes: %.200q", len(message), message)
	}
}
