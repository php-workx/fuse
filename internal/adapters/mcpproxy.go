package adapters

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

const sourceMCPProxy = "mcp-proxy"

type inFlightRequests struct {
	mu      sync.Mutex
	methods map[string]string
}

func newInFlightRequests() *inFlightRequests {
	return &inFlightRequests{methods: make(map[string]string)}
}

func (r *inFlightRequests) add(id interface{}, method string) {
	key := jsonRPCIDKey(id)
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.methods[key] = method
}

func (r *inFlightRequests) pop(id interface{}) (string, bool) {
	key := jsonRPCIDKey(id)
	if key == "" {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	method, ok := r.methods[key]
	if ok {
		delete(r.methods, key)
	}
	return method, ok
}

// RunMCPProxy forwards MCP frames in both directions until either peer disconnects.
func RunMCPProxy(downstreamName string, stdin io.Reader, stdout, stderr io.Writer) error {
	var cfg *config.Config
	mode, modeErr := runtimepolicy.LoadMode()
	if modeErr != nil {
		recordIntegrityFailure(sourceMCPProxy, "", "", modeErr)
		return modeErr
	}
	if mode == config.ModeDisabled {
		var err error
		cfg, err = config.LoadConfig(config.ConfigPath())
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
	} else {
		snapshot, err := runtimepolicy.Load(true)
		if err != nil {
			recordIntegrityFailure(sourceMCPProxy, "", "", err)
			return err
		}
		cfg = snapshot.Config
	}

	proxyCfg, err := findMCPProxy(cfg, downstreamName)
	if err != nil {
		return err
	}

	cmd := exec.Command( // nosemgrep: dangerous-exec-command
		proxyCfg.Command, proxyCfg.Args...,
	)
	cmd.Env = buildProxyEnv(proxyCfg.Env)
	cmd.Stderr = stderr
	configureProxyChild(cmd)
	shutdown, stopSignals := proxySignalContext()
	defer stopSignals()

	downstreamIn, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("downstream stdin: %w", err)
	}

	downstreamOut, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("downstream stdout: %w", err)
	}

	if startErr := cmd.Start(); startErr != nil {
		return fmt.Errorf("start downstream %s: %w", downstreamName, startErr)
	}
	cleanup := proxyChildCleanup(cmd)
	defer func() {
		_ = downstreamIn.Close()
		_ = downstreamOut.Close()
		cleanup()
		_ = cmd.Wait()
	}()

	requests := newInFlightRequests()
	agentWriter := &lockedWriter{w: stdout}
	errCh := make(chan error, 2)

	go func() {
		proxyErr := proxyAgentToDownstream(stdin, downstreamIn, agentWriter, requests)
		_ = downstreamIn.Close()
		errCh <- proxyErr
	}()
	go func() {
		errCh <- proxyDownstreamToAgent(downstreamOut, agentWriter, requests)
	}()

	select {
	case err = <-errCh:
	case <-shutdown.Done():
		return nil
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func proxyAgentToDownstream(stdin io.Reader, downstream, agent io.Writer, requests *inFlightRequests) error {
	reader := bufio.NewReader(stdin)
	for {
		payload, err := readMCPFrame(reader)
		if err != nil {
			return handleAgentFrameError(err, agent)
		}

		msg, err := decodeJSONRPC(payload)
		if err != nil {
			if writeErr := sendAgentError(agent, -32700, fmt.Sprintf("invalid JSON-RPC request: %v", err)); writeErr != nil {
				return writeErr
			}
			continue
		}

		if forwarded, err := handleAgentMethod(msg, agent, requests); err != nil {
			return err
		} else if !forwarded {
			continue
		}

		if err := writeMCPFrame(downstream, payload); err != nil {
			return err
		}
	}
}

// handleAgentFrameError processes frame-level read errors from the agent side.
// Returns nil for EOF and oversized-frame errors (after sending an error response),
// or the original error for unrecoverable conditions.
func handleAgentFrameError(err error, agent io.Writer) error {
	var frameErr *mcpFrameTooLargeError
	if errors.As(err, &frameErr) {
		slog.Warn("rejecting oversized MCP agent request", "content_length", frameErr.contentLength)
		return sendAgentError(agent, -32600, frameErr.Error())
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// sendAgentError encodes and writes a JSON-RPC error response to the agent.
func sendAgentError(agent io.Writer, code int, message string) error {
	data, err := encodeJSONRPC(jsonRPCErrorResponse(nil, code, message))
	if err != nil {
		return err
	}
	return writeMCPFrame(agent, data)
}

// handleAgentMethod intercepts a JSON-RPC method call from the agent. Returns
// (true, nil) if the message should be forwarded downstream, (false, nil) if it
// was handled (blocked/rejected), or (false, err) on failure.
func handleAgentMethod(msg jsonRPCMessage, agent io.Writer, requests *inFlightRequests) (bool, error) {
	method, _ := msg["method"].(string)
	if method == "" {
		return true, nil
	}

	allowed, response, err := interceptProxyRequest(msg)
	if err != nil {
		return false, err
	}
	if !allowed {
		if response != nil {
			if _, hasID := response["id"]; !hasID || response["id"] == nil {
				return false, nil
			}
			data, encErr := encodeJSONRPC(response)
			if encErr != nil {
				return false, encErr
			}
			if writeErr := writeMCPFrame(agent, data); writeErr != nil {
				return false, writeErr
			}
		}
		return false, nil
	}
	requests.add(msg["id"], method)
	return true, nil
}

func proxyDownstreamToAgent(downstream io.Reader, agent io.Writer, requests *inFlightRequests) error {
	reader := bufio.NewReader(downstream)
	for {
		payload, err := readMCPFrame(reader)
		if err != nil {
			slog.Warn("downstream MCP frame error", "error", err)
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		forward, err := processDownstreamMessage(payload, requests)
		if err != nil {
			return err
		}
		if !forward {
			continue
		}

		if err := writeMCPFrame(agent, payload); err != nil {
			return err
		}
	}
}

// processDownstreamMessage decodes and validates a downstream JSON-RPC message.
// Returns true if the payload should be forwarded to the agent, false if it
// should be dropped (unsolicited response or notification without ID).
func processDownstreamMessage(payload []byte, requests *inFlightRequests) (bool, error) {
	msg, err := decodeJSONRPC(payload)
	if err != nil {
		slog.Warn("forwarding malformed downstream payload", "error", err)
		return true, nil // forward raw payload
	}
	if !isJSONRPCResponseEnvelope(msg) {
		slog.Warn("received malformed downstream JSON-RPC envelope", "message", msg)
	}

	if _, hasMethod := msg["method"]; hasMethod {
		return true, nil
	}

	_, hasID := msg["id"]
	if !hasID {
		slog.Warn("dropping downstream notification without matching request")
		return false, nil
	}

	method, ok := requests.pop(msg["id"])
	if !ok {
		slog.Warn("dropping unsolicited downstream response", "id", msg["id"])
		return false, nil
	}
	if method == "tools/list" {
		logToolNames(msg)
	}
	return true, nil
}

// interceptProxyRequest applies policy before allowing a request to reach the downstream server.
func interceptProxyRequest(msg jsonRPCMessage) (bool, jsonRPCMessage, error) {
	mode, modeErr := runtimepolicy.LoadMode()
	if modeErr != nil {
		recordIntegrityFailure(sourceMCPProxy, "", "", modeErr)
		return false, jsonRPCErrorResponse(msg["id"], -32000, modeErr.Error()), nil
	}
	if mode == config.ModeDisabled {
		return true, nil, nil // fully disabled: zero processing
	}

	method, _ := msg["method"].(string)
	switch method {
	case "tools/call":
		return interceptToolCall(msg, mode == config.ModeDryRun)
	case "resources/read", "resources/subscribe":
		params, _ := msg["params"].(map[string]interface{})
		uri, _ := params["uri"].(string)
		if strings.TrimSpace(uri) == "" {
			return false, jsonRPCErrorResponse(msg["id"], -32602, "invalid resource URI"), nil
		}
		if _, err := runtimepolicy.Load(true); err != nil {
			recordIntegrityFailure(sourceMCPProxy, "", "", err)
			return false, jsonRPCErrorResponse(msg["id"], -32000, err.Error()), nil
		}
		if sensitive, target := isSensitiveResourceRequest(msg); sensitive && mode != config.ModeDryRun {
			return false, jsonRPCErrorResponse(msg["id"], -32000, fmt.Sprintf("fuse denied sensitive resource access: %s", boundForAgent(target))), nil
		}
	default:
		// Pass through unrecognised methods.
	}
	return true, nil, nil
}

// interceptToolCall classifies the request and gates approval-required tool calls.
func interceptToolCall(msg jsonRPCMessage, dryRun bool) (bool, jsonRPCMessage, error) {
	params, ok := msg["params"].(map[string]interface{})
	name, _ := params["name"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return false, jsonRPCErrorResponse(msg["id"], -32602, "invalid MCP tool name or params"), nil
	}
	var arguments map[string]interface{}
	if raw, exists := params["arguments"]; exists {
		arguments, ok = raw.(map[string]interface{})
		if !ok || arguments == nil {
			return false, jsonRPCErrorResponse(msg["id"], -32602, "invalid MCP arguments object"), nil
		}
	}
	snapshot, err := runtimepolicy.Load(true)
	if err != nil {
		recordIntegrityFailure(sourceMCPProxy, "", "", err)
		return false, jsonRPCErrorResponse(msg["id"], -32000, err.Error()), nil
	}
	result := classifyMCPToolCall(name, arguments, snapshot.Evaluator, snapshot.URLs)
	if dryRun {
		return true, nil, nil
	}

	switch result.Decision {
	default:
		// Safe/Caution — pass through.
	case core.DecisionBlocked:
		return false, jsonRPCErrorResponse(msg["id"], -32000, fmt.Sprintf("fuse blocked MCP tool %s: %s", boundForAgent(name), boundForAgent(result.Reason))), nil
	case core.DecisionApproval:
		// The proxy does not yet carry a stable downstream identity through this
		// call path. Never grant incomplete analysis against a generic tool key.
		if result.HasIncompleteAnalysis() {
			return false, jsonRPCErrorResponse(msg["id"], -32000, "MCP argument analysis incomplete; exact approval context unavailable"), nil
		}
		approved, err := requestMCPApproval(name, arguments, result.Reason)
		if err != nil {
			return false, jsonRPCErrorResponse(msg["id"], -32000, err.Error()), nil
		}
		if !approved {
			return false, jsonRPCErrorResponse(msg["id"], -32000, fmt.Sprintf("fuse denied MCP tool %s", boundForAgent(name))), nil
		}
	}

	return true, nil, nil
}

func requestMCPApproval(name string, arguments map[string]interface{}, reason string) (bool, error) {
	database, secret, err := openDBAndSecret()
	if err != nil {
		return false, err
	}
	defer func() { _ = database.Close() }()

	mgr, err := approve.NewManager(database, secret)
	if err != nil {
		return false, err
	}

	result := &core.ClassifyResult{
		Decision:    core.DecisionApproval,
		Reason:      reason,
		DecisionKey: computeMCPDecisionKey(name, arguments),
		SubResults: []core.SubCommandResult{
			{
				Command:  formatMCPCommand(name, arguments),
				Decision: core.DecisionApproval,
				Reason:   reason,
			},
		},
	}

	// Use a bounded context so headless sessions don't hang indefinitely.
	proxyCtx, proxyCancel := context.WithTimeout(context.Background(), hookTimeout)
	defer proxyCancel()
	decision, err := mgr.RequestApproval(proxyCtx, approve.ApprovalRequest{
		DecisionKey: result.DecisionKey,
		Command:     extractCommandFromResult(result),
		Reason:      result.Reason,
		Source:      sourceMCPProxy,
	})
	if err != nil {
		return false, err
	}
	return decision != core.DecisionBlocked, nil
}

func isSensitiveResourceRequest(msg jsonRPCMessage) (bool, string) {
	params, _ := msg["params"].(map[string]interface{})
	candidates := []string{}
	if uri, _ := params["uri"].(string); uri != "" {
		candidates = append(candidates, uri)
	}
	if path, _ := params["path"].(string); path != "" {
		candidates = append(candidates, path)
	}
	for _, candidate := range candidates {
		if isSensitiveResourceTarget(candidate) {
			return true, candidate
		}
	}
	return false, ""
}

func isSensitiveResourceTarget(target string) bool {
	sensitive := []string{"~/.fuse", "~/.ssh", ".claude", "secret.key", "fuse.db"}
	for _, token := range sensitive {
		if strings.Contains(target, token) {
			return true
		}
	}
	return false
}

func jsonRPCErrorResponse(id interface{}, code int, message string) jsonRPCMessage {
	return jsonRPCMessage{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]interface{}{
			"code":    code,
			"message": message,
		},
	}
}

func logToolNames(msg jsonRPCMessage) {
	result, _ := msg["result"].(map[string]interface{})
	tools, _ := result["tools"].([]interface{})
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		toolMap, _ := tool.(map[string]interface{})
		name, _ := toolMap["name"].(string)
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		slog.Info("downstream tools listed", "tools", names)
		if risky := riskyToolNames(names); len(risky) > 0 {
			slog.Warn("risky downstream tools exposed", "tools", risky)
		}
	}
}

func riskyToolNames(names []string) []string {
	riskyTokens := []string{"delete_", "remove_", "destroy_", "drop_", "execute_sql", "run_shell"}
	risky := make([]string, 0, len(names))
	for _, name := range names {
		lower := strings.ToLower(name)
		for _, token := range riskyTokens {
			if strings.Contains(lower, token) {
				risky = append(risky, name)
				break
			}
		}
	}
	return risky
}

func findMCPProxy(cfg *config.Config, name string) (*config.MCPProxy, error) {
	if cfg == nil {
		return nil, fmt.Errorf("no config loaded")
	}
	for i := range cfg.MCPProxies {
		if cfg.MCPProxies[i].Name == name {
			return &cfg.MCPProxies[i], nil
		}
	}
	return nil, fmt.Errorf("no mcp proxy configured for %q", name)
}

func buildProxyEnv(extra map[string]string) []string {
	env := os.Environ()
	for k, v := range extra {
		env = append(env, fmt.Sprintf("%s=%s", k, v))
	}
	return env
}

func isJSONRPCResponseEnvelope(msg jsonRPCMessage) bool {
	if jsonrpc, _ := msg["jsonrpc"].(string); jsonrpc != "2.0" {
		return false
	}
	if _, ok := msg["id"]; !ok {
		return false
	}
	_, hasResult := msg["result"]
	_, hasError := msg["error"]
	return hasResult != hasError
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}
