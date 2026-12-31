package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/policy"
)

func TestClassifierJSONProfile(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	if err := config.EnsureDirectories(); err != nil {
		t.Fatal(err)
	}
	flags := testClassifyCmd.Flags()
	for name, value := range map[string]string{"json": "true", "profile": "strict"} {
		if err := flags.Set(name, value); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = flags.Set(name, flags.Lookup(name).DefValue) })
	}
	out, _, err := captureCLIOutput(t, func() error {
		return testClassifyCmd.RunE(testClassifyCmd, []string{"fuse-synthetic-unknown password=never-export-this"})
	})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{"schema_version": float64(1), "profile": "strict", "structural_decision": "SAFE", "effective_decision": "APPROVAL", "analysis_status": "unknown_simple", "minimum_decision": "SAFE"} {
		if result[k] != v {
			t.Errorf("%s=%v want %v", k, result[k], v)
		}
	}
	if strings.Contains(out, "never-export-this") {
		t.Fatal("raw credential leaked")
	}
	if result["input_hash"] == nil {
		t.Fatal("missing input hash")
	}
}

func TestReplayExplicitProfileAndDenominator(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	if err := config.EnsureDirectories(); err != nil {
		t.Fatal(err)
	}
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []db.EventRecord{
		{Command: "fuse-synthetic-unknown", Decision: "SAFE", Source: "hook"},
		{Command: "fuse-synthetic-unknown", Decision: "SAFE", Source: "hook"},
		{Command: "echo [REDACTED]", Decision: "SAFE", Source: "hook"},
		{Command: "echo data …[truncated]", Decision: "SAFE", Source: "hook"},
	} {
		if err := database.LogEvent(&rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	flags := testReplayEventsCmd.Flags()
	for name, value := range map[string]string{"json": "true", "profile": "strict"} {
		if err := flags.Set(name, value); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = flags.Set(name, flags.Lookup(name).DefValue) })
	}
	out, _, err := captureCLIOutput(t, func() error { return testReplayEventsCmd.RunE(testReplayEventsCmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{"total": float64(4), "profile": "strict", "unknown_simple_events": float64(2), "redacted_events": float64(1), "truncated_events": float64(1), "comparable_events": float64(2), "comparable_new_approval_prompt_keys": float64(1)} {
		if report[k] != v {
			t.Errorf("%s=%v want %v", k, report[k], v)
		}
	}
}

func TestReplaySnapshotIncludesUncheckpointedRowsAndDoesNotMutateSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.db")
	source, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := source.LogEvent(&db.EventRecord{Command: "echo synthetic", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before, wal := read(path), read(path+"-wal")
	copy, cleanup, err := openReplaySnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	events, err := copy.ListEventsForReplay(0)
	if err != nil || len(events) != 1 || events[0].Command != "echo synthetic" {
		t.Fatalf("copy rows=%v err=%v", events, err)
	}
	if err := copy.LogEvent(&db.EventRecord{Command: "echo copy only", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, read(path)) || !bytes.Equal(wal, read(path+"-wal")) {
		t.Fatal("source database or WAL changed")
	}
}

func TestReplayComparableKeysDoNotDoubleCountPreviouslyReviewedCommand(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, rec := range []db.EventRecord{
		{Command: "fuse-synthetic-unknown", Decision: "SAFE", Source: "hook"},
		{Command: "fuse-synthetic-unknown", Decision: "APPROVAL", Source: "hook"},
		{Command: "mcp__test__tool:{}", Decision: "SAFE", Source: "hook"},
	} {
		if err := database.LogEvent(&rec); err != nil {
			t.Fatal(err)
		}
	}
	report, err := buildReplayEventsReport(database, policy.NewEvaluator(nil), nil, 0, 0, config.ProfileDefaults(config.ProfileStrict))
	if err != nil {
		t.Fatal(err)
	}
	if report.ComparableNewApprovalPromptKeys != 0 || report.ComparableEvents != 2 {
		t.Fatalf("new keys=%d comparable=%d", report.ComparableNewApprovalPromptKeys, report.ComparableEvents)
	}
}

func TestReplaySyntheticProfileMatrix(t *testing.T) {
	database, err := db.OpenDB(filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, rec := range []db.EventRecord{
		{Command: "echo sample", Decision: "SAFE", Source: "hook"},
		{Command: "fuse-synthetic-unknown-b5", Decision: "SAFE", Source: "hook"},
		{Command: "fuse-synthetic-unknown-b5", Decision: "SAFE", Source: "hook"},
		{Command: `"$FUSE_SYNTHETIC_EXECUTABLE"`, Decision: "APPROVAL", Source: "hook"},
		{Command: "rm -rf /", Decision: "BLOCKED", Source: "hook"},
		{Command: "echo [REDACTED]", Decision: "SAFE", Source: "hook"},
		{Command: "echo …[truncated]", Decision: "SAFE", Source: "hook"},
	} {
		if err := database.LogEvent(&rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		profile                  string
		currentApproval, newKeys int
	}{{config.ProfileRelaxed, 1, 0}, {config.ProfileStrict, 3, 1}} {
		report, err := buildReplayEventsReport(database, policy.NewEvaluator(nil), nil, 0, 0, config.ProfileDefaults(tc.profile))
		if err != nil {
			t.Fatal(err)
		}
		if report.Total != 7 || report.ComparableEvents != 5 || report.ComparableUniqueKeys != 4 ||
			report.ComparableHistoricalApprovalEvents != 1 || report.ComparableHistoricalApprovalKeys != 1 ||
			report.ComparableCurrentApprovalEvents != tc.currentApproval || report.ComparableNewApprovalPromptKeys != tc.newKeys ||
			report.DecisionMatrix["BLOCKED"]["BLOCKED"] != 1 {
			t.Fatalf("%s unexpected synthetic matrix: %+v", tc.profile, report)
		}
		t.Logf("synthetic %s: %v; total=%d comparable=%d keys=%d historical approval keys=%d current approval keys=%d new=%d",
			tc.profile, report.DecisionMatrix, report.Total, report.ComparableEvents, report.ComparableUniqueKeys,
			report.ComparableHistoricalApprovalKeys, report.ComparableCurrentApprovalKeys, report.ComparableNewApprovalPromptKeys)
	}
}

func TestReplayComparableDenominatorExcludesMissingCommandsAndInvalidDecisions(t *testing.T) {
	database, err := db.OpenDB(filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, rec := range []db.EventRecord{
		{Command: "", Decision: "BLOCKED", Source: "hook", Reason: "synthetic integrity failure"},
		{Command: " \t\n", Decision: "BLOCKED", Source: "hook"},
		{Command: "", Decision: "APPROVAL", Source: "mcp-proxy"},
		{Command: "fuse-synthetic-unknown-b5", Decision: "SAFE", Source: "hook"},
		{Command: "fuse-synthetic-unknown-b5", Decision: " safe ", Source: "hook"},
		{Command: "fuse-synthetic-unknown-b5", Decision: "PENDING", Source: "hook"},
		{Command: "fuse-synthetic-invalid-label", Decision: "UNKNOWN", Source: "hook"},
		{Command: "fuse-synthetic-empty-label", Decision: "", Source: "hook"},
	} {
		if err := database.LogEvent(&rec); err != nil {
			t.Fatal(err)
		}
	}
	report, err := buildReplayEventsReport(database, policy.NewEvaluator(nil), nil, 0, 0, config.ProfileDefaults(config.ProfileStrict))
	if err != nil {
		t.Fatal(err)
	}
	if report.Total != 8 || report.ClassifiedEvents != 5 || report.ComparableEvents != 2 || report.ComparableExcludedEvents != 6 || report.ComparableUniqueKeys != 1 || report.ComparableCurrentApprovalEvents != 2 || report.ComparableNewApprovalPromptKeys != 1 || report.NonShellEvents != 1 ||
		report.ComparableHistoricalApprovalEvents != 0 || report.ComparableHistoricalApprovalKeys != 0 || report.ComparableCurrentApprovalKeys != 1 {
		t.Fatalf("unexpected replay denominator: %+v", report)
	}
	// Retain the legacy diagnostic histogram/matrix even for invalid labels, but
	// never treat them as comparable historical classifications.
	if report.HistoricalByDecision["BLOCKED"] != 2 || report.HistoricalByDecision["PENDING"] != 1 || report.HistoricalByDecision["UNKNOWN"] != 2 || report.DecisionMatrix["PENDING"]["APPROVAL"] != 1 || report.DecisionMatrix["UNKNOWN"]["APPROVAL"] != 2 || len(report.DecisionMatrix["BLOCKED"]) != 0 {
		t.Fatalf("legacy diagnostic counts changed: %+v", report)
	}
	payload, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["unreplayable_events"] != float64(2) || fields["unrecognized_historical_decision_events"] != float64(3) {
		t.Fatalf("missing exclusion counters: %s", payload)
	}
}
