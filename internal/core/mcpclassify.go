package core

import (
	"fmt"
	"regexp"
	"strings"
)

// MCP tool name prefix classifications (§6.6 Layer 1).
var (
	mcpSafePrefixes = []string{
		"read_", "get_", "list_", "search_", "describe_",
		"show_", "view_", "count_", "check_", "validate_", "verify_",
	}
	mcpCautionPrefixes = []string{
		"create_", "update_", "modify_", "set_", "put_",
		"add_", "enable_", "configure_", "install_",
	}
	mcpApprovalPrefixes = []string{
		"delete_", "remove_", "destroy_", "drop_", "purge_",
		"revoke_", "disable_", "terminate_", "stop_", "kill_",
	}
	mcpReadOnlyExactTools = map[string]bool{
		"query-docs":           true,
		"resolve-library-id":   true,
		"find_file":            true,
		"find_symbol":          true,
		"search_for_pattern":   true,
		"get_symbols_overview": true,
		"list_dir":             true,
		"lapp_read":            true,
		"lapp_grep":            true,
		"codebase_search":      true,
		"sequentialthinking":   true,
	}
)

// Compiled destructive patterns for MCP argument content scanning (§6.6 Layer 2).
var mcpDestructivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\brm\s+-rf\b`),
	regexp.MustCompile(`(?i)\bdrop\s+table\b`),
	regexp.MustCompile(`(?i)\bdrop\s+database\b`),
	regexp.MustCompile(`(?i)\bdelete\s+from\b`),
	regexp.MustCompile(`(?i)\btruncate\b`),
	regexp.MustCompile(`(?i)\bformat\b`),
}

// ClassifyMCPTool classifies an MCP tool call using two-layer analysis (§6.6).
func ClassifyMCPTool(toolName string, args map[string]interface{}) Decision {
	return ClassifyMCPToolWithURLPolicy(toolName, args, nil)
}

func ClassifyMCPToolWithURLPolicy(toolName string, args map[string]interface{}, p *URLPolicy) Decision {
	decision, _ := AnalyzeMCPTool(toolName, args, p)
	return decision
}

// AnalyzeMCPTool preserves mandatory URL blocks and incomplete argument evidence.
func AnalyzeMCPTool(toolName string, args map[string]interface{}, p *URLPolicy) (Decision, AnalysisEvidence) {
	actionName := normalizeMCPToolName(toolName)
	nameDecision := classifyMCPByName(actionName)
	argsDecision := DecisionSafe
	evidence := completedEvidence(EvidenceKnownRisk)
	if nameDecision == DecisionSafe {
		evidence = completedEvidence(EvidenceKnownSafe)
	}
	values, complete := flattenStringValues(args)
	if !complete {
		evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
	}
	if !mcpReadOnlyExactTools[actionName] {
		for _, v := range values {
			if matchesDestructivePattern(v) {
				argsDecision = DecisionApproval
				break
			}
		}
	}
	urlDecision, _ := inspectURLValues(values, p)
	if urlDecision == DecisionBlocked {
		evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, DecisionBlocked))
	}
	return MaxDecision(MaxDecision(MaxDecision(nameDecision, argsDecision), urlDecision), evidence.Floor()), evidence
}

// classifyMCPByName classifies an MCP tool by its name prefix.
// Falls back to CAUTION for unmatched tool names.
func classifyMCPByName(toolName string) Decision {
	lower := normalizeMCPToolName(toolName)

	if mcpReadOnlyExactTools[lower] {
		return DecisionSafe
	}

	// Check all prefix sets. Most restrictive match wins.
	best := matchPrefixDecision(lower, mcpSafePrefixes, DecisionSafe)
	best = MaxDecision(best, matchPrefixDecision(lower, mcpCautionPrefixes, DecisionCaution))
	best = MaxDecision(best, matchPrefixDecision(lower, mcpApprovalPrefixes, DecisionApproval))

	if best == "" {
		return DecisionCaution // fallback for unmatched tool names
	}
	return best
}

func normalizeMCPToolName(toolName string) string {
	lower := strings.ToLower(toolName)
	if strings.HasPrefix(lower, "mcp__") {
		if parts := strings.SplitN(lower, "__", 3); len(parts) == 3 {
			return parts[2]
		}
	}
	return lower
}

// matchPrefixDecision returns decision if name matches any prefix, or empty Decision if none match.
func matchPrefixDecision(name string, prefixes []string, decision Decision) Decision {
	for _, prefix := range prefixes {
		if strings.HasPrefix(name, prefix) {
			return decision
		}
	}
	return ""
}

// flattenStringValues recursively extracts all string values from a map,
// including values nested in maps and slices. Returns (values, complete).
// complete is false when maxExtractDepth was reached and content was skipped.
func flattenStringValues(m map[string]interface{}) ([]string, bool) {
	var result []string
	complete := true
	for _, v := range m {
		strs, c := extractStringsWithFlag(v, 0)
		result = append(result, strs...)
		if !c {
			complete = false
		}
	}
	return result, complete
}

// maxExtractDepth limits recursion into nested JSON structures.
const maxExtractDepth = 32

func extractStringsWithFlag(v interface{}, depth int) ([]string, bool) {
	if v == nil {
		return nil, true
	}
	if depth > maxExtractDepth {
		return nil, false // depth exhausted, extraction incomplete
	}

	complete := true
	switch val := v.(type) {
	case string:
		return []string{val}, true
	case map[string]interface{}:
		var result []string
		for _, mv := range val {
			strs, c := extractStringsWithFlag(mv, depth+1)
			result = append(result, strs...)
			if !c {
				complete = false
			}
		}
		return result, complete
	case []interface{}:
		var result []string
		for _, av := range val {
			strs, c := extractStringsWithFlag(av, depth+1)
			result = append(result, strs...)
			if !c {
				complete = false
			}
		}
		return result, complete
	default:
		s := fmt.Sprintf("%v", val)
		if s != "" {
			return []string{s}, true
		}
		return nil, true
	}
}

// matchesDestructivePattern checks if a string matches any of the
// destructive patterns used for MCP argument scanning.
func matchesDestructivePattern(s string) bool {
	for _, re := range mcpDestructivePatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}
