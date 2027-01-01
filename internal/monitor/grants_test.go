package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
