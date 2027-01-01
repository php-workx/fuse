package db_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestWebRevisionBoundsWithRealSignedPendingAndRetention(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader, err := db.OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := reader.Revision(ctx)
	if err != nil || got.Events.First != 0 || got.Events.Last != 0 || got.PendingTotal != 0 || len(got.PendingRows) != 0 {
		t.Fatalf("empty revision %+v %v", got, err)
	}
	secret, err := db.EnsureSecret(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 101 {
		cmd := fmt.Sprintf("echo inert fixture %d", i)
		_, err := manager.QueueApprovalRequest(ctx, approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, true, cmd), Command: cmd, Source: "hook", ActionKind: "shell"})
		if err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := writer.LogEvent(&db.EventRecord{Command: "echo harmless", Decision: "SAFE", Source: "hook"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err = reader.Revision(ctx)
	if err != nil || got.PendingTotal != 101 || len(got.PendingRows) != 100 || got.PendingFirst != got.PendingRows[0].Position || got.PendingLast <= got.PendingRows[99].Position || got.Events.Last <= got.Events.First {
		t.Fatalf("bound snapshot %+v %v", got, err)
	}
	if err := writer.DeletePendingRequest(got.PendingRows[0].Request.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.PruneEvents(1); err != nil {
		t.Fatal(err)
	}
	next, err := reader.Revision(ctx)
	if err != nil || next.PendingTotal != 100 || next.PendingFirst <= got.PendingFirst || next.PendingLast != got.PendingLast || next.Events.First != got.Events.Last || next.Events.Last != got.Events.Last {
		t.Fatalf("retention snapshot %+v %v", next, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := reader.Revision(canceled); err == nil {
		t.Fatal("canceled revision succeeded")
	}
}
