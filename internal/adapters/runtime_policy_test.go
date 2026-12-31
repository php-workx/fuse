package adapters

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
)

func TestRuntimeIntegrityDeniesMediatedRequests(t *testing.T) {
	for _, bad := range []string{"config", "policy", "judge"} {
		t.Run(bad, func(t *testing.T) {
			withFuseHome(t)
			enableFuseForTest(t)
			path := config.ConfigPath()
			if bad == "policy" {
				path = config.PolicyPath()
			}
			body := "{broken"
			if bad == "judge" {
				body = "llm_judge: {mode: typo}\n"
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, input := range []string{
				`{"tool_name":"Bash","tool_input":{"command":"echo hello"}}`,
				`{"tool_name":"Read","tool_input":{"file_path":"README.md"}}`,
				`{"tool_name":"mcp__server__list_items","tool_input":{}}`,
			} {
				var stderr bytes.Buffer
				if code := RunHook(strings.NewReader(input), &stderr); code != 2 || !strings.Contains(stderr.String(), "fuse:POLICY_BLOCK") {
					t.Errorf("hook %s code=%d stderr=%s", input, code, stderr.String())
				}
			}
			cwd := t.TempDir()
			if code, err := ExecuteCommand("echo harmless > runner-sentinel.txt", cwd, time.Second); code == 0 || err == nil {
				t.Errorf("runner executed: code=%d err=%v", code, err)
			}
			assertSentinel(t, cwd, "runner-sentinel.txt", false)
			if _, _, _, err := executeCodexShellCommand(context.Background(), "echo harmless > codex-sentinel.txt", cwd, "test", time.Second); err == nil {
				t.Error("codex executed despite invalid runtime")
			}
			assertSentinel(t, cwd, "codex-sentinel.txt", false)
			req := jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]interface{}{"name": "list_items", "arguments": map[string]interface{}{}}}
			var downstream, agent bytes.Buffer
			payload, err := encodeJSONRPC(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := proxyAgentToDownstream(strings.NewReader(rawMCPFrame(payload)), &downstream, &agent, newInFlightRequests()); err != nil {
				t.Fatal(err)
			}
			if downstream.Len() != 0 || agent.Len() == 0 {
				t.Errorf("proxy forwarded=%d response=%d", downstream.Len(), agent.Len())
			}
		})
	}
}

func TestRuntimeIntegrityRejectsMalformedMCPAndOversizedHook(t *testing.T) {
	withFuseHome(t)
	enableFuseForTest(t)
	for _, input := range []string{
		`{"tool_name":"mcp__server__list_items","tool_input":"bad"}`,
		`{"tool_name":"mcp__server__list_items","tool_input":null}`,
		`{"tool_name":"Bash","tool_input":{"command":"echo hello"}}` + strings.Repeat(" ", maxMCPFrameBytes+1),
	} {
		var stderr bytes.Buffer
		if code := RunHook(strings.NewReader(input), &stderr); code != 2 {
			t.Errorf("accepted malformed/oversize input (length %d): code=%d", len(input), code)
		}
	}
	for _, params := range []interface{}{nil, map[string]interface{}{"name": "list_items", "arguments": "bad"}, map[string]interface{}{"name": "", "arguments": map[string]interface{}{}}} {
		req := jsonRPCMessage{"id": 1, "method": "tools/call", "params": params}
		allowed, response, err := interceptProxyRequest(req)
		if err != nil || allowed || response == nil {
			t.Errorf("accepted malformed proxy params %#v: allowed=%v response=%v err=%v", params, allowed, response, err)
		}
	}
}

func TestRuntimeIntegrityExplicitModesAndLKG(t *testing.T) {
	withFuseHome(t)
	input := `{"tool_name":"Bash","tool_input":{"command":"echo hello"}}`
	if err := os.WriteFile(config.PolicyPath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := RunHook(strings.NewReader(input), &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("disabled not passthrough: %d %s", code, stderr.String())
	}
	enableDryRunForTest(t)
	if code := RunHook(strings.NewReader(input), &stderr); code != 2 || !strings.Contains(stderr.String(), "policy_invalid") {
		t.Fatalf("dryrun falsely classified invalid settings: %d %s", code, stderr.String())
	}
	if err := os.WriteFile(config.PolicyPath(), []byte("rules: [{pattern: 'echo hello', action: block, reason: 'protected'}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := RunHook(strings.NewReader(input), &stderr); code != 0 {
		t.Fatalf("valid dryrun did enforce: %d %s", code, stderr.String())
	}
	enableFuseForTest(t)
	if err := os.WriteFile(config.PolicyPath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := RunHook(strings.NewReader(input), &stderr); code != 2 || !strings.Contains(stderr.String(), "protected") {
		t.Fatalf("LKG policy not applied: %d %s", code, stderr.String())
	}
}

func TestRuntimeIntegrityCodexLineSize(t *testing.T) {
	withFuseHome(t)
	enableFuseForTest(t)
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_command","arguments":{"command":"echo should-not-run"}}}` + strings.Repeat(" ", maxMCPFrameBytes) + "\n"
	var out bytes.Buffer
	if err := RunCodexShellServer(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "should-not-run") || !strings.Contains(out.String(), "exceeds limit") {
		t.Errorf("oversized line did not produce bounded rejection: %s", out.String())
	}
}

func TestRuntimeIntegrityCorruptModeCannotSilentlyDisable(t *testing.T) {
	withFuseHome(t)
	if err := os.Remove(config.StateDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.StateDir(), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := RunHook(strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"echo hello"}}`), &stderr); code != 2 || !strings.Contains(stderr.String(), "mode_invalid") {
		t.Errorf("corrupt mode allowed: code=%d stderr=%s", code, stderr.String())
	}
}

func assertSentinel(t *testing.T, cwd, name string, want bool) {
	t.Helper()
	_, err := os.Stat(filepath.Join(cwd, name))
	if want && err != nil {
		t.Errorf("expected harmless sentinel %s: %v", name, err)
	}
	if !want && !os.IsNotExist(err) {
		t.Errorf("unexpected sentinel %s: %v", name, err)
	}
}

func TestRuntimeIntegrityModeMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		policy     bool
		lkg        bool
		allow      bool
	}{
		{name: "enabled defaults", mode: "enabled", allow: true},
		{name: "enabled primary", mode: "enabled", policy: true, allow: false},
		{name: "enabled LKG", mode: "enabled", policy: true, lkg: true, allow: false},
		{name: "dryrun validated policy", mode: "dryrun", policy: true, allow: true},
		{name: "disabled malformed policy", mode: "disabled", allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFuseHome(t)
			switch tc.mode {
			case "enabled":
				enableFuseForTest(t)
			case "dryrun":
				enableDryRunForTest(t)
			}
			if tc.policy {
				if err := os.WriteFile(config.PolicyPath(), []byte("rules: [{pattern: 'echo harmless|list_items', action: block, reason: 'protected'}]\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.lkg {
				var stderr bytes.Buffer
				if code := RunHook(strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"echo harmless"}}`), &stderr); code != 2 {
					t.Fatalf("initial primary not enforced: %d %s", code, stderr.String())
				}
				if err := os.Remove(config.PolicyPath()); err != nil {
					t.Fatal(err)
				}
			}
			if tc.mode == "disabled" {
				if err := os.WriteFile(config.PolicyPath(), []byte("{broken"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, input := range []string{`{"tool_name":"Bash","tool_input":{"command":"echo harmless"}}`, `{"tool_name":"mcp__server__list_items","tool_input":{}}`} {
				var stderr bytes.Buffer
				code := RunHook(strings.NewReader(input), &stderr)
				if (code == 0) != tc.allow {
					t.Errorf("unexpected hook exit %d: %s", code, stderr.String())
				}
			}
			// Native file mediation still sees the valid snapshot; its own safe path rules are unchanged.
			if code := RunHook(strings.NewReader(`{"tool_name":"Read","tool_input":{"file_path":"README.md"}}`), &bytes.Buffer{}); code != 0 {
				t.Errorf("safe native read blocked (code %d)", code)
			}
			cwd := t.TempDir()
			code, err := ExecuteCommand("echo harmless > runner-sentinel.txt", cwd, time.Second)
			if (code == 0 && err == nil) != tc.allow {
				t.Errorf("runner: code=%d err=%v", code, err)
			}
			assertSentinel(t, cwd, "runner-sentinel.txt", tc.allow)
			_, _, code, err = executeCodexShellCommand(context.Background(), "echo harmless > codex-sentinel.txt", cwd, "test", time.Second)
			if (code == 0 && err == nil) != tc.allow {
				t.Errorf("codex: code=%d err=%v", code, err)
			}
			assertSentinel(t, cwd, "codex-sentinel.txt", tc.allow)
			req := jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]interface{}{"name": "list_items", "arguments": map[string]interface{}{}}}
			payload, err := encodeJSONRPC(req)
			if err != nil {
				t.Fatal(err)
			}
			var downstream, agent bytes.Buffer
			if err := proxyAgentToDownstream(strings.NewReader(rawMCPFrame(payload)), &downstream, &agent, newInFlightRequests()); err != nil {
				t.Fatal(err)
			}
			if (downstream.Len() > 0) != tc.allow {
				t.Errorf("proxy forwarding mismatch: %d", downstream.Len())
			}
		})
	}
}
