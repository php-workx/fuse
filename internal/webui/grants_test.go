package webui

import (
	"encoding/json"
	"strings"
	"testing"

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
	if item.Handle == "" || item.Revision == "" || item.Handle == foreign.Handle || item.Revision == foreign.Revision {
		t.Fatalf("invalid handle %+v", item)
	}
	path := "/api/v1/grants/" + item.Handle + "/revoke"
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
