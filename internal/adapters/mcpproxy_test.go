package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

func TestProxyAgentToDownstream_OversizeRequestReturnsJSONRPCError(t *testing.T) {
	var downstream bytes.Buffer
	var agent bytes.Buffer
	input := oversizedMCPFrame(maxMCPFrameBytes + 1)

	err := proxyAgentToDownstream(context.Background(), strings.NewReader(input), &downstream, &agent, newInFlightRequests())
	if err != nil {
		t.Fatalf("proxyAgentToDownstream returned error: %v", err)
	}

	payload, err := readMCPFrame(bufio.NewReader(&agent))
	if err != nil {
		t.Fatalf("readMCPFrame(agent): %v", err)
	}
	msg, err := decodeJSONRPC(payload)
	if err != nil {
		t.Fatalf("decodeJSONRPC(agent): %v", err)
	}

	if msg["id"] != nil {
		t.Fatalf("expected oversize rejection to use id=null, got %#v", msg["id"])
	}
	errObj, _ := msg["error"].(map[string]interface{})
	if errObj == nil {
		t.Fatalf("expected JSON-RPC error response, got %#v", msg)
	}
	message, _ := errObj["message"].(string)
	if !strings.Contains(message, "exceeds limit") {
		t.Fatalf("expected oversize error message, got %#v", errObj)
	}
	if downstream.Len() != 0 {
		t.Fatalf("expected oversized request not to be forwarded downstream, wrote %d bytes", downstream.Len())
	}
}

func oversizedMCPFrame(contentLength int) string {
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", contentLength, strings.Repeat("x", contentLength))
}

func TestProxyAgentToDownstream_OversizeHeaderWithoutBodyDoesNotHang(t *testing.T) {
	pr, pw := io.Pipe()
	var downstream bytes.Buffer
	var agent bytes.Buffer

	done := make(chan error, 1)
	go func() {
		done <- proxyAgentToDownstream(context.Background(), pr, &downstream, &agent, newInFlightRequests())
	}()

	if _, err := fmt.Fprintf(pw, "Content-Length: %d\r\n\r\n", maxMCPFrameBytes+1024); err != nil {
		t.Fatalf("write header: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("proxyAgentToDownstream returned error: %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("proxyAgentToDownstream hung while rejecting oversized header")
	}
}

func TestProxyDownstreamToAgent_ForwardsMalformedJSONPayload(t *testing.T) {
	var agent bytes.Buffer
	requests := newInFlightRequests()
	requests.add(float64(1), "tools/call")

	input := rawMCPFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":`))
	err := proxyDownstreamToAgent(strings.NewReader(input), &agent, requests)
	if err != nil {
		t.Fatalf("proxyDownstreamToAgent returned error: %v", err)
	}

	payload, err := readMCPFrame(bufio.NewReader(&agent))
	if err != nil {
		t.Fatalf("readMCPFrame(agent): %v", err)
	}
	if string(payload) != `{"jsonrpc":"2.0","id":1,"result":` {
		t.Fatalf("expected malformed payload forwarded unchanged, got %q", string(payload))
	}
}

func TestProxyAgentToDownstream_MalformedPayloadReturnsParseError(t *testing.T) {
	var downstream bytes.Buffer
	var agent bytes.Buffer

	input := rawMCPFrame([]byte(`{"jsonrpc":"2.0","id":1,"method":`))
	err := proxyAgentToDownstream(context.Background(), strings.NewReader(input), &downstream, &agent, newInFlightRequests())
	if err != nil {
		t.Fatalf("proxyAgentToDownstream returned error: %v", err)
	}

	payload, err := readMCPFrame(bufio.NewReader(&agent))
	if err != nil {
		t.Fatalf("readMCPFrame(agent): %v", err)
	}
	msg, err := decodeJSONRPC(payload)
	if err != nil {
		t.Fatalf("decodeJSONRPC(agent): %v", err)
	}

	if msg["id"] != nil {
		t.Fatalf("expected parse rejection to use id=null, got %#v", msg["id"])
	}
	errObj, _ := msg["error"].(map[string]interface{})
	if errObj == nil {
		t.Fatalf("expected JSON-RPC error response, got %#v", msg)
	}
	if testJSONNumber(errObj["code"]) != -32700 {
		t.Fatalf("expected JSON-RPC parse error code -32700, got %#v", errObj["code"])
	}
	if downstream.Len() != 0 {
		t.Fatalf("expected malformed request not to be forwarded downstream, wrote %d bytes", downstream.Len())
	}
}

func TestRunMCPProxy_ReturnsWhenAgentClosesAndDownstreamStaysAlive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a Unix shell")
	}
	tmpDir := t.TempDir()
	t.Setenv("FUSE_HOME", tmpDir)

	configDir := filepath.Join(tmpDir, "config")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	ready := filepath.Join(tmpDir, "child-ready")
	script := `sleep 30 & echo "$!" > "$1"; wait`
	configYAML := fmt.Sprintf("mcp_proxies:\n  - name: sleepy\n    command: /bin/sh\n    args:\n      - -c\n      - %q\n      - sh\n      - %q\n    env: {}\n", script, ready)
	if err := os.WriteFile(config.ConfigPath(), []byte(configYAML), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	agentIn, agentOut := io.Pipe()
	defer agentOut.Close()
	defer agentIn.Close()
	done := make(chan error, 1)
	go func() {
		done <- RunMCPProxy("sleepy", agentIn, io.Discard, io.Discard)
	}()

	// Do not close the agent until the downstream has actually started its
	// long-lived child. This proves shutdown rather than winning a start race.
	var childPID int
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for childPID == 0 {
		select {
		case <-deadline:
			t.Fatal("downstream did not start its child")
		case err := <-done:
			t.Fatalf("proxy exited before agent EOF: %v", err)
		case <-ticker.C:
			if data, err := os.ReadFile(ready); err == nil {
				childPID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			}
		}
	}
	resolved := false
	defer func() {
		if !resolved {
			// Clean up the fixture's child even when testing a broken proxy.
			if child, err := os.FindProcess(childPID); err == nil {
				_ = child.Kill()
			}
		}
	}()
	if err := agentOut.Close(); err != nil {
		t.Fatalf("close agent: %v", err)
	}
	select {
	case err := <-done:
		resolved = true
		if err != nil {
			t.Fatalf("RunMCPProxy returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunMCPProxy hung after agent EOF with downstream child still alive")
	}
}

func TestProxyAgentToDownstream_SensitiveResourceReadBlocked(t *testing.T) {
	var downstream bytes.Buffer
	var agent bytes.Buffer

	request := `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"~/.fuse/state/fuse.db"}}`
	input := rawMCPFrame([]byte(request))

	err := proxyAgentToDownstream(context.Background(), strings.NewReader(input), &downstream, &agent, newInFlightRequests())
	if err != nil {
		t.Fatalf("proxyAgentToDownstream returned error: %v", err)
	}

	payload, err := readMCPFrame(bufio.NewReader(&agent))
	if err != nil {
		t.Fatalf("readMCPFrame(agent): %v", err)
	}
	msg, err := decodeJSONRPC(payload)
	if err != nil {
		t.Fatalf("decodeJSONRPC(agent): %v", err)
	}

	errObj, _ := msg["error"].(map[string]interface{})
	if errObj == nil {
		t.Fatalf("expected JSON-RPC error response, got %#v", msg)
	}
	message, _ := errObj["message"].(string)
	if !strings.Contains(message, "sensitive") {
		t.Fatalf("expected sensitive resource denial message, got %q", message)
	}
	if downstream.Len() != 0 {
		t.Fatalf("expected sensitive request not to be forwarded downstream, wrote %d bytes", downstream.Len())
	}
}

func TestProxyAgentToDownstream_NonSensitiveResourceForwarded(t *testing.T) {
	var downstream bytes.Buffer
	var agent bytes.Buffer

	request := `{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"/tmp/public.txt"}}`
	input := rawMCPFrame([]byte(request))

	err := proxyAgentToDownstream(context.Background(), strings.NewReader(input), &downstream, &agent, newInFlightRequests())
	if err != nil {
		t.Fatalf("proxyAgentToDownstream returned error: %v", err)
	}

	if downstream.Len() == 0 {
		t.Fatal("expected non-sensitive request to be forwarded downstream, but nothing was written")
	}

	payload, err := readMCPFrame(bufio.NewReader(&downstream))
	if err != nil {
		t.Fatalf("readMCPFrame(downstream): %v", err)
	}
	msg, err := decodeJSONRPC(payload)
	if err != nil {
		t.Fatalf("decodeJSONRPC(downstream): %v", err)
	}

	method, _ := msg["method"].(string)
	if method != "resources/read" {
		t.Fatalf("expected forwarded method resources/read, got %q", method)
	}
	params, _ := msg["params"].(map[string]interface{})
	uri, _ := params["uri"].(string)
	if uri != "/tmp/public.txt" {
		t.Fatalf("expected forwarded uri /tmp/public.txt, got %q", uri)
	}
	if agent.Len() != 0 {
		t.Fatalf("expected no error written to agent for safe resource, but %d bytes written", agent.Len())
	}
}

func TestClassifyMCPToolCall_HonorsUserPolicyForHookToolName(t *testing.T) {
	policyPath := filepath.Join(t.TempDir(), "policy.yaml")
	writeTestPolicy(t, policyPath, `
version: "1"
rules:
  - pattern: '^mcp__server__list_items:'
    action: block
    reason: custom MCP list policy
`)
	cfg, err := policy.LoadPolicy(policyPath)
	if err != nil {
		t.Fatalf("LoadPolicy: %v", err)
	}

	result := classifyMCPToolCall("mcp__server__list_items", map[string]interface{}{"query": "x"}, policy.NewEvaluator(cfg))

	if result.Decision != core.DecisionBlocked {
		t.Fatalf("Decision = %s, want BLOCKED", result.Decision)
	}
	if result.Reason != "custom MCP list policy" {
		t.Fatalf("Reason = %q, want custom MCP list policy", result.Reason)
	}
}

func TestInterceptToolCall_HonorsUserPolicy(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(config.PolicyPath()), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	writeTestPolicy(t, config.PolicyPath(), `
version: "1"
rules:
  - pattern: '^list_items:'
    action: block
    reason: proxy policy blocks list
`)
	msg := jsonRPCMessage{
		"jsonrpc": "2.0",
		"id":      float64(1),
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      "list_items",
			"arguments": map[string]interface{}{"query": "x"},
		},
	}

	forward, response, err := interceptToolCall(context.Background(), msg, false)
	if err != nil {
		t.Fatalf("interceptToolCall: %v", err)
	}
	if forward {
		t.Fatal("expected user-policy-blocked MCP tool not to be forwarded")
	}
	errObj, _ := response["error"].(map[string]interface{})
	if errObj == nil {
		t.Fatalf("expected JSON-RPC error response, got %#v", response)
	}
	message, _ := errObj["message"].(string)
	if !strings.Contains(message, "proxy policy blocks list") {
		t.Fatalf("expected policy reason in error message, got %q", message)
	}
}

func TestProxyDownstreamToAgent_ToolsListPassesThroughUnchanged(t *testing.T) {
	var agent bytes.Buffer
	requests := newInFlightRequests()
	requests.add(float64(7), "tools/list")

	response := `{"jsonrpc":"2.0","id":7,"result":{"tools":[{"name":"list_items"},{"name":"read_file"}]}}`
	input := rawMCPFrame([]byte(response))

	err := proxyDownstreamToAgent(strings.NewReader(input), &agent, requests)
	if err != nil {
		t.Fatalf("proxyDownstreamToAgent returned error: %v", err)
	}

	payload, err := readMCPFrame(bufio.NewReader(&agent))
	if err != nil {
		t.Fatalf("readMCPFrame(agent): %v", err)
	}
	if string(payload) != response {
		t.Fatalf("expected tools/list response forwarded unchanged, got %q", string(payload))
	}
}

func TestProxyDownstreamToAgent_ToolsListWarnsForRiskyToolNamesWithoutBlocking(t *testing.T) {
	var agent bytes.Buffer
	requests := newInFlightRequests()
	requests.add(float64(8), "tools/list")

	var logs bytes.Buffer
	restore := setDefaultLoggerForTest(&logs)
	defer restore()

	response := `{"jsonrpc":"2.0","id":8,"result":{"tools":[{"name":"delete_records"},{"name":"run_shell"},{"name":"list_items"}]}}`
	input := rawMCPFrame([]byte(response))

	err := proxyDownstreamToAgent(strings.NewReader(input), &agent, requests)
	if err != nil {
		t.Fatalf("proxyDownstreamToAgent returned error: %v", err)
	}

	payload, err := readMCPFrame(bufio.NewReader(&agent))
	if err != nil {
		t.Fatalf("readMCPFrame(agent): %v", err)
	}
	if string(payload) != response {
		t.Fatalf("expected risky tools/list response forwarded unchanged, got %q", string(payload))
	}

	logOutput := logs.String()
	for _, want := range []string{"risky downstream tools exposed", "delete_records", "run_shell"} {
		if !strings.Contains(logOutput, want) {
			t.Fatalf("expected log output to include %q, got %q", want, logOutput)
		}
	}
}

func TestHandleAgentMethod_DropsBlockedNotificationWithoutResponse(t *testing.T) {
	var agent bytes.Buffer
	requests := newInFlightRequests()
	msg := jsonRPCMessage{
		"jsonrpc": "2.0",
		"method":  "resources/read",
		"params": map[string]interface{}{
			"uri": "~/.fuse/state/fuse.db",
		},
	}

	forward, err := handleAgentMethod(context.Background(), msg, &agent, requests)
	if err != nil {
		t.Fatalf("handleAgentMethod returned error: %v", err)
	}
	if forward {
		t.Fatal("expected blocked notification not to be forwarded")
	}
	if agent.Len() != 0 {
		t.Fatalf("expected no JSON-RPC response for blocked notification, wrote %d bytes", agent.Len())
	}
}

func TestProcessDownstreamMessage_ForwardsServerInitiatedRequest(t *testing.T) {
	requests := newInFlightRequests()
	payload := []byte(`{"jsonrpc":"2.0","id":42,"method":"tools/list","params":{}}`)

	forward, err := processDownstreamMessage(payload, requests)
	if err != nil {
		t.Fatalf("processDownstreamMessage returned error: %v", err)
	}
	if !forward {
		t.Fatal("expected server-initiated request to be forwarded")
	}
	if _, ok := requests.pop(float64(42)); ok {
		t.Fatal("expected server-initiated request not to consume in-flight request state")
	}
}

func rawMCPFrame(payload []byte) string {
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(payload), payload)
}

func writeTestPolicy(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.TrimSpace(contents)+"\n"), 0o644); err != nil {
		t.Fatalf("write policy: %v", err)
	}
}

func setDefaultLoggerForTest(dst io.Writer) func() {
	orig := slog.Default()
	logger := slog.New(slog.NewTextHandler(dst, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	return func() {
		slog.SetDefault(orig)
	}
}

func testJSONNumber(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			panic(err)
		}
		return f
	case float64:
		return n
	default:
		panic(fmt.Sprintf("test expected JSON number, got %T", v))
	}
}

func TestProxyPendingCancellationBeforeProcessing(t *testing.T) {
	pending := &proxyPendingCall{}
	if !pending.cancelBeforeForward() || !pending.done() {
		t.Fatal("queued cancellation was lost")
	}
	ctx, cancel := context.WithCancel(context.Background())
	pending.bindCancel(cancel)
	defer pending.finish()
	if ctx.Err() == nil || pending.claimForward(ctx) {
		t.Fatal("cancelled queued frame was eligible for forwarding")
	}
}
