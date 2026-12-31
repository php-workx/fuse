package judge

import (
	"testing"

	"github.com/php-workx/fuse/internal/core"
)

func TestEvidenceMinimumBlocksJudgeDowngrade(t *testing.T) {
	result := &core.ClassifyResult{Decision: core.DecisionApproval, Evidence: core.NewAnalysisEvidence(core.AnalysisIncomplete, core.EvidenceParseError, core.DecisionApproval)}
	verdict := &Verdict{JudgeDecision: core.DecisionCaution, Applied: true, Confidence: 1}
	applyDowngradeGuards(verdict, result, PromptContext{})
	if verdict.Applied {
		t.Fatal("judge downgraded the mandatory evidence floor despite incomplete status")
	}
}
