package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/monitor"
)

const testHost = "127.0.0.1:12345"

func testWebHandler(t *testing.T) *Handler {
	t.Helper()
	t.Setenv("FUSE_HOME", t.TempDir())
	reader := monitor.NewReader(config.DBPath(), config.SecretPath())
	h, err := NewHandler(testHost, reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h
}

func webRequest(h *Handler, method, path, token, body string, change func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = testHost
	req.RemoteAddr = "127.0.0.1:43210"
	if method == http.MethodPost {
		req.Header.Set("Origin", "http://"+testHost)
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if change != nil {
		change(req)
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	return res
}

func pairWeb(t *testing.T, h *Handler) string {
	t.Helper()
	code, err := h.auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	res := webRequest(h, "POST", "/api/v1/session/pair", "", `{"code":"`+code+`"}`, nil)
	if res.Code != 200 {
		t.Fatalf("pair HTTP %d: %s", res.Code, res.Body.String())
	}
	var out struct {
		Token    string `json:"token"`
		ReadOnly bool   `json:"read_only"`
	}
	if err = json.Unmarshal(res.Body.Bytes(), &out); err != nil || out.Token == "" || !out.ReadOnly {
		t.Fatal("bad pairing result")
	}
	if strings.Contains(res.Body.String(), code) || res.Header().Get("Set-Cookie") != "" || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("pairing leaked code or persisted response")
	}
	return out.Token
}

func TestWebHTTPBoundary(t *testing.T) {
	h := testWebHandler(t)
	if res := webRequest(h, "GET", "/api/v1/status", "", "", nil); res.Code != 401 {
		t.Fatalf("no auth: %d", res.Code)
	}
	token := pairWeb(t, h)
	valid := webRequest(h, "GET", "/api/v1/status", token, "", nil)
	if valid.Code != 200 || !strings.Contains(valid.Body.String(), `"database":"missing"`) || strings.Contains(valid.Body.String(), token) {
		t.Fatalf("status %d: %s", valid.Code, valid.Body.String())
	}
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
	}{
		{"dns rebinding", func(r *http.Request) { r.Host = "attacker.invalid:12345" }},
		{"wrong port", func(r *http.Request) { r.Host = "127.0.0.1:12346" }},
		{"non-loopback", func(r *http.Request) { r.RemoteAddr = "192.0.2.1:43210" }},
		{"other loopback", func(r *http.Request) { r.RemoteAddr = "127.0.0.2:43210" }},
		{"forwarded", func(r *http.Request) { r.Header.Set("Forwarded", "for=127.0.0.1") }},
		{"proxy header", func(r *http.Request) { r.Header.Set("X-Forwarded-Host", testHost) }},
		{"foreign origin", func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:9999") }},
		{"foreign fetch", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := webRequest(h, "GET", "/api/v1/status", token, "", tc.change)
			if res.Code != 403 {
				t.Fatalf("boundary %d", res.Code)
			}
		})
	}
	for _, origin := range []string{"", "null", "http://127.0.0.1:9999"} {
		res := webRequest(h, "POST", "/api/v1/session/logout", token, "", func(r *http.Request) { r.Header.Set("Origin", origin) })
		if res.Code != 403 {
			t.Fatalf("origin accepted %q: %d", origin, res.Code)
		}
	}
	if res := webRequest(h, "OPTIONS", "/api/v1/status", token, "", nil); res.Code != 403 {
		t.Fatalf("options: %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/status", token, "", func(r *http.Request) { r.Header.Add("Authorization", "Bearer another") }); res.Code != 401 {
		t.Fatalf("multi auth %d", res.Code)
	}
	for _, path := range []string{"/../go.mod", "/assets/%2e%2e/go.mod", "//api/v1/status", "/debug/pprof/", "/assets/fake.js"} {
		if res := webRequest(h, "GET", path, token, "", nil); res.Code == 200 || res.Code == 301 || res.Code == 302 {
			t.Fatalf("unsafe path %q -> %d", path, res.Code)
		}
	}
	for _, path := range []string{"/api/v1/pending/synthetic/response", "/api/v1/grants/synthetic/revoke"} {
		if res := webRequest(h, "POST", path, token, `{}`, nil); res.Code != 403 && res.Code != 404 {
			t.Fatalf("mutation route %s %d", path, res.Code)
		}
	}
	if res := webRequest(h, "POST", "/api/v1/session/logout", token, "", nil); res.Code != 200 {
		t.Fatalf("logout %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/status", token, "", nil); res.Code != 401 {
		t.Fatalf("revoked session %d", res.Code)
	}
}

func TestWebHTTPPairingStrictAndStatic(t *testing.T) {
	h := testWebHandler(t)
	code, err := h.auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"code":"` + code + `","code":"` + code + `"}`, `{"code":"` + code + `","extra":1}`, `{"code":123}`, `{"code":null}`, `{"code":"` + code + `"} {}`} {
		if res := webRequest(h, "POST", "/api/v1/session/pair", "", body, nil); res.Code != 400 {
			t.Fatalf("invalid JSON %d", res.Code)
		}
	}
	if res := webRequest(h, "POST", "/api/v1/session/pair", "", strings.Repeat("q", 2048), nil); res.Code != 413 {
		t.Fatalf("body cap %d", res.Code)
	}
	res := webRequest(h, "GET", "/", "", "", nil)
	csp := res.Header().Get("Content-Security-Policy")
	if res.Code != 200 || !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") || !strings.Contains(csp, "nonce-") || !strings.Contains(res.Body.String(), "fuse-csp-nonce") {
		t.Fatalf("static CSP %d %s", res.Code, csp)
	}
	if strings.Contains(res.Body.String(), code) || res.Header().Get("Access-Control-Allow-Origin") != "" || res.Header().Get("Set-Cookie") != "" || res.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("static security headers leaked or missing")
	}
}

func TestWebHTTPRealDataAndOpaquePendingHandles(t *testing.T) {
	h := testWebHandler(t)
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err = database.LogEvent(&db.EventRecord{Command: "echo <script>private-fixture</script>", Decision: "SAFE", Source: "hook", Cwd: filepath.Dir(config.DBPath())}); err != nil {
		t.Fatal(err)
	}
	secret, err := db.EnsureSecret(config.SecretPath())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	req, err := manager.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, true, "benign"), Command: "echo local-only", Reason: "fixture", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	token := pairWeb(t, h)
	list := webRequest(h, "GET", "/api/v1/events", token, "", nil)
	if list.Code != 200 || !strings.Contains(list.Body.String(), `"decision":"SAFE"`) || strings.Contains(list.Body.String(), "private-fixture") {
		t.Fatalf("event list %d %s", list.Code, list.Body.String())
	}
	detail := webRequest(h, "POST", "/api/v1/events/1/reveal", token, "", nil)
	if detail.Code != 200 || !strings.Contains(detail.Body.String(), "private-fixture") || strings.Contains(detail.Body.String(), "<script>") {
		t.Fatalf("reveal %d", detail.Code)
	}
	queue := webRequest(h, "GET", "/api/v1/pending", token, "", nil)
	var result struct {
		Items []struct {
			Handle string `json:"handle"`
		} `json:"items"`
	}
	if err = json.Unmarshal(queue.Body.Bytes(), &result); err != nil || queue.Code != 200 || len(result.Items) != 1 || result.Items[0].Handle == "" {
		t.Fatalf("queue %d %v %s", queue.Code, err, queue.Body.String())
	}
	if strings.Contains(queue.Body.String(), req.ID) || strings.Contains(queue.Body.String(), req.HMAC) || strings.Contains(queue.Body.String(), req.DecisionKey) || strings.Contains(queue.Body.String(), "local-only") {
		t.Fatal("queue leaked internal identity")
	}
	handle := result.Items[0].Handle
	path := "/api/v1/pending/" + handle + "/reveal"
	if res := webRequest(h, "POST", path, token, "", nil); res.Code != 200 || !strings.Contains(res.Body.String(), "local-only") || strings.Contains(res.Body.String(), req.ID) {
		t.Fatalf("pending reveal %d %s", res.Code, res.Body.String())
	}
	other := pairWeb(t, h)
	if res := webRequest(h, "POST", path, other, "", nil); res.Code != 404 {
		t.Fatalf("cross-session handle %d", res.Code)
	}
	if err = database.DeletePendingRequest(req.ID); err != nil {
		t.Fatal(err)
	}
	if res := webRequest(h, "POST", path, token, "", nil); res.Code != 404 && res.Code != 409 && res.Code != 410 {
		t.Fatalf("stale handle %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/events?limit=101", token, "", nil); res.Code != 400 {
		t.Fatalf("query bound %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/events?limit=1&limit=2", token, "", nil); res.Code != 400 {
		t.Fatalf("duplicate query %d", res.Code)
	}
}

func TestWebHTTPReadRoutesAndFlags(t *testing.T) {
	h := testWebHandler(t)
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err = database.LogEvent(&db.EventRecord{Command: "private-command", Decision: "SAFE", Source: "hook"}); err != nil {
		t.Fatal(err)
	}
	token := pairWeb(t, h)
	for _, tc := range []struct{ path, want string }{{"/api/v1/session", `"read_only":true`}, {"/api/v1/summary?range=1h", `"total":1`}, {"/api/v1/events/1", `"decision":"SAFE"`}, {"/api/v1/exports/events", `"schema_version":2`}, {"/api/v1/exports/stats", `"schema_version":2`}} {
		res := webRequest(h, "GET", tc.path, token, "", nil)
		if res.Code != 200 || !strings.Contains(res.Body.String(), tc.want) || strings.Contains(res.Body.String(), "private-command") || strings.Contains(res.Body.String(), token) {
			t.Fatalf("read %s: %d %s", tc.path, res.Code, res.Body.String())
		}
	}
	for _, p := range []string{"/api/v1/summary?bogus=1", "/api/v1/summary?from=2027-01-01T00:00:00Z", "/api/v1/events?before=0", "/api/v1/events?source=unrecognized", "/api/v1/events?range=1y", "/api/v1/status?x=y"} {
		if res := webRequest(h, "GET", p, token, "", nil); res.Code != 400 {
			t.Fatalf("invalid query %q -> %d", p, res.Code)
		}
	}
	if res := webRequest(h, "GET", "/api/v1/events/999999", token, "", nil); res.Code != 404 {
		t.Fatalf("missing detail %d", res.Code)
	}
	if res := webRequest(h, "POST", "/api/v1/events/1/reveal", token, `{"unexpected":true}`, nil); res.Code != 400 {
		t.Fatalf("unexpected body %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/session/logout", token, "", nil); res.Code != 405 || res.Header().Get("Allow") != "POST" {
		t.Fatalf("method %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/events/1/reveal", token, "", nil); res.Code != 405 {
		t.Fatalf("reveal GET %d", res.Code)
	}
}

func TestWebHTTPPendingPaginationAndChangedHandle(t *testing.T) {
	h := testWebHandler(t)
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	secret, err := db.EnsureSecret(config.SecretPath())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"echo first synthetic", "echo second synthetic"} {
		if _, err = manager.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, false, command), Command: command, Reason: "fixture", Source: "hook", ActionKind: "shell"}); err != nil {
			t.Fatal(err)
		}
	}
	token := pairWeb(t, h)
	first := webRequest(h, "GET", "/api/v1/pending?limit=1", token, "", nil)
	var a pendingPage
	if err = json.Unmarshal(first.Body.Bytes(), &a); err != nil || first.Code != 200 || len(a.Items) != 1 || a.NextCursor == "" {
		t.Fatalf("first page %d %v", first.Code, err)
	}
	second := webRequest(h, "GET", "/api/v1/pending?limit=1&cursor="+a.NextCursor, token, "", nil)
	var b pendingPage
	if err = json.Unmarshal(second.Body.Bytes(), &b); err != nil || second.Code != 200 || len(b.Items) != 1 || b.Items[0].Handle == a.Items[0].Handle || b.NextCursor != "" {
		t.Fatalf("second page %d %v", second.Code, err)
	}
	other := pairWeb(t, h)
	if res := webRequest(h, "GET", "/api/v1/pending?cursor="+a.NextCursor, other, "", nil); res.Code != 400 {
		t.Fatalf("cross-session cursor %d", res.Code)
	}
	path := "/api/v1/pending/" + a.Items[0].Handle
	if res := webRequest(h, "GET", path, token, "", nil); res.Code != 200 || strings.Contains(res.Body.String(), "echo first") || !strings.Contains(res.Body.String(), `"scopes"`) {
		t.Fatalf("metadata %d %s", res.Code, res.Body.String())
	}
	// Simulate a stale server-side handle snapshot, not an actual change to the signed DB.
	id, _ := tokenID(token)
	h.auth.mu.Lock()
	entry := h.auth.sessions[id].handles[a.Items[0].Handle]
	entry.tag = "superseded"
	h.auth.sessions[id].handles[a.Items[0].Handle] = entry
	h.auth.mu.Unlock()
	if res := webRequest(h, "POST", path+"/reveal", token, "", nil); res.Code != 409 {
		t.Fatalf("changed snapshot %d", res.Code)
	}
}

func TestWebHandlerRejectsInvalidBind(t *testing.T) {
	reader := monitor.NewReader("unused", "unused")
	for _, address := range []string{"0.0.0.0:1234", "localhost:1234", "[::1]:1234", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:001"} {
		if _, err := NewHandler(address, reader); err == nil {
			t.Fatalf("invalid bind accepted %s", address)
		}
	}
}

func TestWebEventPageWindowAndCursor(t *testing.T) {
	h := testWebHandler(t)
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for i := 0; i < 3; i++ {
		if err = database.LogEvent(&db.EventRecord{Command: "echo fixture", Decision: "SAFE", Source: "hook"}); err != nil {
			t.Fatal(err)
		}
	}
	token := pairWeb(t, h)
	first := webRequest(h, "GET", "/api/v1/events?range=24h&limit=2", token, "", nil)
	type page struct {
		db.ReadEventPage
		From  time.Time `json:"from"`
		Until time.Time `json:"until"`
	}
	var a, b page
	if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &a) != nil || len(a.Events) != 2 || a.NextBefore != a.Events[1].ID || a.Until.Sub(a.From) != 24*time.Hour {
		t.Fatalf("first page: %d %s", first.Code, first.Body.String())
	}
	if err = database.LogEvent(&db.EventRecord{Command: "echo new fixture", Decision: "SAFE", Source: "hook"}); err != nil {
		t.Fatal(err)
	}
	q := url.Values{"from": {a.From.Format(time.RFC3339Nano)}, "until": {a.Until.Format(time.RFC3339Nano)}, "before": {strconv.FormatInt(a.NextBefore, 10)}, "limit": {"2"}}
	second := webRequest(h, "GET", "/api/v1/events?"+q.Encode(), token, "", nil)
	if second.Code != 200 || json.Unmarshal(second.Body.Bytes(), &b) != nil || len(b.Events) != 1 || b.Events[0].ID >= a.NextBefore || !b.From.Equal(a.From) || !b.Until.Equal(a.Until) {
		t.Fatalf("second page: %d %s", second.Code, second.Body.String())
	}
}

func TestWebStatusContainsOnlyStaticIntegrationInventory(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	reader := monitor.NewReader(config.DBPath(), config.SecretPath()).WithInventory(func(_ context.Context, _ *config.Config) monitor.IntegrationInventory {
		inventory := monitor.UnknownInventory()
		inventory.Claude.State = "configured"
		inventory.Claude.Bash = true
		inventory.MCP.State = "configured"
		inventory.MCP.ProxyCount = 2
		return inventory
	})
	h, err := NewHandler(testHost, reader)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	token := pairWeb(t, h)
	res := webRequest(h, "GET", "/api/v1/status", token, "", nil)
	var status monitor.Status
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &status) != nil || status.Integrations.Claude.State != "configured" ||
		status.Integrations.LiveCertification != "unverified" || status.Integrations.MCP.ProxyCount != 2 || strings.Contains(res.Body.String(), token) {
		t.Fatalf("status: %d %s", res.Code, res.Body.String())
	}
	if _, err = os.Stat(config.DBPath()); !os.IsNotExist(err) {
		t.Fatalf("status created state: %v", err)
	}
}

func TestStaticAssetsAreExplicitlyServedWithSafeCaching(t *testing.T) {
	h := testWebHandler(t)
	for name, asset := range h.files {
		r := webRequest(h, "GET", "/"+name, "", "", nil)
		if r.Code != 200 || r.Header().Get(contentTypeHeader) != asset.contentType || !bytes.Equal(r.Body.Bytes(), asset.data) {
			t.Fatalf("asset %s invalid", name)
		}
		cache := r.Header().Get(cacheHeader)
		if asset.immutable && !strings.Contains(cache, "immutable") {
			t.Fatalf("asset %s not immutable", name)
		}
		if !asset.immutable && cache != "no-store" {
			t.Fatalf("asset %s cache %s", name, cache)
		}
	}
	if r := webRequest(h, "POST", "/", "", "", nil); r.Code != 405 {
		t.Fatalf("static POST %d", r.Code)
	}
	if r := webRequest(h, "GET", "/?ignored=1", "", "", nil); r.Code != 404 {
		t.Fatalf("static query %d", r.Code)
	}
	first := webRequest(h, "GET", "/", "", "", nil)
	second := webRequest(h, "GET", "/index.html", "", "", nil)
	if first.Header().Get("Content-Security-Policy") == second.Header().Get("Content-Security-Policy") {
		t.Fatal("static nonce reused")
	}
}
