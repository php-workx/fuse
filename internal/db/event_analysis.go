package db

import (
	"encoding/json"
	"slices"

	"github.com/php-workx/fuse/internal/core"
)

// EventAnalysis is diagnostic metadata only; it is never used to authorize an action.
type EventAnalysis struct {
	EffectiveDecision   string   `json:"effective_decision,omitempty"`
	AnalysisStatus      string   `json:"analysis_status"`
	MinimumDecision     string   `json:"minimum_decision,omitempty"`
	AnalysisReasonCodes []string `json:"analysis_reason_codes,omitempty"`
	PolicyState         string   `json:"policy_state"`
	AnalysisSubcommands int      `json:"analysis_subcommands,omitempty"`
	AnalysisInputs      int      `json:"analysis_inputs,omitempty"`
}

// NewEventAnalysis records only stable evidence labels and counts, never input identities.
func NewEventAnalysis(result *core.ClassifyResult, state string, effective core.Decision) EventAnalysis {
	event := EventAnalysis{PolicyState: state, EffectiveDecision: string(effective)}
	if result != nil && result.Evidence.Status != "" {
		event.AnalysisStatus = string(result.Evidence.Status)
		event.MinimumDecision = string(result.AnalysisFloor())
		event.AnalysisReasonCodes = slices.Clone(result.Evidence.Codes)
		event.AnalysisSubcommands = len(result.SubResults)
		event.AnalysisInputs = len(result.InputDigests)
	}
	event.normalize()
	return event
}

func (e *EventAnalysis) normalize() {
	switch core.AnalysisStatus(e.AnalysisStatus) {
	case core.AnalysisComplete, core.AnalysisUnknownSimple, core.AnalysisIncomplete:
	default:
		e.AnalysisStatus = "unknown"
		e.MinimumDecision = ""
		e.AnalysisReasonCodes = nil
		e.AnalysisSubcommands = 0
		e.AnalysisInputs = 0
	}
	switch core.Decision(e.EffectiveDecision) {
	case core.DecisionSafe, core.DecisionCaution, core.DecisionApproval, core.DecisionBlocked:
	default:
		e.EffectiveDecision = ""
	}
	switch core.Decision(e.MinimumDecision) {
	case core.DecisionSafe, core.DecisionCaution, core.DecisionApproval, core.DecisionBlocked:
	default:
		e.MinimumDecision = ""
	}
	switch e.PolicyState {
	case "primary", "default", "last_known_good", "invalid":
	default:
		e.PolicyState = "unknown"
	}
	e.AnalysisSubcommands = max(0, e.AnalysisSubcommands)
	e.AnalysisInputs = max(0, e.AnalysisInputs)
	var codes []string
	for _, code := range e.AnalysisReasonCodes {
		if isEvidenceCode(code) && !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	e.AnalysisReasonCodes = codes
}

// Only defined labels are persisted; arbitrary request text cannot become a code.
var evidenceCodeLabels = []string{
	core.EvidenceKnownSafe, core.EvidenceUserPolicy, core.EvidenceBuiltinRule, core.EvidenceHardcodedBlock, core.EvidenceKnownRisk,
	core.EvidenceUnknownCommand, core.EvidenceDynamicExecutable, core.EvidenceDynamicTarget, core.EvidenceDynamicPayload, core.EvidenceDynamicContext,
	core.EvidenceShellDialectUnsupported, core.EvidenceParseError, core.EvidenceWrapperIncomplete, core.EvidenceInspectionMissing,
	core.EvidenceInspectionTruncated, core.EvidenceInspectionUnavailable, core.EvidenceInspectionUnsupported, core.EvidenceFileInspected,
	core.EvidenceBudgetExhausted, core.EvidenceInlineIncomplete, core.EvidenceBinaryIdentity, "sensitive_redirect",
}

func isEvidenceCode(code string) bool { return slices.Contains(evidenceCodeLabels, code) }

func encodeAnalysisCodes(codes []string) string {
	// JSON marshaling a slice of strings cannot fail.
	data, _ := json.Marshal(append([]string{}, codes...))
	return string(data)
}

func decodeAnalysisCodes(data string) []string {
	var codes []string
	if err := json.Unmarshal([]byte(data), &codes); err != nil {
		return nil
	}
	return codes
}

const shellApprovalActionMetadata = "approval-action:shell"

// ApprovalActionMetadata labels a verified pending response without retaining request details.
func ApprovalActionMetadata(actionKind string) string {
	switch actionKind {
	case "shell":
		return shellApprovalActionMetadata
	case "native_file":
		return "approval-action:native_file"
	case "mcp_tool":
		return "approval-action:mcp_tool"
	default:
		return "approval-action:unknown"
	}
}
