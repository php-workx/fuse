package core

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
)

// AnalysisStatus describes supported analysis coverage, not a proof of safety.
type AnalysisStatus string

const (
	AnalysisComplete      AnalysisStatus = "complete"
	AnalysisUnknownSimple AnalysisStatus = "unknown_simple"
	AnalysisIncomplete    AnalysisStatus = "incomplete"
)

// Analysis reason codes are stable and never contain request data.
const (
	EvidenceKnownSafe               = "known_safe"
	EvidenceUserPolicy              = "user_policy"
	EvidenceBuiltinRule             = "builtin_rule"
	EvidenceHardcodedBlock          = "hardcoded_block"
	EvidenceKnownRisk               = "known_risk"
	EvidenceSensitiveRedirect       = "sensitive_redirect"
	EvidenceUnknownCommand          = "unknown_command"
	EvidenceDynamicExecutable       = "dynamic_executable"
	EvidenceDynamicTarget           = "dynamic_target"
	EvidenceDynamicPayload          = "dynamic_payload"
	EvidenceDynamicContext          = "dynamic_context"
	EvidenceShellDialectUnsupported = "unsupported_shell_dialect"
	EvidenceParseError              = "parse_error"
	EvidenceWrapperIncomplete       = "wrapper_incomplete"
	EvidenceInspectionMissing       = "inspection_missing"
	EvidenceInspectionTruncated     = "inspection_truncated"
	EvidenceInspectionUnavailable   = "inspection_unavailable"
	EvidenceInspectionUnsupported   = "inspection_unsupported"
	EvidenceFileInspected           = "file_inspected"
	EvidenceBudgetExhausted         = "analysis_budget_exhausted"
	EvidenceInlineIncomplete        = "inline_incomplete"
	EvidenceBinaryIdentity          = "binary_identity_unverified"
)

const maxEvidenceCodes = 32

// AnalysisEvidence is independent of the risk tier. A mandatory floor cannot
// be weakened by policy, profile selection, compound aggregation or the judge.
type AnalysisEvidence struct {
	Status          AnalysisStatus
	Codes           []string
	MinimumDecision Decision
}

func NewAnalysisEvidence(status AnalysisStatus, code string, floor Decision) AnalysisEvidence {
	e := AnalysisEvidence{Status: status, MinimumDecision: floor}
	if code != "" {
		e.Codes = []string{code}
	}
	return e
}

func completedEvidence(code string) AnalysisEvidence {
	return NewAnalysisEvidence(AnalysisComplete, code, DecisionSafe)
}

func incompleteEvidence(code string) AnalysisEvidence {
	return NewAnalysisEvidence(AnalysisIncomplete, code, DecisionApproval)
}

// Merge preserves the worst analysis status and floor and deduplicates codes.
func (e *AnalysisEvidence) Merge(other AnalysisEvidence) {
	if e.Status == "" {
		e.Status = AnalysisComplete
	}
	if analysisSeverity(other.Status) > analysisSeverity(e.Status) {
		e.Status = other.Status
	}
	e.MinimumDecision = MaxDecision(e.Floor(), other.Floor())
	for _, code := range other.Codes {
		if code != "" && len(e.Codes) < maxEvidenceCodes && !slices.Contains(e.Codes, code) {
			e.Codes = append(e.Codes, code)
		}
	}
}

func analysisSeverity(status AnalysisStatus) int {
	switch status {
	case AnalysisIncomplete:
		return 2
	case AnalysisUnknownSimple:
		return 1
	default:
		return 0
	}
}

// Floor also treats incomplete status itself as approval-required, so a caller
// cannot accidentally construct an incomplete result with a permissive floor.
func (e AnalysisEvidence) Floor() Decision {
	floor := MaxDecision(DecisionSafe, e.MinimumDecision)
	if e.Status == AnalysisIncomplete {
		return MaxDecision(floor, DecisionApproval)
	}
	return floor
}

func (e AnalysisEvidence) Clone() AnalysisEvidence {
	e.Codes = slices.Clone(e.Codes)
	return e
}

// AnalysisFloor incorporates legacy failure flags until their migration is complete.
func (r *ClassifyResult) AnalysisFloor() Decision {
	floor := r.Evidence.Floor()
	if r.FailClosed || r.ExtractionIncomplete {
		return MaxDecision(floor, DecisionApproval)
	}
	return floor
}

func (r *ClassifyResult) HasIncompleteAnalysis() bool {
	return r.Evidence.Status == AnalysisIncomplete || r.FailClosed || r.ExtractionIncomplete
}

// RequiresScopedApproval prevents broad grants for requests without complete evidence.
func (r *ClassifyResult) RequiresScopedApproval() bool {
	return r.HasIncompleteAnalysis() || r.Evidence.Status == AnalysisUnknownSimple
}

const scopedApprovalPrefix = "unverified:v1:"

// ScopedApprovalKey separates grants for unverified requests from ordinary
// approvals and binds them to the exact raw request and adapter context.
// Track C will strengthen general approval identity and request binding.
func ScopedApprovalKey(decisionKey, raw, cwd, source, sessionID string) string {
	h := sha256.New()
	for _, field := range []string{scopedApprovalPrefix, decisionKey, raw, cwd, source, sessionID} {
		writeField(h, field)
	}
	return scopedApprovalPrefix + hex.EncodeToString(h.Sum(nil))
}

func IsScopedApprovalKey(key string) bool {
	return strings.HasPrefix(key, scopedApprovalPrefix) || strings.HasPrefix(key, "unverified:v2:")
}

func fileInspectionEvidence(inspection *FileInspection) AnalysisEvidence {
	if inspection == nil {
		return completedEvidence("")
	}
	e := inspection.Evidence.Clone()
	if slices.Contains(e.Codes, EvidenceBudgetExhausted) {
		return e
	}
	if !inspection.Exists {
		e.Merge(incompleteEvidence(EvidenceInspectionMissing))
	}
	if inspection.Truncated {
		e.Merge(incompleteEvidence(EvidenceInspectionTruncated))
	}
	if inspection.Exists && inspection.Hash == "" {
		e.Merge(incompleteEvidence(EvidenceInspectionUnavailable))
	} else if inspection.Exists && e.Status != AnalysisIncomplete {
		e.Merge(completedEvidence(EvidenceFileInspected))
	}
	return e
}

func finalizeLegacyEvidence(e *AnalysisEvidence, failClosed, extractionIncomplete bool) {
	e.Merge(completedEvidence(""))
	if failClosed && e.Status != AnalysisIncomplete {
		e.Merge(incompleteEvidence(EvidenceInspectionUnavailable))
	}
	if extractionIncomplete {
		e.Merge(incompleteEvidence(EvidenceInlineIncomplete))
	}
}

func evidenceFloorReason(floor Decision) string {
	if floor == DecisionBlocked {
		return "non-overridable safety restriction (blocked)"
	}
	return "analysis incomplete (approval required)"
}

func (sub *SubCommandResult) finalizeEvidence() {
	finalizeLegacyEvidence(&sub.Evidence, sub.FailClosed, sub.ExtractionIncomplete)
	if sub.Evidence.Status == AnalysisIncomplete {
		sub.FailClosed = true
	}
	if floor := sub.Evidence.Floor(); DecisionSeverity(sub.Decision) < DecisionSeverity(floor) {
		sub.Decision, sub.Reason, sub.RuleID = floor, evidenceFloorReason(floor), ""
	}
}

func (r *ClassifyResult) finalizeEvidence(req ShellRequest) {
	finalizeLegacyEvidence(&r.Evidence, r.FailClosed, r.ExtractionIncomplete)
	if r.Evidence.Status == AnalysisIncomplete {
		r.FailClosed = true
	}
	if floor := r.AnalysisFloor(); DecisionSeverity(r.Decision) < DecisionSeverity(floor) {
		r.Decision, r.Reason, r.RuleID = floor, evidenceFloorReason(floor), ""
		if floor == DecisionApproval && r.Evidence.Status != AnalysisIncomplete && slices.Contains(r.Evidence.Codes, EvidenceSensitiveRedirect) {
			r.Reason = "sensitive output redirection requires approval"
		}
	}
	if r.RequiresScopedApproval() && hasScopedContext(req) {
		r.ApprovalKey = ScopedApprovalKey(r.DecisionKey, req.RawCommand, req.Cwd, req.Source, req.SessionID)
	}
}

// ApprovalDecisionKey uses exact-context one-use authorization for unverified
// analysis while retaining the current decision key for ordinary grants.
func (r *ClassifyResult) ApprovalDecisionKey() string {
	if r.RequiresScopedApproval() {
		return r.ApprovalKey
	}
	return r.DecisionKey
}

func hasScopedContext(req ShellRequest) bool {
	if !filepath.IsAbs(req.Cwd) || req.Source == "" {
		return false
	}
	if req.Source == "hook" || req.Source == "codex" {
		return req.SessionID != ""
	}
	return true
}
