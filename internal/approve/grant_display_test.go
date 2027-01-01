package approve

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestSignedGrantDisplaySurvivesActivationAndRejectsTamper(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	key := make([]byte, 32)
	manager, err := NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	decisionKey := core.AuthorizationKeyV2(key, false, "display fixture")
	pending, err := manager.QueueApprovalRequest(ctx, ApprovalRequest{DecisionKey: decisionKey, Command: "echo harmless fixture", Reason: "review", Cwd: "/tmp/fixture", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := manager.RespondPending(ctx, pending, core.DecisionApproval, "command", ResponseWeb, "strict"); err != nil || !receipt.Recorded {
		t.Fatalf("response %+v %v", receipt, err)
	}
	reader, err := db.OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	grants, err := reader.GrantRows(ctx, 10)
	if err != nil || len(grants) != 1 {
		t.Fatalf("grants %+v %v", grants, err)
	}
	grant := grants[0].Grant
	display, err := reader.GrantDisplay(ctx, grant.ID)
	if err != nil || display.Command != pending.Command || display.Cwd != pending.Cwd {
		t.Fatalf("display %+v %v", display, err)
	}
	if err := VerifiedGrantDisplay(key, grant, display); err != nil {
		t.Fatal(err)
	}
	if decision, err := manager.ConsumePendingApproval(ctx, decisionKey, "", pending.ID); err != nil || decision != core.DecisionApproval {
		t.Fatalf("claim %v %v", decision, err)
	}
	active, err := reader.GrantRow(ctx, grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if active.Grant.PendingID != "" || active.Grant.HMAC == grant.HMAC {
		t.Fatal("grant activation did not re-sign")
	}
	if err := VerifiedGrantDisplay(key, active.Grant, display); err != nil {
		t.Fatalf("activated display failed: %v", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approval_display SET command='echo tampered' WHERE grant_id=?", grant.ID); err != nil {
		t.Fatal(err)
	}
	tampered, err := reader.GrantDisplay(ctx, grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifiedGrantDisplay(key, active.Grant, tampered); err == nil {
		t.Fatal("tampered text verified")
	}
	if err := manager.RevokeGrant(ctx, active.Grant); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.GrantDisplay(ctx, grant.ID); err == nil {
		t.Fatal("revocation retained display")
	}
}

func TestGrantDisplayInsertFailureRollsBackPendingAndGrant(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	key := make([]byte, 32)
	manager, err := NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := manager.QueueApprovalRequest(ctx, ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(key, true, "fixture"), Command: "echo harmless", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER reject_display BEFORE INSERT ON approval_display BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	if receipt, err := manager.RespondPending(ctx, pending, core.DecisionApproval, "once", ResponseWeb, "strict"); err == nil || receipt.Recorded {
		t.Fatalf("partial commit %+v %v", receipt, err)
	}
	reader, err := db.OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.PendingRow(ctx, pending.ID); err != nil {
		t.Fatalf("pending lost: %v", err)
	}
	grants, err := reader.GrantRows(ctx, 10)
	if err != nil || len(grants) != 0 {
		t.Fatalf("grant persisted %+v %v", grants, err)
	}
	if _, err := raw.Exec("DROP TRIGGER reject_display"); err != nil {
		t.Fatal(err)
	}
	if receipt, err := manager.RespondPending(ctx, pending, core.DecisionApproval, "once", ResponseWeb, "strict"); err != nil || !receipt.Recorded {
		t.Fatalf("retry after explicit repair %+v %v", receipt, err)
	}
}

func TestSchemaV10PreservesV9SignedGrantsWithoutInventingDisplay(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	manager, err := NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	decisionKey := core.AuthorizationKeyV2(key, false, "old grant")
	if err := manager.CreateApproval(decisionKey, "APPROVAL", "forever", ""); err != nil {
		t.Fatal(err)
	}
	previous, err := writer.ListApprovals(10)
	if err != nil || len(previous) != 1 {
		t.Fatalf("history %+v %v", previous, err)
	}
	_ = writer.Close()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("DROP TABLE approval_display; UPDATE schema_meta SET value='9' WHERE key='version'"); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	if reader, err := db.OpenReadDB(ctx, path); !errors.Is(err, db.ErrReadSchema) {
		if reader != nil {
			_ = reader.Close()
		}
		t.Fatalf("v9 browser read migrated %v", err)
	}
	if dbWriter, err := db.OpenExistingWriter(ctx, path); !errors.Is(err, db.ErrReadSchema) {
		if dbWriter != nil {
			_ = dbWriter.Close()
		}
		t.Fatalf("v9 browser write migrated %v", err)
	}
	writer, err = db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if version, err := writer.SchemaVersion(); err != nil || version != "10" {
		t.Fatalf("migration %s %v", version, err)
	}
	reader, err := db.OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	row, err := reader.GrantRow(ctx, previous[0].ID)
	if err != nil || !verifyRecord(key, row.Grant) {
		t.Fatalf("v9 grant changed: %v", err)
	}
	if _, err := reader.GrantDisplay(ctx, row.Grant.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("legacy display invented %v", err)
	}
	manager, err = NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	if decision, err := manager.ConsumeApproval(decisionKey, ""); err != nil || decision != core.DecisionApproval {
		t.Fatalf("legacy grant invalidated %v %v", decision, err)
	}
}
