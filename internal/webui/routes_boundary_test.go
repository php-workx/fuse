package webui

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
)

func TestWebRoutesRejectInvalidQueriesMethodsAndBodies(t *testing.T) {
	h := testWebHandler(t)
	token := pairWeb(t, h)
	h.readOnly = false
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/v1/session?unknown=1", "", 400},
		{"GET", "/api/v1/events?range=1h&range=24h", "", 400},
		{"GET", "/api/v1/events?limit=", "", 400},
		{"GET", "/api/v1/events?before=-1", "", 400},
		{"GET", "/api/v1/events?limit=NaN", "", 400},
		{"GET", "/api/v1/summary?from=2027-01-01T00:00:00Z", "", 400},
		{"GET", "/api/v1/summary?from=bad&until=2027-01-01T00:00:00Z", "", 400},
		{"GET", "/api/v1/summary?from=2027-01-01T00:00:00Z&until=bad", "", 400},
		{"GET", "/api/v1/summary?from=2027-01-01T00:00:00Z&until=2027-01-02T00:00:00Z&range=1h", "", 400},
		{"GET", "/api/v1/grants/item", "", 404},
		{"GET", "/api/v1/stream", "", 503},
		{"POST", "/api/v1/session/pair", "", 400},
		{"POST", "/api/v1/session/pair", "[]", 400},
		{"POST", "/api/v1/session/pair", `{"code":`, 400},
		{"POST", "/api/v1/session/pair", `{"code":"invalid"`, 400},
		{"POST", "/api/v1/session/pair", `{"code":"invalid"} malformed`, 400},
		{"POST", "/api/v1/pending/item/response", `{"revision":"bad","decision":"approve","scope":"once"}`, 400},
		{"GET", "/api/v1/status", strings.Repeat("q", maxRequestBody+1), 413},
		{"GET", "/api/v1/status", "body", 400},
		{"GET", "/api/v1/session/logout", "", 405},
		{"POST", "/api/v1/summary", "", 405},
		{"GET", "/api/v1/summary?range=unknown", "", 400},
		{"GET", "/api/v1/exports/stats", "body", 400},
		{"POST", "/api/v1/events", "", 405},
		{"GET", "/api/v1/events?range=bad", "", 400},
		{"POST", "/api/v1/pending", "", 405},
		{"GET", "/api/v1/pending?extra=1", "", 400},
		{"GET", "/api/v1/pending?limit=101", "", 400},
		{"GET", "/api/v1/pending?cursor=unknown", "", 400},
		{"POST", "/api/v1/grants", "", 405},
		{"GET", "/api/v1/grants?extra=1", "", 400},
		{"GET", "/api/v1/grants?limit=0", "", 400},
		{"GET", "/api/v1/unknown", "", 404},
		{"GET", "/api/v1/unknown/item", "", 404},
		{"GET", "/api/v1/pending/no/such/action", "", 404},
		{"GET", "/api/v1/pending/item/unknown", "", 404},
		{"GET", "/api/v1/events/0", "", 400},
		{"POST", "/api/v1/events/1/reveal?extra=1", "", 400},
		{"GET", "/api/v1/events/1", "", 404},
		{"POST", "/api/v1/events/1/reveal", "", 404},
		{"GET", "/api/v1/pending/item/response", "", 405},
		{"POST", "/api/v1/pending/item/response?extra=1", "{}", 400},
		{"GET", "/api/v1/grants/item/revoke", "", 405},
	} {
		r := webRequest(h, tc.method, tc.path, token, tc.body, nil)
		if r.Code != tc.status {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, r.Code, tc.status)
		}
	}
	for _, route := range []string{"/api/v1/pending/item/response", "/api/v1/grants/item/revoke", "/api/v1/session/pair"} {
		r := webRequest(h, "POST", route, token, `{}`, func(req *http.Request) { req.Header.Set("Content-Type", "text/plain") })
		if r.Code != 400 {
			t.Fatalf("invalid media accepted %s %d", route, r.Code)
		}
		field := "revision"
		if route == "/api/v1/session/pair" {
			field = "code"
		}
		r = webRequest(h, "POST", route, token, `{"`+field+`":"`+strings.Repeat("x", maxRequestBody*2)+`"}`, func(req *http.Request) { req.ContentLength = -1 })
		if r.Code != 413 {
			t.Fatalf("unbounded chunked body %s %d", route, r.Code)
		}
	}
}

func TestWebReadRoutesReportCorruptExistingDatabaseWithoutLeakingPath(t *testing.T) {
	h := testWebHandler(t)
	token := pairWeb(t, h)
	path := config.DBPath()
	for _, route := range []string{"/api/v1/summary", "/api/v1/events", "/api/v1/pending", "/api/v1/grants", "/api/v1/exports/events", "/api/v1/exports/stats"} {
		r := webRequest(h, "GET", route, token, "", nil)
		if r.Code != 200 || strings.Contains(r.Body.String(), path) {
			t.Fatalf("missing state %s %d", route, r.Code)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/api/v1/events", "/api/v1/pending", "/api/v1/grants", "/api/v1/exports/events", "/api/v1/exports/stats", "/api/v1/events/1", "/api/v1/summary?range=1h", "/api/v1/events/1/reveal"} {
		method := "GET"
		if strings.HasSuffix(route, "/reveal") {
			method = "POST"
		}
		r := webRequest(h, method, route, token, "", nil)
		if r.Code != 503 || strings.Contains(r.Body.String(), path) || strings.Contains(r.Body.String(), "not a database") {
			t.Fatalf("corrupt state %s %d %s", route, r.Code, r.Body.String())
		}
	}
}
