package approve

// Approval integrity regressions from Track C1.
import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func c1ManagerDB(t *testing.T) (*Manager, *db.DB, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "approval-c1.db")
	database, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	raw, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	mgr, err := NewManager(database, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	return mgr, database, raw
}

func TestIntegrity_ImmutableApprovalFieldsAreAuthenticated(t *testing.T) {
	// Only the temporary database is edited. The signing key is never changed.
	for _, tc := range []struct {
		name, decision, scope, session, update, useSession string
		value                                              any
	}{
		{name: "deny changed to allow", decision: "BLOCKED", scope: "command", session: "A", update: "UPDATE approvals SET decision=?", value: "APPROVAL", useSession: "A"},
		{name: "scope expanded", decision: "APPROVAL", scope: "session", session: "A", update: "UPDATE approvals SET scope=?", value: "forever", useSession: "B"},
		{name: "session reassigned", decision: "APPROVAL", scope: "session", session: "A", update: "UPDATE approvals SET session_id=?", value: "B", useSession: "B"},
		{name: "expiry removed", decision: "APPROVAL", scope: "command", session: "A", update: "UPDATE approvals SET expires_at=?", value: nil, useSession: "A"},
		{name: "creation timestamp changed", decision: "APPROVAL", scope: "command", session: "A", update: "UPDATE approvals SET created_at=?", value: "2020-01-01T00:00:00.000Z", useSession: "A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr, _, raw := c1ManagerDB(t)
			if err := mgr.CreateApproval("c1-key", tc.decision, tc.scope, tc.session); err != nil {
				t.Fatal(err)
			}
			result, err := raw.Exec(tc.update+" WHERE decision_key=?", tc.value, "c1-key")
			if err != nil {
				t.Fatal(err)
			}
			n, err := result.RowsAffected()
			if err != nil || n != 1 {
				t.Fatalf("tamper fixture changed %d rows: %v", n, err)
			}
			decision, err := mgr.ConsumeApproval("c1-key", tc.useSession)
			if err == nil && decision == core.DecisionApproval {
				t.Fatalf("mutated signed grant accepted: decision=%s", decision)
			}
			if err == nil {
				t.Error("mutated candidate should report integrity failure, not silently disappear")
			}
		})
	}
}

func TestIntegrity_InvalidOnceSignatureNotConsumedBeforeVerification(t *testing.T) {
	mgr, database, raw := c1ManagerDB(t)
	if err := mgr.CreateApproval("c1-key", "APPROVAL", "once", "A"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE approvals SET hmac=? WHERE decision_key=?", "bad-mac", "c1-key"); err != nil {
		t.Fatal(err)
	}
	if decision, err := mgr.ConsumeApproval("c1-key", "A"); err == nil || decision == core.DecisionApproval {
		t.Fatalf("bad HMAC accepted: %s %v", decision, err)
	}
	rows, err := database.ListApprovals(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListApprovals: %v %v", rows, err)
	}
	if rows[0].ConsumedAt != nil {
		t.Fatal("signature failure mutated once record before authentication")
	}
}

func TestIntegrity_DenyWinsOverExistingReusableGrant(t *testing.T) {
	mgr, _, _ := c1ManagerDB(t)
	if err := mgr.CreateApproval("c1-key", "APPROVAL", "forever", "A"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.CreateApproval("c1-key", "BLOCKED", "once", "A"); err != nil {
		t.Fatal(err)
	}
	decision, err := mgr.ConsumeApproval("c1-key", "A")
	if err != nil || decision != core.DecisionBlocked {
		t.Fatalf("later explicit deny masked: got %s err=%v", decision, err)
	}
}

func TestIntegrity_InvalidCandidateCannotBeSilentlyMasked(t *testing.T) {
	mgr, _, raw := c1ManagerDB(t)
	if err := mgr.CreateApproval("c1-key", "APPROVAL", "forever", "A"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.CreateApproval("c1-key", "BLOCKED", "once", "A"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE approvals SET hmac=? WHERE decision_key=? AND decision='BLOCKED'", "bad-mac", "c1-key"); err != nil {
		t.Fatal(err)
	}
	decision, err := mgr.ConsumeApproval("c1-key", "A")
	if err == nil && decision == core.DecisionApproval {
		t.Fatal("tampered deny masked by reusable grant")
	}
	if err == nil {
		t.Error("expected observable integrity failure for tampered candidate")
	}
}

func TestIntegrity_TTYOnceCannotAuthorizeCurrentAndFollowingRequest(t *testing.T) {
	mgr, _, _ := c1ManagerDB(t)
	req := testReq("c1-key", "echo harmless", "test approval", "A")
	// Actual resolution entry point with a benign synthetic TTY result; no terminal required.
	decision, err := mgr.resolveApproval(req, approvalResult{decision: core.DecisionApproval, scope: "once"}, make(chan approvalResult))
	if err != nil || decision != core.DecisionApproval {
		t.Fatalf("first grant: %s %v", decision, err)
	}
	next, err := mgr.ConsumeApproval(req.DecisionKey, req.SessionID)
	if err != nil || next == core.DecisionApproval {
		t.Fatalf("one TTY approval replayed: %s %v", next, err)
	}
}

func TestIntegrity_PreCanceledRequestCannotConsumeCachedOnce(t *testing.T) {
	mgr, database, _ := c1ManagerDB(t)
	req := testReq("c1-key", "echo harmless", "test approval", "A")
	if err := mgr.CreateApproval(req.DecisionKey, "APPROVAL", "once", req.SessionID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	decision, err := mgr.RequestApproval(ctx, req)
	if err == nil && decision == core.DecisionApproval {
		t.Error("pre-cancelled request received cached grant")
	}
	rows, listErr := database.ListApprovals(10)
	if listErr != nil || len(rows) != 1 {
		t.Fatalf("ListApprovals: %v %v", rows, listErr)
	}
	if rows[0].ConsumedAt != nil {
		t.Error("pre-cancelled request spent the one-time approval")
	}
}

func TestIntegrity_OnceGrantCannotBeClaimedByUnrelatedPendingSession(t *testing.T) {
	mgr, _, _ := c1ManagerDB(t)
	// The old API cannot express a pending nonce. Different request sessions provide
	// a minimal observable disambiguator; C2 must adapt to explicit pending identity.
	if err := mgr.CreateApproval("c1-key", "APPROVAL", "once", "A"); err != nil {
		t.Fatal(err)
	}
	decision, err := mgr.ConsumeApproval("c1-key", "B")
	if err == nil && decision == core.DecisionApproval {
		t.Fatal("one-time grant issued to A was consumed by unrelated B")
	}
}

func TestIntegrity_ActualOnceConsumptionAcrossDBConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrency.db")
	first, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	a, err := NewManager(first, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewManager(second, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CreateApproval("c1-key", "APPROVAL", "once", "A"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan core.Decision, 16)
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		mgr := a
		if i%2 == 1 {
			mgr = b
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			d, err := mgr.ConsumeApproval("c1-key", "A")
			results <- d
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	count := 0
	for d := range results {
		if d == core.DecisionApproval {
			count++
		}
	}
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent consume: %v", err)
		}
	}
	if count != 1 {
		t.Errorf("one grant authorized %d requests", count)
	}
}

func TestIntegrity_RevokedAndExpiredApprovalsIgnored(t *testing.T) {
	mgr, database, _ := c1ManagerDB(t)
	if err := mgr.CreateApproval("revoked", "APPROVAL", "forever", "A"); err != nil {
		t.Fatal(err)
	}
	rows, err := database.ListApprovals(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list: %v %v", rows, err)
	}
	if err := database.DeleteApproval(rows[0].ID); err != nil {
		t.Fatal(err)
	}
	if d, err := mgr.ConsumeApproval("revoked", "A"); err != nil || d != "" {
		t.Fatalf("revoked: %s %v", d, err)
	}
	expiry := time.Now().Add(-time.Hour).UTC().Format(db.TimestampMillisFormat)
	a := db.Approval{ID: "expired-id", DecisionKey: "expired", Decision: "APPROVAL", Scope: "once", SessionID: "A", SignatureVersion: approvalSignatureVersion, CreatedAt: time.Now().Add(-2 * time.Hour).UTC().Format(db.TimestampMillisFormat), ExpiresAt: &expiry}
	a.HMAC = signRecord(testSecret(), a)
	if err := database.CreateApprovalRecord(a, nil); err != nil {
		t.Fatal(err)
	}
	if d, err := mgr.ConsumeApproval("expired", "A"); err != nil || d != "" {
		t.Fatalf("expired: %s %v", d, err)
	}
}

func TestIntegrity_SessionScopeRequiresNonemptySessionID(t *testing.T) {
	mgr, _, _ := c1ManagerDB(t)
	if err := mgr.CreateApproval("c1-key", "APPROVAL", "session", ""); err == nil {
		decision, consumeErr := mgr.ConsumeApproval("c1-key", "")
		t.Fatalf("empty session became reusable: decision=%s err=%v", decision, consumeErr)
	}
}

func TestIntegrity_ConcurrentRevokeAndConsumeLinearization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "revoke-race.db")
	aDB, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer aDB.Close()
	bDB, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer bDB.Close()
	a, err := NewManager(aDB, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewManager(bDB, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CreateApproval("c1-key", "APPROVAL", "command", "A"); err != nil {
		t.Fatal(err)
	}
	rows, err := aDB.ListApprovals(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list: %v %v", rows, err)
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() { <-start; _, err := b.ConsumeApproval("c1-key", "A"); done <- err }()
	go func() { <-start; done <- aDB.DeleteApproval(rows[0].ID) }()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	// A concurrent pre-revoke authorization may linearize before revoke. Fresh
	// authorizations after successful revoke must never reuse the deleted row.
	if d, err := b.ConsumeApproval("c1-key", "A"); err != nil || d != "" {
		t.Fatalf("grant survived successful revoke: %s %v", d, err)
	}
}

func TestIntegrity_OnceGrantBoundToExactPendingRequest(t *testing.T) {
	mgr, _, _ := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "same-key", Command: "echo harmless", Source: "hook", SessionID: "same-session"}
	reqA, err := mgr.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	reqB, err := mgr.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.CreatePendingApproval(reqA, "APPROVAL", "once"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.CreatePendingApproval(reqA, "APPROVAL", "once"); err == nil {
		t.Fatal("duplicate response created additional approval")
	}
	if got, err := mgr.ConsumeApproval(reqA.DecisionKey, reqA.SessionID); err != nil || got != "" {
		t.Fatalf("unbound claim: %s %v", got, err)
	}
	if got, err := mgr.ConsumePendingApproval(context.Background(), reqB.DecisionKey, reqB.SessionID, reqB.ID); err != nil || got != "" {
		t.Fatalf("other request claimed grant: %s %v", got, err)
	}
	if got, err := mgr.ConsumePendingApproval(context.Background(), reqA.DecisionKey, reqA.SessionID, reqA.ID); err != nil || got != core.DecisionApproval {
		t.Fatalf("correct request could not claim: %s %v", got, err)
	}
	if got, err := mgr.ConsumePendingApproval(context.Background(), reqA.DecisionKey, reqA.SessionID, reqA.ID); err != nil || got != "" {
		t.Fatalf("replayed nonce: %s %v", got, err)
	}
}

func TestIntegrity_AdditionalSignedFields(t *testing.T) {
	for _, tc := range []struct {
		name, update string
		value        any
	}{
		{"version", "UPDATE approvals SET signature_version=?", 1},
		{"pending nonce", "UPDATE approvals SET pending_id=?", "other"},
		{"record ID", "UPDATE approvals SET id=?", "altered"},
		{"authorization key", "UPDATE approvals SET decision_key=?", "altered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, raw := c1ManagerDB(t)
			if err := m.CreateApproval("original", "APPROVAL", "once", "session"); err != nil {
				t.Fatal(err)
			}
			if _, err := raw.Exec(tc.update, tc.value); err != nil {
				t.Fatal(err)
			}
			key := "original"
			if tc.name == "authorization key" {
				key = "altered"
			}
			if got, err := m.ConsumeApproval(key, "session"); got != "" || err == nil {
				t.Fatalf("tamper accepted: %s %v", got, err)
			}
		})
	}
}

func TestIntegrity_ExpiredValidCandidateDoesNotMaskOtherGrant(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	if err := m.CreateApproval("same", "APPROVAL", "command", "session"); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(-time.Hour).UTC().Format(db.TimestampMillisFormat)
	a := db.Approval{ID: "expired-deny", DecisionKey: "same", Decision: "BLOCKED", Scope: "once", SessionID: "session", SignatureVersion: approvalSignatureVersion, CreatedAt: time.Now().Add(-2 * time.Hour).UTC().Format(db.TimestampMillisFormat), ExpiresAt: &expiry}
	a.HMAC = signRecord(testSecret(), a)
	if err := database.CreateApprovalRecord(a, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := m.ConsumeApproval("same", "session"); err != nil || got != core.DecisionApproval {
		t.Fatalf("expired deny masked live grant: %s %v", got, err)
	}
}

func TestIntegrity_ConcurrentTTYDenialWins(t *testing.T) {
	m, _, _ := c1ManagerDB(t)
	req := testReq("key", "echo harmless", "reason", "session")
	ch := make(chan approvalResult, 1)
	ch <- approvalResult{decision: core.DecisionApproval, fromPoll: true}
	if got, err := m.resolveApproval(req, approvalResult{decision: core.DecisionBlocked}, ch); err != nil || got != core.DecisionBlocked {
		t.Fatalf("explicit denial masked: %s %v", got, err)
	}
}

func TestIntegrity_StaleAndTamperedPendingCannotCreateGrant(t *testing.T) {
	mgr, database, raw := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "key", Command: "echo harmless", Source: "hook", SessionID: "session", ActionKind: "shell", Cwd: t.TempDir()}
	p, err := mgr.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE pending_requests SET command='changed display' WHERE id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	requests, err := database.ListPendingRequests()
	if err != nil || len(requests) != 1 {
		t.Fatalf("pending: %v %v", requests, err)
	}
	if err := mgr.CreatePendingApproval(requests[0], "APPROVAL", "forever"); err == nil {
		t.Fatal("tampered pending display accepted")
	}
	if err := mgr.CreatePendingApproval(p, "APPROVAL", "forever"); err == nil {
		t.Fatal("outdated displayed row accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	expired, err := mgr.QueueApprovalRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	if err := mgr.CreatePendingApproval(expired, "APPROVAL", "forever"); err == nil {
		t.Fatal("expired pending accepted broad grant")
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 0 {
		t.Fatalf("stale prompts created grants: %+v %v", rows, err)
	}
}

func TestIntegrity_MissingOrInvalidSecretNeverReplaced(t *testing.T) {
	_, database, _ := c1ManagerDB(t)
	path := filepath.Join(t.TempDir(), "secret.key")
	key, err := database.EnsureApprovalSecret(path)
	if err != nil || len(key) != 32 {
		t.Fatalf("initial secret: %v", err)
	}
	mgr, err := NewManager(database, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.CreateApproval("key", "APPROVAL", "command", "session"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := database.EnsureApprovalSecret(path); err == nil {
		t.Fatal("missing existing key regenerated")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("missing key changed: %v", err)
	}
	if err := os.WriteFile(path, []byte("malformed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := database.EnsureApprovalSecret(path); err == nil {
		t.Fatal("malformed key replaced")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "malformed" {
		t.Fatalf("invalid key overwritten: %v", err)
	}
}

func TestIntegrity_TamperedExpiryCannotBePurgedAndMaskDenial(t *testing.T) {
	m, database, raw := c1ManagerDB(t)
	if err := m.CreateApproval("same", "APPROVAL", "forever", "session"); err != nil {
		t.Fatal(err)
	}
	if err := m.CreateApproval("same", "BLOCKED", "once", "session"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE approvals SET expires_at=? WHERE decision='BLOCKED'", time.Now().Add(-time.Hour).UTC().Format(db.TimestampMillisFormat)); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CleanupConsumed(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CleanupExpired(); err == nil {
		t.Fatal("tampered expiry purged silently")
	}
	if got, err := m.ConsumeApproval("same", "session"); got != "" || err == nil {
		t.Fatalf("tampered denial masked: %s %v", got, err)
	}
}

func TestIntegrity_UnclaimedReusablePendingResponseCannotEscape(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "same", Command: "echo harmless", SessionID: "session"}
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "APPROVAL", "forever"); err != nil {
		t.Fatal(err)
	}
	if got, err := m.ConsumeApproval(req.DecisionKey, req.SessionID); got != "" || err != nil {
		t.Fatalf("unclaimed staged response escaped: %s %v", got, err)
	}
	if err := m.CreateApproval(req.DecisionKey, "BLOCKED", "once", req.SessionID); err != nil {
		t.Fatal(err)
	}
	if got, err := m.ConsumePendingApproval(context.Background(), req.DecisionKey, req.SessionID, p.ID); got != core.DecisionBlocked || err != nil {
		t.Fatalf("deny masked: %s %v", got, err)
	}
	if err := database.RetirePendingResponse(p.ID, m.verifyApproval); err != nil {
		t.Fatal(err)
	}
	if got, err := m.ConsumeApproval(req.DecisionKey, req.SessionID); got != "" || err != nil {
		t.Fatalf("unused response escaped after deny: %s %v", got, err)
	}
}

func TestIntegrity_MatchingPendingActivatesReusableOnlyUponClaim(t *testing.T) {
	m, _, _ := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "same", Command: "echo harmless", SessionID: "session"}
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "APPROVAL", "command"); err != nil {
		t.Fatal(err)
	}
	if got, err := m.ConsumePendingApproval(context.Background(), req.DecisionKey, req.SessionID, "wrong"); got != "" || err != nil {
		t.Fatalf("other nonce claimed reusable: %s %v", got, err)
	}
	if got, err := m.ConsumePendingApproval(context.Background(), req.DecisionKey, req.SessionID, p.ID); got != core.DecisionApproval || err != nil {
		t.Fatalf("matching nonce could not activate: %s %v", got, err)
	}
	if got, err := m.ConsumeApproval(req.DecisionKey, req.SessionID); got != core.DecisionApproval || err != nil {
		t.Fatalf("activated reusable unavailable: %s %v", got, err)
	}
}

func TestIntegrity_PendingResponseCreationRollsBackOnTamperedGrant(t *testing.T) {
	m, database, raw := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "same", Command: "echo harmless", SessionID: "session"}
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreateApproval(req.DecisionKey, "BLOCKED", "once", req.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE approvals SET hmac='invalid'"); err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "APPROVAL", "forever"); err == nil {
		t.Fatal("created grant despite corrupt matching row")
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 1 {
		t.Fatalf("response leaked: %+v %v", rows, err)
	}
	if rows, err := database.ListPendingRequests(); err != nil || len(rows) != 1 {
		t.Fatalf("pending lost on rollback: %+v %v", rows, err)
	}
}

func TestIntegrity_PendingExpiryTamperIsNotFilteredBeforeVerification(t *testing.T) {
	m, database, raw := c1ManagerDB(t)
	p, err := m.QueueApprovalRequest(context.Background(), ApprovalRequest{DecisionKey: "same", Command: "echo harmless"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE pending_requests SET expires_at=? WHERE id=?", time.Now().Add(-time.Hour).UTC().Format(db.TimestampMillisFormat), p.ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := m.CurrentPendingRequests(); err == nil || len(rows) != 0 {
		t.Fatalf("tampered expiry hidden: %+v %v", rows, err)
	}
	if _, err := database.CleanupStalePendingRequests(0); err != nil {
		t.Fatal(err)
	}
	if rows, err := database.ListPendingRequests(); err != nil || len(rows) != 1 {
		t.Fatalf("unauthenticated cleanup erased tamper: %+v %v", rows, err)
	}
}

func TestIntegrity_TamperedStagedGrantSurvivesFailedRetirement(t *testing.T) {
	m, database, raw := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "same", Command: "echo harmless", SessionID: "session"}
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "BLOCKED", "once"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE approvals SET hmac='invalid' WHERE pending_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.RetirePendingResponse(p.ID, m.verifyApproval); err == nil {
		t.Fatal("tampered response retired silently")
	}
	rows, err := database.ListApprovals(10)
	if err != nil || len(rows) != 1 || rows[0].ConsumedAt != nil {
		t.Fatalf("tamper evidence lost: %+v %v", rows, err)
	}
	if got, err := m.ConsumeApproval(req.DecisionKey, req.SessionID); got != "" || err == nil {
		t.Fatalf("tampered denial masked: %s %v", got, err)
	}
}

func TestIntegrity_ActualPendingReusableClaimAndCachedReuse(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	req := testReq("key", "echo harmless", "reason", "session")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan approvalResult, 1)
	go func() { d, err := m.RequestApproval(ctx, req); done <- approvalResult{decision: d, err: err} }()
	deadline := time.Now().Add(time.Second)
	var pending db.PendingRequest
	for {
		rows, err := m.CurrentPendingRequests()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 {
			pending = rows[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual request not pending")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := m.CreatePendingApproval(pending, "APPROVAL", "command"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.decision != core.DecisionApproval || got.err != nil {
			t.Fatalf("claim: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("claim hung")
	}
	if rows, err := database.ListPendingRequests(); err != nil || len(rows) != 0 {
		t.Fatalf("pending retained: %+v %v", rows, err)
	}
	if got, err := m.RequestApproval(context.Background(), req); got != core.DecisionApproval || err != nil {
		t.Fatalf("cached approval failed: %s %v", got, err)
	}
}

func TestIntegrity_PollReportsCorruptedStagedResponseWithoutConsuming(t *testing.T) {
	m, database, raw := c1ManagerDB(t)
	req := testReq("key", "echo harmless", "reason", "session")
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "APPROVAL", "once"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE approvals SET hmac='corrupt'"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var workers sync.WaitGroup
	workers.Add(1)
	out := make(chan approvalResult, 1)
	go m.runDBPoll(ctx, req, p.ID, out, &workers)
	select {
	case result := <-out:
		if result.err == nil || !result.fromPoll || result.decision != "" {
			t.Fatalf("poll ignored integrity error: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal("poll failed to report corruption")
	}
	workers.Wait()
	rows, err := database.ListApprovals(10)
	if err != nil || len(rows) != 1 || rows[0].ConsumedAt != nil {
		t.Fatalf("invalid record consumed: %+v %v", rows, err)
	}
}

func TestIntegrity_RequestAndScopeValidationFailurePaths(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	for _, tc := range []struct{ key, decision, scope, session string }{{"", "APPROVAL", "once", "session"}, {"key", "SAFE", "once", "session"}, {"key", "APPROVAL", "bad", "session"}, {"key", "APPROVAL", "session", " "}} {
		if err := m.CreateApproval(tc.key, tc.decision, tc.scope, tc.session); err == nil {
			t.Fatalf("invalid grant accepted: %+v", tc)
		}
	}
	if got, err := m.RequestApproval(context.Background(), ApprovalRequest{}); got != core.DecisionBlocked || err == nil {
		t.Fatalf("empty request allowed: %s %v", got, err)
	}
	if err := m.CreatePendingApproval(db.PendingRequest{}, "APPROVAL", "once"); err == nil {
		t.Fatal("unsigned pending response accepted")
	}
	if got, err := m.resolveApproval(testReq("key", "echo harmless", "reason", "session"), approvalResult{decision: core.DecisionApproval, scope: "command"}, nil); got != core.DecisionApproval || err != nil {
		t.Fatalf("valid TTY reusable grant: %s %v", got, err)
	}
	if got, err := m.ConsumeApproval("key", "session"); got != core.DecisionApproval || err != nil {
		t.Fatalf("TTY reusable grant missing: %s %v", got, err)
	}
	if got, err := m.resolveApproval(testReq("bad", "echo harmless", "reason", "session"), approvalResult{decision: core.DecisionApproval, scope: "invalid"}, nil); got != core.DecisionBlocked || err == nil {
		t.Fatalf("invalid TTY scope not denied: %s %v", got, err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := m.RequestApproval(context.Background(), testReq("key", "echo harmless", "reason", "session")); got != core.DecisionBlocked || err == nil {
		t.Fatalf("missing database allowed request: %s %v", got, err)
	}
	if _, err := m.CurrentPendingRequests(); err == nil {
		t.Fatal("closed database pending listing succeeded")
	}
}

func TestIntegrity_PollDoesNotActivateBeforeWinningDecision(t *testing.T) {
	m, _, _ := c1ManagerDB(t)
	req := testReq("staged-denial", "echo harmless", "reason", "session")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	pending, err := m.QueueApprovalRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.CreatePendingApproval(pending, "APPROVAL", "forever"); err != nil {
		t.Fatal(err)
	}
	out := make(chan approvalResult, 2)
	var workers sync.WaitGroup
	workers.Add(1)
	go m.runDBPoll(ctx, req, pending.ID, out, &workers)
	select {
	case got := <-out:
		if got.err != nil || got.decision != core.DecisionApproval {
			t.Fatalf("unexpected poll result %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("poll failed to observe pending approval")
	}
	workers.Wait()
	if got, err := m.ConsumeApproval(req.DecisionKey, req.SessionID); err != nil || got != "" {
		t.Fatalf("approval activated before winner chosen: %s %v", got, err)
	}
	m.retirePending(pending.ID)
	if got, err := m.ConsumeApproval(req.DecisionKey, req.SessionID); err != nil || got != "" {
		t.Fatalf("retired staged response still usable: %s %v", got, err)
	}
}

func TestIntegrity_ExplicitDenialSurvivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan approvalResult, 2)
	sendApprovalResult(ctx, ch, approvalResult{decision: core.DecisionBlocked})
	select {
	case got := <-ch:
		if got.decision != core.DecisionBlocked {
			t.Fatal("denial lost")
		}
	default:
		t.Fatal("denial discarded on cancellation")
	}
}

func TestIntegrity_CleanupOnlyAuthenticatedExpiredPending(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	expired := time.Now().Add(-time.Hour).UTC().Format(db.TimestampMillisFormat)
	for _, id := range []string{"valid", "tampered"} {
		p := db.PendingRequest{ID: id, DecisionKey: "key", AuthorizationVersion: 2, CreatedAt: expired, ExpiresAt: expired}
		p.HMAC = signPending(m.secret, p)
		if id == "tampered" {
			p.Command = "changed"
		}
		if err := database.InsertPendingRequest(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.QueueApprovalRequest(context.Background(), ApprovalRequest{DecisionKey: "current"}); err != nil {
		t.Fatal(err)
	}
	if n, err := m.CleanupExpiredPendingRequests(); n != 1 || err == nil {
		t.Fatalf("cleanup authenticated result: %d %v", n, err)
	}
	rows, err := database.ListPendingRequests()
	if err != nil || len(rows) != 2 || rows[0].ID != "tampered" {
		t.Fatalf("cleanup removed wrong records: %+v %v", rows, err)
	}
}

func TestIntegrity_TTYDenialDoesNotActivateStagedApproval(t *testing.T) {
	m, _, _ := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "key", SessionID: "session"}
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "APPROVAL", "forever"); err != nil {
		t.Fatal(err)
	}
	ch := make(chan approvalResult, 2)
	ch <- approvalResult{decision: core.DecisionBlocked}
	got, err := m.completeApproval(context.Background(), req, p.ID, approvalResult{decision: core.DecisionApproval, fromPoll: true}, ch)
	if got != core.DecisionBlocked || err != nil {
		t.Fatalf("decision %s: %v", got, err)
	}
	m.retirePending(p.ID)
	if got, err := m.ConsumeApproval(req.DecisionKey, req.SessionID); got != "" || err != nil {
		t.Fatalf("denied staged grant active: %s %v", got, err)
	}
}

func TestIntegrity_ApprovalDeadlineMatchesPending(t *testing.T) {
	t.Setenv("FUSE_NON_INTERACTIVE", "")
	m, _, _ := c1ManagerDB(t)
	for _, interactive := range []bool{false, true} {
		req := ApprovalRequest{DecisionKey: "key", NonInteractive: !interactive}
		ctx, cancel := approvalDeadline(context.Background(), req)
		p, err := m.QueueApprovalRequest(ctx, req)
		deadline, _ := ctx.Deadline()
		cancel()
		if err != nil || p.ExpiresAt != deadline.UTC().Format(db.TimestampMillisFormat) {
			t.Fatalf("deadline mismatch: %+v %v", p, err)
		}
		want := 2 * time.Minute
		if interactive {
			want = 7 * time.Minute
		}
		if remaining := time.Until(deadline); remaining > want || remaining < want-time.Second {
			t.Fatalf("deadline %v want %v", remaining, want)
		}
	}
}

func TestIntegrity_TTYApprovalHonorsCommittedMonitorDenial(t *testing.T) {
	m, _, _ := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "fixture", SessionID: "session"}
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "BLOCKED", "forever"); err != nil {
		t.Fatal(err)
	}
	// The monitor committed before the TTY winner, while polling has not seen it.
	got, err := m.completeApproval(context.Background(), req, p.ID,
		approvalResult{decision: core.DecisionApproval, scope: "once"}, make(chan approvalResult, 2))
	if err != nil || got != core.DecisionBlocked {
		t.Fatalf("TTY overrode monitor denial: %v %v", got, err)
	}
	m.retirePending(p.ID)
	got, err = m.ConsumeApproval(req.DecisionKey, req.SessionID)
	if err != nil || got != core.DecisionBlocked {
		t.Fatalf("winning durable denial unavailable: %v %v", got, err)
	}
}

func TestIntegrity_RevokedPollCandidateCannotAuthorize(t *testing.T) {
	m, database, _ := c1ManagerDB(t)
	req := ApprovalRequest{DecisionKey: "fixture", SessionID: "session"}
	p, err := m.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingApproval(p, "APPROVAL", "forever"); err != nil {
		t.Fatal(err)
	}
	grants, err := database.ListApprovals(10)
	if err != nil || len(grants) != 1 {
		t.Fatalf("staged approval: %+v %v", grants, err)
	}
	candidate, err := database.PeekVerifiedApproval(context.Background(), req.DecisionKey, req.SessionID, p.ID, m.verifyApproval)
	if err != nil || candidate == nil {
		t.Fatalf("monitor preview unavailable: %+v %v", candidate, err)
	}
	if err := database.DeleteApproval(grants[0].ID); err != nil {
		t.Fatal(err)
	}
	got, err := m.completeApproval(context.Background(), req, p.ID,
		approvalResult{decision: core.Decision(candidate.Decision), fromPoll: true}, make(chan approvalResult, 2))
	if got != core.DecisionBlocked || err == nil {
		t.Fatalf("revoked candidate authorized: %v %v", got, err)
	}
}
