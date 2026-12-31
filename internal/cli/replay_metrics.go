package cli

import (
	"strings"

	"github.com/php-workx/fuse/internal/adapters"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func notShellReplay(event *db.EventRecord) bool {
	// TUI rows record approval responses, not new shell classifications.
	if event.Source == "tui" || event.Source == "mcp-proxy" || strings.HasPrefix(event.Command, "mcp__") {
		return true
	}
	if event.Source != "hook" {
		return false
	}
	name, _, _ := strings.Cut(event.Command, " ")
	switch name {
	case "Read", "Write", "Edit", "MultiEdit":
		return true
	}
	return false
}

// Non-shell and missing-command rows have historical diagnostic value but
// cannot be reconstructed as shell requests. Non-shell takes precedence.
func replayableShellEvent(report *replayEventsReport, event *db.EventRecord) bool {
	if notShellReplay(event) {
		report.NonShellEvents++
		return false
	}
	if strings.TrimSpace(event.Command) == "" {
		report.UnreplayableEvents++
		return false
	}
	return true
}

func knownReplayDecision(decision string) bool {
	switch core.Decision(decision) {
	case core.DecisionSafe, core.DecisionCaution, core.DecisionApproval, core.DecisionBlocked:
		return true
	default:
		return false
	}
}

// Keep the original normalized label in the legacy histogram and matrix,
// but distinguish rows without an actual historical classification tier.
func recordHistoricalDecision(report *replayEventsReport, label string) string {
	decision := normalizeReplayDecision(label)
	report.Total++
	report.HistoricalByDecision[decision]++
	if decision == string(core.DecisionApproval) {
		report.HistoricalApprovalEvents++
	}
	if !knownReplayDecision(decision) {
		report.UnrecognizedHistoricalDecisionEvents++
	}
	return decision
}

func recordReplayArtifactMarkers(report *replayEventsReport, command string) bool {
	redacted := containsRedactionMarker(command)
	truncated := strings.Contains(command, "…[truncated]")
	if redacted {
		report.RedactedEvents++
	}
	if truncated {
		report.TruncatedEvents++
	}
	return redacted || truncated
}

func recordReplayEvidence(report *replayEventsReport, result *core.ClassifyResult) {
	report.ClassifiedEvents++
	report.AnalysisByStatus[string(result.Evidence.Status)]++
	if result.Evidence.Status == core.AnalysisUnknownSimple {
		report.UnknownSimpleEvents++
	}
	if result.AnalysisFloor() != core.DecisionSafe {
		for _, code := range result.Evidence.Codes {
			report.MandatoryReasonCounts[code]++
		}
	}
}

func replayProfileResult(result *core.ClassifyResult, cfg *config.Config) *core.ClassifyResult {
	if cfg == nil {
		return result
	}
	if effective := adapters.EffectiveDecision(result, nil, cfg); effective != result.Decision {
		return result.WithDecision(effective, "profile decision without judge")
	}
	return result
}

type replayComparableKeys struct{ all, old, current map[string]bool }

func (keys replayComparableKeys) record(report *replayEventsReport, result *core.ClassifyResult, oldDecision string) {
	report.ComparableEvents++
	keys.all[result.DecisionKey] = true
	if oldDecision == string(core.DecisionApproval) {
		report.ComparableHistoricalApprovalEvents++
		keys.old[result.DecisionKey] = true
	}
	if result.Decision == core.DecisionApproval {
		report.ComparableCurrentApprovalEvents++
		keys.current[result.DecisionKey] = true
	}
}

func (keys replayComparableKeys) finish(report *replayEventsReport) {
	report.ComparableExcludedEvents = report.Total - report.ComparableEvents
	report.ComparableUniqueKeys = len(keys.all)
	report.ComparableHistoricalApprovalKeys = len(keys.old)
	report.ComparableCurrentApprovalKeys = len(keys.current)
	for key := range keys.current {
		if !keys.old[key] {
			report.ComparableNewApprovalPromptKeys++
		}
	}
}

func recordDecisionMatrix(report *replayEventsReport, oldDecision string, decision core.Decision) {
	newDecision := string(decision)
	report.CurrentByDecision[newDecision]++
	if report.DecisionMatrix[oldDecision] == nil {
		report.DecisionMatrix[oldDecision] = make(map[string]int)
	}
	report.DecisionMatrix[oldDecision][newDecision]++
}

func recordHistoricalReplayMetadata(report *replayEventsReport, event *db.EventRecord) string {
	oldDecision := recordHistoricalDecision(report, event.Decision)
	report.HistoricalAnalysisByStatus[event.AnalysisStatus]++
	report.HistoricalPolicyByState[event.PolicyState]++
	return oldDecision
}

func replaySourceAgent(event *db.EventRecord) string {
	return exportLabel(event.Source, "hook", "run", "codex-shell", "mcp-proxy", "shell") + "/" + exportLabel(event.Agent, "claude", "codex", "manual")
}
