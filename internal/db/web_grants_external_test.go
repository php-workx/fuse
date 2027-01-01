package db_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestVerifiedGrantReadAndRevokeExact(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	key, err := db.EnsureSecret(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := db.OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.GrantRows(ctx, 101); !errors.Is(err, db.ErrReadQuery) {
		t.Fatalf("invalid limit %v", err)
	}
	create := func(name, scope string) db.Approval {
		t.Helper()
		decisionKey := core.AuthorizationKeyV2(key, false, name)
		if err := manager.CreateApproval(decisionKey, "APPROVAL", scope, "private-session"); err != nil {
			t.Fatal(err)
		}
		rows, err := reader.GrantRows(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Grant.DecisionKey == decisionKey && !row.Oversized {
				return row.Grant
			}
		}
		t.Fatal("missing grant")
		return db.Approval{}
	}
	a := create("first", "command")
	if got, err := reader.GrantRow(ctx, a.ID); err != nil || got.Grant.HMAC != a.HMAC || got.Grant.ExpiresAt == nil {
		t.Fatalf("lookup %+v %v", got, err)
	}
	if _, err := reader.GrantRow(ctx, "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing row %v", err)
	}
	if err := writer.RevokeVerifiedGrant(ctx, a, nil); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("missing verifier %v", err)
	}
	expected := a
	expected.ExpiresAt = nil
	if err := manager.RevokeGrant(ctx, expected); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("stale expiry %v", err)
	}
	if err := manager.RevokeGrant(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := manager.RevokeGrant(ctx, a); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("missing grant revoke %v", err)
	}
	b := create("forever", "forever")
	if b.ExpiresAt != nil {
		t.Fatal("forever expiry")
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approvals SET hmac='invalid' WHERE id=?", b.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.RevokeGrant(ctx, b); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("changed signature %v", err)
	}
	// Simulate the TUI's unsigned snapshot: current signed columns are still
	// authenticated, so omitting the HMAC never authorizes a tampered record.
	b.HMAC = ""
	if err := manager.RevokeGrant(ctx, b); err == nil {
		t.Fatal("tampered grant deleted")
	}
	if _, err := reader.GrantRow(ctx, b.ID); err != nil {
		t.Fatalf("tampered grant was removed: %v", err)
	}
}

func TestGrantDisplayAndLocalRepairTransactions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	key, err := db.EnsureSecret(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	request, err := manager.QueueApprovalRequest(ctx, approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(key, false, "fixture"), Command: "echo harmless", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := manager.RespondPending(ctx, request, core.DecisionApproval, "forever", approve.ResponseWeb, "strict"); err != nil || !receipt.Recorded {
		t.Fatalf("response %+v %v", receipt, err)
	}
	reader, err := db.OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	rows, err := reader.GrantRows(ctx, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("grants %+v %v", rows, err)
	}
	grant := rows[0].Grant
	display, err := reader.GrantDisplay(ctx, grant.ID)
	if err != nil || approve.VerifiedGrantDisplay(key, grant, display) != nil {
		t.Fatalf("display %+v %v", display, err)
	}
	if err := manager.RepairInvalidGrant(ctx, grant); !errors.Is(err, db.ErrGrantStillValid) {
		t.Fatalf("repaired valid grant %v", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approval_display SET command=? WHERE grant_id=?", strings.Repeat("x", db.MaxGrantDisplayField+1), grant.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.GrantDisplay(ctx, grant.ID); !errors.Is(err, db.ErrReadQuery) {
		t.Fatalf("oversized display %v", err)
	}
	if _, err := raw.Exec("UPDATE approvals SET hmac='damaged' WHERE id=?", grant.ID); err != nil {
		t.Fatal(err)
	}
	grant.HMAC = ""
	if err := manager.RepairInvalidGrant(ctx, grant); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.GrantDisplay(ctx, grant.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("repair retained display %v", err)
	}
}

func TestGrantRecoveryRefusesCanceledOrChangedState(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	secret, err := db.EnsureSecret(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	key := core.AuthorizationKeyV2(secret, false, "repair fixture")
	if err := manager.CreateApproval(key, "APPROVAL", "forever", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := writer.ListApprovals(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("history %+v %v", rows, err)
	}
	grant := rows[0]
	if err := writer.RepairInvalidGrant(ctx, grant, nil); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatal(err)
	}
	if err := manager.RepairInvalidGrant(ctx, db.Approval{}); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := manager.RepairInvalidGrant(canceled, grant); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := manager.RevokeGrant(canceled, grant); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approvals SET hmac='damaged', consumed_at=created_at WHERE id=?", grant.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.RepairInvalidGrant(ctx, grant); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatal(err)
	}
	if err := manager.RevokeGrant(ctx, grant); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatal(err)
	}
	rows, err = writer.ListApprovals(10)
	if err != nil || len(rows) != 1 || rows[0].ConsumedAt == nil {
		t.Fatalf("consumed history changed %+v %v", rows, err)
	}
	if err := manager.RepairInvalidGrant(ctx, rows[0]); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatal(err)
	}
}

func TestLocalRevocationPreservesExactLongGrantIdentity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	secret, err := db.EnsureSecret(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := db.OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, length := range []int{1024, 1025} {
		session := strings.Repeat("s", length)
		key := core.AuthorizationKeyV2(secret, false, session)
		if err := manager.CreateApproval(key, "APPROVAL", "forever", session); err != nil {
			t.Fatal(err)
		}
		rows, err := writer.ListApprovals(10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("history %+v %v", rows, err)
		}
		grant := rows[0]
		if grant.SessionID != session {
			t.Fatal("local snapshot truncated")
		}
		projected, err := reader.GrantRow(ctx, grant.ID)
		if err != nil || projected.Oversized != (length > 1024) || len(projected.Grant.SessionID) != 1024 {
			t.Fatalf("bounded projection length %d oversized=%t err=%v", len(projected.Grant.SessionID), projected.Oversized, err)
		}
		if length > 1024 {
			if err := manager.RevokeGrant(ctx, projected.Grant); !errors.Is(err, db.ErrGrantNotCurrent) {
				t.Fatalf("truncated identity accepted: %v", err)
			}
		}
		changed := grant
		changed.SessionID += "!"
		if err := manager.RevokeGrant(ctx, changed); !errors.Is(err, db.ErrGrantNotCurrent) {
			t.Fatalf("changed identity accepted: %v", err)
		}
		if err := manager.RepairInvalidGrant(ctx, grant); !errors.Is(err, db.ErrGrantStillValid) {
			t.Fatalf("valid grant not retained by repair: %v", err)
		}
		if err := manager.RevokeGrant(ctx, grant); err != nil {
			t.Fatalf("exact grant of length %d could not be revoked: %v", length, err)
		}
		if _, err := reader.GrantRow(ctx, grant.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("revoked grant remains: %v", err)
		}
	}
}
