package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/monitor"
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

func writeStatsV2(w io.Writer, summary db.EventSummary) error {
	return writeDiagnosticEnvelope(w, monitor.SafeStatsV2(summary))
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
