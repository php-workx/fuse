package monitor

import (
	"context"
	"path/filepath"
	"testing"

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
