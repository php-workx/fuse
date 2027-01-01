package db

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEventAnalysisMigrationPreservesLegacyRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v8.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureSchemaMeta(raw); err != nil {
		t.Fatal(err)
	}
	for _, step := range migrationSteps[:8] {
		if err := step.apply(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec(`INSERT INTO events(command,decision) VALUES('legacy event','SAFE')`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		database, err := OpenDB(path)
		if err != nil {
			t.Fatal(err)
		}
		var status, minimum, codes, state string
		if err := database.db.QueryRow(`SELECT analysis_status,minimum_decision,analysis_reason_codes,policy_state FROM events WHERE command='legacy event'`).Scan(&status, &minimum, &codes, &state); err != nil {
			t.Fatal(err)
		}
		if status != "unknown" || minimum != "" || codes != "[]" || state != "unknown" {
			t.Fatalf("misleading legacy metadata: %q %q %q %q", status, minimum, codes, state)
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEventAnalysisRoundTripAndSummary(t *testing.T) {
	database, err := OpenDB(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	events := []EventRecord{
		{Command: "echo sample", Decision: "SAFE", Source: "hook", Agent: "claude"},
		{Command: "synthetic", Decision: "APPROVAL", Source: "hook", Agent: "claude", EventAnalysis: EventAnalysis{AnalysisStatus: "incomplete", MinimumDecision: "APPROVAL", PolicyState: "last_known_good", AnalysisReasonCodes: []string{"dynamic_executable", "dynamic_executable", "secret-request-text"}, AnalysisSubcommands: 2, AnalysisInputs: 1}},
		{Command: "unknown", Decision: "SAFE", Source: "run", Agent: "manual", EventAnalysis: EventAnalysis{AnalysisStatus: "unknown_simple", MinimumDecision: "SAFE", PolicyState: "default", AnalysisReasonCodes: []string{"unknown_command"}}},
	}
	for i := range events {
		if err := database.LogEvent(&events[i]); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := database.ListEventsForReplay(0)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	got := rows[1].EventAnalysis
	if got.AnalysisStatus != "incomplete" || got.MinimumDecision != "APPROVAL" || got.PolicyState != "last_known_good" || got.AnalysisSubcommands != 2 || got.AnalysisInputs != 1 || !reflect.DeepEqual(got.AnalysisReasonCodes, []string{"dynamic_executable"}) {
		t.Fatalf("bad roundtrip: %+v", got)
	}
	summary, err := database.SummarizeEvents()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	var gotSummary map[string]map[string]int
	// The total is an integer; use raw messages to inspect the new maps only.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	gotSummary = make(map[string]map[string]int)
	for _, key := range []string{"by_analysis_status", "by_analysis_reason", "by_policy_state", "approval_by_source_agent"} {
		var counts map[string]int
		if err := json.Unmarshal(fields[key], &counts); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		gotSummary[key] = counts
	}
	if gotSummary["by_analysis_status"]["unknown"] != 1 || gotSummary["by_analysis_status"]["incomplete"] != 1 || gotSummary["by_analysis_reason"]["dynamic_executable"] != 1 || gotSummary["by_policy_state"]["last_known_good"] != 1 || gotSummary["approval_by_source_agent"][sourceAgentKey("hook", "claude")] != 1 {
		t.Fatalf("bad summary %v", gotSummary)
	}
}

func TestEventMigrationRollbackAndRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v8-rollback.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err := ensureSchemaMeta(raw); err != nil {
		t.Fatal(err)
	}
	for _, step := range migrationSteps[:8] {
		if err := step.apply(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec(`ALTER TABLE events ADD COLUMN effective_decision TEXT`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO events(command,decision) VALUES('preserve event','SAFE')`); err != nil {
		t.Fatal(err)
	}
	if database, err := OpenDB(path); err == nil {
		database.Close()
		t.Fatal("partial migration accepted")
	}
	if v, err := readSchemaVersion(raw); err != nil || v != "8" {
		t.Fatalf("version=%s err=%v", v, err)
	}
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('events') WHERE name IN ('analysis_status','minimum_decision')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial columns %d err=%v", count, err)
	}
	if _, err := raw.Exec(`ALTER TABLE events DROP COLUMN effective_decision`); err != nil {
		t.Fatal(err)
	}
	database, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	events, err := database.ListEventsForReplay(0)
	if err != nil || len(events) != 1 || events[0].Command != "preserve event" || events[0].AnalysisStatus != "unknown" {
		t.Fatalf("events=%v err=%v", events, err)
	}
}

func TestApprovalSourceAgentCountsEffectiveBeforeLegacyOutcome(t *testing.T) {
	database, err := OpenDB(filepath.Join(t.TempDir(), "approval-counts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, event := range []EventRecord{
		{Command: "synthetic denied", Decision: "BLOCKED", Source: "hook", Agent: "claude", EventAnalysis: EventAnalysis{EffectiveDecision: "APPROVAL"}},
		{Command: "synthetic approved", Decision: "APPROVAL", Source: "hook", Agent: "claude", EventAnalysis: EventAnalysis{EffectiveDecision: "APPROVAL"}},
		{Command: "synthetic legacy", Decision: "APPROVAL", Source: "hook", Agent: "codex"},
		{Command: "synthetic known safe", Decision: "APPROVAL", Source: "run", Agent: "manual", EventAnalysis: EventAnalysis{EffectiveDecision: "SAFE"}},
		{Command: "synthetic protected block", Decision: "BLOCKED", Source: "hook", Agent: "claude", EventAnalysis: EventAnalysis{EffectiveDecision: "BLOCKED"}},
	} {
		if err := database.LogEvent(&event); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := database.SummarizeEvents()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"hook/claude": 2, "hook/codex": 1}
	if !reflect.DeepEqual(summary.ApprovalBySourceAgent, want) {
		t.Fatalf("approval counts got %v want %v", summary.ApprovalBySourceAgent, want)
	}
}

func TestFrequentApprovalsRequiresRecordedUserApproval(t *testing.T) {
	database, err := OpenDB(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, record := range []EventRecord{
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)", Metadata: "approval-action:shell"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: session)", Metadata: "approval-action:shell"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "web", UserResponse: "approved_via_web (scope: once)", Metadata: "approval-action:shell"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "web", UserResponse: "approved_via_tui (scope: once)", Metadata: "approval-action:shell"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_web (scope: once)", Metadata: "approval-action:shell"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "web", UserResponse: "approved_via_web (scope: once)", Metadata: "approval-action:mcp_tool"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "web", UserResponse: "approved_via_web (scope: once)", Metadata: "approval-action:native_file"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "web", UserResponse: "approved_via_web (scope: once)"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "web", UserResponse: "denied_via_web", Metadata: "approval-action:shell"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "hook"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "denied_via_tui"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)", Metadata: "approval-action:native_file"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)", Metadata: "approval-action:mcp_tool"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)", Metadata: "approval-action:shell-extra"},
		{Command: "synthetic granted", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)", Metadata: "approval-action:unknown"},
		{Command: "synthetic pending", Decision: "APPROVAL", Source: "hook"},
		{Command: "synthetic pending", Decision: "APPROVAL", Source: "hook"},
		{Command: "synthetic unknown", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: unknown)", Metadata: "approval-action:shell"},
		{Command: "synthetic unknown", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: unknown)", Metadata: "approval-action:shell"},
		{Command: "", Decision: "APPROVAL", Source: "mcp-proxy"},
		{Command: "", Decision: "APPROVAL", Source: "mcp-proxy"},
	} {
		if err := database.LogEvent(&record); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := database.FrequentApprovals(2)
	if err != nil || len(recs) != 1 || recs[0].Command != "synthetic granted" || recs[0].Count != 3 {
		t.Fatalf("recommendations must count only actual recorded approvals: %+v, %v", recs, err)
	}
}
