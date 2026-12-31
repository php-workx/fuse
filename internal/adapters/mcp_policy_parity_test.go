package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
	"gopkg.in/yaml.v3"
)

// The proxy writes only to an in-memory downstream in this test. No server
// is started and no fixture action is executed.
func TestMCPProxyRiskAndFallback(t *testing.T) {
	var deep any = "fixture"
	for i := 0; i < 40; i++ {
		deep = map[string]any{"nested": deep}
	}
	for _, tc := range []struct {
		name, tool, fallback, rule string
		args                       map[string]any
		dryRun, forward            bool
	}{
		{name: "read-only", tool: "list_fixture", fallback: "approve", forward: true},
		{name: "caution log", tool: "update_fixture", fallback: "log", forward: true},
		{name: "caution approval", tool: "update_fixture", fallback: "approve"},
		{name: "unknown caution log", tool: "custom_fixture", fallback: "log", forward: true},
		{name: "unknown caution approval", tool: "custom_fixture", fallback: "approve"},
		{name: "destructive even with log", tool: "delete_fixture", fallback: "log"},
		{name: "explicit allow", tool: "delete_fixture", fallback: "approve", rule: "allow", forward: true},
		{name: "explicit block", tool: "list_fixture", fallback: "log", rule: "block"},
		{name: "blocked URL overrides allow", tool: "list_fixture", fallback: "log", rule: "allow", args: map[string]any{"url": "http://169.254.169.254/example"}},
		{name: "incomplete overrides allow", tool: "list_fixture", fallback: "log", rule: "allow", args: map[string]any{"query": deep}},
		{name: "dry-run caution approval", tool: "update_fixture", fallback: "approve", dryRun: true, forward: true},
		{name: "dry-run destructive", tool: "delete_fixture", fallback: "log", dryRun: true, forward: true},
		{name: "dry-run blocked", tool: "list_fixture", fallback: "log", rule: "block", dryRun: true, forward: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFuseHome(t)
			if tc.dryRun {
				enableDryRunForTest(t)
			} else {
				enableFuseForTest(t)
			}
			writeProfileConfigForBehaviorTest(t, "profile: relaxed\nllm_judge: {mode: off}\ncaution_fallback: "+tc.fallback+"\n")
			if tc.rule != "" {
				c1Policy(t, "^"+tc.tool, tc.rule)
			}
			params := map[string]any{"name": tc.tool}
			if tc.args != nil {
				params["arguments"] = tc.args
			}
			payload, err := json.Marshal(jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
			if err != nil {
				t.Fatal(err)
			}
			var downstream, agent bytes.Buffer
			if err := proxyAgentToDownstream(context.Background(), strings.NewReader(rawMCPFrame(payload)), &downstream, &agent, newInFlightRequests()); err != nil {
				t.Fatal(err)
			}
			if tc.forward {
				if agent.Len() != 0 || downstream.Len() == 0 {
					t.Fatalf("expected forwarding, downstream=%q agent=%q", downstream.String(), agent.String())
				}
			} else if downstream.Len() != 0 || !bytes.Contains(agent.Bytes(), []byte(`"error"`)) {
				t.Fatalf("expected denial without forwarding, downstream=%q agent=%q", downstream.String(), agent.String())
			}
		})
	}
}

func setMCPParityFallback(t *testing.T, fallback string) {
	t.Helper()
	data, err := os.ReadFile(config.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["caution_fallback"] = fallback
	cfg["llm_judge"] = map[string]string{"mode": "off"}
	data, err = yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Actual proxy, signed approval manager, and a fake downstream process which
// records inert frames rather than carrying out any action.
func TestMCPProxyRiskApprovalLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, tool, fallback string
		approve, change      bool
	}{
		{name: "destructive approval", tool: "delete_fixture", fallback: "log", approve: true},
		{name: "caution approval", tool: "update_fixture", fallback: "approve", approve: true},
		{name: "caution denial", tool: "update_fixture", fallback: "approve"},
		{name: "fallback changes during approval", tool: "update_fixture", fallback: "approve", approve: true, change: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mgr := c1Runtime(t)
			marker, _ := c1FakeProxyConfig(t)
			setMCPParityFallback(t, tc.fallback)
			old := hookTimeout
			hookTimeout = 2 * time.Second
			t.Cleanup(func() { hookTimeout = old })

			call := c1LaunchProxyTool(t, "c1-server-a", tc.tool, map[string]any{"item": "fixture"})
			pending := c1Pending(t, database, time.Second)
			c1RequireFrame(t, marker, false) // held before decision
			if tc.change {
				setMCPParityFallback(t, "log")
			}
			if tc.approve {
				c1Grant(t, mgr, pending, "once")
			} else if err := mgr.CreatePendingApproval(pending, "BLOCKED", "once"); err != nil {
				t.Fatal(err)
			}
			reply := c1WaitMCP(t, call)
			if reply.err != nil {
				t.Fatal(reply.err)
			}
			want := tc.approve && !tc.change
			c1RequireFrame(t, marker, want)
			if (reply.msg["result"] != nil) != want || (reply.msg["error"] != nil) == want {
				t.Fatalf("unexpected approval response: %+v", reply.msg)
			}
			if !want {
				return
			}

			// A second identical invocation must be held under the exact same
			// authorization identity; the signed once grant has been consumed.
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			repeat := c1LaunchProxyTool(t, "c1-server-a", tc.tool, map[string]any{"item": "fixture"})
			next := c1Pending(t, database, time.Second)
			if next.ID == pending.ID || next.DecisionKey != pending.DecisionKey {
				t.Fatal("expected a fresh pending request for the same exact authorization identity")
			}
			c1RequireFrame(t, marker, false)
			if err := mgr.CreatePendingApproval(next, "BLOCKED", "once"); err != nil {
				t.Fatal(err)
			}
			reply = c1WaitMCP(t, repeat)
			if reply.err != nil || reply.msg["error"] == nil {
				t.Fatalf("expected repeated invocation denied: %+v", reply)
			}
			c1RequireFrame(t, marker, false)
		})
	}
}

func TestMCPProxyRiskDiagnosticDistinguishesStructuralAndEffective(t *testing.T) {
	withFuseHome(t)
	enableDryRunForTest(t)
	writeProfileConfigForBehaviorTest(t, "profile: relaxed\ncaution_fallback: approve\nllm_judge: {mode: off}\n")
	msg := jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "update_fixture", "arguments": map[string]any{"query": "synthetic-private-argument"}}}
	if allowed, _, err := interceptToolCall(context.Background(), msg, true); !allowed || err != nil {
		t.Fatalf("dry-run decision: %t %v", allowed, err)
	}
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	events, err := database.ListEvents(&db.EventFilter{Source: sourceMCPProxy, Limit: 1})
	if err != nil || len(events) != 1 {
		t.Fatalf("events=%v err=%v", events, err)
	}
	raw, err := json.Marshal(events[0])
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"structural_decision": "CAUTION", "effective_decision": "APPROVAL", "decision": "APPROVAL", "metadata": "dry-run"} {
		if got[key] != want {
			t.Errorf("%s=%v want %v", key, got[key], want)
		}
	}
	if strings.Contains(string(raw), "synthetic-private-argument") || strings.Contains(string(raw), "update_fixture") {
		t.Fatalf("unexpected retained request data: %s", raw)
	}
}

// These are the hook-path controls for the same resolved action and profile.
func TestMCPHookCautionFallbackParity(t *testing.T) {
	for _, tc := range []struct {
		name, tool, fallback string
		want                 int
	}{
		{name: "read-only", tool: "list_fixture", fallback: "approve", want: 0},
		{name: "caution log", tool: "update_fixture", fallback: "log", want: 0},
		{name: "caution approval", tool: "update_fixture", fallback: "approve", want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enableHookForTest(t)
			t.Setenv("FUSE_NON_INTERACTIVE", "1")
			writeProfileConfigForBehaviorTest(t, "profile: relaxed\nllm_judge: {mode: off}\ncaution_fallback: "+tc.fallback+"\n")
			var stderr bytes.Buffer
			input := hookInput(t, "mcp__fixture__"+tc.tool, map[string]any{"item": "fixture"})
			if code := RunHook(strings.NewReader(input), &stderr); code != tc.want {
				t.Fatalf("hook exit=%d, want %d; %s", code, tc.want, stderr.String())
			}
		})
	}
}

func TestMCPProxyRiskWithActiveJudgeProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider fixture uses a Unix shell")
	}
	withFuseHome(t)
	enableFuseForTest(t)
	log := setFakeJudgePathForBehaviorTest(t)
	truncateJudgeLog(t, log)
	writeProfileConfigForBehaviorTest(t, "profile: balanced\ncaution_fallback: approve\nllm_judge: {mode: active, provider: claude}\n")
	msg := jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "update_fixture", "arguments": map[string]any{"item": "fixture"}}}
	forward, response, err := interceptToolCall(context.Background(), msg, false)
	if err != nil || forward || response["error"] == nil {
		t.Fatalf("expected approval required, not forwarded: %t %v %v", forward, response, err)
	}
	if got := judgeInvocationCount(t, log); got != 0 {
		t.Fatalf("proxy unexpectedly invoked judge %d times", got)
	}
}
