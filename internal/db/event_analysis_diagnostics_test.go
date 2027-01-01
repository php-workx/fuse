package db

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/core"
)

func TestNewEventAnalysisKeepsEvidenceButNotInputIdentity(t *testing.T) {
	result := &core.ClassifyResult{
		Evidence:     core.NewAnalysisEvidence(core.AnalysisIncomplete, core.EvidenceDynamicTarget, core.DecisionApproval),
		SubResults:   []core.SubCommandResult{{Command: "synthetic private command"}},
		InputDigests: []core.InputDigest{{Digest: "synthetic-private-digest"}, {}},
	}
	result.Evidence.Codes = append(result.Evidence.Codes, core.EvidenceDynamicTarget, "synthetic-private-label")
	observed := NewEventAnalysis(result, "primary", core.DecisionApproval)
	if observed.AnalysisStatus != "incomplete" || observed.MinimumDecision != "APPROVAL" || observed.EffectiveDecision != "APPROVAL" || observed.PolicyState != "primary" || observed.AnalysisSubcommands != 1 || observed.AnalysisInputs != 2 || !slices.Equal(observed.AnalysisReasonCodes, []string{core.EvidenceDynamicTarget}) {
		t.Fatalf("unexpected observation: %+v", observed)
	}
	if len(result.Evidence.Codes) != 3 || result.Evidence.Codes[2] != "synthetic-private-label" {
		t.Fatal("diagnostic normalization modified classifier evidence")
	}
	payload, err := json.Marshal(observed)
	if err != nil || strings.Contains(string(payload), "synthetic-private") {
		t.Fatalf("diagnostic retains private input: %s (%v)", payload, err)
	}
	unclassified := NewEventAnalysis(nil, "invalid", core.DecisionBlocked)
	if unclassified.AnalysisStatus != "unknown" || unclassified.MinimumDecision != "" || unclassified.EffectiveDecision != "BLOCKED" || unclassified.PolicyState != "invalid" || unclassified.AnalysisInputs != 0 || len(unclassified.AnalysisReasonCodes) != 0 {
		t.Fatalf("unclassified failure inferred analysis: %+v", unclassified)
	}
}

func TestApprovalActionMetadataOnlyLabelsKnownActionKinds(t *testing.T) {
	for _, tc := range []struct{ kind, want string }{
		{"shell", "approval-action:shell"},
		{"native_file", "approval-action:native_file"},
		{"mcp_tool", "approval-action:mcp_tool"},
		{"synthetic-private-action", "approval-action:unknown"},
	} {
		if got := ApprovalActionMetadata(tc.kind); got != tc.want {
			t.Errorf("action kind %q mapped to %q, want %q", tc.kind, got, tc.want)
		}
	}
}

func TestMalformedRecordedEvidenceDoesNotLeakIntoDiagnostics(t *testing.T) {
	database, err := OpenDB(filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if version, err := database.SchemaVersion(); err != nil || version != currentSchemaVersion() {
		t.Fatalf("opened schema version=%q err=%v", version, err)
	}
	for _, row := range []struct{ command, codes string }{
		{"synthetic malformed", "not-json-synthetic-private"},
		{"synthetic untrusted", `["dynamic_target","dynamic_target","synthetic-private-label"]`},
	} {
		event := &EventRecord{Command: row.command, Decision: "APPROVAL", EventAnalysis: EventAnalysis{AnalysisStatus: "incomplete", MinimumDecision: "APPROVAL", PolicyState: "primary"}}
		if err := database.LogEvent(event); err != nil {
			t.Fatal(err)
		}
		// Simulate malformed persisted metadata in this disposable database only.
		if _, err := database.db.Exec(`UPDATE events SET analysis_reason_codes=? WHERE command=?`, row.codes, row.command); err != nil {
			t.Fatal(err)
		}
	}
	events, err := database.ListEventsForReplay(0)
	if err != nil || len(events) != 2 {
		t.Fatalf("event count=%d err=%v", len(events), err)
	}
	for _, event := range events {
		if event.Command == "synthetic malformed" && len(event.AnalysisReasonCodes) != 0 {
			t.Fatalf("malformed evidence retained: %+v", event.EventAnalysis)
		}
		if event.Command == "synthetic untrusted" && !slices.Equal(event.AnalysisReasonCodes, []string{core.EvidenceDynamicTarget}) {
			t.Fatalf("untrusted or duplicate evidence retained: %+v", event.EventAnalysis)
		}
	}
	summary, err := database.SummarizeEvents()
	if err != nil || len(summary.ByAnalysisReason) != 1 || summary.ByAnalysisReason[core.EvidenceDynamicTarget] != 1 {
		t.Fatalf("summary included malformed, private, or duplicate evidence: %v (%v)", summary.ByAnalysisReason, err)
	}
}

func TestSummaryRejectsMissingDiagnosticColumnsInsteadOfReturningPartialCounts(t *testing.T) {
	for _, tc := range []struct{ column, message string }{
		{"analysis_status", "summarize analysis:"},
		{"effective_decision", "summarize analysis source/agent:"},
	} {
		t.Run(tc.column, func(t *testing.T) {
			database, err := OpenDB(filepath.Join(t.TempDir(), "synthetic.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if err := database.LogEvent(&EventRecord{Command: "synthetic observation", Decision: "SAFE"}); err != nil {
				t.Fatal(err)
			}
			// Simulate damaged metadata schema after a successful open.
			if _, err := database.db.Exec("ALTER TABLE events RENAME COLUMN " + tc.column + " TO missing_diagnostic"); err != nil {
				t.Fatal(err)
			}
			summary, err := database.SummarizeEvents()
			if err == nil || !strings.Contains(err.Error(), tc.message) || summary.Total != 0 {
				t.Fatalf("expected error instead of partial summary: %+v (%v)", summary, err)
			}
		})
	}
}
