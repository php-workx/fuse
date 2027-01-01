package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestWebVerifiedPendingAndGrantHandlesBoundLongLivedSessions(t *testing.T) {
	h := testWebHandler(t)
	writer, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	secret, err := db.EnsureSecret(config.SecretPath())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	token := pairWeb(t, h)
	// Create synthetic signed rows, not fake handles: each new newest grant page
	// and pending cursor may introduce additional handles in a long-lived session.
	for i := 0; i <= maxHandles; i++ {
		name := fmt.Sprintf("synthetic-%d", i)
		key := core.AuthorizationKeyV2(secret, false, name)
		if err := manager.CreateApproval(key, "APPROVAL", "forever", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, true, name), Command: "echo " + name, Source: "hook", ActionKind: "shell"}); err != nil {
			t.Fatal(err)
		}
		if (i+1)%100 == 0 {
			if res := webRequest(h, "GET", "/api/v1/grants?limit=100", token, "", nil); res.Code != 200 {
				t.Fatalf("history at %d: %d", i, res.Code)
			}
		}
	}
	if res := webRequest(h, "GET", "/api/v1/grants?limit=100", token, "", nil); res.Code != 429 {
		t.Fatalf("grant handle cap: %d", res.Code)
	}
	cursor := ""
	for i := 0; i < maxHandles/100; i++ {
		path := "/api/v1/pending?limit=100"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		res := webRequest(h, "GET", path, token, "", nil)
		var page pendingPage
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != 200 || len(page.Items) != 100 || page.NextCursor == "" {
			t.Fatalf("pending page %d: %d %v", i, res.Code, err)
		}
		cursor = page.NextCursor
	}
	if res := webRequest(h, "GET", "/api/v1/pending?limit=100&cursor="+cursor, token, "", nil); res.Code != 429 {
		t.Fatalf("pending handle cap: %d", res.Code)
	}
	other := pairWeb(t, h)
	if res := webRequest(h, "GET", "/api/v1/grants?limit=100", other, "", nil); res.Code != 200 {
		t.Fatalf("other session inherited cap: %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/pending?limit=100&cursor="+cursor, other, "", nil); res.Code != 400 {
		t.Fatalf("foreign cursor accepted: %d", res.Code)
	}
	if res := webRequest(h, "GET", "/api/v1/pending?limit=100", other, "", nil); res.Code != 200 {
		t.Fatalf("other session inherited cap: %d", res.Code)
	}
}
