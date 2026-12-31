package core

import (
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Inspect only execution words here. B2 will extend role-aware analysis to
// targets, wrappers, and bounded static value resolution.
func executableEvidence(command string) AnalysisEvidence {
	if DetectShellType(command) != ShellBash || !strings.ContainsAny(command, "'$\"`") {
		return completedEvidence("")
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return completedEvidence("")
	} // the compound parser reports errors
	var evidence AnalysisEvidence
	syntax.Walk(prog, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if ok && len(call.Args) > 0 {
			literal, nonempty := literalExecutionParts(call.Args[0].Parts)
			if !literal || !nonempty {
				evidence.Merge(incompleteEvidence(EvidenceDynamicExecutable))
			}
		}
		return true
	})
	return evidence
}

func literalExecutionParts(parts []syntax.WordPart) (literal, nonempty bool) {
	for _, part := range parts {
		switch v := part.(type) {
		case *syntax.Lit:
			nonempty = nonempty || v.Value != ""
		case *syntax.SglQuoted:
			nonempty = nonempty || v.Value != ""
		case *syntax.DblQuoted:
			resolved, inner := literalExecutionParts(v.Parts)
			if !resolved {
				return false, nonempty
			}
			nonempty = nonempty || inner
		default:
			return false, nonempty
		}
	}
	return true, nonempty
}

// An unmatched explicit path is not a literal command-name fallback: its
// executable contents are not accounted for by a known rule.
func explicitExecutablePath(command string) string {
	parts, _ := tokenizeQuoteAware(command)
	var normalized ClassifiedCommand
	i := stripWrappers(parts, 0, &normalized)
	i = skipLeadingEnvAssignments(parts, i, &normalized)
	if i < len(parts) && strings.ContainsAny(parts[i], "/\\") {
		return parts[i]
	}
	return ""
}

func normalizedExecutionToken(raw string, tokens []string, i int, result *ClassifiedCommand) string {
	token := tokens[i]
	if i > 0 && strings.ContainsAny(token, "$`") && !literalWrappedWord(raw, tokens, i) {
		result.Evidence.Merge(incompleteEvidence(EvidenceDynamicExecutable))
	}
	return token
}

// Only exempt a wrapper target when the Bash AST accounts for every source
// token and confirms the actual execution word is literal. Otherwise retain
// the existing conservative guard until B2's role-aware resolver.
func literalWrappedWord(raw string, tokens []string, i int) bool {
	if DetectShellType(raw) != ShellBash {
		return false
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(raw), "")
	if err != nil || len(prog.Stmts) != 1 {
		return false
	}
	call, ok := prog.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args)+len(call.Assigns) != len(tokens) {
		return false
	}
	index := i - len(call.Assigns)
	if index < 0 || index >= len(call.Args) {
		return false
	}
	word := call.Args[index]
	literal, nonempty := literalExecutionParts(word.Parts)
	if !literal || !nonempty {
		return false
	}
	start, end := int(word.Pos().Offset()), int(word.End().Offset())
	if start < 0 || end > len(raw) || start >= end {
		return false
	}
	decoded, unbalanced := tokenizeQuoteAware(raw[start:end])
	return !unbalanced && len(decoded) == 1 && decoded[0] == tokens[i]
}

// A relative path or a path within the current workspace is never a known
// command-name alias. For other absolute paths retain existing known rules;
// the B2/C stages strengthen executable identity and context validation.
func workspaceExecutable(path, cwd string) bool {
	if !filepath.IsAbs(path) {
		return true
	}
	if cwd == "" {
		return false
	}
	rel, err := filepath.Rel(cwd, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func knownExecutableCommand(command string) bool {
	base := extractBasename(command)
	return IsUnconditionalSafe(base) || IsUnconditionalSafeCmd(command) || IsConditionallySafe(base, command) || KnownSafeVerbs[base]
}

func uninspectedExplicitPath(raw, normalized string, evidence AnalysisEvidence, inspection *FileInspection) bool {
	if explicitExecutablePath(raw) == "" || inspection != nil {
		return false
	}
	if evidence.Status == AnalysisUnknownSimple {
		return true
	}
	return slices.Contains(evidence.Codes, EvidenceUserPolicy) && !knownExecutableCommand(normalized) && !slices.Contains(evidence.Codes, EvidenceBuiltinRule)
}
