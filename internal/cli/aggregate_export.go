package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/php-workx/fuse/internal/db"
)

func validateDiagnosticVersion(version int, jsonOutput bool) error {
	if version < 0 || version > 2 {
		return fmt.Errorf("unsupported diagnostic schema version %d", version)
	}
	if version == 2 && !jsonOutput {
		return fmt.Errorf("--schema-version 2 requires --json")
	}
	return nil
}

func writeDiagnosticEnvelope(w io.Writer, report any) error {
	envelope := struct {
		SchemaVersion int `json:"schema_version"`
		Report        any `json:"report"`
	}{2, report}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(envelope)
}

func exportCounts(counts map[string]int, normalize func(string) string) map[string]int {
	result := make(map[string]int)
	for key, count := range counts {
		result[normalize(key)] += count
	}
	return result
}

func normalizedSourceAgent(label string) string {
	source, agent, _ := strings.Cut(label, "/")
	return exportLabel(source, "hook", "run", "codex-shell", "mcp-proxy", "shell") + "/" + exportLabel(agent, "claude", "codex", "manual")
}

func exportStatus(value string) string {
	return exportLabel(value, "complete", "incomplete", "unknown_simple", "unknown")
}

func exportPolicyState(value string) string {
	return exportLabel(value, "default", "primary", "last_known_good", "invalid", "unknown")
}

func writeStatsV2(w io.Writer, summary db.EventSummary) error {
	// Preserve aggregates only; workspace paths and unrecognized free-form labels
	// cannot enter a versioned export.
	summary.ByWorkspace = nil
	summary.ByDecision = exportCounts(summary.ByDecision, exportDecision)
	summary.BySource = exportCounts(summary.BySource, func(s string) string { return exportLabel(s, "hook", "run", "codex-shell", "mcp-proxy", "shell") })
	summary.ByAgent = exportCounts(summary.ByAgent, func(s string) string { return exportLabel(s, "claude", "codex", "manual") })
	summary.BySourceAgent = exportCounts(summary.BySourceAgent, normalizedSourceAgent)
	summary.ApprovalBySourceAgent = exportCounts(summary.ApprovalBySourceAgent, normalizedSourceAgent)
	summary.AnalysisBySourceAgent = exportCounts(summary.AnalysisBySourceAgent, func(s string) string {
		pair, status, _ := strings.Cut(s, " / ")
		return normalizedSourceAgent(pair) + " / " + exportStatus(status)
	})
	summary.ByAnalysisStatus = exportCounts(summary.ByAnalysisStatus, exportStatus)
	summary.ByPolicyState = exportCounts(summary.ByPolicyState, exportPolicyState)
	return writeDiagnosticEnvelope(w, summary)
}

func exportDecisionMatrix(matrix map[string]map[string]int) map[string]map[string]int {
	safe := make(map[string]map[string]int)
	for old, row := range matrix {
		key := exportDecision(old)
		if safe[key] == nil {
			safe[key] = make(map[string]int)
		}
		for current, count := range row {
			safe[key][exportDecision(current)] += count
		}
	}
	return safe
}

func writeReplayV2(w io.Writer, report *replayEventsReport) error {
	safe := *report
	safe.HistoricalByDecision = exportCounts(report.HistoricalByDecision, exportDecision)
	safe.CurrentByDecision = exportCounts(report.CurrentByDecision, exportDecision)
	safe.DecisionMatrix = exportDecisionMatrix(report.DecisionMatrix)
	safe.RemainingClusters = nil
	safe.ReplayDriftClusters = nil
	safe.ReplayArtifactClusters = nil
	safe.ClassificationErrorCount = len(report.ClassificationErrors)
	safe.ClassificationErrors = nil
	return writeDiagnosticEnvelope(w, safe)
}
