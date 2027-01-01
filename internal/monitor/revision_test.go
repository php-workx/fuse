package monitor

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestRevisionTracksSeparateWriterAndPruning(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	secretPath := filepath.Join(dir, "secret.key")
	reader := NewReader(path, secretPath)
	missing, err := reader.Revision(ctx)
	if err != nil || missing.Database != "missing" {
		t.Fatalf("missing %+v %v", missing, err)
	}
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	ready, err := reader.Revision(ctx)
	if err != nil || ready.Database != "ready" || ready.SameDatabase(missing) {
		t.Fatalf("database recovery %+v %v", ready, err)
	}
	if err = writer.LogEvent(&db.EventRecord{Command: "private synthetic", Source: "hook", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	events, err := reader.Revision(ctx)
	if err != nil || !events.SameDatabase(ready) || events.Events == ready.Events {
		t.Fatalf("append %+v %v", events, err)
	}
	secret, err := db.EnsureSecret(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := approve.NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := mgr.QueueApprovalRequest(ctx, approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, true, "benign"), Command: "echo private fixture", Reason: "fixture", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	revision, err := reader.Revision(ctx)
	if err != nil || revision.Pending == events.Pending || revision.VerifiedPending != 1 {
		t.Fatalf("pending %+v %v", revision, err)
	}
	if err = writer.DeletePendingRequest(pending.ID); err != nil {
		t.Fatal(err)
	}
	if err = writer.LogEvent(&db.EventRecord{Command: "second", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	beforePrune, err := reader.Revision(ctx)
	if err != nil || beforePrune.VerifiedPending != 0 || beforePrune.Pending == revision.Pending {
		t.Fatal("pending resolution not observed")
	}
	if _, err = writer.PruneEvents(1); err != nil {
		t.Fatal(err)
	}
	after, err := reader.Revision(ctx)
	if err != nil || after.Events == beforePrune.Events || after.Events.Last != beforePrune.Events.Last {
		t.Fatal("pruning not observed")
	}
}

func TestRevisionFingerprintDetectsExpiryTamperAndKeyLoss(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	keyPath := filepath.Join(dir, "key")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	secret, err := db.EnsureSecret(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	makePending := func(ctx context.Context, name string) db.PendingRequest {
		t.Helper()
		p, err := manager.QueueApprovalRequest(ctx, approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, true, name), Command: "echo " + name, Source: "hook", ActionKind: "shell"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	expired := makePending(short, "expires")
	tampered := makePending(ctx, "tampered")
	reader := NewReader(path, keyPath)
	initial, err := reader.Revision(ctx)
	if err != nil || initial.VerifiedPending != 2 {
		t.Fatalf("initial %+v %v", initial, err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE pending_requests SET command='changed' WHERE id=?", tampered.ID); err != nil {
		t.Fatal(err)
	}
	changed, err := reader.Revision(ctx)
	if err != nil || changed.VerifiedPending != 1 || changed.Pending == initial.Pending {
		t.Fatalf("tamper %+v %v", changed, err)
	}
	<-short.Done()
	after, err := reader.Revision(ctx)
	if err != nil || after.VerifiedPending != 0 || after.Pending == changed.Pending {
		t.Fatalf("expiry %+v %v", after, err)
	}
	page, err := reader.Pending(ctx, PendingQuery{})
	if err != nil || len(page.Items) != 0 || page.Rejected != 1 {
		t.Fatalf("expired vs rejected %+v %v", page, err)
	}
	if _, err := reader.RevealPending(ctx, expired.ID); err == nil {
		t.Fatal("expired request revealed")
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	lost, err := reader.Revision(ctx)
	if err != nil || lost.VerifiedPending != 0 || lost.Pending == after.Pending {
		t.Fatalf("key loss %+v %v", lost, err)
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatal("key recreated")
	}
}
