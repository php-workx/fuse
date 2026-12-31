package adapters

import (
	"fmt"

	"github.com/php-workx/fuse/internal/core"
)

func classifyMCPToolCall(toolName string, args map[string]interface{}, evaluator core.PolicyEvaluator, policies ...*core.URLPolicy) *core.ClassifyResult {
	var urls *core.URLPolicy
	if len(policies) > 0 {
		urls = policies[0]
	}
	decision, evidence := core.AnalyzeMCPTool(toolName, args, urls)
	reason := fmt.Sprintf("MCP tool %s classified as %s", toolName, decision)
	if evaluator != nil {
		if d, ruleReason := evaluator.EvaluateUserRules(formatMCPCommand(toolName, args)); d != "" {
			evidence.Merge(core.NewAnalysisEvidence(core.AnalysisComplete, core.EvidenceUserPolicy, core.DecisionSafe))
			decision = core.MaxDecision(d, evidence.Floor())
			if decision == d {
				reason = ruleReason
			} else {
				reason = "MCP mandatory analysis floor cannot be overridden"
			}
		}
	}
	return mcpToolResult(toolName, args, decision, reason, evidence)
}

func mcpToolResult(toolName string, args map[string]interface{}, decision core.Decision, reason string, evidence core.AnalysisEvidence) *core.ClassifyResult {
	command := formatMCPCommand(toolName, args)
	return &core.ClassifyResult{
		Decision:    decision,
		Reason:      reason,
		DecisionKey: computeMCPDecisionKey(toolName, args),
		Evidence:    evidence,
		FailClosed:  evidence.Status == core.AnalysisIncomplete,
		SubResults: []core.SubCommandResult{
			{
				Command:  command,
				Decision: decision,
				Reason:   reason,
				Evidence: evidence.Clone(),
			},
		},
	}
}
