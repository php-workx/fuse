package db

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// These fixtures test storage independently of the approve package's HMAC.
func (d *DB) CreateApproval(id, decisionKey, decision, scope, sessionID, hmac string, expiresAt *time.Time) error {
	a := Approval{ID: id, DecisionKey: decisionKey, Decision: decision, Scope: scope, SessionID: sessionID, HMAC: hmac, SignatureVersion: 2, CreatedAt: time.Now().UTC().Format(TimestampMillisFormat)}
	if expiresAt != nil {
		v := expiresAt.UTC().Format(TimestampMillisFormat)
		a.ExpiresAt = &v
	}
	return d.CreateApprovalRecord(a, nil)
}

func verifyStorageFixture(a Approval) error {
	if a.SignatureVersion != 2 || a.HMAC == "" {
		return fmt.Errorf("invalid storage test fixture")
	}
	return nil
}

func (d *DB) ConsumeApproval(key, session string) (*Approval, error) {
	return d.ConsumeVerifiedApproval(context.Background(), key, session, "", verifyStorageFixture, nil)
}

func TestStoragePendingGrantAtomicActivation(t *testing.T) {
	d := openTestDB(t)
	req := PendingRequest{ID: "pending", DecisionKey: "key", Command: "echo harmless", SessionID: "session", Source: "run", CreatedAt: time.Now().UTC().Format(TimestampMillisFormat), ExpiresAt: time.Now().Add(time.Hour).UTC().Format(TimestampMillisFormat), AuthorizationVersion: 2, HMAC: "pending-fixture"}
	if err := d.InsertPendingRequestContext(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour).UTC().Format(TimestampMillisFormat)
	a := Approval{ID: "grant", DecisionKey: req.DecisionKey, Decision: "APPROVAL", Scope: "command", SessionID: req.SessionID, PendingID: req.ID, CreatedAt: req.CreatedAt, ExpiresAt: &expiry, SignatureVersion: 2, HMAC: "staged"}
	verify := func(a Approval) error {
		if a.PendingID == req.ID && a.HMAC == "staged" || a.PendingID == "" && a.HMAC == "active" {
			return nil
		}
		return fmt.Errorf("invalid signed storage fixture")
	}
	if err := d.CreateApprovalRecord(a, &req); err == nil {
		t.Fatal("missing verifier accepted")
	}
	if err := d.CreateApprovalRecord(a, &req, verify); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateApprovalRecord(a, &req, verify); err == nil {
		t.Fatal("duplicate response accepted")
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), req.DecisionKey, req.SessionID, "", verify, nil); got != nil || err != nil {
		t.Fatalf("staged grant escaped: %+v %v", got, err)
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), req.DecisionKey, req.SessionID, req.ID, verify, nil); got != nil || err == nil {
		t.Fatalf("unsigned activation allowed: %+v %v", got, err)
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), req.DecisionKey, req.SessionID, req.ID, verify, func(Approval) string { return "bad" }); got != nil || err == nil {
		t.Fatalf("invalid activation allowed: %+v %v", got, err)
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), req.DecisionKey, req.SessionID, req.ID, verify, func(Approval) string { return "active" }); got == nil || err != nil || got.PendingID != "" || got.HMAC != "active" {
		t.Fatalf("valid activation failed: %+v %v", got, err)
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), req.DecisionKey, req.SessionID, "", verify, nil); got == nil || err != nil {
		t.Fatalf("reusable grant unavailable: %+v %v", got, err)
	}
}

func TestStorageRetirementAndVerifiedExpiry(t *testing.T) {
	d := openTestDB(t)
	expiry := time.Now().Add(-time.Hour).UTC().Format(TimestampMillisFormat)
	a := Approval{ID: "staged", DecisionKey: "key", Decision: "BLOCKED", Scope: "once", SessionID: "session", PendingID: "pending", CreatedAt: time.Now().Add(-2 * time.Hour).UTC().Format(TimestampMillisFormat), ExpiresAt: &expiry, SignatureVersion: 2, HMAC: "fixture"}
	if err := d.CreateApprovalRecord(a, nil); err != nil {
		t.Fatal(err)
	}
	reject := func(Approval) error { return fmt.Errorf("fixture signature does not verify") }
	if _, err := d.CleanupExpired(reject); err == nil {
		t.Fatal("invalid expiry erased")
	}
	if err := d.RetirePendingResponse("pending", reject); err == nil {
		t.Fatal("invalid response retired")
	}
	rows, err := d.ListApprovals(10)
	if err != nil || len(rows) != 1 || rows[0].ConsumedAt != nil {
		t.Fatalf("evidence lost: %+v %v", rows, err)
	}
	if err := d.RetirePendingResponse("pending", verifyStorageFixture); err != nil {
		t.Fatal(err)
	}
	rows, err = d.ListApprovals(10)
	if err != nil || len(rows) != 1 || rows[0].ConsumedAt == nil {
		t.Fatalf("retirement missing: %+v %v", rows, err)
	}
}

func TestStorageSecretLifecycle(t *testing.T) {
	dir := t.TempDir()
	d, err := OpenDB(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	path := filepath.Join(dir, "key")
	first, err := d.EnsureApprovalSecret(path)
	if err != nil || len(first) != 32 {
		t.Fatalf("initialization: %v", err)
	}
	second, err := d.EnsureApprovalSecret(path)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("existing key changed: %v", err)
	}
	if err := d.CreateApproval("signed", "key", "APPROVAL", "forever", "session", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EnsureApprovalSecret(path); err == nil {
		t.Fatal("missing secret recreated")
	}
	if err := os.WriteFile(path, []byte("malformed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EnsureApprovalSecret(path); err == nil {
		t.Fatal("bad secret replaced")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "malformed" {
		t.Fatalf("bad secret altered: %v", err)
	}
}

func TestStorageMissingAndCorruptDatabaseFailClosed(t *testing.T) {
	d := openTestDB(t)
	if err := d.CreateApproval("fixture", "key", "APPROVAL", "once", "session", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	// Session identity is immutable: NULL must not normalize into an empty value.
	if _, err := d.db.Exec("UPDATE approvals SET session_id=NULL WHERE id='fixture'"); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), "key", "", "", verifyStorageFixture, nil); got != nil || err == nil {
		t.Fatalf("NULL session accepted: %+v %v", got, err)
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), "key", "session", "", nil, nil); got != nil || err == nil {
		t.Fatalf("missing verifier accepted: %+v %v", got, err)
	}
	if _, err := d.CleanupExpired(nil); err == nil {
		t.Fatal("missing purge verifier accepted")
	}
	if err := d.RetirePendingResponse("pending", nil); err == nil {
		t.Fatal("missing retirement verifier accepted")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	checks := map[string]func() error{
		"create": func() error { return d.CreateApprovalRecord(Approval{}, nil) },
		"lookup": func() error {
			_, err := d.ConsumeVerifiedApproval(context.Background(), "key", "session", "", verifyStorageFixture, nil)
			return err
		},
		"pending insert": func() error { return d.InsertPendingRequestContext(context.Background(), PendingRequest{}) },
		"retire":         func() error { return d.RetirePendingResponse("pending", verifyStorageFixture) },
		"purge":          func() error { _, err := d.CleanupExpired(verifyStorageFixture); return err },
		"cleanup":        func() error { _, err := d.CleanupConsumed(); return err },
		"secret":         func() error { _, err := d.EnsureApprovalSecret(filepath.Join(t.TempDir(), "secret")); return err },
		"legacy count":   func() error { _, err := d.LegacyApprovalCount(); return err },
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); err == nil {
				t.Fatal("closed database operation succeeded")
			}
		})
	}
}

func TestStoragePendingExpiryAndSelectionAreGuarded(t *testing.T) {
	d := openTestDB(t)
	now := time.Now().UTC().Format(TimestampMillisFormat)
	expired := time.Now().Add(-time.Hour).UTC().Format(TimestampMillisFormat)
	p := PendingRequest{ID: "expired", DecisionKey: "key", SessionID: "session", Source: "run", Command: "echo harmless", CreatedAt: now, ExpiresAt: expired, AuthorizationVersion: 2, HMAC: "fixture"}
	if err := d.InsertPendingRequest(p); err != nil {
		t.Fatal(err)
	}
	a := Approval{ID: "decision", DecisionKey: p.DecisionKey, Decision: "APPROVAL", Scope: "once", SessionID: p.SessionID, PendingID: p.ID, HMAC: "fixture", SignatureVersion: 2, CreatedAt: now, ExpiresAt: &expired}
	if err := d.CreateApprovalRecord(a, &p, verifyStorageFixture); err == nil {
		t.Fatal("expired pending accepted")
	}
	if rows, err := d.ListPendingRequests(); err != nil || len(rows) != 1 {
		t.Fatalf("expiry failure deleted pending: %+v %v", rows, err)
	}
	p.ID = "active"
	p.ExpiresAt = time.Now().Add(time.Hour).UTC().Format(TimestampMillisFormat)
	if err := d.InsertPendingRequest(p); err != nil {
		t.Fatal(err)
	}
	a.PendingID = p.ID
	a.ExpiresAt = &p.ExpiresAt
	if err := d.CreateApprovalRecord(a, &p, verifyStorageFixture); err != nil {
		t.Fatal(err)
	}
	for _, claim := range []struct {
		session, pending string
		only             bool
	}{{"wrong", p.ID, false}, {p.SessionID, "wrong", true}, {p.SessionID, "", true}} {
		got, err := d.ConsumeVerifiedApproval(context.Background(), p.DecisionKey, claim.session, claim.pending, verifyStorageFixture, nil, claim.only)
		if got != nil || err != nil {
			t.Fatalf("wrong scope accepted: %+v %v", got, err)
		}
	}
	if got, err := d.ConsumeVerifiedApproval(context.Background(), p.DecisionKey, p.SessionID, p.ID, verifyStorageFixture, nil, true); got == nil || err != nil || got.ConsumedAt == nil {
		t.Fatalf("correct once claim: %+v %v", got, err)
	}
}

func TestStorageKeyReadFailuresAreNotDestructive(t *testing.T) {
	dir := t.TempDir()
	if _, err := EnsureSecret(dir); err == nil {
		t.Fatal("directory accepted as signing key")
	}
	parent := filepath.Join(dir, "not-directory")
	if err := os.WriteFile(parent, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureSecret(filepath.Join(parent, "key")); err == nil {
		t.Fatal("invalid secret parent accepted")
	}
	if got, err := os.ReadFile(parent); err != nil || string(got) != "existing" {
		t.Fatalf("existing path overwritten: %v", err)
	}
}
