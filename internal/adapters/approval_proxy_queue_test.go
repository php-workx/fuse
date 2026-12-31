package adapters

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"gopkg.in/yaml.v3"
)

func TestAuthorizationFakeTwoFrames(t *testing.T) {
	marker := os.Getenv("FUSE_REVIEW_TWO_FRAMES")
	if marker == "" {
		t.Skip("fake subprocess")
	}
	r := bufio.NewReader(os.Stdin)
	f, err := os.Create(marker)
	if err != nil {
		os.Exit(3)
	}
	for i := 0; i < 2; i++ {
		raw, err := readMCPFrame(r)
		if err != nil {
			os.Exit(4)
		}
		msg, err := decodeJSONRPC(raw)
		if err != nil {
			os.Exit(5)
		}
		if _, err := f.WriteString(jsonRPCIDKey(msg["id"]) + "\n"); err != nil {
			os.Exit(8)
		}
		if err := f.Sync(); err != nil {
			os.Exit(9)
		}
		result, _ := encodeJSONRPC(jsonRPCMessage{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]interface{}{"ok": true}})
		if err := writeMCPFrame(os.Stdout, result); err != nil {
			os.Exit(6)
		}
	}
	f.Close()
	os.Exit(0)
}

func TestAuthorization_QueuedLegitimateFramesStayOrdered(t *testing.T) {
	db, mgr := c1Runtime(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "frames")
	data, err := yaml.Marshal(map[string]any{"mcp_proxies": []map[string]any{{"name": "review-server", "command": exe, "args": []string{"-test.run=^TestAuthorizationFakeTwoFrames$"}, "env": map[string]string{"FUSE_REVIEW_TWO_FRAMES": marker}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(config.ConfigPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	c1Policy(t, "^"+c1ToolName, "approval")
	old := hookTimeout
	hookTimeout = 3 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	ir, iw := io.Pipe()
	or, ow := io.Pipe()
	defer ir.Close()
	defer iw.Close()
	defer or.Close()
	defer ow.Close()
	done := make(chan error, 1)
	go func() { done <- RunMCPProxy("review-server", ir, ow, io.Discard) }()
	send := func(id int, name string) {
		raw, e := encodeJSONRPC(jsonRPCMessage{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]interface{}{"name": name, "arguments": map[string]interface{}{"item": "fixture"}}})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = iw.Write([]byte(rawMCPFrame(raw))); e != nil {
			t.Fatal(e)
		}
	}
	send(1, c1ToolName)
	pending := c1Pending(t, db, time.Second)
	send(2, "list_items")
	c1Grant(t, mgr, pending, "once")
	received := make(chan string, 1)
	go func() {
		r := bufio.NewReader(or)
		out := ""
		for i := 0; i < 2; i++ {
			raw, err := readMCPFrame(r)
			if err != nil {
				received <- "error:" + err.Error()
				return
			}
			msg, err := decodeJSONRPC(raw)
			if err != nil {
				received <- "error:" + err.Error()
				return
			}
			out += jsonRPCIDKey(msg["id"]) + "/"
		}
		received <- out
	}()
	select {
	case got := <-received:
		if got != "1/2/" {
			t.Fatalf("incorrect response order %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued frames failed")
	}
	body, err := os.ReadFile(marker)
	if err != nil || string(body) != "1\n2\n" {
		t.Fatalf("marker %q %v", body, err)
	}
	_ = iw.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("proxy did not exit")
	}
}

func queuedFixtureFrame(id int) string {
	payload, _ := encodeJSONRPC(jsonRPCMessage{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]interface{}{"name": "fixture"}})
	return rawMCPFrame(payload)
}

func TestAuthorization_ReadAheadRejectsDuplicateInflight(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan proxyFrame, 4)
	err := readProxyFrames(ctx, strings.NewReader(queuedFixtureFrame(1)+queuedFixtureFrame(1)), frames, cancel, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "duplicate in-flight") || ctx.Err() == nil {
		t.Fatalf("duplicate request did not fail closed: %v %v", err, ctx.Err())
	}
}

func TestAuthorization_ReadAheadOverflowRejectsRequestAndObservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan proxyFrame, 1)
	var agent bytes.Buffer
	data := queuedFixtureFrame(1) + queuedFixtureFrame(2) + rawMCPFrame([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`))
	err := readProxyFrames(ctx, strings.NewReader(data), frames, cancel, &agent)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("overflow terminated before EOF: %v", err)
	}
	frame := <-frames
	if frame.call == nil || !frame.call.done() {
		t.Fatal("queued cancellation was lost during overflow")
	}
	payload, err := readMCPFrame(bufio.NewReader(&agent))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := decodeJSONRPC(payload)
	if err != nil || jsonRPCIDKey(msg["id"]) != "2" || msg["error"] == nil {
		t.Fatalf("excess request had no correlated error: %+v %v", msg, err)
	}
}

func TestReadAheadTruncatedFrameCancelsSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan proxyFrame, 2)
	input := rawMCPFrame([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fixture"}}`)) + "Content-Length: 20\r\n\r\n{"
	err := readProxyFrames(ctx, strings.NewReader(input), frames, cancel, io.Discard)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("truncated frame did not cancel: %v, %v", err, ctx.Err())
	}
}

func TestReadAheadMalformedCancellationCannotChangeCallState(t *testing.T) {
	for _, malformed := range []string{`{"jsonrpc":"1.0","method":"notifications/cancelled","params":{"requestId":1}}`, `{"jsonrpc":"2.0","id":2,"method":"notifications/cancelled","params":{"requestId":1}}`} {
		ctx, cancel := context.WithCancel(context.Background())
		frames := make(chan proxyFrame, 4)
		input := rawMCPFrame([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fixture"}}`)) + rawMCPFrame([]byte(malformed))
		_ = readProxyFrames(ctx, strings.NewReader(input), frames, cancel, io.Discard)
		frame := <-frames
		cancel()
		if frame.call == nil || frame.call.done() {
			t.Fatal("malformed cancellation changed pending call state")
		}
	}
}
