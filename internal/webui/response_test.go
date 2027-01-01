package webui

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestWebSignedResponseRequiresExplicitCurrentReveal(t *testing.T) {
	h := testWebHandler(t)
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	key, err := db.EnsureSecret(config.SecretPath())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(database, key)
	if err != nil {
		t.Fatal(err)
	}
	req, err := manager.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(key, true, "fixture"), Command: "echo harmless", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	token := pairWeb(t, h)
	other := pairWeb(t, h)
	queue := func(token string) string {
		t.Helper()
		res := webRequest(h, "GET", "/api/v1/pending", token, "", nil)
		var page pendingPage
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != 200 || len(page.Items) != 1 {
			t.Fatalf("queue %d %v %s", res.Code, err, res.Body.String())
		}
		return "/api/v1/pending/" + page.Items[0].Handle
	}
	path, foreignPath := queue(token), queue(other)
	body := func(revision, decision, scope string) string {
		return `{"revision":"` + revision + `","decision":"` + decision + `","scope":"` + scope + `"}`
	}
	if res := webRequest(h, "POST", path+"/response", token, body("fake", "approve", "once"), nil); res.Code != 403 {
		t.Fatalf("read-only %d", res.Code)
	}
	h.readOnly = false
	reveal := func(path, token string) string {
		t.Helper()
		res := webRequest(h, "POST", path+"/reveal", token, "", nil)
		var value struct {
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &value); err != nil || res.Code != 200 || value.Revision == "" {
			t.Fatalf("reveal %d %v %s", res.Code, err, res.Body.String())
		}
		for _, v := range []string{req.ID, req.HMAC, req.DecisionKey} {
			if strings.Contains(res.Body.String(), v) {
				t.Fatal("reveal leaked private identity")
			}
		}
		return value.Revision
	}
	if res := webRequest(h, "GET", path, token, "", nil); res.Code != 200 || strings.Contains(res.Body.String(), `"revision"`) {
		t.Fatalf("GET issued revision: %d %s", res.Code, res.Body.String())
	}
	unrevealed, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	if res := webRequest(h, "POST", path+"/response", token, body(unrevealed, "approve", "once"), nil); res.Code != 409 {
		t.Fatalf("unrevealed %d", res.Code)
	}
	old := reveal(path, token)
	revision := reveal(path, token)
	foreign := reveal(foreignPath, other)
	if old == revision || foreign == revision {
		t.Fatal("reused revision")
	}
	for _, tc := range []struct {
		path, token, body string
		status            int
	}{
		{path, token, body(old, "approve", "once"), 409},
		{foreignPath, other, body(revision, "approve", "once"), 409},
		{path, token, body(revision, "approve", "forever"), 403},
		{path, token, body(revision, "deny", "forever"), 400},
		{path, token, `{"revision":"` + revision + `","decision":"deny","decision":"approve","scope":"once"}`, 400},
		{path, token, body(revision, "approve", "once") + " {}", 400},
		{path, token, `{"revision":"` + revision + `","decision":"approve","scope":null}`, 400},
		{path, token, `{"revision":"` + revision + `","decision":"approve","scope":"once","command":"echo arbitrary"}`, 400},
		{path, token, strings.Repeat("x", maxRequestBody+1), 413},
	} {
		if res := webRequest(h, "POST", tc.path+"/response", tc.token, tc.body, nil); res.Code != tc.status {
			t.Fatalf("bad response %d want %d %s", res.Code, tc.status, res.Body.String())
		}
	}
	revision = reveal(path, token)
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, call := range []struct{ path, token, revision string }{{path, token, revision}, {foreignPath, other, foreign}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := webRequest(h, "POST", call.path+"/response", call.token, body(call.revision, "approve", "once"), nil)
			codes <- res.Code
		}()
	}
	wg.Wait()
	close(codes)
	wins := 0
	for code := range codes {
		if code == 200 {
			wins++
		} else if code != 409 {
			t.Fatalf("loser %d", code)
		}
	}
	if wins != 1 {
		t.Fatalf("wins %d", wins)
	}
	if res := webRequest(h, "POST", path+"/response", token, body(revision, "approve", "once"), nil); res.Code != 409 {
		t.Fatalf("replay %d", res.Code)
	}
	grants, err := database.ListApprovals(10)
	if err != nil || len(grants) != 1 || grants[0].Scope != "once" {
		t.Fatalf("grant list %+v %v", grants, err)
	}
}
