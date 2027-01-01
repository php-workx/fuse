package webui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/monitor"
)

func TestWebServerRealLoopbackLifecycle(t *testing.T) {
	t.Run("read-only", func(t *testing.T) { testWebServerRealLoopbackLifecycle(t, true) })
	t.Run("approval-enabled", func(t *testing.T) { testWebServerRealLoopbackLifecycle(t, false) })
}

func testWebServerRealLoopbackLifecycle(t *testing.T, readOnly bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	terminalIn, terminalWriter := io.Pipe()
	defer terminalWriter.Close()
	defer terminalIn.Close()
	terminalOut, serverWriter := io.Pipe()
	defer terminalOut.Close()
	defer serverWriter.Close()
	dir := t.TempDir()
	reader := monitor.NewReader(filepath.Join(dir, "absent.db"), filepath.Join(dir, "absent.key"))
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Port: 0, ReadOnly: readOnly, NoOpen: true, Input: terminalIn, Output: serverWriter, Reader: reader})
		_ = serverWriter.Close()
	}()
	scanner := bufio.NewScanner(terminalOut)
	if !scanner.Scan() {
		t.Fatal("no local URL")
	}
	url := strings.TrimPrefix(scanner.Text(), "Fuse console: ")
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("unexpected listener %s", url)
	}
	if !scanner.Scan() {
		t.Fatal("no pairing challenge")
	}
	code := strings.TrimPrefix(scanner.Text(), "Pairing code: ")
	if len(code) != 43 || strings.Contains(url, code) {
		t.Fatal("invalid challenge or token in URL")
	}
	if !scanner.Scan() {
		t.Fatal("no rotation instruction")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(url + "/api/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal("unauthenticated real listener accepted")
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url+"/api/v1/session/pair", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", url)
	req.Header.Set("Content-Type", "application/json")
	response, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Token    string `json:"token"`
		ReadOnly bool   `json:"read_only"`
	}
	err = json.NewDecoder(response.Body).Decode(&result)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != 200 || result.Token == "" || result.ReadOnly != readOnly {
		t.Fatal("real pairing failed")
	}
	req, err = http.NewRequestWithContext(ctx, "GET", url+"/api/v1/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+result.Token)
	response, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != 200 || !strings.Contains(string(data), `"database":"missing"`) {
		t.Fatal("paired read failed")
	}
	if _, err = terminalWriter.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	if !scanner.Scan() {
		t.Fatal("no rotated code")
	}
	rotated := strings.TrimPrefix(scanner.Text(), "Pairing code: ")
	if rotated == code || len(rotated) != 43 {
		t.Fatal("rotation failed")
	}
	if !scanner.Scan() {
		t.Fatal("no rotation instruction")
	}
	cancel()
	_ = terminalWriter.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	client.CloseIdleConnections()
	if response, err = client.Get(url); err == nil {
		_ = response.Body.Close()
		t.Fatal("listener remained open")
	}
}

func TestWebRunRejectsInvalidOptionsAndPortConflict(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	dir := t.TempDir()
	reader := monitor.NewReader(filepath.Join(dir, "absent.db"), filepath.Join(dir, "absent.key"))
	var output bytes.Buffer
	valid := Options{Port: 0, ReadOnly: true, NoOpen: true, Input: strings.NewReader(""), Output: &output, Reader: reader}
	for _, change := range []func(*Options){func(o *Options) { o.Port = -1 }, func(o *Options) { o.Port = 65536 }, func(o *Options) { o.Reader = nil }, func(o *Options) { o.Output = nil }, func(o *Options) { o.Input = nil }} {
		opts := valid
		change(&opts)
		if err := Run(ctx, opts); err == nil {
			t.Fatal("invalid options accepted")
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	valid.Port = listener.Addr().(*net.TCPAddr).Port
	if err = Run(ctx, valid); err == nil {
		t.Fatal("occupied port silently accepted")
	}
	if output.Len() != 0 {
		t.Fatal("pairing information printed for failed start")
	}
}

func TestWebRunStopsOnTerminalEOFAndWriteFailure(t *testing.T) {
	dir := t.TempDir()
	reader := monitor.NewReader(filepath.Join(dir, "absent.db"), filepath.Join(dir, "absent.key"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var out bytes.Buffer
	opts := Options{Port: 0, NoOpen: true, Input: strings.NewReader("\n"), Output: &out, Reader: reader}
	if err := Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if len(lines) < 6 || !strings.HasPrefix(lines[0], "Fuse console: http://127.0.0.1:") || lines[1] == lines[3] || !strings.HasPrefix(lines[3], "Pairing code: ") {
		t.Fatal("EOF did not complete rotation lifecycle")
	}
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	if res, err := client.Get(strings.TrimPrefix(lines[0], "Fuse console: ")); err == nil {
		res.Body.Close()
		t.Fatal("EOF left listener open")
	}
	// Fail output at launch, at initial pairing instructions, and at operator rotation.
	// Use a real short writer that refuses further output after a bounded number of writes.
	for _, allowed := range []int{0, 1, 2, 3} {
		out := &limitedTerminalWriter{remaining: allowed}
		opts.Output = out
		opts.Input = strings.NewReader("\n")
		if err := Run(ctx, opts); err == nil {
			t.Fatalf("terminal failure after %d writes ignored", allowed)
		}
	}
}

type limitedTerminalWriter struct{ remaining int }

func (w *limitedTerminalWriter) Write(p []byte) (int, error) {
	if w.remaining == 0 {
		return 0, io.ErrClosedPipe
	}
	w.remaining--
	return len(p), nil
}

func TestWebLimitedListenerUnblocksAndReleasesSlots(t *testing.T) {
	raw, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := newLimitedListener(raw, 1)
	defer listener.Close()
	dial := func() net.Conn {
		t.Helper()
		c, err := net.DialTimeout("tcp4", raw.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	client := dial()
	defer client.Close()
	first, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	secondClient := dial()
	defer secondClient.Close()
	accepted := make(chan net.Conn, 1)
	failed := make(chan error, 1)
	go func() {
		c, e := listener.Accept()
		if e != nil {
			failed <- e
			return
		}
		accepted <- c
	}()
	select {
	case c := <-accepted:
		c.Close()
		t.Fatal("limit exceeded")
	case e := <-failed:
		t.Fatal(e)
	case <-time.After(30 * time.Millisecond):
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// Repeated Close must not release another slot.
	_ = first.Close()
	select {
	case c := <-accepted:
		defer c.Close()
	case e := <-failed:
		t.Fatal(e)
	case <-time.After(time.Second):
		t.Fatal("released slot not available")
	}
	go func() {
		c, e := listener.Accept()
		if c != nil {
			c.Close()
		}
		failed <- e
	}()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-failed:
		if e == nil {
			t.Fatal("accept succeeded after close")
		}
	case <-time.After(time.Second):
		t.Fatal("close stranded blocked accept")
	}
}
