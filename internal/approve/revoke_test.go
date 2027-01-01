package approve

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestVerifiedGrantRevocationSnapshotAndConsume(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenDB(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	key := make([]byte, 32)
	manager, err := NewManager(database, key)
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) db.Approval {
		t.Helper()
		decisionKey := core.AuthorizationKeyV2(key, true, name)
		if err := manager.CreateApproval(decisionKey, "APPROVAL", "once", ""); err != nil {
			t.Fatal(err)
		}
		rows, err := database.ListApprovals(100)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range rows {
			if a.DecisionKey == decisionKey {
				return a
			}
		}
		t.Fatal("missing grant")
		return db.Approval{}
	}
	a := create("stale")
	changed := a
	changed.Scope = "forever"
	if err := manager.RevokeGrant(ctx, changed); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("stale accepted: %v", err)
	}
	if err := manager.RevokeGrant(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := manager.RevokeGrant(ctx, a); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("repeat %v", err)
	}
	b := create("consume")
	if decision, err := manager.ConsumeApproval(b.DecisionKey, ""); err != nil || decision != core.DecisionApproval {
		t.Fatalf("consume %v %v", decision, err)
	}
	if err := manager.RevokeGrant(ctx, b); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("consumed revoked %v", err)
	}
	c := create("race")
	var wg sync.WaitGroup
	wg.Add(2)
	start := make(chan struct{})
	var revoked error
	var decision core.Decision
	var consumeErr error
	go func() { defer wg.Done(); <-start; revoked = manager.RevokeGrant(ctx, c) }()
	go func() { defer wg.Done(); <-start; decision, consumeErr = manager.ConsumeApproval(c.DecisionKey, "") }()
	close(start)
	wg.Wait()
	if consumeErr != nil {
		t.Fatal(consumeErr)
	}
	if revoked == nil && decision == core.DecisionApproval {
		t.Fatal("both revoke and consume won")
	}
	if revoked != nil && (!errors.Is(revoked, db.ErrGrantNotCurrent) || decision != core.DecisionApproval) {
		t.Fatalf("neither won: %v %v", revoked, decision)
	}
}

func TestVerifiedGrantStatusRejectsTamperedAndMalformedRecords(t *testing.T) {
	key := make([]byte, 32)
	now := time.Now().UTC().Truncate(time.Millisecond)
	created := now.Add(-time.Hour).Format(db.TimestampMillisFormat)
	expired := now.Add(-time.Minute).Format(db.TimestampMillisFormat)
	future := now.Add(time.Hour).Format(db.TimestampMillisFormat)
	consumed := now.Add(-time.Second).Format(db.TimestampMillisFormat)
	malformed := ""
	original := db.Approval{ID: "test", DecisionKey: core.AuthorizationKeyV2(key, false, "fixture"), Decision: "APPROVAL", Scope: "command", CreatedAt: created, ExpiresAt: &future, SignatureVersion: 2}
	for _, tc := range []struct {
		name   string
		change func(*db.Approval)
		want   string
	}{
		{"active", func(_ *db.Approval) {}, "active"},
		{"recorded", func(a *db.Approval) { a.PendingID = "pending" }, "recorded"},
		{"expired", func(a *db.Approval) { a.ExpiresAt = &expired }, "expired"},
		{"consumed", func(a *db.Approval) { a.ConsumedAt = &consumed }, "consumed"},
		{"malformed consumption", func(a *db.Approval) { a.ConsumedAt = &malformed }, ""},
		{"malformed expiry", func(a *db.Approval) { a.ExpiresAt = &malformed }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := original
			tc.change(&a)
			a.HMAC = signRecord(key, a)
			status, err := VerifiedGrantStatus(key, a, now)
			if status != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("status %q err %v", status, err)
			}
			a.Decision = "BLOCKED"
			if _, err := VerifiedGrantStatus(key, a, now); err == nil {
				t.Fatal("tampered grant verified")
			}
		})
	}
}

func TestRepairInvalidGrantIsSeparateAndAllowsFreshReview(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	database, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	key := make([]byte, 32)
	manager, err := NewManager(database, key)
	if err != nil {
		t.Fatal(err)
	}
	decisionKey := core.AuthorizationKeyV2(key, false, "repair fixture")
	if err := manager.CreateApproval(decisionKey, "APPROVAL", "forever", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := database.ListApprovals(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("history %+v %v", rows, err)
	}
	expected := rows[0]
	if err := manager.RepairInvalidGrant(ctx, expected); !errors.Is(err, db.ErrGrantStillValid) {
		t.Fatalf("valid grant repaired %v", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approvals SET hmac='damaged' WHERE id=?", expected.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ConsumeApproval(decisionKey, ""); err == nil {
		t.Fatal("tampered grant did not fail closed")
	}
	if err := manager.RevokeGrant(ctx, expected); err == nil {
		t.Fatal("ordinary revoke removed invalid grant")
	}
	stale := expected
	stale.Scope = "command"
	if err := manager.RepairInvalidGrant(ctx, stale); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("stale repair %v", err)
	}
	if err := manager.RepairInvalidGrant(ctx, expected); err != nil {
		t.Fatal(err)
	}
	if err := manager.RepairInvalidGrant(ctx, expected); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("replayed repair %v", err)
	}
	p, err := manager.QueueApprovalRequest(ctx, ApprovalRequest{DecisionKey: decisionKey, Command: "echo harmless", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := manager.RespondPending(ctx, p, core.DecisionApproval, "once", ResponseTUI, "strict"); err != nil || !receipt.Recorded {
		t.Fatalf("fresh review %+v %v", receipt, err)
	}
}
