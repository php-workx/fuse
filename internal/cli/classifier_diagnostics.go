package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/php-workx/fuse/internal/adapters"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
)

// Diagnostic comparisons use the existing enforcement calculation with no judge
// verdict. Only profile-level settings are overridden, never the active rules.
func diagnosticProfile(profile string, current *config.Config) (*config.Config, error) {
	switch profile {
	case "", "current":
		return current, nil
	case config.ProfileRelaxed, config.ProfileBalanced, config.ProfileStrict:
		return config.ProfileDefaults(profile), nil
	default:
		return nil, fmt.Errorf("invalid diagnostic profile %q (use current, relaxed, balanced or strict)", profile)
	}
}

type diagnosticEvidence struct {
	StructuralDecision core.Decision       `json:"structural_decision"`
	EffectiveDecision  core.Decision       `json:"effective_decision"`
	AnalysisStatus     core.AnalysisStatus `json:"analysis_status"`
	MinimumDecision    core.Decision       `json:"minimum_decision"`
	ReasonCodes        []string            `json:"reason_codes"`
	RuleID             string              `json:"rule_id,omitempty"`
}

type diagnosticResult struct {
	PolicyState         string `json:"policy_state"`
	AnalysisInputs      int    `json:"analysis_inputs"`
	AnalysisSubcommands int    `json:"analysis_subcommands"`
	diagnosticEvidence
	SchemaVersion int                  `json:"schema_version"`
	Profile       string               `json:"profile"`
	InputHash     string               `json:"input_hash"`
	SubResults    []diagnosticEvidence `json:"sub_results"`
}

func diagnosticSummary(result *core.ClassifyResult, cfg *config.Config) diagnosticEvidence {
	return diagnosticEvidence{
		StructuralDecision: result.Decision, EffectiveDecision: adapters.EffectiveDecision(result, nil, cfg),
		AnalysisStatus: result.Evidence.Status, MinimumDecision: result.AnalysisFloor(),
		ReasonCodes: append([]string{}, result.Evidence.Codes...), RuleID: result.RuleID,
	}
}

func writeClassifierJSON(w io.Writer, command string, result *core.ClassifyResult, cfg *config.Config, policyState string) error {
	sum := sha256.Sum256([]byte(command))
	report := diagnosticResult{
		diagnosticEvidence: diagnosticSummary(result, cfg), SchemaVersion: 1, Profile: cfg.Profile,
		PolicyState: policyState, AnalysisInputs: len(result.InputDigests), AnalysisSubcommands: len(result.SubResults),
		InputHash: hex.EncodeToString(sum[:]), SubResults: make([]diagnosticEvidence, 0, len(result.SubResults)),
	}
	for i := range result.SubResults {
		sub := &result.SubResults[i]
		subResult := &core.ClassifyResult{
			Decision: sub.Decision, Evidence: sub.Evidence, RuleID: sub.RuleID,
			FailClosed: sub.FailClosed, ExtractionIncomplete: sub.ExtractionIncomplete,
		}
		report.SubResults = append(report.SubResults, diagnosticSummary(subResult, cfg))
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
