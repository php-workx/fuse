package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestVerifiedGrantHistoryAndRevoke(t *testing.T) {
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
	decisionKey := core.AuthorizationKeyV2(secret, false, "grant-fixture")
	if err := manager.CreateApproval(decisionKey, "APPROVAL", "command", "private-session"); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(path, secretPath)
	page, err := reader.Grants(ctx, 100)
	if err != nil || len(page.Items) != 1 || page.Items[0].Status != "active" || !page.Items[0].Revocable {
		t.Fatalf("history %+v %v", page, err)
	}
	item := page.Items[0]
	wire, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{item.LocalID(), item.LocalTag(), decisionKey, "private-session"} {
		if value == "" || strings.Contains(string(wire), value) {
			t.Fatal("history leaked verification data")
		}
	}
	if err := reader.RevokeGrant(ctx, item.LocalID(), "wrong-tag"); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("stale %v", err)
	}
	if err := reader.RevokeGrant(ctx, item.LocalID(), item.LocalTag()); err != nil {
		t.Fatal(err)
	}
	if err := reader.RevokeGrant(ctx, item.LocalID(), item.LocalTag()); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("replayed %v", err)
	}
	page, err = reader.Grants(ctx, 100)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("revoked still visible %+v %v", page, err)
	}
}

func TestGrantHistoryOmitsTamperedAndMalformedConsumedRows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, secretPath := filepath.Join(dir, "state.db"), filepath.Join(dir, "secret.key")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	key, err := db.EnsureSecret(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(writer, key)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewReader(path, secretPath)
	create := func(name string) GrantSummary {
		t.Helper()
		decisionKey := core.AuthorizationKeyV2(key, false, name)
		if err := manager.CreateApproval(decisionKey, "APPROVAL", "command", "private-session"); err != nil {
			t.Fatal(err)
		}
		page, err := reader.Grants(ctx, 100)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("history %+v %v", page, err)
		}
		return page.Items[0]
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	tampered := create("tampered")
	if _, err := raw.Exec("UPDATE approvals SET decision='BLOCKED' WHERE id=?", tampered.LocalID()); err != nil {
		t.Fatal(err)
	}
	if err := reader.RevokeGrant(ctx, tampered.LocalID(), tampered.LocalTag()); err == nil {
		t.Fatal("tampered grant revoked")
	}
	malformed := create("malformed")
	if _, err := raw.Exec("UPDATE approvals SET consumed_at='' WHERE id=?", malformed.LocalID()); err != nil {
		t.Fatal(err)
	}
	if err := reader.RevokeGrant(ctx, malformed.LocalID(), malformed.LocalTag()); err == nil {
		t.Fatal("malformed consumed grant revoked")
	}
	current := create("current")
	page, err := reader.Grants(ctx, 100)
	if err != nil || page.Rejected != 2 || len(page.Items) != 1 || page.Items[0].LocalID() != current.LocalID() {
		t.Fatalf("history %+v %v", page, err)
	}
	if err := reader.RevokeGrant(ctx, current.LocalID(), current.LocalTag()); err != nil {
		t.Fatal(err)
	}
}

func TestGrantAndResponseServicesNeverInitializeMissingState(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	path, secretPath := filepath.Join(dir, "state.db"), filepath.Join(dir, "secret.key")
	reader := NewReader(path, secretPath)
	page, err := reader.Grants(ctx, 100)
	if err != nil || page.Database != "missing" || page.Secret != "unknown" || len(page.Items) != 0 {
		t.Fatalf("missing %+v %v", page, err)
	}
	if _, err := reader.Grants(ctx, 101); !errors.Is(err, db.ErrReadQuery) {
		t.Fatalf("limit %v", err)
	}
	if err := reader.RevokeGrant(ctx, "missing", "tag"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing revoke %v", err)
	}
	if receipt, err := reader.RespondPending(ctx, "missing", "tag", core.DecisionApproval, "once"); !errors.Is(err, os.ErrNotExist) || receipt.Recorded {
		t.Fatalf("missing response %+v %v", receipt, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing state was initialized")
	}
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	page, err = reader.Grants(ctx, 100)
	if err != nil || page.Database != "ready" || page.Secret != "unavailable" {
		t.Fatalf("no key %+v %v", page, err)
	}
	if err := reader.RevokeGrant(ctx, "missing", "tag"); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatalf("no key revoke %v", err)
	}
	if receipt, err := reader.RespondPending(ctx, "missing", "tag", core.DecisionApproval, "once"); !errors.Is(err, approve.ErrPendingIntegrity) || receipt.Recorded {
		t.Fatalf("no key response %+v %v", receipt, err)
	}
	if _, err := os.Stat(secretPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("approval key was initialized")
	}
}

func TestGrantDetailIsExplicitVerifiedAndPrivate(t *testing.T) {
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
	decisionKey := core.AuthorizationKeyV2(secret, false, "grant detail")
	pending, err := manager.QueueApprovalRequest(ctx, approve.ApprovalRequest{DecisionKey: decisionKey, Command: "echo private-operation", Reason: "review", Cwd: "/private/location", Source: "hook", ActionKind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := manager.RespondPending(ctx, pending, core.DecisionApproval, "command", approve.ResponseWeb, "strict"); err != nil || !receipt.Recorded {
		t.Fatalf("response %+v %v", receipt, err)
	}
	reader := NewReader(path, secretPath)
	page, err := reader.Grants(ctx, 100)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("history %+v %v", page, err)
	}
	item := page.Items[0]
	wire, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if item.Reference == "" || strings.Contains(string(wire), "private-operation") || strings.Contains(string(wire), item.LocalID()) {
		t.Fatal("list leaked or lacked safe reference")
	}
	detail, err := reader.RevealGrant(ctx, item.LocalID(), item.LocalTag())
	if err != nil || !detail.Available || detail.Command != "echo private-operation" || detail.Cwd != "/private/location" || detail.Summary.Reference != item.Reference {
		t.Fatalf("reveal %+v %v", detail, err)
	}
	if _, err := reader.RevealGrant(ctx, item.LocalID(), "old tag"); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatalf("stale detail %v", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approval_display SET cwd='/tampered' WHERE grant_id=?", item.LocalID()); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.RevealGrant(ctx, item.LocalID(), item.LocalTag()); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatalf("tampered detail %v", err)
	}
}
