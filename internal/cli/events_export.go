package cli

import (
	"encoding/json"
	"io"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

// v2 deliberately omits commands, arguments, free-form reasons, metadata,
// sessions, workspaces, approval IDs and judge text (including on old rows).
type eventExportV2 struct {
	db.EventAnalysis
	ID                 int64  `json:"id"`
	Timestamp          string `json:"timestamp"`
	Decision           string `json:"decision"`
	StructuralDecision string `json:"structural_decision,omitempty"`
	Profile            string `json:"profile"`
	Source             string `json:"source"`
	Agent              string `json:"agent"`
}

type eventsEnvelopeV2 struct {
	SchemaVersion int             `json:"schema_version"`
	Events        []eventExportV2 `json:"events"`
}

func writeEventsV2(w io.Writer, events []db.EventRecord) error {
	envelope := eventsEnvelopeV2{SchemaVersion: 2, Events: make([]eventExportV2, 0, len(events))}
	for i := range events {
		e := &events[i]
		envelope.Events = append(envelope.Events, eventExportV2{
			EventAnalysis: e.EventAnalysis, ID: e.ID, Timestamp: exportTimestamp(e.Timestamp),
			Decision: exportDecision(e.Decision), StructuralDecision: exportDecision(e.StructuralDecision),
			Source: exportLabel(e.Source, "hook", "run", "codex-shell", "mcp-proxy", "shell"),
			Agent:  exportLabel(e.Agent, "claude", "codex", "manual"), Profile: exportLabel(e.Profile, "relaxed", "balanced", "strict", "custom"),
		})
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(envelope)
}

func exportLabel(value string, allowed ...string) string {
	for _, item := range allowed {
		if item == value {
			return value
		}
	}
	return "unknown"
}

func exportDecision(value string) string {
	return exportLabel(value, string(core.DecisionSafe), string(core.DecisionCaution), string(core.DecisionApproval), string(core.DecisionBlocked))
}

func exportTimestamp(value string) string {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return ""
	}
	return parsed.UTC().Format(time.RFC3339Nano)
}
