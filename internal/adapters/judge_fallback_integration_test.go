package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/judge"
	"github.com/php-workx/fuse/internal/policy"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

type fallbackProviderCase struct {
	name        string
	mode        string
	body        string
	wantCalls   int
	wantError   bool
	wantReview  bool
	wantResult  core.Decision
	skipTrigger bool
	fallback    bool
}

func TestJudgeFallbackProviderOutcomes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses isolated Unix CLI fixtures")
	}
	const (
		cautionResponse  = `printf '%s\n' '{"decision":"CAUTION","confidence":0.99,"reasoning":"reviewed"}'`
		safeResponse     = `printf '%s\n' '{"decision":"SAFE","confidence":0.99,"reasoning":"reviewed"}'`
		approvalResponse = `printf '%s\n' '{"decision":"APPROVAL","confidence":0.99,"reasoning":"reviewed"}'`
	)
	tests := []fallbackProviderCase{
		{name: "off", mode: "off", body: cautionResponse, wantResult: core.DecisionCaution, fallback: true},
		{name: "unavailable", mode: "active", wantResult: core.DecisionCaution, fallback: true},
		{name: "shadow", mode: "shadow", body: cautionResponse, wantCalls: 1, wantReview: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "empty mode defaults to shadow", body: safeResponse, wantCalls: 1, wantReview: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "noncanonical active", mode: " ACTIVE ", body: safeResponse, wantCalls: 1, wantReview: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "shadow failed", mode: "shadow", body: "exit 1", wantCalls: 1, wantReview: true, wantError: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "not triggered", mode: "active", body: cautionResponse, skipTrigger: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "nonzero exit", mode: "active", body: "exit 1", wantCalls: 1, wantReview: true, wantError: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "malformed response", mode: "active", body: "printf '%s\\n' invalid", wantCalls: 1, wantReview: true, wantError: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "invalid decision", mode: "active", body: `printf '%s\n' '{"decision":"ALLOW","confidence":0.99}'`, wantCalls: 1, wantReview: true, wantError: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "timeout", mode: "active", body: "exec /bin/sleep 10", wantCalls: 1, wantReview: true, wantError: true, wantResult: core.DecisionCaution, fallback: true},
		{name: "same decision", mode: "active", body: cautionResponse, wantCalls: 1, wantReview: true, wantResult: core.DecisionCaution},
		{name: "downgrade", mode: "active", body: safeResponse, wantCalls: 1, wantReview: true, wantResult: core.DecisionSafe},
		{name: "upgrade", mode: "active", body: approvalResponse, wantCalls: 1, wantReview: true, wantResult: core.DecisionApproval},
	}
	for _, tc := range tests {
		for _, fallback := range []string{"approve", "log"} {
			t.Run(tc.name+"/"+fallback, func(t *testing.T) {
				assertFallbackProviderOutcome(t, tc, fallback)
			})
		}
	}
}

func assertFallbackProviderOutcome(t *testing.T, tc fallbackProviderCase, fallback string) {
	t.Helper()
	logPath := installFallbackTestJudge(t, tc.body)
	cfg := config.ProfileDefaults(config.ProfileBalanced)
	cfg.CautionFallback = fallback
	cfg.LLMJudge.Mode = tc.mode
	cfg.LLMJudge.Provider = "claude"
	// Use a unique config per fixture to prevent cached judge state leaking between tests.
	cfg.LLMJudge.Model = t.Name()
	cfg.LLMJudge.Timeout = "5s"
	if tc.skipTrigger {
		cfg.LLMJudge.TriggerDecisions = []string{"approval"}
	}
	if tc.name == "timeout" {
		cfg.LLMJudge.Timeout = "1s"
	}
	result := &core.ClassifyResult{Decision: core.DecisionCaution, Reason: "test classification"}
	classified, verdict := judge.MaybeJudge(context.Background(), cfg, result, profileJudgePromptContext(core.DecisionCaution))
	if (verdict != nil) != tc.wantReview || (verdict != nil && verdict.Error != "") != tc.wantError {
		t.Fatalf("unexpected judge outcome: %+v", verdict)
	}
	if classified.Decision != tc.wantResult {
		t.Fatalf("judge decision %q, want %q", classified.Decision, tc.wantResult)
	}
	want := tc.wantResult
	if fallback == "approve" && tc.fallback {
		want = core.DecisionApproval
	}
	if got := EffectiveDecision(classified, verdict, cfg); got != want {
		t.Errorf("effective decision %q, want %q", got, want)
	}
	if count := judgeInvocationCount(t, logPath); count != tc.wantCalls {
		t.Fatalf("judge calls = %d, want %d", count, tc.wantCalls)
	}
}

func TestJudgeFallbackRateLimited(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses isolated Unix CLI fixtures")
	}
	logPath := installFallbackTestJudge(t, `printf '%s\n' '{"decision":"CAUTION","confidence":0.99,"reasoning":"reviewed"}'`)
	cfg := config.ProfileDefaults(config.ProfileStrict)
	cfg.CautionFallback = "approve"
	cfg.LLMJudge.Provider = "claude"
	cfg.LLMJudge.Model = t.Name()
	cfg.LLMJudge.MaxCallsPerMinute = 1
	result := &core.ClassifyResult{Decision: core.DecisionCaution}
	for i, want := range []core.Decision{core.DecisionCaution, core.DecisionApproval} {
		classified, verdict := judge.MaybeJudge(context.Background(), cfg, result, profileJudgePromptContext(core.DecisionCaution))
		if (verdict != nil) != (i == 0) {
			t.Fatalf("attempt %d unexpected judge outcome: %+v", i, verdict)
		}
		if got := EffectiveDecision(classified, verdict, cfg); got != want {
			t.Fatalf("attempt %d effective decision %q, want %q", i, got, want)
		}
	}
	if count := judgeInvocationCount(t, logPath); count != 1 {
		t.Fatalf("judge calls = %d, want 1", count)
	}
}

func TestJudgeFallbackDeniedBeforeExecution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses isolated Unix CLI fixtures")
	}
	for _, adapter := range []string{"hook", "runner", "codex"} {
		t.Run(adapter, func(t *testing.T) {
			withFuseHome(t)
			enableFuseForTest(t)
			t.Setenv("FUSE_NON_INTERACTIVE", "1")
			t.Setenv("FUSE_HOOK_TIMEOUT", "4s")
			logPath := installFallbackTestJudge(t, "exit 1")
			writeProfileConfigForBehaviorTest(t, "profile: balanced\ncaution_fallback: approve\nllm_judge:\n  provider: claude\n  model: "+adapter+"-fallback-test\n")
			const command = "touch fallback-sentinel"
			cwd := t.TempDir()
			writeTestPolicy(t, config.PolicyPath(), "version: \"1\"\nrules:\n  - pattern: '^touch fallback-sentinel$'\n    action: caution\n    reason: test approval fallback\n")
			createFallbackDenial(t, adapter, command, cwd)
			var err error
			var exit int
			switch adapter {
			case "hook":
				var stderr bytes.Buffer
				input, marshalErr := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}, "session_id": "fallback", "cwd": cwd})
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				exit = RunHook(bytes.NewReader(input), &stderr)
				if exit != 2 || !strings.Contains(stderr.String(), "fuse:USER_DENIED") {
					t.Errorf("hook exit = %d, stderr = %q, want user denial", exit, stderr.String())
				}
			case "runner":
				exit, err = ExecuteCommand(command, cwd, time.Second)
				if exit != 1 || err != nil {
					t.Errorf("runner exit = %d, error = %v, want cached user denial", exit, err)
				}
			case "codex":
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _, exit, err = executeCodexShellCommand(ctx, command, cwd, "fallback", time.Second)
				if !errors.Is(err, errApprovalDenied) {
					t.Errorf("Codex shell exit = %d, error = %v, want cached user denial", exit, err)
				}
			}
			if _, err := os.Stat(filepath.Join(cwd, "fallback-sentinel")); !os.IsNotExist(err) {
				t.Errorf("sentinel exists or check failed: %v", err)
			}
			if count := judgeInvocationCount(t, logPath); count != 1 {
				t.Fatalf("judge calls = %d, want 1", count)
			}
		})
	}
}

func createFallbackDenial(t *testing.T, adapter, command, cwd string) {
	t.Helper()
	cwd, err := resolveExecutionCwd(cwd)
	if err != nil {
		t.Fatal(err)
	}
	policyConfig, err := policy.LoadPolicy(config.PolicyPath())
	if err != nil {
		t.Fatal(err)
	}
	classified, err := core.Classify(core.ShellRequest{RawCommand: command, Cwd: cwd}, policy.NewEvaluator(policyConfig))
	if err != nil || classified.Decision != core.DecisionCaution {
		t.Fatalf("fixture must classify CAUTION: %+v, %v", classified, err)
	}
	database, secret, err := openDBAndSecret()
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(database, secret)
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	snap, err := runtimepolicy.Load(true)
	if err != nil {
		t.Fatal(err)
	}
	source, session := adapter, "fallback"
	if adapter == "runner" {
		source = "run"
		session = ""
	}
	req := core.ShellRequest{RawCommand: command, Cwd: cwd, Source: source, SessionID: session, URLPolicy: snap.URLs}
	original, err := core.Classify(req, snap.Evaluator)
	if err != nil {
		t.Fatal(err)
	}
	err = manager.CreateApproval(shellAuthorization(snap, req, original).key, string(core.DecisionBlocked), "once", session)
	_ = database.Close()
	if err != nil {
		t.Fatal(err)
	}
}

func installFallbackTestJudge(t *testing.T, body string) string {
	t.Helper()
	bin := t.TempDir()
	logPath := filepath.Join(bin, "judge.log")
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		script := "#!/bin/sh\n/bin/cat >> \"$FALLBACK_TEST_JUDGE_LOG\"\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FALLBACK_TEST_JUDGE_LOG", logPath)
	// Use only the temporary directory so the unavailable case cannot call a real judge.
	t.Setenv("PATH", bin)
	return logPath
}
