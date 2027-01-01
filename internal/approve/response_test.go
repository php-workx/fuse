package approve

import (
	"context"
	"sync"
	"testing"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func responseFixture(t *testing.T, m *Manager, once bool, session string) db.PendingRequest {
	t.Helper()
	p, err := m.QueueApprovalRequest(context.Background(), ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(testSecret(), once, "synthetic response"), Command: "echo harmless", Reason: "fixture", Source: "hook", ActionKind: "shell", SessionID: session})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRespondPendingWebOnceAndRecordedOrigin(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	p := responseFixture(t, m, true, "session")
	receipt, err := m.RespondPending(context.Background(), p, core.DecisionApproval, "once", ResponseWeb, "strict")
	if err != nil || !receipt.Recorded || !receipt.Audited {
		t.Fatalf("receipt %+v %v", receipt, err)
	}
	if _, err = m.RespondPending(context.Background(), p, core.DecisionApproval, "once", ResponseWeb, "strict"); err == nil {
		t.Fatal("duplicate response succeeded")
	}
	rows, err := database.ListApprovals(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("grants %+v %v", rows, err)
	}
	events, err := database.ListEvents(&db.EventFilter{Limit: 10})
	if err != nil || len(events) != 1 || events[0].Source != "web" || events[0].UserResponse != "approved_via_web (scope: once)" || events[0].Metadata != db.ApprovalActionMetadata("shell") {
		t.Fatalf("audit %+v %v", events, err)
	}
	if got, err := m.ConsumePendingApproval(context.Background(), p.DecisionKey, p.SessionID, p.ID); err != nil || got != core.DecisionApproval {
		t.Fatalf("claim %s %v", got, err)
	}
	if got, err := m.ConsumePendingApproval(context.Background(), p.DecisionKey, p.SessionID, p.ID); err != nil || got != "" {
		t.Fatalf("replayed claim %s %v", got, err)
	}
}

func TestRespondPendingWebRejectsInvalidScopeAndTamper(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	p := responseFixture(t, m, true, "session")
	for _, tc := range []struct {
		decision core.Decision
		scope    string
		origin   ResponseOrigin
		pending  db.PendingRequest
	}{
		{core.DecisionApproval, "forever", ResponseWeb, p},
		{core.DecisionBlocked, "session", ResponseWeb, p},
		{core.DecisionApproval, "once", ResponseOrigin("other"), p},
		{core.DecisionSafe, "once", ResponseWeb, p},
	} {
		if receipt, err := m.RespondPending(context.Background(), tc.pending, tc.decision, tc.scope, tc.origin, "strict"); err == nil || receipt.Recorded {
			t.Fatalf("invalid accepted %+v %+v", tc, receipt)
		}
	}
	tampered := p
	tampered.Command = "echo altered"
	if _, err := m.RespondPending(context.Background(), tampered, core.DecisionApproval, "once", ResponseWeb, "strict"); err == nil {
		t.Fatal("tampered accepted")
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected grant %+v %v", rows, err)
	}
}

func TestRespondPendingCompetingTUIAndWebOnlyOneWins(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	p := responseFixture(t, m, true, "session")
	start := make(chan struct{})
	results := make(chan ResponseReceipt, 2)
	var wg sync.WaitGroup
	for _, origin := range []ResponseOrigin{ResponseWeb, ResponseTUI} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			receipt, _ := m.RespondPending(context.Background(), p, core.DecisionBlocked, "once", origin, "strict")
			results <- receipt
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	count := 0
	for result := range results {
		if result.Recorded {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("recorded %d responses", count)
	}
	grants, err := database.ListApprovals(10)
	if err != nil || len(grants) != 1 || grants[0].Decision != "BLOCKED" {
		t.Fatalf("grants %+v %v", grants, err)
	}
	events, err := database.ListEvents(&db.EventFilter{Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("audit %+v %v", events, err)
	}
}

func TestRespondPendingAuditFailureIsKnownCommit(t *testing.T) {
	m, database, raw := c1ManagerDB(t)
	p := responseFixture(t, m, false, "session")
	if _, err := raw.Exec("DROP TABLE events"); err != nil {
		t.Fatal(err)
	}
	receipt, err := m.RespondPending(context.Background(), p, core.DecisionApproval, "command", ResponseWeb, "strict")
	if err != nil || !receipt.Recorded || receipt.Audited {
		t.Fatalf("receipt %+v %v", receipt, err)
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 1 {
		t.Fatalf("committed grants %+v %v", rows, err)
	}
	if _, err = m.RespondPending(context.Background(), p, core.DecisionApproval, "command", ResponseWeb, "strict"); err == nil {
		t.Fatal("audit failure allowed retry")
	}
}

func TestRespondPendingCanceledAndChangedSignedSnapshot(t *testing.T) {
	m, database, raw := c1ManagerDB(t)
	p := responseFixture(t, m, true, "session")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if receipt, err := m.RespondPending(ctx, p, core.DecisionApproval, "once", ResponseWeb, "strict"); err == nil || receipt.Recorded {
		t.Fatalf("canceled response %+v %v", receipt, err)
	}
	changed := p
	changed.Reason = "different signed fixture"
	changed.HMAC = signPending(testSecret(), changed)
	if _, err := raw.Exec("UPDATE pending_requests SET reason=?,hmac=? WHERE id=?", changed.Reason, changed.HMAC, p.ID); err != nil {
		t.Fatal(err)
	}
	if receipt, err := m.RespondPending(context.Background(), p, core.DecisionApproval, "once", ResponseWeb, "strict"); err == nil || receipt.Recorded {
		t.Fatalf("old response %+v %v", receipt, err)
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected grants %+v %v", rows, err)
	}
	if receipt, err := m.RespondPending(context.Background(), changed, core.DecisionBlocked, "once", ResponseWeb, "strict"); err != nil || !receipt.Recorded {
		t.Fatalf("fresh denial %+v %v", receipt, err)
	}
}
