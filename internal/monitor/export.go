package monitor

import (
	"strings"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

// EventExportV2 deliberately omits commands, arguments, free-form reasons,
// sessions, workspaces, approval IDs and judge text, including on old rows.
type EventExportV2 struct {
	db.EventAnalysis
	ID                 int64  `json:"id"`
	Timestamp          string `json:"timestamp"`
	Decision           string `json:"decision"`
	StructuralDecision string `json:"structural_decision,omitempty"`
	Profile            string `json:"profile"`
	Source             string `json:"source"`
	Agent              string `json:"agent"`
}

type EventsEnvelopeV2 struct {
	SchemaVersion int             `json:"schema_version"`
	Events        []EventExportV2 `json:"events"`
}

func EventsV2(events []db.EventRecord) EventsEnvelopeV2 {
	envelope := EventsEnvelopeV2{SchemaVersion: 2, Events: make([]EventExportV2, 0, len(events))}
	for i := range events {
		e := &events[i]
		envelope.Events = append(envelope.Events, projectEvent(e.EventAnalysis, e.ID, e.Timestamp, e.Decision, e.StructuralDecision, e.Source, e.Agent, e.Profile))
	}
	return envelope
}

func EventsV2FromRead(page db.ReadEventPage) EventsEnvelopeV2 {
	envelope := EventsEnvelopeV2{SchemaVersion: 2, Events: make([]EventExportV2, 0, len(page.Events))}
	for i := range page.Events {
		e := &page.Events[i]
		envelope.Events = append(envelope.Events, projectEvent(e.EventAnalysis, e.ID, e.Timestamp, e.Decision, e.StructuralDecision, e.Source, e.Agent, e.Profile))
	}
	return envelope
}

func projectEvent(analysis db.EventAnalysis, id int64, timestamp, decision, structural, source, agent, profile string) EventExportV2 {
	return EventExportV2{
		EventAnalysis: analysis, ID: id, Timestamp: ExportTimestamp(timestamp),
		Decision: ExportDecision(decision), StructuralDecision: ExportDecision(structural),
		Source: ExportLabel(source, "hook", "run", "codex-shell", "mcp-proxy", "shell"), Agent: ExportLabel(agent, "claude", "codex", "manual"),
		Profile: ExportLabel(profile, "relaxed", "balanced", "strict", "custom"),
	}
}

func ExportLabel(value string, allowed ...string) string {
	for _, item := range allowed {
		if item == value {
			return value
		}
	}
	return "unknown"
}

func ExportDecision(value string) string {
	return ExportLabel(value, string(core.DecisionSafe), string(core.DecisionCaution), string(core.DecisionApproval), string(core.DecisionBlocked))
}

func ExportTimestamp(value string) string {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return ""
	}
	return parsed.UTC().Format(time.RFC3339Nano)
}

// SafeStatsV2 keeps the original schema and normalizes every free-form dimension.
func SafeStatsV2(summary db.EventSummary) db.EventSummary {
	summary.ByWorkspace = nil
	summary.ByDecision = exportCounts(summary.ByDecision, ExportDecision)
	summary.BySource = exportCounts(summary.BySource, exportSource)
	summary.ByAgent = exportCounts(summary.ByAgent, exportAgent)
	summary.BySourceAgent = exportCounts(summary.BySourceAgent, normalizedSourceAgent)
	summary.ApprovalBySourceAgent = exportCounts(summary.ApprovalBySourceAgent, normalizedSourceAgent)
	summary.AnalysisBySourceAgent = exportCounts(summary.AnalysisBySourceAgent, func(s string) string {
		pair, status, _ := strings.Cut(s, " / ")
		return normalizedSourceAgent(pair) + " / " + exportStatus(status)
	})
	summary.ByAnalysisStatus = exportCounts(summary.ByAnalysisStatus, exportStatus)
	summary.ByPolicyState = exportCounts(summary.ByPolicyState, func(s string) string {
		return ExportLabel(s, "default", "primary", "last_known_good", "invalid", "unknown")
	})
	return summary
}

func exportCounts(counts map[string]int, normalize func(string) string) map[string]int {
	result := make(map[string]int)
	for k, v := range counts {
		result[normalize(k)] += v
	}
	return result
}

func exportSource(s string) string {
	return ExportLabel(s, "hook", "run", "codex-shell", "mcp-proxy", "shell")
}
func exportAgent(s string) string { return ExportLabel(s, "claude", "codex", "manual") }
func exportStatus(s string) string {
	return ExportLabel(s, "complete", "incomplete", "unknown_simple", "unknown")
}

func normalizedSourceAgent(s string) string {
	source, agent, _ := strings.Cut(s, "/")
	return exportSource(source) + "/" + exportAgent(agent)
}
