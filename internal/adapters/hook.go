package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/events"
	"github.com/php-workx/fuse/internal/judge"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

// hookTimeout is fuse's internal safety timeout.
// Claude Code's default hook timeout is 600s; users can configure per-hook
// via the "timeout" field in settings. We default to 300s — long enough for a
// human to notice and approve via fuse monitor, but well under Claude Code's
// limit. Override with FUSE_HOOK_TIMEOUT env var or test helpers.
var hookTimeout = 300 * time.Second

// pendingApprovalMsg tells the agent the approval is still pending.
// Used when the hook times out before the user approves via the TUI.
const pendingApprovalMsg = "fuse:PENDING_APPROVAL WAIT. This command requires user approval " +
	"via fuse monitor. The approval request expired without authorization. " +
	"Retry the same command to request fresh approval; expired responses cannot authorize a future invocation."

// pendingApprovalMessage returns a platform-aware message for pending approvals.
// On Windows, the approval TUI is not yet available, so the message tells the
// agent the command is blocked rather than suggesting a retry.
func pendingApprovalMessage() string {
	if runtime.GOOS == "windows" {
		return "fuse:APPROVAL_NOT_AVAILABLE STOP. This command requires approval " +
			"but the approval prompt is not yet available on Windows. " +
			"The command has been blocked. Do not retry."
	}
	return pendingApprovalMsg
}

func init() {
	if v := os.Getenv("FUSE_HOOK_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 3*time.Second {
			hookTimeout = d
		}
	}
}

// HookRequest is the JSON input from a tool-use or skill-shell hook.
type HookRequest struct {
	HookEventName string          `json:"hook_event_name"`
	ToolUseID     string          `json:"tool_use_id"`
	ToolName      string          `json:"tool_name"`
	ToolInput     json.RawMessage `json:"tool_input"`
	SessionID     string          `json:"session_id"`
	Cwd           string          `json:"cwd"`
}

func hookAgent() string {
	if agent := strings.TrimSpace(os.Getenv("FUSE_HOOK_AGENT")); agent != "" {
		return agent
	}
	return "claude"
}

// BashToolInput is the tool_input for Bash tool calls.
type BashToolInput struct {
	Command string `json:"command"`
}

// RunHook processes a Claude Code hook request.
// Returns the exit code: 0 = allow, 2 = block.
// Writes directive messages to stderr.
// NEVER writes to stdout (stdout is for tool output in hook mode).
func RunHook(stdin io.Reader, stderr io.Writer) int {
	// Re-check env var at call time so t.Setenv works in integration tests.
	timeout := hookTimeout
	if v := os.Getenv("FUSE_HOOK_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 3*time.Second {
			timeout = d
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	resultCh := make(chan int, 1)
	go func() {
		resultCh <- runHookInternal(ctx, stdin, stderr)
	}()

	select {
	case code := <-resultCh:
		return code
	case <-ctx.Done():
		if runtime.GOOS == "windows" {
			fmt.Fprintln(stderr, "fuse: hook timed out. The command could not be classified in time. "+
				"Do not retry — this may indicate the command requires approval which is not yet supported on Windows.")
		} else {
			fmt.Fprintln(stderr, pendingApprovalMsg)
		}
		return 2
	}
}

// runHookInternal contains the core hook logic without timeout management.
func runHookInternal(ctx context.Context, stdin io.Reader, stderr io.Writer) int {
	mode, modeErr := runtimepolicy.LoadMode()
	if modeErr != nil {
		recordIntegrityFailure("hook", hookAgent(), "", modeErr)
		fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s.\n", boundForAgent(modeErr.Error()))
		return 2
	}
	if mode == config.ModeDisabled {
		return 0 // fully disabled: zero processing
	}
	dryRun := mode == config.ModeDryRun

	// Read and parse JSON from stdin.
	data, err := io.ReadAll(io.LimitReader(stdin, maxMCPFrameBytes+1))
	if err != nil {
		slog.Error("failed to read stdin", "error", err)
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Failed to read input. Do not retry this exact command. Ask the user for guidance.")
		return 2 // fail-closed
	}

	if len(data) > maxMCPFrameBytes {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Hook input exceeds size limit.")
		return 2
	}
	var req HookRequest
	fields, decodeErr := decodeJSONObject(data)
	if decodeErr != nil || !exactJSONFields(fields, "tool_name", "tool_input", "session_id", "cwd", "hook_event_name", "tool_use_id") {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Invalid or ambiguous JSON input.")
		return 2
	}
	if parseErr := json.Unmarshal(data, &req); parseErr != nil {
		slog.Error("invalid JSON input", "error", parseErr)
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Invalid JSON input. Do not retry this exact command. Ask the user for guidance.")
		return 2 // fail-closed
	}

	// Validate tool_name is present.
	if req.ToolName == "" {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Missing tool_name. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}

	if eventErr := validateHookEvent(fields, req); eventErr != nil {
		fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s.\n", eventErr)
		return 2
	}

	if req.ToolName != "Bash" && !strings.HasPrefix(req.ToolName, "mcp__") && !isNativeClaudeFileTool(req.ToolName) && !isNativeSearchTool(req.ToolName) {
		return 0
	}
	snapshot, err := runtimepolicy.Load(true)
	if err != nil {
		recordIntegrityFailure("hook", hookAgent(), req.SessionID, err)
		fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s.\n", boundForAgent(err.Error()))
		return 2
	}
	cfg := snapshot.Config
	if cfg.LogLevel != "" {
		events.SetLogLevel(cfg.LogLevel)
	}
	var exitCode int
	switch {
	case strings.HasPrefix(req.ToolName, "mcp__"):
		exitCode = handleMCPTool(ctx, req, stderr, snapshot, dryRun)
	case req.ToolName == "Bash":
		exitCode = handleBashTool(ctx, req, stderr, snapshot, dryRun)
	case isNativeSearchTool(req.ToolName):
		exitCode = handleNativeSearch(ctx, req, stderr, snapshot, dryRun)
	default:
		exitCode = handleNativeFileTool(ctx, req, stderr, snapshot, dryRun)
	}

	return exitCode
}

// handleMCPTool handles MCP tool classification.
func handleMCPTool(ctx context.Context, req HookRequest, stderr io.Writer, snapshot runtimepolicy.Snapshot, dryRun bool) int {
	cfg := snapshot.Config
	// Parse tool_input as a generic map for MCP argument scanning.
	args, err := decodeJSONObject(req.ToolInput)
	if err != nil {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Invalid MCP tool_input object.")
		return 2
	}
	mcpCommand := formatMCPCommand(req.ToolName, args)

	// LLM judge: get a second opinion on MCP tool classification.
	mcpResult := classifyMCPToolCall(req.ToolName, args, snapshot.Evaluator, snapshot.URLs)
	server := hookMCPIdentity(req.ToolName)
	authorization := mcpAuthorization(snapshot, server, req.ToolName, args, mcpResult, req.SessionID)
	authorization.cwd = server
	verify := func() error {
		fresh, err := revalidateSnapshot(ctx, config.ModeEnabled)
		if err != nil {
			return err
		}
		r := classifyMCPToolCall(req.ToolName, args, fresh.Evaluator, fresh.URLs)
		return verifyAuthorization(authorization, mcpAuthorization(fresh, server, req.ToolName, args, r, req.SessionID), r)
	}
	mcpPromptCtx := judge.PromptContext{
		Command:         mcpCommand,
		Cwd:             req.Cwd,
		WorkspaceRoot:   judge.ShortenToLastN(req.Cwd, 2),
		CurrentDecision: string(mcpResult.Decision),
		Reason:          mcpResult.Reason,
		ToolName:        req.ToolName,
	}
	var mcpVerdict *judge.Verdict
	mcpResult, mcpVerdict = judge.MaybeJudge(ctx, cfg, mcpResult, mcpPromptCtx)
	structuralDecision := StructuralDecision(mcpResult, mcpVerdict)
	effectiveDecision := EffectiveDecision(mcpResult, mcpVerdict, cfg)
	decision := effectiveDecision

	// MCP tools don't use tag_overrides — dryrun always allows.
	if dryRun {
		logHookEventWithVerdict(req.SessionID, mcpCommand, req.Cwd, mcpResult, structuralDecision, effectiveDecision, snapshot, mcpVerdict)
		return 0
	}

	switch decision {
	case core.DecisionBlocked:
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. MCP tool call blocked by policy. Do not retry this exact command. Ask the user for guidance.")
		logHookEventWithVerdict(req.SessionID, mcpCommand, req.Cwd, mcpResult, structuralDecision, effectiveDecision, snapshot, mcpVerdict)
		return 2
	case core.DecisionCaution:
		fmt.Fprintf(stderr, "[fuse] CAUTION: MCP tool %s classified as CAUTION\n", boundForAgent(req.ToolName))
		logHookEventWithVerdict(req.SessionID, mcpCommand, req.Cwd, mcpResult, structuralDecision, effectiveDecision, snapshot, mcpVerdict)
		return allowHookAfterVerification(stderr, verify)
	case core.DecisionApproval:
		return handleApproval(ctx, stderr, hookApprovalInput{
			req: req, result: mcpResult, verdict: mcpVerdict,
			cfg: cfg, dryRun: dryRun, policyState: string(snapshot.Policy.State),
			authorization: authorization,
			raw:           mcpCommand, verify: verify,
		})
	default:
		// SAFE
		logHookEventWithVerdict(req.SessionID, mcpCommand, req.Cwd, mcpResult, structuralDecision, effectiveDecision, snapshot, mcpVerdict)
		return allowHookAfterVerification(stderr, verify)
	}
}

// extractMCPAction strips the "mcp__<server>__" prefix from an MCP tool name
// to get the action portion for classification.
func extractMCPAction(toolName string) string {
	// Format: mcp__<server>__<action>
	// Strip "mcp__" prefix first.
	rest := strings.TrimPrefix(toolName, "mcp__")
	// Find the next "__" separator.
	idx := strings.Index(rest, "__")
	if idx >= 0 && idx+2 < len(rest) {
		return rest[idx+2:]
	}
	// If no second separator, use the whole remainder.
	return rest
}

// handleBashTool handles Bash tool classification.
func handleBashTool(ctx context.Context, req HookRequest, stderr io.Writer, snapshot runtimepolicy.Snapshot, dryRun bool) int {
	cfg := snapshot.Config
	// Parse tool_input to extract command.
	if len(req.ToolInput) == 0 {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Missing tool_input. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}

	input, decodeErr := decodeBashToolInput(req.ToolInput)
	if decodeErr != nil {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Invalid or ambiguous Bash tool input.")
		return 2
	}

	// Empty command is blocked per spec §3.1.
	if input.Command == "" {
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Empty command. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}

	// Classify the command.
	shellReq := core.ShellRequest{
		RawCommand: input.Command,
		Cwd:        knownHookCwd(req.Cwd),
		Source:     "hook",
		SessionID:  req.SessionID,
		URLPolicy:  snapshot.URLs,
	}

	result, err := core.ClassifyContext(ctx, shellReq, snapshot.Evaluator)
	if err != nil {
		slog.Error("classification error", "error", err)
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Classification error. Do not retry this exact command. Ask the user for guidance.")
		return 2 // fail-closed
	}
	if result == nil {
		slog.Error("classification returned nil result")
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Classification error. Do not retry this exact command. Ask the user for guidance.")
		return 2 // fail-closed
	}

	bindHookScopedApproval(result, req, input.Command, "hook")
	authorization := shellAuthorization(snapshot, shellReq, result)
	mode := config.ModeEnabled
	if dryRun {
		mode = config.ModeDryRun
	}
	verify := func() error {
		next := shellReq
		next.Cwd = req.Cwd
		return revalidateShell(ctx, mode, next, authorization)
	}

	// LLM judge: get a second opinion on the classification.
	// Skip for tag-override-enforced results — policy overrides are authoritative.
	var verdict *judge.Verdict
	if !result.TagOverrideEnforced {
		promptCtx := buildJudgeContext(input.Command, req.Cwd, "Bash", result)
		result, verdict = judge.MaybeJudge(ctx, cfg, result, promptCtx)
	}
	structuralDecision := StructuralDecision(result, verdict)
	effectiveDecision := EffectiveDecision(result, verdict, cfg)

	// Log per-tag dryrun matches for observability.
	for i := range result.DryRunMatches {
		m := &result.DryRunMatches[i]
		logHookEventFields(req.SessionID, input.Command, req.Cwd,
			string(m.Decision), m.RuleID, m.Reason+" (dryrun-override)", string(snapshot.Policy.State))
	}

	// In dryrun mode, only enforce decisions from tag_overrides.
	// Without TagOverrideEnforced, log and allow all commands.
	if dryRun && !result.TagOverrideEnforced {
		logHookEventWithVerdict(req.SessionID, input.Command, req.Cwd, result, structuralDecision, effectiveDecision, snapshot, verdict)
		if effectiveDecision == core.DecisionCaution {
			fmt.Fprintf(stderr, "[fuse] CAUTION: %s\n", boundForAgent(result.Reason))
		}
		return 0
	}

	switch effectiveDecision {
	case core.DecisionSafe:
		logHookEventWithVerdict(req.SessionID, input.Command, req.Cwd, result, structuralDecision, effectiveDecision, snapshot, verdict)
		return allowHookAfterVerification(stderr, verify)

	case core.DecisionBlocked:
		// Scrub the reason to avoid echoing destructive patterns back into the agent's context.
		scrubbed := boundForAgent(db.ScrubCredentials(result.Reason))
		msg := fmt.Sprintf("fuse:POLICY_BLOCK STOP. %s Do not retry this exact command. Ask the user for guidance.", scrubbed)
		fmt.Fprintln(stderr, msg)
		logHookEventWithVerdict(req.SessionID, input.Command, req.Cwd, result, structuralDecision, effectiveDecision, snapshot, verdict)
		return 2

	case core.DecisionCaution:
		fmt.Fprintf(stderr, "[fuse] CAUTION: %s\n", boundForAgent(result.Reason))
		logHookEventWithVerdict(req.SessionID, input.Command, req.Cwd, result, structuralDecision, effectiveDecision, snapshot, verdict)
		return allowHookAfterVerification(stderr, verify)

	case core.DecisionApproval:
		return handleBashApproval(ctx, stderr, hookApprovalInput{
			req: req, result: result, verdict: verdict,
			cfg: cfg, dryRun: dryRun, policyState: string(snapshot.Policy.State),
			authorization: authorization,
			raw:           input.Command, verify: verify,
		}, snapshot, structuralDecision)

	default:
		// Unknown decision: fail-closed.
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Unknown classification result. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}
}

type hookApprovalInput struct {
	policyState   string
	req           HookRequest
	result        *core.ClassifyResult
	verdict       *judge.Verdict
	cfg           *config.Config
	dryRun        bool
	authorization authorizationContext
	raw           string
	logCommand    string // optional privacy-minimized history label
	verify        func() error
}

// handleApproval handles the APPROVAL decision path, which requires DB access.
func handleApproval(ctx context.Context, stderr io.Writer, input hookApprovalInput) int {
	req, result, verdict, cfg := input.req, input.result, input.verdict, input.cfg
	// No approval mechanism on Windows yet. Short-circuit before opening
	// the DB or starting the approval manager — there is no TUI to resolve the
	// request, so polling would just hang for the full hook timeout (~298s).
	// Remove when Phase 3 adds Console API or web-based approval.
	if runtime.GOOS == "windows" {
		fmt.Fprintln(stderr, pendingApprovalMessage())
		return 2
	}

	// Lazy DB access: only APPROVAL path opens the database.
	database, secret, err := openDBAndSecret()
	if err != nil {
		slog.Error("failed to open database for approval", "error", err)
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Internal error (database). Do not retry this exact command. Ask the user for guidance.")
		return 2
	}
	defer func() { _ = database.Close() }()

	mgr, mgrErr := approve.NewManager(database, secret)
	if mgrErr != nil {
		slog.Error("failed to create approval manager", "error", mgrErr)
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Internal error (approval). Do not retry this exact command. Ask the user for guidance.")
		return 2
	}

	// Re-read the env var so that t.Setenv works in integration tests
	// and so we use the same dynamically-resolved timeout as RunHook.
	timeout := hookTimeout
	if v := os.Getenv("FUSE_HOOK_TIMEOUT"); v != "" {
		if d, parseErr := time.ParseDuration(v); parseErr == nil && d > 3*time.Second {
			timeout = d
		}
	}
	// Use the hook timeout (minus 2s margin) as the approval context.
	// This ensures the DB poll respects the hook's timeout budget and doesn't
	// wait indefinitely with context.Background().
	approvalCtx, approvalCancel := context.WithTimeout(ctx, timeout-2*time.Second)
	defer approvalCancel()
	approvalReq := input.authorization.request(input.raw, result.Reason, req.SessionID, "hook")
	approvalReq.HookMode = true
	approvalReq.NonInteractive = input.dryRun
	decision, err := mgr.RequestApproval(approvalCtx, approvalReq)
	if err != nil {
		slog.Error("approval error", "error", err)
		// If the error is from a non-interactive prompt timeout, tell the agent
		// to retry — the user may approve via fuse monitor.
		if strings.Contains(err.Error(), "NON_INTERACTIVE_MODE") || strings.Contains(err.Error(), "TIMEOUT_WAITING") {
			fmt.Fprintln(stderr, pendingApprovalMessage())
			return 2
		}
		if msg := extractFuseDirective(err); msg != "" {
			fmt.Fprintln(stderr, msg)
			return 2
		}
		fmt.Fprintln(stderr, "fuse:POLICY_BLOCK STOP. Approval process failed. Do not retry this exact command. Ask the user for guidance.")
		return 2
	}

	cleanupExecutionState(database, cfg)

	cmd := input.logCommand
	if cmd == "" {
		cmd = input.raw
	}
	if cmd == "" {
		cmd = extractCommandFromResult(result)
	}
	structuralDecision := StructuralDecision(result, verdict)
	profile := resolvedProfile(cfg)
	switch decision {
	case core.DecisionApproval, core.DecisionSafe, core.DecisionCaution:
		event := &db.EventRecord{
			SessionID: req.SessionID, Command: cmd, Decision: string(decision),
			StructuralDecision: string(structuralDecision), Profile: profile,
			RuleID: result.RuleID, Reason: result.Reason, Source: "hook", Agent: hookAgent(), Cwd: req.Cwd,
		}
		event.EventAnalysis = db.NewEventAnalysis(result, input.policyState, EffectiveDecision(result, verdict, cfg))
		applyVerdict(event, verdict)
		_ = database.LogEvent(event)
		if code := allowHookAfterVerification(stderr, input.verify); code != 0 {
			return code
		}
		fmt.Fprintln(stderr, "[fuse] Command approved.")
		return 0
	default:
		event := &db.EventRecord{
			SessionID: req.SessionID, Command: cmd, Decision: "BLOCKED",
			StructuralDecision: string(structuralDecision), Profile: profile,
			RuleID: result.RuleID, Reason: "user denied", Source: "hook", Agent: hookAgent(), Cwd: req.Cwd,
		}
		event.EventAnalysis = db.NewEventAnalysis(result, input.policyState, EffectiveDecision(result, verdict, cfg))
		applyVerdict(event, verdict)
		_ = database.LogEvent(event)
		fmt.Fprintln(stderr, "fuse:USER_DENIED STOP. Do not retry this exact command without new user input.")
		return 2
	}
}

// logHookEventFields logs a hook event with individual fields. Best-effort.
func logHookEventFields(sessionID, command, cwd, decision, ruleID, reason, policyState string) {
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		return // best-effort: skip if DB unavailable
	}
	defer func() { _ = database.Close() }()
	_ = database.LogEvent(&db.EventRecord{
		EventAnalysis: db.NewEventAnalysis(nil, policyState, ""),
		SessionID:     sessionID,
		Command:       command,
		Decision:      decision,
		RuleID:        ruleID,
		Reason:        reason,
		Source:        "hook",
		Agent:         hookAgent(),
		Cwd:           cwd,
	})
	cfg, _ := config.LoadConfig(config.ConfigPath())
	cleanupExecutionState(database, cfg)
}

// buildJudgeContext builds a judge PromptContext for shell commands, including
// script contents when a referenced file is detected. Used by all shell adapters.
func buildJudgeContext(command, cwd, toolName string, result *core.ClassifyResult) judge.PromptContext {
	ctx := judge.PromptContext{
		Command:              command,
		Cwd:                  cwd,
		WorkspaceRoot:        judge.ShortenToLastN(cwd, 2),
		CurrentDecision:      string(result.Decision),
		Reason:               result.Reason,
		RuleID:               result.RuleID,
		ToolName:             toolName,
		InlineScriptBody:     result.InlineBody,
		ExtractionIncomplete: result.ExtractionIncomplete,
	}
	if cwd != "" {
		if scriptPath := core.DetectReferencedFile(command); scriptPath != "" {
			if content := readScriptSafe(cwd, scriptPath); content != "" {
				ctx.ScriptContents = content
				ctx.ScriptPath = scriptPath
			}
		}
	}
	return ctx
}

// readScriptSafe reads a script file only if it's a regular file within cwd,
// resolving symlinks to prevent escaping the workspace. Returns empty string
// if the file is outside cwd, not a regular file, too large, or unreadable.
func readScriptSafe(cwd, scriptPath string) string {
	absPath := filepath.Clean(filepath.Join(cwd, scriptPath))
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "" // file doesn't exist
	}
	cleanCwd := filepath.Clean(cwd)
	if cwdResolved, evalErr := filepath.EvalSymlinks(cleanCwd); evalErr == nil {
		cleanCwd = cwdResolved
	}
	if !strings.HasPrefix(resolved, cleanCwd+string(filepath.Separator)) && resolved != cleanCwd {
		return "" // path traversal
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() > judge.MaxScriptBytes {
		return "" // not a regular file or too large
	}
	content, err := os.ReadFile(resolved)
	if err != nil {
		return ""
	}
	return string(content)
}

// applyVerdict populates the LLM judge fields on an EventRecord from a Verdict.
// Structural and effective decisions are recorded separately by the caller, so
// this helper only copies the judge-specific fields and preserves existing
// structural_decision/profile values on the event.
func applyVerdict(event *db.EventRecord, verdict *judge.Verdict) {
	if verdict != nil {
		if event.StructuralDecision == "" && verdict.OriginalDecision != "" {
			event.StructuralDecision = string(verdict.OriginalDecision)
		}
		event.JudgeDecision = string(verdict.JudgeDecision)
		event.JudgeConfidence = verdict.Confidence
		event.JudgeReasoning = verdict.Reasoning
		event.JudgeApplied = verdict.Applied
		event.JudgeProvider = verdict.ProviderName
		event.JudgeLatencyMs = verdict.LatencyMs
		event.JudgeError = verdict.Error
	}
}

// logHookEventWithVerdict logs a hook event with judge verdict fields. Best-effort.
func logHookEventWithVerdict(
	sessionID, command, cwd string,
	result *core.ClassifyResult,
	structuralDecision, effectiveDecision core.Decision,
	snapshot runtimepolicy.Snapshot,
	verdict *judge.Verdict,
) {
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		return // best-effort: skip if DB unavailable
	}
	defer func() { _ = database.Close() }()
	event := &db.EventRecord{
		SessionID:          sessionID,
		Command:            command,
		Decision:           string(effectiveDecision),
		StructuralDecision: string(structuralDecision),
		Profile:            resolvedProfile(snapshot.Config),
		EventAnalysis:      db.NewEventAnalysis(result, string(snapshot.Policy.State), effectiveDecision),
		RuleID:             result.RuleID,
		Reason:             result.Reason,
		Source:             "hook",
		Agent:              hookAgent(),
		Cwd:                cwd,
	}
	applyVerdict(event, verdict)
	_ = database.LogEvent(event)
	cleanupExecutionState(database, snapshot.Config)
}

// extractCommandFromResult returns the raw command from the first sub-result,
// or a placeholder if unavailable.
func extractCommandFromResult(result *core.ClassifyResult) string {
	if len(result.SubResults) > 0 {
		return result.SubResults[0].Command
	}
	return "(unknown command)"
}

// openDBAndSecret opens the SQLite database and reads the HMAC secret.
func openDBAndSecret() (*db.DB, []byte, error) {
	if err := config.EnsureDirectories(); err != nil {
		return nil, nil, fmt.Errorf("ensure directories: %w", err)
	}

	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		return nil, nil, fmt.Errorf("open database: %w", err)
	}

	secret, err := database.EnsureApprovalSecret(config.SecretPath())
	if err != nil {
		_ = database.Close()
		return nil, nil, fmt.Errorf("read secret: %w", err)
	}

	return database, secret, nil
}

func computeMCPDecisionKey(toolName string, args map[string]interface{}) string {
	return core.ComputeDecisionKey(formatMCPCommand(toolName, args), "")
}

func formatMCPCommand(toolName string, args map[string]interface{}) string {
	if len(args) == 0 {
		return toolName
	}
	data, err := json.Marshal(args)
	if err != nil {
		return toolName
	}
	return toolName + ":" + string(data)
}

func extractFuseDirective(err error) string {
	msg := err.Error()
	idx := strings.Index(msg, "fuse:")
	if idx < 0 {
		return ""
	}
	return msg[idx:]
}

func hookMCPIdentity(name string) string {
	rest := strings.TrimPrefix(name, "mcp__")
	server, action, ok := strings.Cut(rest, "__")
	if !ok || server == "" || action == "" {
		return ""
	}
	return "hook:" + hookAgent() + ":" + server
}

func allowHookAfterVerification(stderr io.Writer, verify func() error) int {
	if err := verify(); err != nil {
		fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s. Request fresh authorization.\n", boundForAgent(err.Error()))
		return 2
	}
	return 0
}

// The typed hook fields have exact protocol names. Go's struct decoder also
// accepts case variants, which may disagree with the tool's interpretation.
func exactJSONFields(object map[string]interface{}, fields ...string) bool {
	for name := range object {
		for _, field := range fields {
			if name != field && strings.EqualFold(name, field) {
				return false
			}
		}
	}
	return true
}

func decodeBashToolInput(raw []byte) (BashToolInput, error) {
	fields, err := decodeJSONObject(raw)
	if err != nil || !exactJSONFields(fields, "command") {
		return BashToolInput{}, fmt.Errorf("invalid or ambiguous Bash command")
	}
	var input BashToolInput
	if value, exists := fields["command"]; exists {
		command, ok := value.(string)
		if !ok {
			return BashToolInput{}, fmt.Errorf("bash command must be a string")
		}
		input.Command = command
	}
	return input, nil
}
