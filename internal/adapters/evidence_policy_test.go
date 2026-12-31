package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/runtimepolicy"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

func TestUnknownCommandPolicyProfiles(t *testing.T) {
	result, err := core.Classify(core.ShellRequest{RawCommand: "fuse-fixture-custom --describe", Cwd: t.TempDir()}, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		profile string
		want    core.Decision
	}{
		{config.ProfileRelaxed, core.DecisionSafe},
		{config.ProfileBalanced, core.DecisionSafe},
		{config.ProfileStrict, core.DecisionApproval},
		{config.ProfileCustom, core.DecisionSafe},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			if got := EffectiveDecision(result, nil, config.ProfileDefaults(tc.profile)); got != tc.want {
				t.Fatalf("effective %s, want %s", got, tc.want)
			}
		})
	}
}

func TestMCPMandatoryBlockCannotBeOverridden(t *testing.T) {
	withFuseHome(t)
	writeTestPolicy(t, config.PolicyPath(), "version: \"1\"\nrules:\n  - pattern: '^mcp__test__read'\n    action: allow\n    reason: custom allow\n")
	cfg, err := policy.LoadPolicy(config.PolicyPath())
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]interface{}{"url": "http://169.254.169.254/example"}
	if got := classifyMCPToolCall("mcp__test__read", args, policy.NewEvaluator(cfg)).Decision; got != core.DecisionBlocked {
		t.Fatalf("MCP mandatory URL block was overridden: %s", got)
	}
}

func TestMCPIncompleteArgsRequireApproval(t *testing.T) {
	var nested interface{} = "fictional text"
	for i := 0; i < 40; i++ {
		nested = map[string]interface{}{"nested": nested}
	}
	args := map[string]interface{}{"query": nested}
	if got := classifyMCPToolCall("mcp__test__read_items", args, policy.NewEvaluator(nil)).Decision; got != core.DecisionApproval {
		t.Fatalf("MCP deep argument extraction: %s, want APPROVAL", got)
	}
}

func TestUnknownCommandPolicyExplicitOverrides(t *testing.T) {
	r, err := core.Classify(core.ShellRequest{RawCommand: "fuse-fixture-custom --describe", Cwd: t.TempDir()}, policy.NewEvaluator(nil))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.ProfileDefaults(config.ProfileStrict)
	for _, tc := range []struct {
		unknown, fallback string
		want              core.Decision
	}{{"allow", "approve", core.DecisionSafe}, {"log", "log", core.DecisionCaution}, {"log", "approve", core.DecisionApproval}, {"approve", "log", core.DecisionApproval}} {
		cfg.UnknownCommandPolicy = tc.unknown
		cfg.CautionFallback = tc.fallback
		if got := EffectiveDecision(r, nil, cfg); got != tc.want {
			t.Fatalf("unknown=%q fallback=%q got %q want %q", tc.unknown, tc.fallback, got, tc.want)
		}
	}
}

func TestUnverifiedHookApprovalIsExactAndSingleUse(t *testing.T) {
	for _, tc := range []struct{ name, command, policy string }{
		{"unknown", `fuse-fixture-custom --describe`, "version: '1'\n"},
		{"incomplete", `"$FUSE_FIXTURE_TOOL" --describe`, "version: '1'\nrules:\n  - pattern: '.*'\n    action: allow\n    reason: fixture allowance\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enableHookForTest(t)
			t.Setenv("FUSE_NON_INTERACTIVE", "1")
			writeProfileConfigForBehaviorTest(t, "profile: strict\nllm_judge:\n  mode: off\n")
			writeTestPolicy(t, config.PolicyPath(), tc.policy)
			cwd, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			other := t.TempDir()
			snap, err := runtimepolicy.Load(true)
			if err != nil {
				t.Fatal(err)
			}
			req := core.ShellRequest{RawCommand: tc.command, Cwd: cwd, Source: "hook", SessionID: "fixture", URLPolicy: snap.URLs}
			result, err := core.Classify(req, snap.Evaluator)
			if err != nil {
				t.Fatal(err)
			}
			key := result.ApprovalDecisionKey()
			if !core.IsScopedApprovalKey(key) {
				t.Fatalf("not scoped: %+v", result)
			}
			database, secret, err := openDBAndSecret()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			mgr, err := approve.NewManager(database, secret)
			if err != nil {
				t.Fatal(err)
			}
			if err = mgr.CreateApproval(result.DecisionKey, string(core.DecisionApproval), "forever", req.SessionID); err != nil {
				t.Fatal(err)
			}
			run := func(path string, want int) {
				t.Helper()
				input, err := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": tc.command}, "session_id": req.SessionID, "cwd": path})
				if err != nil {
					t.Fatal(err)
				}
				var stderr bytes.Buffer
				if got := RunHook(bytes.NewReader(input), &stderr); got != want {
					t.Fatalf("hook exit %d want %d: %s", got, want, stderr.String())
				}
			}
			run(cwd, 2) // the old broad grant does not authorize an unverified request
			if err = mgr.CreateApproval(key, string(core.DecisionApproval), "once", req.SessionID); err != nil {
				t.Fatal(err)
			}
			run(other, 2)
			run(".", 2)
			run(filepath.Join(other, "does-not-exist"), 2)
			run(cwd, 0)
			run(cwd, 2)
		})
	}
}

func TestUnverifiedExecutionAdaptersEnforceScopedApproval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix shell built-in printf")
	}
	for _, source := range []string{"run", "codex"} {
		t.Run(source, func(t *testing.T) {
			withFuseHome(t)
			enableFuseForTest(t)
			t.Setenv("FUSE_NON_INTERACTIVE", "1")
			t.Setenv("FUSE_FIXTURE_TOOL", "printf")
			writeProfileConfigForBehaviorTest(t, "profile: relaxed\nllm_judge:\n  mode: off\n")
			cwd, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			session := ""
			if source == "codex" {
				session = "fixture"
			}
			const command = `"$FUSE_FIXTURE_TOOL" '%s' fixture > approval-sentinel`
			snap, err := runtimepolicy.Load(true)
			if err != nil {
				t.Fatal(err)
			}
			result, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: cwd, Source: source, SessionID: session, URLPolicy: snap.URLs}, snap.Evaluator)
			if err != nil {
				t.Fatal(err)
			}
			if result.Decision != core.DecisionApproval || !core.IsScopedApprovalKey(result.ApprovalDecisionKey()) {
				t.Fatalf("fixture not incomplete: %+v", result)
			}
			db, secret, err := openDBAndSecret()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mgr, err := approve.NewManager(db, secret)
			if err != nil {
				t.Fatal(err)
			}
			if err = mgr.CreateApproval(result.DecisionKey, string(core.DecisionApproval), "forever", session); err != nil {
				t.Fatal(err)
			}
			execute := func(wantAllow bool) {
				t.Helper()
				var status int
				var err error
				switch source {
				case "run":
					status, err = ExecuteCommand(command, cwd, 3*time.Second)
				case "codex":
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					_, _, status, err = executeCodexShellCommand(ctx, command, cwd, session, 3*time.Second)
				}
				if wantAllow {
					if status != 0 || err != nil {
						t.Fatalf("approved fixture did not run: %d %v", status, err)
					}
				} else if source == "codex" {
					if !errors.Is(err, errApprovalDenied) {
						t.Fatalf("not user-denied: %d %v", status, err)
					}
				} else if status != 1 || err != nil {
					t.Fatalf("not user-denied: %d %v", status, err)
				}
			}
			if err = mgr.CreateApproval(result.ApprovalDecisionKey(), string(core.DecisionBlocked), "once", session); err != nil {
				t.Fatal(err)
			}
			execute(false)
			sentinel := filepath.Join(cwd, "approval-sentinel")
			if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
				t.Fatalf("denied execution created sentinel: %v", err)
			}
			if err = mgr.CreateApproval(result.ApprovalDecisionKey(), string(core.DecisionApproval), "once", session); err != nil {
				t.Fatal(err)
			}
			execute(true)
			body, err := os.ReadFile(sentinel)
			if err != nil || string(body) != "fixture" {
				t.Fatalf("approved fixture sentinel %q: %v", body, err)
			}
		})
	}
}

func TestMCPProxyDoesNotForwardIncompleteArguments(t *testing.T) {
	withFuseHome(t)
	enableFuseForTest(t)
	writeTestPolicy(t, config.PolicyPath(), "version: '1'\nrules:\n  - pattern: '^read_items'\n    action: allow\n    reason: fixture allowance\n")
	var deep any = "fixture"
	for i := 0; i < 40; i++ {
		deep = map[string]any{"nested": deep}
	}
	for _, tc := range []struct {
		name    string
		query   any
		forward bool
	}{{"complete", "fixture", true}, {"incomplete", deep, false}} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "read_items", "arguments": map[string]any{"query": tc.query}}})
			if err != nil {
				t.Fatal(err)
			}
			var downstream, agent bytes.Buffer
			if err := proxyAgentToDownstream(bytes.NewReader([]byte(rawMCPFrame(payload))), &downstream, &agent, newInFlightRequests()); err != nil {
				t.Fatal(err)
			}
			if (downstream.Len() > 0) != tc.forward {
				t.Fatalf("forwarded=%t want %t; response=%s", downstream.Len() > 0, tc.forward, agent.String())
			}
			if !tc.forward && !bytes.Contains(agent.Bytes(), []byte("exact approval context unavailable")) {
				t.Fatalf("missing scoped-context failure: %s", agent.String())
			}
		})
	}
}

func TestRelativeExecutionCwdUsesActualScopedContext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix shell built-in printf")
	}
	for _, source := range []string{"run", "codex"} {
		t.Run(source, func(t *testing.T) {
			withFuseHome(t)
			enableFuseForTest(t)
			t.Setenv("FUSE_NON_INTERACTIVE", "1")
			t.Setenv("FUSE_FIXTURE_TOOL", "printf")
			writeProfileConfigForBehaviorTest(t, "profile: relaxed\nllm_judge:\n  mode: off\n")
			session := ""
			if source == "codex" {
				session = "fixture"
			}
			const command = `"$FUSE_FIXTURE_TOOL" '%s' fixture > relative-sentinel`
			snap, err := runtimepolicy.Load(true)
			if err != nil {
				t.Fatal(err)
			}
			d, secret, err := openDBAndSecret()
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			mgr, err := approve.NewManager(d, secret)
			if err != nil {
				t.Fatal(err)
			}
			for _, allow := range []bool{true, false} {
				actual, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				t.Chdir(actual)
				result, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: actual, Source: source, SessionID: session, URLPolicy: snap.URLs}, snap.Evaluator)
				if err != nil {
					t.Fatal(err)
				}
				decision := core.DecisionBlocked
				if allow {
					decision = core.DecisionApproval
				}
				if err = mgr.CreateApproval(result.ApprovalDecisionKey(), string(decision), "once", session); err != nil {
					t.Fatal(err)
				}
				// A denial under the former relative key must not affect the actual cwd grant.
				if err = mgr.CreateApproval(core.ScopedApprovalKey(result.DecisionKey, command, ".", source, session), string(core.DecisionBlocked), "once", session); err != nil {
					t.Fatal(err)
				}
				var status int
				switch source {
				case "run":
					status, err = ExecuteCommand(command, ".", 3*time.Second)
				case "codex":
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					_, _, status, err = executeCodexShellCommand(ctx, command, ".", session, 3*time.Second)
					cancel()
				}
				sentinel := filepath.Join(actual, "relative-sentinel")
				if allow {
					if status != 0 || err != nil {
						t.Fatalf("actual cwd approval failed: %d %v", status, err)
					}
					body, err := os.ReadFile(sentinel)
					if err != nil || string(body) != "fixture" {
						t.Fatalf("fixture sentinel %q: %v", body, err)
					}
				} else {
					if source == "codex" {
						if !errors.Is(err, errApprovalDenied) {
							t.Fatalf("different cwd not user-denied: %d %v", status, err)
						}
					} else if status != 1 || err != nil {
						t.Fatalf("different cwd not user-denied: %d %v", status, err)
					}
					if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
						t.Fatalf("denied cwd executed: %v", err)
					}
				}
			}
		})
	}
}

func TestResolveExecutionCwdRejectsUnresolvedOrNonDirectory(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "fixture.txt")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, filepath.Join(root, "missing")} {
		if resolved, err := resolveExecutionCwd(path); err == nil {
			t.Fatalf("invalid cwd resolved to %q", resolved)
		}
	}
	target := t.TempDir()
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolveExecutionCwd(alias); got != want || err != nil {
		t.Fatalf("cwd alias resolved %q %v; want %q", got, err, want)
	}
}
