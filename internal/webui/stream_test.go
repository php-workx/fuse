package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/monitor"
)

func TestWebStreamRealConnectionClosesOnLogout(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	server := httptest.NewUnstartedServer(nil)
	reader := monitor.NewReader(config.DBPath(), config.SecretPath())
	h, err := NewHandler(server.Listener.Addr().String(), reader)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	server.Config.Handler = h
	server.Start()
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	code, err := h.auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, token, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if method == "POST" {
			req.Header.Set("Origin", server.URL)
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := request("POST", "/api/v1/session/pair", "", `{"code":"`+code+`"}`)
	var session struct {
		Token string `json:"token"`
	}
	err = json.NewDecoder(res.Body).Decode(&session)
	_ = res.Body.Close()
	if err != nil || res.StatusCode != 200 || session.Token == "" {
		t.Fatalf("pair failed %d %v", res.StatusCode, err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"POST", "/api/v1/stream", 405}, {"GET", "/api/v1/stream?extra=1", 400},
	} {
		r := request(tc.method, tc.path, session.Token, "")
		_ = r.Body.Close()
		if r.StatusCode != tc.status {
			t.Fatalf("route %s %d", tc.path, r.StatusCode)
		}
	}
	stream := request("GET", "/api/v1/stream", session.Token, "")
	defer stream.Body.Close()
	if stream.StatusCode != 200 || !strings.HasPrefix(stream.Header.Get("Content-Type"), "text/event-stream") || stream.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("not authenticated SSE")
	}
	body := bufio.NewReader(stream.Body)
	line, err := body.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "data: ") || strings.Contains(line, session.Token) || strings.Contains(line, code) {
		t.Fatalf("invalid frame %v", err)
	}
	var frame Invalidation
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame); err != nil || frame.Epoch == "" {
		t.Fatalf("frame %+v %v", frame, err)
	}
	// Every actual authenticated stream consumes a bounded per-session slot.
	var additional []io.ReadCloser
	for range maxSessionStreams - 1 {
		r := request("GET", "/api/v1/stream", session.Token, "")
		if r.StatusCode != 200 {
			_ = r.Body.Close()
			t.Fatalf("stream slot %d", r.StatusCode)
		}
		defer r.Body.Close()
		additional = append(additional, r.Body)
	}
	capped := request("GET", "/api/v1/stream", session.Token, "")
	_ = capped.Body.Close()
	if capped.StatusCode != 429 {
		t.Fatalf("unbounded stream accepted: %d", capped.StatusCode)
	}
	for _, body := range additional {
		_ = body.Close()
	}
	logout := request("POST", "/api/v1/session/logout", session.Token, "")
	_ = logout.Body.Close()
	if logout.StatusCode != 200 {
		t.Fatalf("logout %d", logout.StatusCode)
	}
	for {
		_, err = body.ReadString('\n')
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("stream did not close cleanly: %v", err)
		}
	}
	rejected := request("GET", "/api/v1/stream", session.Token, "")
	_ = rejected.Body.Close()
	if rejected.StatusCode != 401 {
		t.Fatalf("revoked stream reopened: %d", rejected.StatusCode)
	}
}
