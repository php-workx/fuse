package adapters

import (
	"testing"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/judge"
)

func TestEffectiveDecision_CautionApproveWithoutJudgeReview(t *testing.T) {
	result := &core.ClassifyResult{Decision: core.DecisionCaution}
	cfg := &config.Config{CautionFallback: "approve"}
	if got := EffectiveDecision(result, nil, cfg); got != core.DecisionApproval {
		t.Fatalf("EffectiveDecision = %q, want APPROVAL", got)
	}
}

func TestEffectiveDecision_CautionStaysCautionAfterActiveJudgeReview(t *testing.T) {
	result := &core.ClassifyResult{Decision: core.DecisionCaution}
	cfg := &config.Config{
		CautionFallback: "approve",
		LLMJudge:        config.LLMJudgeConfig{Mode: "active"},
	}
	verdict := &judge.Verdict{OriginalDecision: core.DecisionCaution, JudgeDecision: core.DecisionCaution}
	if got := EffectiveDecision(result, verdict, cfg); got != core.DecisionCaution {
		t.Fatalf("EffectiveDecision = %q, want CAUTION", got)
	}
}

func TestEffectiveDecision_CautionRequiresApprovalOnJudgeError(t *testing.T) {
	result := &core.ClassifyResult{Decision: core.DecisionCaution}
	cfg := &config.Config{
		CautionFallback: "approve",
		LLMJudge:        config.LLMJudgeConfig{Mode: "active"},
	}
	verdict := &judge.Verdict{OriginalDecision: core.DecisionCaution, Error: "timeout"}
	if got := EffectiveDecision(result, verdict, cfg); got != core.DecisionApproval {
		t.Fatalf("EffectiveDecision = %q, want APPROVAL", got)
	}
}

func TestEffectiveDecision_HonorsConfiguredFallbackWhenJudgeFails(t *testing.T) {
	tests := []struct {
		name    string
		cfg     *config.Config
		verdict *judge.Verdict
		want    core.Decision
	}{
		{
			name: "balanced profile with approve fallback",
			cfg: &config.Config{
				Profile:         config.ProfileBalanced,
				CautionFallback: "approve",
				LLMJudge:        config.LLMJudgeConfig{Mode: "active"},
			},
			verdict: &judge.Verdict{OriginalDecision: core.DecisionCaution, Error: "timeout"},
			want:    core.DecisionApproval,
		},
		{
			name: "strict profile with log fallback",
			cfg: &config.Config{
				Profile:         config.ProfileStrict,
				CautionFallback: "log",
				LLMJudge:        config.LLMJudgeConfig{Mode: "active"},
			},
			verdict: &judge.Verdict{OriginalDecision: core.DecisionCaution, Error: "rate limited"},
			want:    core.DecisionCaution,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := &core.ClassifyResult{Decision: core.DecisionCaution}
			if got := EffectiveDecision(result, tc.verdict, tc.cfg); got != tc.want {
				t.Fatalf("EffectiveDecision = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEffectiveDecision_ApprovalStaysApproval(t *testing.T) {
	result := &core.ClassifyResult{Decision: core.DecisionApproval}
	cfg := &config.Config{CautionFallback: "approve"}
	if got := EffectiveDecision(result, nil, cfg); got != core.DecisionApproval {
		t.Fatalf("EffectiveDecision = %q, want APPROVAL", got)
	}
}

func TestEffectiveDecision_RestrictiveResultsRemainRestrictive(t *testing.T) {
	for _, decision := range []core.Decision{core.DecisionApproval, core.DecisionBlocked} {
		for _, fallback := range []string{"approve", "log"} {
			cfg := config.ProfileDefaults(config.ProfileBalanced)
			cfg.CautionFallback = fallback
			result := &core.ClassifyResult{Decision: decision, FailClosed: true}
			verdict := &judge.Verdict{OriginalDecision: decision, Error: "timeout"}
			if got := EffectiveDecision(result, verdict, cfg); got != decision {
				t.Errorf("EffectiveDecision(%q, %q) = %q, want %q", decision, fallback, got, decision)
			}
		}
	}
}
