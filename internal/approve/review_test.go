package approve

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestVerifiedReviewScopes(t *testing.T) {
	secret := testSecret()
	writer, err := db.OpenDB(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	m, err := NewManager(writer, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, session string
		once          bool
		want          int
	}{{"reusable", "session", false, 4}, {"no session", "", false, 3}, {"exact once", "session", true, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := m.QueueApprovalRequest(context.Background(), ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, tc.once, "synthetic"), Command: "echo harmless", Reason: "fixture", ActionKind: "shell", Source: "hook", Cwd: t.TempDir(), SessionID: tc.session})
			if err != nil {
				t.Fatal(err)
			}
			scopes, err := VerifiedReviewScopes(secret, p, time.Now())
			if err != nil || len(scopes) != tc.want || scopes[0] != "once" {
				t.Fatalf("scopes %v %v", scopes, err)
			}
			for _, mutate := range []func(*db.PendingRequest){func(x *db.PendingRequest) { x.ExpiresAt = "9999-01-01T00:00:00.000Z" }, func(x *db.PendingRequest) { x.ActionKind = "mcp_tool" }, func(x *db.PendingRequest) { x.Source = "run" }, func(x *db.PendingRequest) { x.Cwd = "changed" }, func(x *db.PendingRequest) { x.HMAC = "tampered" }, func(x *db.PendingRequest) { x.AuthorizationVersion = 0 }} {
				tampered := p
				mutate(&tampered)
				if _, err := VerifiedReviewScopes(secret, tampered, time.Now()); !errors.Is(err, ErrPendingIntegrity) {
					t.Fatalf("tamper accepted: %v", err)
				}
			}
			if _, err := VerifiedReviewScopes(secret, p, time.Now().Add(time.Hour)); !errors.Is(err, ErrPendingExpired) {
				t.Fatalf("expiry: %v", err)
			}
			if _, err := VerifiedReviewScopes(nil, p, time.Now()); !errors.Is(err, ErrPendingIntegrity) {
				t.Fatalf("missing key: %v", err)
			}
		})
	}
}

func TestReviewRejectsAuthenticatedButInvalidIdentity(t *testing.T) {
	secret := testSecret()
	now := time.Now().UTC()
	p := db.PendingRequest{ID: "a4e935b2-fe65-46f8-bb92-3726debc4568", DecisionKey: core.AuthorizationKeyV2(secret, false, "fixture"), AuthorizationVersion: 2, ActionKind: "shell", Source: "hook", Command: "echo harmless", CreatedAt: now.Add(-time.Second).Format(db.TimestampMillisFormat), ExpiresAt: now.Add(time.Minute).Format(db.TimestampMillisFormat)}
	for _, mutate := range []func(*db.PendingRequest){func(x *db.PendingRequest) { x.ID = "not-uuid" }, func(x *db.PendingRequest) { x.DecisionKey = "legacy" }, func(x *db.PendingRequest) { x.DecisionKey = "auth:v2:" + strings.Repeat("q", 64) }, func(x *db.PendingRequest) { x.ActionKind = "unknown" }, func(x *db.PendingRequest) { x.Source = "unknown" }, func(x *db.PendingRequest) { x.Command = " " }, func(x *db.PendingRequest) { x.CreatedAt = "invalid" }, func(x *db.PendingRequest) { x.ExpiresAt = x.CreatedAt }} {
		invalid := p
		mutate(&invalid)
		invalid.HMAC = signPending(secret, invalid)
		if _, err := VerifiedReviewScopes(secret, invalid, now); !errors.Is(err, ErrPendingIntegrity) {
			t.Fatalf("invalid signed row accepted: %v", err)
		}
	}
}
