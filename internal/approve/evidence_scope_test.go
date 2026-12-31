package approve

import (
	"context"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/db"

	"github.com/php-workx/fuse/internal/core"
)

func TestIncompleteApprovalCannotBeReusable(t *testing.T) {
	m := setupTestManager(t)
	for _, scope := range []string{"command", "session", "forever"} {
		t.Run(scope, func(t *testing.T) {
			if err := m.CreateApproval("unverified:v1:fixture-key", string(core.DecisionApproval), scope, "session"); err == nil {
				t.Fatalf("created reusable approval for unverified analysis with %s scope", scope)
			}
		})
	}
}

func TestUnverifiedApprovalConsumedOnce(t *testing.T) {
	m := setupTestManager(t)
	key := core.ScopedApprovalKey("old-key", "fixture", "workspace", "hook", "session")
	if err := m.CreateApproval(key, string(core.DecisionApproval), "once", "session"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []core.Decision{core.DecisionApproval, ""} {
		got, err := m.ConsumeApproval(key, "session")
		if err != nil || got != want {
			t.Fatalf("consume %q, %v; want %q", got, err, want)
		}
	}
	// An already-approved interactive invocation must not leave a second grant.
	got, err := m.resolveApproval(ApprovalRequest{DecisionKey: key, SessionID: "session"}, approvalResult{decision: core.DecisionApproval, scope: "once"}, nil)
	if err != nil || got != core.DecisionApproval {
		t.Fatalf("interactive result %q %v", got, err)
	}
	got, err = m.ConsumeApproval(key, "session")
	if err != nil || got != "" {
		t.Fatalf("interactive approval left reusable record %q %v", got, err)
	}
}

func TestCanceledScopedRequestDoesNotConsumeApproval(t *testing.T) {
	m := setupTestManager(t)
	key := core.ScopedApprovalKey("old", "fixture", "workspace", "hook", "session")
	if err := m.CreateApproval(key, string(core.DecisionApproval), "once", "session"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := m.RequestApproval(ctx, ApprovalRequest{DecisionKey: key, SessionID: "session"}); got != core.DecisionBlocked || err == nil {
		t.Fatalf("canceled request: %q %v", got, err)
	}
	if got, err := m.ConsumeApproval(key, "session"); got != core.DecisionApproval || err != nil {
		t.Fatalf("approval consumed by canceled request: %q %v", got, err)
	}
}

func TestScopedApprovalRejectsBroadStoredRecord(t *testing.T) {
	m := setupTestManager(t)
	key := core.ScopedApprovalKey("old", "fixture", "workspace", "hook", "session")
	const id = "existing-record"
	record := db.Approval{ID: id, DecisionKey: key, Decision: string(core.DecisionApproval), Scope: "forever", SessionID: "session", SignatureVersion: approvalSignatureVersion, CreatedAt: time.Now().UTC().Format(db.TimestampMillisFormat)}
	record.HMAC = signRecord(m.secret, record)
	if err := m.db.CreateApprovalRecord(record, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := m.ConsumeApproval(key, "session"); got != "" || err == nil {
		t.Fatalf("accepted broad scoped record: %q %v", got, err)
	}
}
