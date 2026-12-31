package approve

import (
	"testing"

	"github.com/php-workx/fuse/internal/db"
)

func TestRecordSignature(t *testing.T) {
	secret := []byte("01234567890123456789012345678901")
	expires := "2027-01-01T00:00:00.000Z"
	a := db.Approval{ID: "first", DecisionKey: "auth:v2:fixture", Decision: "APPROVAL", Scope: "once", SessionID: "session", PendingID: "pending", CreatedAt: "2026-12-31T23:00:00.000Z", ExpiresAt: &expires, SignatureVersion: approvalSignatureVersion}
	a.HMAC = signRecord(secret, a)
	if len(a.HMAC) != 64 || !verifyRecord(secret, a) || signRecord(secret, a) != a.HMAC {
		t.Fatal("valid deterministic HMAC failed")
	}
	if verifyRecord([]byte("other-secret-key"), a) {
		t.Fatal("wrong key accepted")
	}
	for _, tc := range []struct {
		name   string
		mutate func(*db.Approval)
	}{
		{"id", func(b *db.Approval) { b.ID = "other" }},
		{"key", func(b *db.Approval) { b.DecisionKey = "other" }},
		{"decision", func(b *db.Approval) { b.Decision = "BLOCKED" }},
		{"scope", func(b *db.Approval) { b.Scope = "forever" }},
		{"session", func(b *db.Approval) { b.SessionID = "other" }},
		{"pending", func(b *db.Approval) { b.PendingID = "other" }},
		{"created", func(b *db.Approval) { b.CreatedAt = "other" }},
		{"expiry", func(b *db.Approval) { v := "2027-02-01T00:00:00.000Z"; b.ExpiresAt = &v }},
		{"no expiry", func(b *db.Approval) { b.ExpiresAt = nil }},
		{"version", func(b *db.Approval) { b.SignatureVersion = 1 }},
		{"mac", func(b *db.Approval) { b.HMAC = "bad" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := a
			tc.mutate(&b)
			if verifyRecord(secret, b) {
				t.Fatal("mutated field accepted")
			}
		})
	}
}

func TestSignatureLengthPrefixesDisambiguateFields(t *testing.T) {
	a := db.Approval{ID: "ab", DecisionKey: "c", SignatureVersion: approvalSignatureVersion}
	b := a
	b.ID = "a"
	b.DecisionKey = "bc"
	if signRecord(testSecret(), a) == signRecord(testSecret(), b) {
		t.Fatal("concatenated field boundaries aliased")
	}
}
