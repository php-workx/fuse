package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/monitor"
)

func TestFeedBoundedSubscribersAndSlowReader(t *testing.T) {
	broker, err := newChangeBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer broker.close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var id sessionID
	first, stop, err := broker.subscribe(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	initial := <-first
	if initial.Epoch == "" || len(initial.Changed) != 1 || initial.Changed[0] != "refresh" {
		t.Fatalf("initial %+v", initial)
	}
	for i := 0; i < 3; i++ {
		_, stop, err := broker.subscribe(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
	}
	if _, _, err := broker.subscribe(ctx, id); !errors.Is(err, errRate) {
		t.Fatalf("per-session cap %v", err)
	}
	for k := byte(1); k <= 3; k++ {
		other := sessionID{k}
		for i := 0; i < 4; i++ {
			_, stop, err := broker.subscribe(ctx, other)
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
		}
	}
	if _, _, err := broker.subscribe(ctx, sessionID{4}); !errors.Is(err, errRate) {
		t.Fatalf("global cap %v", err)
	}
	broker.publish("events")
	broker.publish("pending")
	latest := <-first
	if latest.Sequence <= initial.Sequence || len(latest.Changed) != 1 || latest.Changed[0] != "refresh" {
		t.Fatalf("slow reader not coalesced %+v", latest)
	}
	wire, err := json.Marshal(latest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "session") || strings.Contains(string(wire), "private") || strings.Contains(string(wire), "command") {
		t.Fatal("frame leaked sensitive metadata")
	}
	stop()
	if _, open := <-first; open {
		t.Fatal("subscriber did not close")
	}
}

func TestFeedWorkerSeparateDatabaseAndLogout(t *testing.T) {
	h := testWebHandler(t)
	defer h.Close()
	writer, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	token := pairWeb(t, h)
	id, _ := tokenID(token)
	frames, stop, err := h.feed.broker.subscribe(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	initial := <-frames
	if initial.Sequence == 0 {
		select {
		case <-frames:
		case <-time.After(3 * time.Second):
			t.Fatal("initial revision not observed")
		}
	}
	if err = writer.LogEvent(&db.EventRecord{Command: "private synthetic", Source: "hook", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(3 * time.Second)
	for {
		select {
		case frame := <-frames:
			if strings.Contains(strings.Join(frame.Changed, ","), "events") {
				goto observed
			}
		case <-timeout:
			t.Fatal("separate writer did not invalidate feed")
		}
	}
observed:
	signal, err := h.auth.sessionDone(id)
	if err != nil {
		t.Fatal(err)
	}
	h.auth.revoke(id)
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal("logout did not close session signals")
	}
}

func TestAuthenticatedSSEClosesAfterLogout(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := listener.Addr().String()
	h, err := NewHandler(host, monitor.NewReader(config.DBPath(), config.SecretPath()))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: h, WriteTimeout: 150 * time.Millisecond}
	go func() { _ = server.Serve(listener) }()
	defer func() { h.Close(); _ = server.Close() }()
	writer, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	origin, err := localOrigin(host)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(origin + "/api/v1/stream")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatalf("unauthenticated stream %d", response.StatusCode)
	}
	code, err := h.auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	token, err := h.auth.pair(code)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest("GET", origin+"/api/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("stream status %d", response.StatusCode)
	}
	scanner := bufio.NewScanner(response.Body)
	if !scanner.Scan() || !strings.HasPrefix(scanner.Text(), "data: ") {
		t.Fatal("no initial authenticated frame")
	}
	var first Invalidation
	if err = json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &first); err != nil || first.Epoch == "" {
		t.Fatalf("frame %v", err)
	}
	// First worker snapshot may follow the subscription's initial refresh.
	if first.Sequence == 0 {
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "data: ") {
				if err = json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &first); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
	}
	// The stream must survive the ordinary short server WriteTimeout.
	time.Sleep(200 * time.Millisecond)
	if err = writer.LogEvent(&db.EventRecord{Command: "private synthetic SSE", Source: "hook", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	observed := false
	for scanner.Scan() {
		if !strings.HasPrefix(scanner.Text(), "data: ") {
			continue
		}
		var frame Invalidation
		if err = json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &frame); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(frame.Changed, ","), "events") {
			observed = true
			break
		}
	}
	if !observed {
		t.Fatal("stream did not survive write timeout and observe real append")
	}
	logout, err := http.NewRequest("POST", origin+"/api/v1/session/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	logout.Header.Set("Origin", origin)
	logout.Header.Set("Authorization", "Bearer "+token)
	result, err := client.Do(logout)
	if err != nil {
		t.Fatal(err)
	}
	_ = result.Body.Close()
	if result.StatusCode != 200 {
		t.Fatalf("logout %d", result.StatusCode)
	}
	closed := make(chan struct{})
	go func() {
		for scanner.Scan() {
		}
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("logout did not close SSE connection")
	}
}

func TestHeartbeatRefreshesOverflowPendingPages(t *testing.T) {
	overflow := monitor.RevisionSnapshot{PendingOverflow: true}
	if got := heartbeatChanges(&overflow, false); !slices.Equal(got, []string{"heartbeat", "pending"}) {
		t.Fatalf("overflow heartbeat %v", got)
	}
	if got := heartbeatChanges(&overflow, true); !slices.Equal(got, []string{"heartbeat"}) {
		t.Fatalf("unavailable heartbeat %v", got)
	}
	if got := heartbeatChanges(nil, false); !slices.Equal(got, []string{"heartbeat"}) {
		t.Fatalf("ordinary heartbeat %v", got)
	}
}

func TestFeedWorkerReportsFailureRecoveryAndFreshHeartbeat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	keyPath := filepath.Join(dir, "key")
	// A new server does not create missing state; corrupt restored DB must cause an
	// invalidation, and a valid new DB must recover without re-pairing.
	h, err := NewHandler("127.0.0.1:12345", monitor.NewReader(path, keyPath))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	token := pairWeb(t, h)
	id, _ := tokenID(token)
	frames, stop, err := h.feed.broker.subscribe(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	wait := func(change string, after uint64) Invalidation {
		t.Helper()
		timeout := time.NewTimer(18 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case f, ok := <-frames:
				if !ok {
					t.Fatal("closed feed")
				}
				if f.Sequence > after && slices.Contains(f.Changed, change) {
					return f
				}
			case <-timeout.C:
				t.Fatalf("no %s invalidation", change)
			}
		}
	}
	first := wait("refresh", 0)
	if err := os.WriteFile(path, []byte("incomplete restore"), 0o600); err != nil {
		t.Fatal(err)
	}
	failed := wait("unavailable", first.Sequence)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.LogEvent(&db.EventRecord{Command: "echo synthetic", Decision: "SAFE", Source: "hook"}); err != nil {
		t.Fatal(err)
	}
	recovered := wait("refresh", failed.Sequence)
	if recovered.Epoch != first.Epoch {
		t.Fatal("recovery silently replaced paired feed")
	}
	heartbeat := wait("heartbeat", recovered.Sequence)
	if heartbeat.Epoch != first.Epoch || heartbeat.ServerNow.Before(recovered.ServerNow) {
		t.Fatal("heartbeat is stale")
	}
	status := wait("status", heartbeat.Sequence)
	if status.Epoch != first.Epoch {
		t.Fatal("status heartbeat changed epoch")
	}
	// Closing a paired session must also retire an idle stream without another request.
	signal, err := h.auth.sessionDone(id)
	if err != nil {
		t.Fatal(err)
	}
	h.auth.revoke(id)
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal("revoked session still active")
	}
}
