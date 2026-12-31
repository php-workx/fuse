package adapters

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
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
	proxyCtx, cancelProxy := context.WithCancel(shutdown)
	defer cancelProxy()
	signer := loadAuthorizationSigner(mode != config.ModeDisabled)
	identity := proxyAuthorization{name: downstreamName, digest: proxyConfigDigest(signer.secret, proxyCfg), secret: signer.secret}
	if signer.persistent {
		identity.execution = proxyExecutionDigest(signer.secret, cmd)
	}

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
	errCh := make(chan error, 3)
	frames := make(chan proxyFrame, 16)
	if reader, ok := stdin.(io.ReadCloser); ok {
		defer func() { _ = reader.Close() }()
	}
	go func() {
		if readErr := readProxyFrames(proxyCtx, stdin, frames, cancelProxy, agentWriter); readErr != nil {
			errCh <- readErr
		}
	}()
	go func() {
		proxyErr := proxyAgentFrames(proxyCtx, func() proxyFrame {
			select {
			case frame, ok := <-frames:
				if !ok {
					return proxyFrame{err: io.EOF}
				}
				return frame
			case <-proxyCtx.Done():
				return proxyFrame{err: proxyCtx.Err()}
			}
		}, downstreamIn, agentWriter, requests, identity)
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
	if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func proxyAgentToDownstream(
	ctx context.Context, stdin io.Reader, downstream, agent io.Writer, requests *inFlightRequests, identities ...proxyAuthorization,
) error {
	reader := bufio.NewReader(stdin)
	next := func() proxyFrame { payload, err := readMCPFrame(reader); return proxyFrame{payload: payload, err: err} }
	return proxyAgentFrames(ctx, next, downstream, agent, requests, selectedProxy(identities))
}

type proxyFrame struct {
	payload []byte
	err     error
	call    *proxyPendingCall
}

type proxyPendingCall struct {
	mu        sync.Mutex
	cancel    context.CancelFunc
	cancelled bool
	forwarded bool
	finished  bool
}

func (p *proxyPendingCall) bindCancel(cancel context.CancelFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancel = cancel
	if p.cancelled {
		cancel()
	}
}

func (p *proxyPendingCall) finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finished = true
	p.cancel()
}

func (p *proxyPendingCall) done() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cancelled || p.finished
}

func (p *proxyPendingCall) cancelBeforeForward() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.forwarded {
		return false
	}
	p.cancelled = true
	if p.cancel != nil {
		p.cancel()
	}
	return true
}

func (p *proxyPendingCall) claimForward(ctx context.Context) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancelled || ctx.Err() != nil {
		return false
	}
	p.forwarded = true
	return true
}

// Read ahead while approval is pending so EOF and cancellation notifications
// revoke permission to forward, without reordering ordinary frames.
func readProxyFrames(ctx context.Context, input io.Reader, frames chan<- proxyFrame, cancel context.CancelFunc, agent io.Writer) error {
	defer close(frames)
	reader := bufio.NewReader(input)
	calls := make(map[string]*proxyPendingCall)
	for {
		payload, err := readMCPFrame(reader)
		if err != nil {
			return finishProxyRead(ctx, frames, cancel, err)
		}
		frame := proxyFrame{payload: payload}
		msg, parseErr := decodeJSONRPC(payload)
		if parseErr == nil {
			skip, trackErr := trackProxyFrame(msg, &frame, calls, agent)
			if trackErr != nil {
				cancel()
				return trackErr
			}
			if skip {
				continue
			}
		}
		select {
		case frames <- frame:
		case <-ctx.Done():
			return ctx.Err()
		default:
			// Reject only answerable requests at the bounded queue limit. Never
			// silently drop a protocol response or unanswerable notification.
			if err := rejectOverloadedFrame(msg, frame.call, calls, agent); err != nil {
				cancel()
				return err
			}
		}
	}
}

func finishProxyRead(ctx context.Context, frames chan<- proxyFrame, cancel context.CancelFunc, err error) error {
	var tooLarge *mcpFrameTooLargeError
	if !errors.As(err, &tooLarge) {
		cancel()
		return err
	}
	// Preserve the established oversized-frame protocol response.
	select {
	case frames <- proxyFrame{err: err}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		cancel()
		return err
	}
}

func trackProxyFrame(msg jsonRPCMessage, frame *proxyFrame, calls map[string]*proxyPendingCall, agent io.Writer) (bool, error) {
	method, _ := msg["method"].(string)
	switch method {
	case "tools/call":
		for id, call := range calls {
			if call.done() {
				delete(calls, id)
			}
		}
		id := jsonRPCIDKey(msg["id"])
		if id != "" {
			if _, exists := calls[id]; exists {
				return false, fmt.Errorf("duplicate in-flight MCP request ID")
			}
			frame.call = &proxyPendingCall{}
			calls[id] = frame.call
		}
	case "notifications/cancelled":
		params, _ := msg["params"].(map[string]interface{})
		if _, hasID := msg["id"]; hasID || msg["jsonrpc"] != "2.0" || !validMCPRequestID(params["requestId"]) {
			return true, writeProxyError(agent, msg["id"], -32600, "invalid MCP cancellation notification")
		}
		if call := calls[jsonRPCIDKey(params["requestId"])]; call != nil && call.cancelBeforeForward() {
			return true, nil
		}
	}
	return false, nil
}

func validMCPRequestID(id any) bool {
	switch id.(type) {
	case string, json.Number:
		return true
	default:
		return false
	}
}

func rejectOverloadedFrame(msg jsonRPCMessage, rejected *proxyPendingCall, calls map[string]*proxyPendingCall, agent io.Writer) error {
	method, _ := msg["method"].(string)
	if msg["jsonrpc"] != "2.0" || method == "" || !validMCPRequestID(msg["id"]) {
		return fmt.Errorf("MCP pending frame queue limit exceeded for unanswerable frame")
	}
	// The request will not enter the processor; release its registration so
	// a later retry is possible. JSON-RPC replies are correlated by ID.
	id := jsonRPCIDKey(msg["id"])
	if existing := calls[id]; existing != nil && existing != rejected {
		return fmt.Errorf("duplicate in-flight MCP request ID")
	}
	if rejected != nil {
		delete(calls, id)
	}
	return writeProxyError(agent, msg["id"], -32000, "MCP pending frame queue limit exceeded; retry after pending calls complete")
}

func writeProxyError(agent io.Writer, id any, code int, message string) error {
	data, err := encodeJSONRPC(jsonRPCErrorResponse(id, code, message))
	if err != nil {
		return err
	}
	return writeMCPFrame(agent, data)
}

func proxyAgentFrames(ctx context.Context, next func() proxyFrame, downstream, agent io.Writer, requests *inFlightRequests, identity proxyAuthorization) error {
	for {
		frame := next()
		if frame.err != nil {
			return handleAgentFrameError(frame.err, agent)
		}
		if err := processAgentFrame(ctx, frame, downstream, agent, requests, identity); err != nil {
			return err
		}
	}
}

func processAgentFrame(ctx context.Context, frame proxyFrame, downstream, agent io.Writer, requests *inFlightRequests, identity proxyAuthorization) error {
	payload := frame.payload
	if frame.call != nil {
		callCtx, cancel := context.WithCancel(ctx)
		frame.call.bindCancel(cancel)
		defer frame.call.finish()
		ctx = callCtx
	}
	msg, err := decodeJSONRPC(payload)
	if err != nil {
		return sendAgentError(agent, -32700, fmt.Sprintf("invalid JSON-RPC request: %v", err))
	}
	forwarded, err := handleAgentMethod(ctx, msg, agent, requests, identity)
	if err != nil || !forwarded {
		return err
	}
	if frame.call != nil && !frame.call.claimForward(ctx) {
		_, _ = requests.pop(msg["id"])
		data, encodeErr := encodeJSONRPC(jsonRPCErrorResponse(msg["id"], -32000, "MCP request cancelled before forwarding"))
		if encodeErr != nil {
			return encodeErr
		}
		return writeMCPFrame(agent, data)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeMCPFrame(downstream, payload)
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
func handleAgentMethod(ctx context.Context, msg jsonRPCMessage, agent io.Writer, requests *inFlightRequests, identities ...proxyAuthorization) (bool, error) {
	method, _ := msg["method"].(string)
	if method == "" {
		return true, nil
	}

	allowed, response, err := interceptProxyRequest(ctx, msg, selectedProxy(identities))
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
func interceptProxyRequest(ctx context.Context, msg jsonRPCMessage, identities ...proxyAuthorization) (bool, jsonRPCMessage, error) {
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
		return interceptToolCall(ctx, msg, mode == config.ModeDryRun, selectedProxy(identities))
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
func interceptToolCall(ctx context.Context, msg jsonRPCMessage, dryRun bool, identities ...proxyAuthorization) (bool, jsonRPCMessage, error) {
	identity := selectedProxy(identities)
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
	// The proxy does not invoke an LLM judge; CAUTION therefore follows
	// the configured fallback when there is no active review.
	decision := EffectiveDecision(result, nil, snapshot.Config)
	recordProxyClassification(snapshot, result, decision, dryRun)
	if dryRun {
		return true, nil, nil
	}

	authorization := mcpAuthorization(snapshot, identity.key(), name, params, result, "")
	authorization.cwd = identity.name
	switch decision {
	case core.DecisionSafe, core.DecisionCaution:
	case core.DecisionBlocked:
		return false, jsonRPCErrorResponse(msg["id"], -32000, fmt.Sprintf("fuse blocked MCP tool %s: %s", boundForAgent(name), boundForAgent(result.Reason))), nil
	case core.DecisionApproval:
		if authorization.key == "" {
			return false, jsonRPCErrorResponse(msg["id"], -32000, "MCP exact approval context unavailable (trusted downstream identity required)"), nil
		}
		approved, approvalErr := requestMCPApproval(ctx, authorization, name, arguments, result.Reason)
		if approvalErr != nil {
			return false, jsonRPCErrorResponse(msg["id"], -32000, approvalErr.Error()), nil
		}
		if !approved {
			return false, jsonRPCErrorResponse(msg["id"], -32000, fmt.Sprintf("fuse denied MCP tool %s", boundForAgent(name))), nil
		}
	default:
		return false, jsonRPCErrorResponse(msg["id"], -32000, "unknown MCP decision"), nil
	}
	fresh, err := revalidateSnapshot(ctx, config.ModeEnabled)
	if err == nil && identity.name != "" {
		var current *config.MCPProxy
		current, err = findMCPProxy(fresh.Config, identity.name)
		if err == nil && proxyConfigDigest(identity.secret, current) != identity.digest {
			err = fmt.Errorf("MCP server configuration changed; reconnect and request fresh authorization")
		}
	}
	if err == nil {
		r := classifyMCPToolCall(name, arguments, fresh.Evaluator, fresh.URLs)
		if EffectiveDecision(r, nil, fresh.Config) != decision {
			err = fmt.Errorf("MCP effective decision changed; fresh approval required")
		} else {
			err = verifyAuthorization(authorization, mcpAuthorization(fresh, identity.key(), name, params, r, ""), r)
		}
	}
	if err != nil {
		return false, jsonRPCErrorResponse(msg["id"], -32000, err.Error()), nil
	}
	return true, nil, nil
}

func requestMCPApproval(ctx context.Context, authorization authorizationContext, name string, arguments map[string]interface{}, reason string) (bool, error) {
	database, secret, err := openDBAndSecret()
	if err != nil {
		return false, err
	}
	defer func() { _ = database.Close() }()
	mgr, err := approve.NewManager(database, secret)
	if err != nil {
		return false, err
	}
	proxyCtx, proxyCancel := context.WithTimeout(ctx, hookTimeout)
	defer proxyCancel()
	decision, err := mgr.RequestApproval(proxyCtx, authorization.request(formatMCPCommand(name, arguments), reason, "", sourceMCPProxy))
	return decision == core.DecisionApproval, err
}

type proxyAuthorization struct {
	secret    []byte
	name      string
	digest    string
	execution string
}

func selectedProxy(values []proxyAuthorization) proxyAuthorization {
	if len(values) > 0 {
		return values[0]
	}
	return proxyAuthorization{}
}

func (p proxyAuthorization) key() string {
	if p.name == "" || p.digest == "" || p.execution == "" {
		return ""
	}
	return "proxy:" + p.name + ":" + p.digest + ":" + p.execution
}

func proxyConfigDigest(secret []byte, p *config.MCPProxy) string {
	data, _ := json.Marshal(p)
	return core.AuthorizationKeyV2(secret, false, "mcp-config", string(data))
}

func proxyExecutionDigest(secret []byte, cmd *exec.Cmd) string {
	cwd, err := resolveExecutionCwd(cmd.Dir)
	if err != nil {
		return ""
	}
	executable, err := filepath.EvalSymlinks(cmd.Path)
	if err != nil {
		return ""
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return ""
	}
	fields := []string{"mcp-execution", executable, cwd, environmentDigest(secret, cmd.Env)}
	return core.AuthorizationKeyV2(secret, false, append(fields, cmd.Args...)...)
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
