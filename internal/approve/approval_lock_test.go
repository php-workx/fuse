package approve

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestIntegrity_LockHeldAcrossVerificationAndConsumption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	d, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	m, err := NewManager(d, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	if err = m.CreateApproval("key", "APPROVAL", "once", "session"); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(75)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		a, e := d.ConsumeVerifiedApproval(context.Background(), "key", "session", "", func(a db.Approval) error { e := m.verifyApproval(a); close(entered); <-release; return e }, nil)
		if e == nil && (a == nil || a.Decision != "APPROVAL" || a.ConsumedAt == nil) {
			t.Error("verified grant missing after release")
		}
		done <- e
	}()
	<-entered
	_, updateErr := raw.Exec("UPDATE approvals SET decision='BLOCKED' WHERE decision_key='key'")
	close(release)
	if updateErr == nil {
		t.Fatal("second DB writer changed verified row before consumption")
	}
	t.Logf("concurrent writer blocked: %v", updateErr)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if v, err := m.ConsumeApproval("key", "session"); err != nil || v != "" {
		t.Fatalf("once grant remained reusable: %s %v", v, err)
	}
}

func TestIntegrity_TwoManagersRaceToResolveOnePending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	a, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	m1, err := NewManager(a, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	m2, err := NewManager(b, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	p, err := m1.QueueApprovalRequest(context.Background(), ApprovalRequest{DecisionKey: "key", Command: "echo harmless", SessionID: "session"})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	out := make(chan error, 2)
	var wg sync.WaitGroup
	for _, m := range []*Manager{m1, m2} {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; out <- m.CreatePendingApproval(p, "APPROVAL", "once") }()
	}
	close(start)
	wg.Wait()
	close(out)
	successes := 0
	for err := range out {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("one pending ID created %d grants", successes)
	}
	if v, err := m2.ConsumePendingApproval(context.Background(), p.DecisionKey, p.SessionID, p.ID); err != nil || v != core.DecisionApproval {
		t.Fatalf("cannot consume proper once: %s %v", v, err)
	}
	if v, err := m1.ConsumePendingApproval(context.Background(), p.DecisionKey, p.SessionID, p.ID); err != nil || v != "" {
		t.Fatalf("reused once: %s %v", v, err)
	}
}

func TestIntegrity_ConcurrentSecretInitializationSameKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	secretPath := filepath.Join(dir, "secret.key")
	a, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	type result struct {
		k []byte
		e error
	}
	start := make(chan struct{})
	out := make(chan result, 2)
	for _, d := range []*db.DB{a, b} {
		go func() { <-start; k, e := d.EnsureApprovalSecret(secretPath); out <- result{k, e} }()
	}
	close(start)
	var r1, r2 result
	select {
	case r1 = <-out:
	case <-time.After(5 * time.Second):
		t.Fatal("secret race hung")
	}
	select {
	case r2 = <-out:
	case <-time.After(5 * time.Second):
		t.Fatal("secret race hung")
	}
	if r1.e != nil || r2.e != nil || len(r1.k) != 32 || len(r2.k) != 32 || string(r1.k) != string(r2.k) {
		t.Fatalf("secret initialization inconsistent: %v %v (keys never logged)", r1.e, r2.e)
	}
}

func TestIntegrity_CanceledQueueMustNotPublishPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	d, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	m, err := NewManager(d, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	tx, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		p db.PendingRequest
		e error
	}
	out := make(chan result, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		p, e := m.QueueApprovalRequest(ctx, ApprovalRequest{DecisionKey: "key", Command: "echo harmless", SessionID: "session"})
		out <- result{p, e}
	}()
	<-started
	select {
	case r := <-out:
		t.Fatalf("pending insertion failed to wait on write lock: %v", r.e)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var r result
	select {
	case r = <-out:
	case <-time.After(3 * time.Second):
		t.Fatal("canceled queue hung")
	}
	rows, err := d.ListPendingRequests()
	if err != nil {
		t.Fatal(err)
	}
	if r.e == nil || len(rows) != 0 {
		t.Fatalf("canceled queue published stale actionable row (returned success=%v; rows=%d)", r.e == nil, len(rows))
	}
}
