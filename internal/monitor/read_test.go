package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestMonitorReadMissingDoesNotCreateState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	reader := NewReader(filepath.Join(dir, "fuse.db"), filepath.Join(dir, "secret.key"))
	ctx := context.Background()
	page, err := reader.Pending(ctx, PendingQuery{})
	if err != nil || page.Database != "missing" || len(page.Items) != 0 {
		t.Fatalf("missing page %+v %v", page, err)
	}
	now := time.Now()
	events, err := reader.Events(ctx, db.ReadEventQuery{Window: db.ReadWindow{From: now.Add(-time.Hour), Until: now}})
	if err != nil || len(events.Events) != 0 {
		t.Fatalf("missing events %+v %v", events, err)
	}
	if _, err := reader.Events(ctx, db.ReadEventQuery{}); !errors.Is(err, db.ErrReadQuery) {
		t.Fatalf("invalid query ignored: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state created %v", err)
	}
}

func TestMonitorPendingPrivacyAndIntegrity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fuse.db")
	secretPath := filepath.Join(dir, "secret.key")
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
	ctx := context.Background()
	create := func(command string, once bool) db.PendingRequest {
		t.Helper()
		p, err := manager.QueueApprovalRequest(ctx, approve.ApprovalRequest{DecisionKey: core.AuthorizationKeyV2(secret, once, "synthetic", command), Command: command, Reason: "private reason", Source: "hook", ActionKind: "shell", Cwd: dir, SessionID: "private-session"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ordinary := create("echo safe\x1b[31m\u202e", true)
	redacted := create("echo token=private-fixture", false)
	tampered := create("echo private-tampered", false)
	oversized := create("echo "+strings.Repeat("q ", 35000), false)
	if err := writer.DeletePendingRequest(tampered.ID); err != nil {
		t.Fatal(err)
	}
	tampered.Source = "run"
	if err := writer.InsertPendingRequest(tampered); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(path, secretPath)
	page, err := reader.Pending(ctx, PendingQuery{})
	if err != nil || len(page.Items) != 2 || page.Rejected != 2 {
		t.Fatalf("pending %+v %v", page, err)
	}
	wire, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	for _, secretText := range []string{ordinary.ID, ordinary.DecisionKey, ordinary.HMAC, "private-session", "private reason", "private-fixture", dir, "echo safe"} {
		if strings.Contains(string(wire), secretText) {
			t.Fatalf("page leaked %q", secretText)
		}
	}
	detail, err := reader.RevealPending(ctx, ordinary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.Complete || len(detail.Scopes) != 1 || detail.Scopes[0] != "once" || strings.Contains(detail.Command, "\x1b") || strings.Contains(detail.Command, "\u202e") || !strings.Contains(detail.Command, `\u001b`) || !strings.Contains(detail.Command, `\u202e`) {
		t.Fatalf("display %+v", detail)
	}
	hidden, err := reader.RevealPending(ctx, redacted.ID)
	if err != nil || hidden.Complete || len(hidden.Scopes) != 0 {
		t.Fatalf("redacted request actionable %+v %v", hidden, err)
	}
	if _, err := reader.RevealPending(ctx, oversized.ID); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatalf("oversized: %v", err)
	}
	first, err := reader.Pending(ctx, PendingQuery{Limit: 1})
	if err != nil || len(first.Items) != 1 || first.NextAfter <= 0 {
		t.Fatalf("first page %+v %v", first, err)
	}
	next, err := reader.Pending(ctx, PendingQuery{After: first.NextAfter, Limit: 1})
	if err != nil || len(next.Items) != 1 || next.Items[0].LocalID() == first.Items[0].LocalID() {
		t.Fatalf("pending cursor %+v %v", next, err)
	}
	if _, err := reader.RevealPending(ctx, tampered.ID); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatalf("tamper %v", err)
	}
	if err := os.Remove(secretPath); err != nil {
		t.Fatal(err)
	}
	page, err = reader.Pending(ctx, PendingQuery{})
	if err != nil || page.Secret != "unavailable" || len(page.Items) != 0 {
		t.Fatalf("lost secret %+v %v", page, err)
	}
	if _, err := os.Stat(secretPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("secret recreated")
	}
}

func TestMonitorPrivateEventAndV2Export(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err = writer.LogEvent(&db.EventRecord{Command: "echo private-fixture", Reason: "private reason", Source: "tui", Agent: "private-agent", Decision: "APPROVAL", UserResponse: "approved_via_tui (scope: once)", SessionID: "private-session", Cwd: "/tmp/private-dir"}); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(path, filepath.Join(t.TempDir(), "secret.key"))
	ctx := context.Background()
	now := time.Now()
	page, err := reader.Events(ctx, db.ReadEventQuery{Window: db.ReadWindow{From: now.Add(-time.Hour), Until: now.Add(time.Hour)}})
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("page %+v %v", page, err)
	}
	detail, err := reader.Event(ctx, page.Events[0].ID)
	if err != nil || detail.Response != "approved" {
		t.Fatalf("detail %+v %v", detail, err)
	}
	actual, err := json.Marshal(EventsV2FromRead(page))
	if err != nil {
		t.Fatal(err)
	}
	old, err := writer.ListEvents(&db.EventFilter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(EventsV2(old))
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(expected) {
		t.Fatalf("web and CLI v2 differ:\n%s\n%s", actual, expected)
	}
	for _, private := range []string{"private-fixture", "private reason", "private-agent", "private-session", "private-dir", "approved_via_tui"} {
		if strings.Contains(string(actual), private) {
			t.Fatalf("export leaks %s", private)
		}
	}
	stats, err := reader.StatsV2(ctx, db.ReadWindow{From: now.Add(-time.Hour), Until: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	legacyStats, err := writer.SummarizeEvents()
	if err != nil {
		t.Fatal(err)
	}
	actualStats, _ := json.Marshal(stats)
	expectedStats, _ := json.Marshal(SafeStatsV2(legacyStats))
	if string(actualStats) != string(expectedStats) {
		t.Fatalf("web and CLI v2 stats differ:\n%s\n%s", actualStats, expectedStats)
	}
	revealed, err := reader.RevealEvent(ctx, detail.ID)
	if err != nil || revealed.Command != "echo private-fixture" {
		t.Fatalf("reveal %+v %v", revealed, err)
	}
}

func TestMonitorStatusDoesNotRefreshPolicy(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	path := filepath.Join(os.Getenv("FUSE_HOME"), "state", "fuse.db")
	secret := filepath.Join(os.Getenv("FUSE_HOME"), "state", "secret.key")
	reader := NewReader(path, secret)
	ctx := context.Background()
	status := reader.Status(ctx)
	if status.Database != "missing" || status.Mode != "disabled" || status.Profile != "relaxed" || status.Policy != "default" {
		t.Fatalf("initial: %+v", status)
	}
	policyPath := filepath.Join(os.Getenv("FUSE_HOME"), "config", "policy.yaml")
	if err := os.MkdirAll(filepath.Dir(policyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policyPath, []byte("rules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status = reader.Status(ctx)
	if status.Policy != "primary" {
		t.Fatalf("configured policy: %+v", status)
	}
	if _, err := os.Stat(policyPath + ".lkg"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read refreshed last-known-good")
	}
	if err := os.WriteFile(policyPath, []byte("rules: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if status = reader.Status(ctx); status.Policy != "invalid" {
		t.Fatalf("invalid policy: %+v", status)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status created state directory")
	}
}

func TestMonitorSummaryReadyMissingAndInvalidWindow(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state", "fuse.db")
	reader := NewReader(path, filepath.Join(dir, "key"))
	now := time.Now()
	window := db.ReadWindow{From: now.Add(-time.Hour), Until: now.Add(time.Hour)}
	empty, err := reader.Summary(ctx, window)
	if err != nil || empty.Total != 0 || empty.Buckets == nil {
		t.Fatalf("missing summary: %+v %v", empty, err)
	}
	if _, err = os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("summary created state: %v", err)
	}
	if _, err = reader.Summary(ctx, db.ReadWindow{}); !errors.Is(err, db.ErrReadQuery) {
		t.Fatalf("invalid range: %v", err)
	}
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	for _, decision := range []string{"SAFE", "APPROVAL", "BLOCKED"} {
		if err = writer.LogEvent(&db.EventRecord{Command: "synthetic private", Source: "hook", Decision: decision}); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := reader.Summary(ctx, window)
	if err != nil || summary.Total != 3 || summary.ApprovalRequired != 1 || summary.ByEffectiveDecision["BLOCKED"] != 1 {
		t.Fatalf("summary %+v %v", summary, err)
	}
	invalid := NewReader(filepath.Join(dir, "not-a-db"), filepath.Join(dir, "key"))
	if err = os.WriteFile(invalid.databasePath, []byte("not SQLite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = invalid.Summary(ctx, window); err == nil {
		t.Fatal("corrupt database treated as an empty summary")
	}
}

func TestMonitorInventoryProviderCopyAndLocalMode(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	dir := os.Getenv("FUSE_HOME")
	reader := NewReader(filepath.Join(dir, "state", "fuse.db"), filepath.Join(dir, "state", "key"))
	with := reader.WithInventory(func(_ context.Context, cfg *config.Config) IntegrationInventory {
		if cfg == nil {
			t.Fatal("valid default config absent")
		}
		inventory := UnknownInventory()
		inventory.Codex.State = "configured"
		inventory.Codex.Mode = "fallback"
		return inventory
	})
	if status := reader.Status(context.Background()); status.Integrations.Codex.State != "unavailable" {
		t.Fatal("original reader mutated")
	}
	if status := with.Status(context.Background()); status.Integrations.Codex.Mode != "fallback" || status.Integrations.LiveCertification != "unverified" {
		t.Fatalf("provider missing %+v", status)
	}
	if err := config.EnsureDirectories(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.EnabledMarkerPath(), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if status := with.Status(context.Background()); status.Mode != "enabled" {
		t.Fatalf("enabled mode: %+v", status)
	}
	if err := os.WriteFile(config.DryRunMarkerPath(), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if status := with.Status(context.Background()); status.Mode != "enabled" {
		t.Fatalf("enabled overrides dry-run marker: %+v", status)
	}
	if err := os.Remove(config.EnabledMarkerPath()); err != nil {
		t.Fatal(err)
	}
	if status := with.Status(context.Background()); status.Mode != "dry_run" {
		t.Fatalf("dry run mode: %+v", status)
	}
}

func TestMonitorRevealEventPreservesEmbeddedNUL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	database, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err = database.LogEvent(&db.EventRecord{Command: "echo before\x00; echo after", Reason: "left\x00right", Decision: "SAFE", Source: "hook"}); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(path, filepath.Join(dir, "key"))
	detail, err := reader.RevealEvent(context.Background(), 1)
	if err != nil || !detail.Complete || !strings.Contains(detail.Command, `before\u0000; echo after`) || !strings.Contains(detail.Reason, `left\u0000right`) {
		t.Fatalf("incomplete or silently shortened projection: %+v %v", detail, err)
	}
}

func TestMonitorStatusReflectsExistingModeAndSecretWithoutWriting(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	ctx := context.Background()
	path, secretPath := config.DBPath(), config.SecretPath()
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader := NewReader(path, secretPath)
	if status := reader.Status(ctx); status.Database != "ready" || status.Secret != "unavailable" || status.Mode != "disabled" {
		t.Fatalf("no key %+v", status)
	}
	if _, err := db.EnsureSecret(secretPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.DryRunMarkerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if status := reader.Status(ctx); status.Secret != "available" || status.Mode != "dry_run" {
		t.Fatalf("dry run %+v", status)
	}
	if err := os.WriteFile(config.EnabledMarkerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if status := reader.Status(ctx); status.Mode != "enabled" {
		t.Fatalf("enabled %+v", status)
	}
	if err := os.Remove(config.EnabledMarkerPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(config.EnabledMarkerPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if status := reader.Status(ctx); status.Mode != "invalid" {
		t.Fatalf("invalid mode %+v", status)
	}
}
