package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWebReaderNeverCreatesOrMigrates(t *testing.T) {
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "missing", "fuse.db")
	if _, err := OpenReadDB(ctx, missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created state directory: %v", err)
	}
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.db.Exec("UPDATE schema_meta SET value='8' WHERE key='version'"); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReadDB(ctx, path); !errors.Is(err, ErrReadSchema) {
		t.Fatalf("old schema: %v", err)
	}
	var version string
	if err := writer.db.QueryRow("SELECT value FROM schema_meta WHERE key='version'").Scan(&version); err != nil || version != "8" {
		t.Fatalf("schema mutated: %s %v", version, err)
	}
	if _, err := writer.db.Exec("UPDATE schema_meta SET value=? WHERE key='version'", currentSchemaVersion()); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.db.Exec("DELETE FROM events"); err == nil {
		t.Fatal("read connection allowed a write")
	}
	if _, err := reader.db.Exec("PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.db.Exec("DELETE FROM events"); err == nil {
		t.Fatal("read-only URI allowed a write")
	}
}

func TestWebEventsCursorAndSummary(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)
	at := from.Add(time.Hour).Format(TimestampMillisFormat)
	// A large synthetic history, without any real command or session data.
	_, err = writer.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100000)
 INSERT INTO events(timestamp,decision,effective_decision,source,agent,metadata,command,analysis_status,policy_state)
 SELECT ?, 'SAFE', CASE WHEN i%2=0 THEN 'APPROVAL' ELSE 'SAFE' END, 'hook','claude',CASE WHEN i%5=0 THEN 'dry-run' ELSE '' END,'private-fixture','complete','primary' FROM n`, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writer.db.Exec(`INSERT INTO events(timestamp,decision,source,agent,metadata) VALUES(?, 'APPROVAL', 'unknown-private','private-agent','old marker'),(?, 'BLOCKED','hook','claude','')`, from.Format(TimestampMillisFormat), until.Format(TimestampMillisFormat)); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	window := ReadWindow{From: from, Until: until}
	first, err := reader.Events(ctx, ReadEventQuery{Window: window})
	if err != nil || len(first.Events) != 50 || first.NextBefore != first.Events[49].ID {
		t.Fatalf("first page %d %d %v", len(first.Events), first.NextBefore, err)
	}
	done := make(chan error, 1)
	go func() {
		_, e := writer.db.Exec(`INSERT INTO events(timestamp,decision,source,agent) VALUES(?,'SAFE','run','manual')`, at)
		done <- e
	}()
	second, err := reader.Events(ctx, ReadEventQuery{Window: window, Before: first.NextBefore})
	if err != nil || len(second.Events) != 50 || second.Events[0].ID >= first.NextBefore {
		t.Fatalf("second page %d %v", len(second.Events), err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if first.Events[0].Source != "unknown" || first.Events[0].Agent != "unknown" || first.Events[0].EffectiveDecision != "APPROVAL" {
		t.Fatalf("legacy normalization: %+v", first.Events[0])
	}
	if _, err := writer.db.Exec(`INSERT INTO events(timestamp,decision,source,user_response) VALUES (?,'APPROVAL','tui','approved_via_tui (scope: once)'), (?,'BLOCKED','tui','denied_via_tui'), (?,'APPROVAL','web','approved_via_web (scope: once)'), (?,'BLOCKED','web','denied_via_web'), (?,'APPROVAL','web','approved_via_tui (scope: once)')`, at, at, at, at, at); err != nil {
		t.Fatal(err)
	}
	summary, err := reader.Summary(ctx, window)
	if err != nil || summary.Total != 100007 || summary.ApprovalRequired != 50001 || summary.DryRun != 20000 || summary.BySource["unknown"] != 1 || summary.ObservedApprovals != 2 || summary.ObservedDenials != 2 || summary.BySource["web"] != 3 || summary.ApprovalBySourceAgent["web/unknown"] != 0 || summary.ApprovalBySourceAgent["tui/unknown"] != 0 {
		t.Fatalf("summary %+v %v", summary, err)
	}
	if _, err = reader.Events(ctx, ReadEventQuery{Window: window, Limit: 101}); !errors.Is(err, ErrReadQuery) {
		t.Fatalf("oversized page %v", err)
	}
	if _, err = reader.Events(ctx, ReadEventQuery{Window: window, Source: "private-agent"}); !errors.Is(err, ErrReadQuery) {
		t.Fatalf("unknown filter %v", err)
	}
	filtered, err := reader.Events(ctx, ReadEventQuery{Window: window, Source: "unknown", Limit: 1})
	if err != nil || len(filtered.Events) != 1 || filtered.NextBefore != 0 {
		t.Fatalf("filter %+v %v", filtered, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = reader.Summary(canceled, window); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestReadExistingSecretDoesNotInitialize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	if _, err := ReadExistingApprovalSecret(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("secret was created")
	}
	if err := os.WriteFile(path, make([]byte, 33), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadExistingApprovalSecret(path); err == nil {
		t.Fatal("oversized key accepted")
	}
	if err := os.WriteFile(path, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if key, err := ReadExistingApprovalSecret(path); err != nil || len(key) != 32 {
		t.Fatalf("existing key: %v", err)
	}
}

func BenchmarkWebReadSummary(b *testing.B) {
	ctx := context.Background()
	path := filepath.Join(b.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		b.Fatal(err)
	}
	defer writer.Close()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	window := ReadWindow{From: from, Until: from.Add(24 * time.Hour)}
	_, err = writer.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100000)
 INSERT INTO events(timestamp,decision,effective_decision,source,agent,metadata,analysis_status,policy_state)
 SELECT ?, CASE i%4 WHEN 0 THEN 'SAFE' WHEN 1 THEN 'CAUTION' WHEN 2 THEN 'APPROVAL' ELSE 'BLOCKED' END,
 CASE i%3 WHEN 0 THEN 'APPROVAL' WHEN 1 THEN 'SAFE' ELSE 'BLOCKED' END,
 CASE i%4 WHEN 0 THEN 'hook' WHEN 1 THEN 'run' WHEN 2 THEN 'codex-shell' ELSE 'mcp-proxy' END,
 CASE i%3 WHEN 0 THEN 'claude' WHEN 1 THEN 'codex' ELSE 'manual' END,
 CASE i%5 WHEN 0 THEN 'dry-run' ELSE '' END,CASE i%3 WHEN 0 THEN 'complete' WHEN 1 THEN 'incomplete' ELSE 'unknown' END,'primary' FROM n`, from.Format(TimestampMillisFormat))
	if err != nil {
		b.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		b.Fatal(err)
	}
	defer reader.Close()
	if _, err = reader.Summary(ctx, window); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := reader.Summary(ctx, window)
		if err != nil || s.Total != 100000 {
			b.Fatalf("summary %d %v", s.Total, err)
		}
	}
}

func TestReadDatabaseEscapedURIAndPrivateMode(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	original := filepath.Join(dir, "origin.db")
	writer, err := OpenDB(original)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state # percent%.db")
	if err := os.Rename(original, path); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenReadDB(ctx, path); err == nil {
			t.Fatal("insecure file mode accepted")
		}
	}
}

func TestWebSummaryJudgeEvidenceAndBuckets(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)
	_, err = writer.db.Exec(`INSERT INTO events(timestamp,decision,structural_decision,judge_decision,judge_error,judge_latency_ms,judge_applied,source,agent,analysis_status,analysis_reason_codes,policy_state)
  VALUES (?,'APPROVAL','SAFE','SAFE','',12,0,'hook','claude','complete','["known_safe","private-code"]','primary'),
  (?,'SAFE','CAUTION','SAFE','',18,1,'run','manual','complete','["known_safe","known_safe"]','primary'),
  (?,'SAFE','SAFE','SAFE','private-error',0,0,'hook','claude','unknown','[]','unknown')`, from.Format(TimestampMillisFormat), from.Add(time.Hour).Format(TimestampMillisFormat), from.Add(time.Hour).Format(TimestampMillisFormat))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	summary, err := reader.Summary(ctx, ReadWindow{From: from, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Judge.Evaluated != 3 || summary.Judge.Comparable != 2 || summary.Judge.Agreed != 1 || summary.Judge.Errors != 1 || summary.Judge.Applied != 1 || summary.Judge.LatencySamples != 2 || summary.Judge.AverageLatencyMs != 15 {
		t.Fatalf("judge: %+v", summary.Judge)
	}
	if len(summary.Buckets) != 2 || summary.Buckets[0].Count != 1 || summary.Buckets[1].Count != 2 {
		t.Fatalf("buckets: %+v", summary.Buckets)
	}
	stats, err := reader.StatsV2Source(ctx, ReadWindow{From: from, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total != 3 || stats.ByAnalysisReason["known_safe"] != 2 || len(stats.ByAnalysisReason) != 1 || stats.ApprovalBySourceAgent["hook/claude"] != 1 {
		t.Fatalf("stats: %+v", stats)
	}
}

func TestWebPendingReadBoundedAndExact(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	id := "a4e935b2-fe65-46f8-bb92-3726debc4568"
	other := "f8e01641-2591-4a14-9f2d-c81ea9fa18bf"
	now := time.Now().UTC()
	req := PendingRequest{ID: id, DecisionKey: "synthetic-key", Command: "echo benign", Reason: "fixture", Source: "hook", Cwd: "/tmp", WorkspaceRoot: "/tmp", ActionKind: "shell", AuthorizationVersion: 2, HMAC: "synthetic-hmac", CreatedAt: now.Format(TimestampMillisFormat), ExpiresAt: now.Add(time.Minute).Format(TimestampMillisFormat)}
	if err = writer.InsertPendingRequest(req); err != nil {
		t.Fatal(err)
	}
	oversized := req
	oversized.ID = other
	oversized.Command = strings.Repeat("q ", 35000)
	if err = writer.InsertPendingRequest(oversized); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	page, err := reader.PendingRows(ctx, 0, 1)
	if err != nil || len(page.Rows) != 1 || page.NextAfter <= 0 || page.Rows[0].Request != req || page.Rows[0].Oversized {
		t.Fatalf("first page %+v %v", page, err)
	}
	next, err := reader.PendingRows(ctx, page.NextAfter, 1)
	if err != nil || len(next.Rows) != 1 || !next.Rows[0].Oversized || len(next.Rows[0].Request.Command) > 65536 {
		t.Fatalf("oversized row not bounded %v", err)
	}
	got, err := reader.PendingRow(ctx, id)
	if err != nil || got.Request != req {
		t.Fatalf("exact row %+v %v", got, err)
	}
	got, err = reader.PendingRow(ctx, other)
	if err != nil || !got.Oversized {
		t.Fatalf("oversized detail not rejected %v", err)
	}
	if _, err = reader.PendingRows(ctx, 0, 101); !errors.Is(err, ErrReadQuery) {
		t.Fatalf("limit %v", err)
	}
	if _, err = reader.PendingRow(ctx, "bad"); !errors.Is(err, ErrReadQuery) {
		t.Fatalf("bad id %v", err)
	}
	if err = writer.DeletePendingRequest(id); err != nil {
		t.Fatal(err)
	}
	if _, err = reader.PendingRow(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted request %v", err)
	}
}

func TestWebEventDetailBounds(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err = writer.db.Exec(`INSERT INTO events(command,reason,decision) VALUES (?,'synthetic','SAFE')`, strings.Repeat("q ", 20000)); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	row, err := reader.Event(ctx, 1)
	if err != nil || row.ID != 1 || row.Decision != "SAFE" {
		t.Fatalf("detail %+v %v", row, err)
	}
	raw, err := reader.EventText(ctx, 1)
	if err != nil || !raw.Truncated || len(raw.Command) != 16384 {
		t.Fatalf("detail unbounded: %v", err)
	}
	if _, err = reader.Event(ctx, 0); !errors.Is(err, ErrReadQuery) {
		t.Fatalf("invalid event ID %v", err)
	}
	if _, err = reader.EventText(ctx, 0); !errors.Is(err, ErrReadQuery) {
		t.Fatalf("invalid reveal ID %v", err)
	}
}

func TestWebEventDetailMatchesListProjection(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	for _, record := range []EventRecord{
		{Command: "private fixture", Source: "hook", Agent: "claude", Decision: "APPROVAL", StructuralDecision: "CAUTION", Profile: "strict", Metadata: "dry-run", EventAnalysis: EventAnalysis{EffectiveDecision: "BLOCKED", AnalysisStatus: "incomplete", MinimumDecision: "APPROVAL", PolicyState: "primary", AnalysisReasonCodes: []string{"dynamic_target"}, AnalysisInputs: 1}},
		{Command: "private legacy", Source: "tui", Agent: "manual", Decision: "APPROVAL", UserResponse: "approved_via_tui (scope: once)", Profile: "custom"},
		{Command: "private web approval", Source: "web", Decision: "APPROVAL", UserResponse: "approved_via_web (scope: once)"},
		{Command: "private web denial", Source: "web", Decision: "BLOCKED", UserResponse: "denied_via_web"},
		{Command: "mismatched origin", Source: "web", Decision: "APPROVAL", UserResponse: "approved_via_tui (scope: once)"},
		{Command: "private unsupported", Source: "unrecognized source", Agent: "unknown agent", Decision: "unknown outcome", StructuralDecision: "unknown structural", Profile: "legacy profile"},
	} {
		if err = writer.LogEvent(&record); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	now := time.Now()
	page, err := reader.Events(ctx, ReadEventQuery{Window: ReadWindow{From: now.Add(-time.Hour), Until: now.Add(time.Hour)}})
	if err != nil || len(page.Events) != 6 {
		t.Fatalf("page: %+v %v", page, err)
	}
	for _, listed := range page.Events {
		detail, err := reader.Event(ctx, listed.ID)
		if err != nil || !reflect.DeepEqual(listed, detail) {
			t.Fatalf("inconsistent metadata projection for %d: %+v != %+v (%v)", listed.ID, listed, detail, err)
		}
	}
}
