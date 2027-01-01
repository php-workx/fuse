package monitor

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestMonitorRespondOnlyExactCompletePending(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, secretPath := filepath.Join(dir, "state.db"), filepath.Join(dir, "secret.key")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	secret, err := db.EnsureSecret(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	queue := func(cmd string) db.PendingRequest {
		t.Helper()
		p, err := manager.QueueApprovalRequest(ctx, approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, true, "synthetic", cmd), Command: cmd, Source: "hook", ActionKind: "shell", Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	reader := NewReader(path, secretPath)
	p := queue("echo ordinary\x00 trailing")
	q := queue("echo token=private-fixture")
	if receipt, err := reader.RespondPending(ctx, p.ID, q.HMAC, core.DecisionApproval, "once"); !errors.Is(err, db.ErrPendingNotCurrent) || receipt.Recorded {
		t.Fatalf("stale accepted: %+v %v", receipt, err)
	}
	if receipt, err := reader.RespondPending(ctx, q.ID, q.HMAC, core.DecisionApproval, "once"); !errors.Is(err, approve.ErrResponseInvalid) || receipt.Recorded {
		t.Fatalf("redacted accepted: %+v %v", receipt, err)
	}
	if receipt, err := reader.RespondPending(ctx, p.ID, p.HMAC, core.DecisionApproval, "forever"); !errors.Is(err, approve.ErrResponseInvalid) || receipt.Recorded {
		t.Fatalf("scope accepted: %+v %v", receipt, err)
	}
	if receipt, err := reader.RespondPending(ctx, p.ID, p.HMAC, core.DecisionApproval, "once"); err != nil || !receipt.Recorded || !receipt.Audited {
		t.Fatalf("valid failed: %+v %v", receipt, err)
	}
	if receipt, err := reader.RespondPending(ctx, p.ID, p.HMAC, core.DecisionApproval, "once"); err == nil || receipt.Recorded {
		t.Fatalf("replayed: %+v %v", receipt, err)
	}
	if receipt, err := reader.RespondPending(ctx, q.ID, q.HMAC, core.DecisionBlocked, "once"); err != nil || !receipt.Recorded {
		t.Fatalf("deny failed: %+v %v", receipt, err)
	}
}
