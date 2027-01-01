package adapters

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/judge"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

const sourceCodexShell = "codex-shell"

// codexDrainTimeout is the time to wait for in-flight requests before cancelling.
// codexDrainPostCancel is the extra drain after cancel for response writes.
// Overridable in tests to avoid 5s+ waits.
var (
	codexDrainTimeout    = 5 * time.Second
	codexDrainPostCancel = 1 * time.Second
)

type codexShellTransport int

const (
	codexShellTransportFramed codexShellTransport = iota
	codexShellTransportLineDelimited
)

func generateSessionID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("codex-%x", b)
}

func RunCodexShellServer(stdin io.Reader, stdout io.Writer) error {
	return runCodexShellServer(context.Background(), stdin, stdout)
}

func runCodexShellServer(parent context.Context, stdin io.Reader, stdout io.Writer) error {
	drainTimeout, postCancelTimeout := codexDrainTimeout, codexDrainPostCancel
	reader := bufio.NewReader(stdin)
	sessionID := generateSessionID()
	transport, err := detectCodexShellTransport(reader)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	writer := &codexShellWriter{writer: bufio.NewWriter(stdout), transport: transport}
	var wg sync.WaitGroup

	for {
		payload, err := readCodexShellPayload(reader, transport)
		if err != nil {
			var oversized *mcpFrameTooLargeError
			if errors.As(err, &oversized) {
				_ = writer.writeResponse(jsonRPCErrorResponse(nil, -32600, oversized.Error()))
			}
			break // EOF or read error — shut down
		}

		msg, err := decodeJSONRPC(payload)
		if err != nil {
			_ = writer.writeResponse(jsonRPCErrorResponse(nil, -32700, err.Error()))
			continue
		}

		wg.Add(1)
		go func(m jsonRPCMessage) {
			defer wg.Done()
			processRequest(ctx, m, sessionID, writer)
		}(msg)
	}

	// Wait for in-flight requests to complete naturally, then cancel
	// any stragglers (kills child processes via exec.CommandContext).
	drained := waitGroupWithTimeout(&wg, drainTimeout)
	cancel()
	// Give cancelled requests a bounded opportunity to report their result.
	if !drained && !waitGroupWithTimeout(&wg, postCancelTimeout) {
		// If a real pipe is blocked, break its pending write before sealing.
		if output, ok := stdout.(interface{ SetWriteDeadline(time.Time) error }); ok {
			_ = output.SetWriteDeadline(time.Now())
		}
	}
	// The caller may reuse or read its output immediately after return.
	// Stragglers from a cancelled request must never write to it afterwards.
	writer.seal()
	return nil
}

// processRequest handles a single MCP request in its own goroutine.
// Errors are converted to JSON-RPC error responses (non-fatal to server).
func processRequest(ctx context.Context, msg jsonRPCMessage, sessionID string, writer *codexShellWriter) {
	defer func() {
		if r := recover(); r != nil {
			if id, ok := msg["id"]; ok {
				_ = writer.writeResponse(jsonRPCErrorResponse(id, -32603, fmt.Sprintf("internal error: %v", r)))
			}
		}
	}()

	response, respond, err := handleCodexShellMessage(ctx, msg, sessionID)
	if err != nil {
		if id, ok := msg["id"]; ok {
			_ = writer.writeResponse(jsonRPCErrorResponse(id, -32603, err.Error()))
		}
		return
	}
	if !respond || response == nil {
		return
	}
	_ = writer.writeResponse(response)
}

func detectCodexShellTransport(reader *bufio.Reader) (codexShellTransport, error) {
	for {
		b, err := reader.Peek(1)
		if err != nil {
			return codexShellTransportFramed, err
		}
		switch b[0] {
		case ' ', '\t', '\r', '\n':
			if _, err := reader.ReadByte(); err != nil {
				return codexShellTransportFramed, err
			}
		case '{', '[':
			return codexShellTransportLineDelimited, nil
		default:
			return codexShellTransportFramed, nil
		}
	}
}

func readCodexShellPayload(reader *bufio.Reader, transport codexShellTransport) ([]byte, error) {
	if transport == codexShellTransportLineDelimited {
		return readJSONRPCLine(reader)
	}
	return readMCPFrame(reader)
}

func writeCodexShellPayload(writer *bufio.Writer, payload []byte, transport codexShellTransport) error {
	if transport == codexShellTransportLineDelimited {
		if _, err := writer.Write(payload); err != nil {
			return err
		}
		if err := writer.WriteByte('\n'); err != nil {
			return err
		}
		return writer.Flush()
	}
	if err := writeMCPFrame(writer, payload); err != nil {
		return err
	}
	return writer.Flush()
}

func readJSONRPCLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(line)+len(chunk) > maxMCPFrameBytes+1 {
			return nil, &mcpFrameTooLargeError{contentLength: len(line) + len(chunk)}
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(line) > maxMCPFrameBytes && line[len(line)-1] != '\n' {
			return nil, &mcpFrameTooLargeError{contentLength: len(line)}
		}
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			return line, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func handleCodexShellMessage(ctx context.Context, msg jsonRPCMessage, sessionID string) (jsonRPCMessage, bool, error) {
	method, _ := msg["method"].(string)
	switch method {
	case "initialize":
		return jsonRPCMessage{
			"jsonrpc": "2.0",
			"id":      msg["id"],
			"result": map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]interface{}{
					"tools": map[string]interface{}{},
				},
				"serverInfo": map[string]interface{}{
					"name":    "fuse-shell",
					"version": "dev",
				},
			},
		}, true, nil
	case "notifications/initialized":
		return nil, false, nil
	case "tools/list":
		return jsonRPCMessage{
			"jsonrpc": "2.0",
			"id":      msg["id"],
			"result": map[string]interface{}{
				"tools": []map[string]interface{}{
					{
						"name":        "run_command",
						"description": "Execute a shell command through fuse safety runtime",
						"inputSchema": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"command": map[string]interface{}{
									"type":        "string",
									"description": "The shell command to execute",
								},
								"cwd": map[string]interface{}{
									"type":        "string",
									"description": "Working directory (optional)",
								},
							},
							"required": []string{"command"},
						},
					},
				},
			},
		}, true, nil
	case "tools/call":
		return handleCodexShellToolCall(ctx, msg, sessionID)
	default:
		if _, ok := msg["id"]; ok {
			return jsonRPCErrorResponse(msg["id"], -32601, fmt.Sprintf("method %s not found", method)), true, nil
		}
		return nil, false, nil
	}
}

func handleCodexShellToolCall(ctx context.Context, msg jsonRPCMessage, sessionID string) (jsonRPCMessage, bool, error) {
	params, _ := msg["params"].(map[string]interface{})
	name, _ := params["name"].(string)
	if name != "run_command" {
		return jsonRPCErrorResponse(msg["id"], -32601, fmt.Sprintf("tool %s not found", name)), true, nil
	}

	arguments, _ := params["arguments"].(map[string]interface{})
	command, _ := arguments["command"].(string)
	cwd, _ := arguments["cwd"].(string)
	if raw, exists := arguments["cwd"]; exists {
		if _, ok := raw.(string); !ok {
			return jsonRPCErrorResponse(msg["id"], -32602, "invalid cwd"), true, nil
		}
	}
	if command == "" {
		return jsonRPCErrorResponse(msg["id"], -32602, "missing command"), true, nil
	}

	out, errOut, exitCode, err := executeCodexShellCommand(ctx, command, cwd, sessionID, 30*time.Minute)
	if err != nil {
		return jsonRPCErrorResponse(msg["id"], -32000, err.Error()), true, nil
	}

	return jsonRPCMessage{
		"jsonrpc": "2.0",
		"id":      msg["id"],
		"result": map[string]interface{}{
			"content": []map[string]interface{}{
				{
					"type": "text",
					"text": out + errOut,
				},
			},
			"stdout":    out,
			"stderr":    errOut,
			"exit_code": exitCode,
		},
	}, true, nil
}

func executeCodexShellCommand(ctx context.Context, command, cwd, sessionID string, timeout time.Duration) (string, string, int, error) {
	mode, modeErr := runtimepolicy.LoadMode()
	if modeErr != nil {
		recordIntegrityFailure(sourceCodexShell, "codex", sessionID, modeErr)
		return "", "", 1, modeErr
	}
	if mode == config.ModeDisabled {
		execResult, err := executeCapturedShellCommand(ctx, command, cwd, timeout)
		return execResult.Stdout, execResult.Stderr, execResult.ExitCode, err
	}
	dryRun := mode == config.ModeDryRun

	if ctx.Err() != nil {
		return "", "", 0, ctx.Err()
	}

	snapshot, err := runtimepolicy.Load(true)
	if err != nil {
		recordIntegrityFailure(sourceCodexShell, "codex", sessionID, err)
		return "", "", 1, err
	}
	cfg, evaluator := snapshot.Config, snapshot.Evaluator
	cwd, cwdErr := resolveExecutionCwd(cwd)
	if cwdErr != nil {
		return "", "", 1, cwdErr
	}

	req := core.ShellRequest{RawCommand: command, Cwd: cwd, Source: "codex", SessionID: sessionID, URLPolicy: snapshot.URLs}

	result, err := core.ClassifyContext(ctx, req, evaluator)
	if err != nil {
		return "", "", 0, err
	}

	authorization := shellAuthorization(snapshot, req, result)
	// LLM judge: get a second opinion on the classification.
	var verdict *judge.Verdict
	result, verdict = judge.MaybeJudge(ctx, cfg, result, buildJudgeContext(command, cwd, "Bash", result))
	structuralDecision := StructuralDecision(result, verdict)
	effectiveDecision := EffectiveDecision(result, verdict, cfg)

	if ctx.Err() != nil {
		return "", "", 0, ctx.Err()
	}

	database, dbErr := db.OpenDB(config.DBPath())
	if dbErr != nil {
		database = nil
	}
	if database != nil {
		defer func() { _ = database.Close() }()
	}

	// logWithVerdict is a helper to log events with judge verdict fields.
	logWithVerdict := func(outcome string) {
		event := newEvent(
			result,
			structuralDecision,
			effectiveDecision,
			resolvedProfile(cfg),
			sourceCodexShell,
			"codex",
			sessionID,
			command,
			cwd,
			outcome,
		)
		event.EventAnalysis = db.NewEventAnalysis(result, string(snapshot.Policy.State), effectiveDecision)
		applyVerdict(event, verdict)
		logEvent(database, event)
	}

	proceed, err := handleCodexDecision(codexDecisionContext{
		ctx:               ctx,
		result:            result,
		effectiveDecision: effectiveDecision,
		command:           command,
		sessionID:         sessionID,
		database:          database,
		cfg:               cfg,
		verdict:           verdict,
		dryRun:            dryRun,
		logWithVerdict:    logWithVerdict,
		authorization:     authorization,
	})
	if !proceed {
		return "", "", 0, err
	}

	if ctx.Err() != nil {
		return "", "", 0, ctx.Err()
	}

	if !dryRun {
		if verifyErr := revalidateShell(ctx, mode, req, authorization); verifyErr != nil {
			return "", "", 0, verifyErr
		}
	}

	execResult, err := executeCapturedShellCommand(ctx, command, cwd, timeout)
	outcome := "executed"
	if err != nil {
		outcome = "error"
	}
	logWithVerdict(outcome)
	cleanupExecutionState(database, cfg)
	return execResult.Stdout, execResult.Stderr, execResult.ExitCode, err
}

// codexDecisionContext bundles the parameters needed by handleCodexDecision.
type codexDecisionContext struct {
	ctx               context.Context
	result            *core.ClassifyResult
	effectiveDecision core.Decision
	command           string
	sessionID         string
	database          *db.DB
	cfg               *config.Config
	verdict           *judge.Verdict
	dryRun            bool
	logWithVerdict    func(string)
	authorization     authorizationContext
}

// handleCodexDecision handles the decision switch for codex shell commands.
// Returns (proceed, err) where proceed=true means execution should continue.
func handleCodexDecision(dc codexDecisionContext) (bool, error) {
	result := dc.result
	logWithVerdict := dc.logWithVerdict
	database := dc.database
	cfg := dc.cfg
	dryRun := dc.dryRun
	switch dc.effectiveDecision {
	case core.DecisionBlocked:
		logWithVerdict("blocked")
		cleanupExecutionState(database, cfg)
		if !dryRun {
			return false, fmt.Errorf("fuse blocked command: %s", boundForAgent(result.Reason))
		}
	case core.DecisionSafe, core.DecisionCaution:
		// Execute directly.
	case core.DecisionApproval:
		if !dryRun {
			decision, err := handleCodexApproval(dc.ctx, result, dc.command, dc.sessionID, database, dc.authorization)
			if err != nil {
				return false, err
			}
			if decision == core.DecisionBlocked {
				logWithVerdict("denied")
				cleanupExecutionState(database, cfg)
				return false, errApprovalDenied
			}
		} else {
			logWithVerdict("dry-run")
		}
	default:
		// Unknown decision — execute directly (safe fallback).
	}
	return true, nil
}

// handleCodexApproval manages the approval flow for codex shell commands.
func handleCodexApproval(
	ctx context.Context,
	result *core.ClassifyResult,
	command, sessionID string,
	database *db.DB,
	authorization authorizationContext,
) (core.Decision, error) {
	if database == nil {
		return "", fmt.Errorf("database unavailable for approval")
	}
	secret, secretErr := database.EnsureApprovalSecret(config.SecretPath())
	if secretErr != nil {
		return "", secretErr
	}
	mgr, mgrErr := approve.NewManager(database, secret)
	if mgrErr != nil {
		return "", mgrErr
	}
	return mgr.RequestApproval(ctx, authorization.request(command, result.Reason, sessionID, sourceCodexShell))
}

// codexShellWriter serializes MCP response writes to stdout.
// Encode + frame + flush happen under one mutex hold to prevent
// frame interleaving from concurrent goroutines.
type codexShellWriter struct {
	mu        sync.Mutex
	writer    *bufio.Writer
	transport codexShellTransport
	sealed    bool
}

func (w *codexShellWriter) writeResponse(msg jsonRPCMessage) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sealed {
		return io.ErrClosedPipe
	}
	data, err := encodeJSONRPC(msg)
	if err != nil {
		return err
	}
	return writeCodexShellPayload(w.writer, data, w.transport)
}

func (w *codexShellWriter) seal() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sealed = true
}

// waitGroupWithTimeout blocks until all goroutines in wg finish or timeout
// elapses. Used for bounded drain during shutdown.
func waitGroupWithTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
