package webui

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestWebGrantHistoryAndConfirmedRevoke(t *testing.T) {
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
	decisionKey := core.AuthorizationKeyV2(key, false, "grant-fixture")
	if err := manager.CreateApproval(decisionKey, "APPROVAL", "command", "private-session"); err != nil {
		t.Fatal(err)
	}
	token := pairWeb(t, h)
	other := pairWeb(t, h)
	list := func(token string) grantItem {
		t.Helper()
		res := webRequest(h, "GET", "/api/v1/grants", token, "", nil)
		var page struct {
			Items []grantItem `json:"items"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != 200 || len(page.Items) != 1 {
			t.Fatalf("history %d %v %s", res.Code, err, res.Body.String())
		}
		if strings.Contains(res.Body.String(), decisionKey) || strings.Contains(res.Body.String(), "private-session") {
			t.Fatal("grant history leaked private identity")
		}
		return page.Items[0]
	}
	readonly := list(token)
	if readonly.Revision != "" {
		t.Fatal("read-only revision")
	}
	if res := webRequest(h, "POST", "/api/v1/grants/"+readonly.Handle+"/revoke", token, "{}", nil); res.Code != 403 {
		t.Fatalf("read-only action %d", res.Code)
	}
	h.readOnly = false
	item := list(token)
	foreign := list(other)
	if item.Handle == "" || item.Revision != "" || item.Handle == foreign.Handle || item.Reference == "" || item.Reference != foreign.Reference {
		t.Fatalf("invalid history handle %+v", item)
	}
	grantPath := "/api/v1/grants/" + item.Handle
	unrevealed, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	if res := webRequest(h, "POST", grantPath+"/revoke", token, `{"revision":"`+unrevealed+`","confirm":"revoke"}`, nil); res.Code != 409 {
		t.Fatalf("unrevealed grant %d", res.Code)
	}
	if res := webRequest(h, "POST", grantPath+"/reveal", other, "", nil); res.Code != 404 {
		t.Fatalf("foreign grant reveal %d", res.Code)
	}
	res := webRequest(h, "POST", grantPath+"/reveal", token, "", nil)
	var detail struct {
		Summary   grantItem `json:"summary"`
		Available bool      `json:"available"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || res.Code != 200 || detail.Available || detail.Summary.Revision == "" || detail.Summary.Reference != item.Reference {
		t.Fatalf("legacy detail %d %v %s", res.Code, err, res.Body.String())
	}
	item.Revision = detail.Summary.Revision
	path := grantPath + "/revoke"
	body := `{"revision":"` + item.Revision + `","confirm":"revoke"}`
	if res := webRequest(h, "POST", path, other, body, nil); res.Code != 404 {
		t.Fatalf("foreign handle %d", res.Code)
	}
	if res := webRequest(h, "POST", path, token, `{"revision":"`+item.Revision+`","confirm":"wrong"}`, nil); res.Code != 400 {
		t.Fatalf("missing confirmation %d", res.Code)
	}
	if res := webRequest(h, "POST", path, token, body, nil); res.Code != 200 || !strings.Contains(res.Body.String(), `"revoked":true`) {
		t.Fatalf("revoke %d %s", res.Code, res.Body.String())
	}
	if res := webRequest(h, "POST", path, token, body, nil); res.Code != 409 {
		t.Fatalf("replay %d", res.Code)
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 0 {
		t.Fatalf("grant not removed %+v %v", rows, err)
	}
}

func TestWebGrantRevealVerifiesOperationAndRefusesTamperedDisplay(t *testing.T) {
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
	decisionKey := core.AuthorizationKeyV2(key, false, "grant detail fixture")
	pending, err := manager.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: decisionKey, Command: "echo private-operation", Reason: "review", Cwd: "/private/location", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := manager.RespondPending(context.Background(), pending, core.DecisionApproval, "command", approve.ResponseWeb, "strict"); err != nil || !receipt.Recorded {
		t.Fatalf("response %+v %v", receipt, err)
	}
	token := pairWeb(t, h)
	list := webRequest(h, "GET", "/api/v1/grants", token, "", nil)
	var page struct {
		Items []grantItem `json:"items"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || strings.Contains(list.Body.String(), "private-operation") {
		t.Fatalf("history %d %v", list.Code, err)
	}
	item := page.Items[0]
	path := "/api/v1/grants/" + item.Handle
	type revealedGrant struct {
		Summary   grantItem `json:"summary"`
		Available bool      `json:"available"`
		Command   string    `json:"command"`
	}
	reveal := func() revealedGrant {
		t.Helper()
		res := webRequest(h, "POST", path+"/reveal", token, "", nil)
		var d revealedGrant
		if err := json.Unmarshal(res.Body.Bytes(), &d); err != nil || res.Code != 200 || !d.Available || d.Command != "echo private-operation" || d.Summary.Reference != item.Reference {
			t.Fatalf("reveal %d %v", res.Code, err)
		}
		return d
	}

	if readOnly := reveal(); readOnly.Summary.Revision != "" {
		t.Fatal("read-only revision")
	}
	h.readOnly = false
	first := reveal()
	second := reveal()
	if first.Summary.Revision == "" || second.Summary.Revision == "" || first.Summary.Revision == second.Summary.Revision {
		t.Fatal("revision not rotated")
	}
	body := func(revision string) string { return `{"revision":"` + revision + `","confirm":"revoke"}` }
	if res := webRequest(h, "POST", path+"/revoke", token, body(first.Summary.Revision), nil); res.Code != 409 {
		t.Fatalf("stale revision accepted %d", res.Code)
	}
	raw, err := sql.Open("sqlite", config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approval_display SET command='echo tampered'"); err != nil {
		t.Fatal(err)
	}
	if res := webRequest(h, "POST", path+"/reveal", token, "", nil); res.Code != 503 || strings.Contains(res.Body.String(), "tampered") {
		t.Fatalf("tampered reveal %d", res.Code)
	}
	if res := webRequest(h, "POST", path+"/revoke", token, body(second.Summary.Revision), nil); res.Code != 409 {
		t.Fatalf("previous revision was not retired %d", res.Code)
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 1 {
		t.Fatalf("unexpected revoke %+v %v", rows, err)
	}
}

func TestWebGrantHandleExpiresAndFreshRevealIsRequired(t *testing.T) {
	h := testWebHandler(t)
	var wall atomic.Int64
	wall.Store(time.Now().UnixNano())
	h.auth.mu.Lock()
	h.auth.now = func() time.Time { return time.Unix(0, wall.Load()) }
	h.auth.mu.Unlock()
	writer, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	key, err := db.EnsureSecret(config.SecretPath())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.CreateApproval(core.AuthorizationKeyV2(key, false, "fixture"), "APPROVAL", "forever", ""); err != nil {
		t.Fatal(err)
	}
	token := pairWeb(t, h)
	h.readOnly = false
	get := func() grantItem {
		t.Helper()
		res := webRequest(h, "GET", "/api/v1/grants", token, "", nil)
		var page struct {
			Items []grantItem `json:"items"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || len(page.Items) != 1 {
			t.Fatalf("history %d %v", res.Code, err)
		}
		res = webRequest(h, "POST", "/api/v1/grants/"+page.Items[0].Handle+"/reveal", token, "", nil)
		var detail struct {
			Summary grantItem `json:"summary"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || detail.Summary.Revision == "" {
			t.Fatalf("reveal %d %v", res.Code, err)
		}
		return detail.Summary
	}
	old := get()
	wall.Add(int64(grantHandleTTL))
	revoke := func(item grantItem) int {
		return webRequest(h, "POST", "/api/v1/grants/"+item.Handle+"/revoke", token, `{"revision":"`+item.Revision+`","confirm":"revoke"}`, nil).Code
	}
	if code := revoke(old); code != 409 {
		t.Fatalf("expired revision %d", code)
	}
	fresh := get()
	if fresh.Handle == old.Handle || fresh.Reference != old.Reference {
		t.Fatal("handle not rotated or reference changed")
	}
	if code := revoke(fresh); code != 200 {
		t.Fatalf("fresh revision %d", code)
	}
}
