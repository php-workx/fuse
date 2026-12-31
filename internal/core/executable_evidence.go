package core

import (
	"path/filepath"
	"slices"
	"strings"
)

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
