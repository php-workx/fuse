package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/policy"
)

func TestEventsVersionedExportDoesNotExposeApprovalOrRequestData(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := database.LogEvent(&db.EventRecord{Command: "echo synthetic password=dont-export", Decision: "SAFE", ApprovalID: "secret-approval-id", SessionID: "private-session", Cwd: "/tmp/private-workspace", Metadata: "private metadata approval-action:shell", JudgeReasoning: "private reasoning"}); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"schema-version": "2", "json": "true"} {
		flags := eventsCmd.Flags()
		if err := flags.Set(name, value); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = flags.Set(name, flags.Lookup(name).DefValue) })
	}
	output, _, err := captureCLIOutput(t, func() error { return eventsCmd.RunE(eventsCmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"dont-export", "secret-approval-id", "private-session", "private-workspace", "private metadata", "approval-action:shell", "private reasoning", "echo synthetic"} {
		if strings.Contains(output, secret) {
			t.Errorf("export includes %q", secret)
		}
	}
	var report struct {
		SchemaVersion int              `json:"schema_version"`
		Events        []map[string]any `json:"events"`
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != 2 || len(report.Events) != 1 || report.Events[0]["analysis_status"] != "unknown" {
		t.Fatalf("bad export: %s", output)
	}
}

func TestVersionedStatsAndReplayOmitRequestDetails(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := database.LogEvent(&db.EventRecord{Command: "just private-task", Decision: "CAUTION", Source: "hook", Agent: "claude", Cwd: "/tmp/private-workspace", WorkspaceRoot: "/tmp/private-workspace"}); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	for _, command := range []*cobra.Command{statsCmd, testReplayEventsCmd} {
		flags := command.Flags()
		for name, value := range map[string]string{"schema-version": "2", "json": "true"} {
			if err := flags.Set(name, value); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = flags.Set(name, flags.Lookup(name).DefValue) })
		}
		out, _, err := captureCLIOutput(t, func() error { return command.RunE(command, nil) })
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "private-task") || strings.Contains(out, "private-workspace") {
			t.Errorf("%s leaks local request details", command.Name())
		}
		var envelope map[string]any
		if err := json.Unmarshal([]byte(out), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope["schema_version"] != float64(2) {
			t.Errorf("%s missing version: %s", command.Name(), out)
		}
	}
}

func TestVersionedEmptyEventsAndLegacyArray(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	for _, tc := range []struct {
		version int
		want    string
	}{{1, "[]"}, {2, `"events": []`}} {
		out, _, err := captureCLIOutput(t, func() error { return runEvents(&eventsOptions{json: true, schemaVersion: tc.version}) })
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, tc.want) || !json.Valid([]byte(out)) {
			t.Fatalf("version %d output %q", tc.version, out)
		}
	}
}

func TestDoctorReportsConfiguredMatcherCoverage(t *testing.T) {
	settings := make(map[string]interface{})
	mergeFuseHook(settings)
	if got := installedFuseMatcherSummary(settings); !strings.Contains(got, "Bash: yes") || !strings.Contains(got, "MCP: yes") || !strings.Contains(got, "native file: 0/4") {
		t.Fatalf("normal install summary %q", got)
	}
	mergeFuseSecureNativeFileHooks(settings)
	if got := installedFuseMatcherSummary(settings); !strings.Contains(got, "native file: 4/4") {
		t.Fatalf("secure install summary %q", got)
	}
	entries := settings["hooks"].(map[string]interface{})["PreToolUse"].([]interface{})
	for _, entry := range entries {
		matcher := entry.(map[string]interface{})
		if matcher["matcher"] == "Read" {
			hooks := matcher["hooks"].([]interface{})
			hooks[0].(map[string]interface{})["timeout"] = float64(1)
		}
	}
	if got := installedFuseMatcherSummary(settings); !strings.Contains(got, "native file: 3/4") {
		t.Fatalf("malformed native hook must not count as configured: %q", got)
	}
}

func TestReplayHistoricalMetadataAndDenominatorsCountEachRowOnce(t *testing.T) {
	database, err := db.OpenDB(filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	rows := []db.EventRecord{
		{Decision: "APPROVAL", Source: "mcp-proxy", EventAnalysis: db.EventAnalysis{AnalysisStatus: "complete", PolicyState: "default"}},
		{Command: "Read synthetic-local-path", Decision: "APPROVAL", Source: "hook", EventAnalysis: db.EventAnalysis{AnalysisStatus: "incomplete", PolicyState: "primary"}},
		{Decision: "BLOCKED", Source: "hook", EventAnalysis: db.EventAnalysis{PolicyState: "invalid"}},
		{Command: "echo synthetic", Decision: "SAFE", Source: "hook"},
		{Command: "echo synthetic", Decision: "PENDING", Source: "hook"},
		{Command: "Read synthetic-local-path", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)"},
		{Command: "echo synthetic", Decision: "APPROVAL", Source: "tui", UserResponse: "approved_via_tui (scope: once)"},
	}
	for i := range rows {
		if err := database.LogEvent(&rows[i]); err != nil {
			t.Fatal(err)
		}
	}
	report, err := buildReplayEventsReport(database, policy.NewEvaluator(nil), nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Total != 7 || report.NonShellEvents != 4 || report.UnreplayableEvents != 1 ||
		report.UnrecognizedHistoricalDecisionEvents != 1 || report.ClassifiedEvents != 2 ||
		report.ComparableEvents != 1 || report.ComparableExcludedEvents != 6 ||
		report.HistoricalApprovalEvents != 4 || report.HistoricalByDecision["APPROVAL"] != 4 ||
		report.HistoricalAnalysisByStatus["unknown"] != 5 || report.HistoricalAnalysisByStatus["complete"] != 1 ||
		report.HistoricalAnalysisByStatus["incomplete"] != 1 || report.HistoricalPolicyByState["unknown"] != 4 ||
		report.HistoricalPolicyByState["invalid"] != 1 || report.HistoricalPolicyByState["primary"] != 1 ||
		report.HistoricalPolicyByState["default"] != 1 {
		t.Fatalf("historical metadata and denominators must count rows once: %+v", report)
	}
}
