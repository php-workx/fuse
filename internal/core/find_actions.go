package core

import (
	"path/filepath"
	"strings"
)

const (
	findExecDir = "-execdir"
	findOKDir   = "-okdir"
	findFprintf = "-fprintf"
)

// GNU find expressions consume predicate operands, including literal text
// that looks like another predicate. Keep output destinations and child argv
// ranges distinct from data expressions.
type findAction struct {
	kind             string
	start, end       int
	directoryContext bool
}

func findActions(tokens []string, start int) ([]findAction, bool) {
	var actions []findAction
	complete := true
	for i := start; i < len(tokens); i++ {
		// Unknown text here can become an expression action or a starting
		// path. Known predicate operands and child argv are consumed below.
		if strings.ContainsRune(tokens[i], 0) {
			complete = false
			continue
		}
		switch tokens[i] {
		case "-delete":
			actions = append(actions, findAction{kind: tokens[i], start: i, end: i + 1})
		case "-exec", findExecDir, "-ok", findOKDir:
			action := findAction{kind: tokens[i], start: i + 1, directoryContext: tokens[i] == findExecDir || tokens[i] == findOKDir}
			i++
			for i < len(tokens) && tokens[i] != ";" && tokens[i] != "+" {
				i++
			}
			if i == action.start || i >= len(tokens) {
				return actions, false
			}
			action.end = i
			actions = append(actions, action)
		case "-fprint", "-fprint0", "-fls", findFprintf:
			n := 1
			if tokens[i] == findFprintf {
				n = 2
			}
			if i+n >= len(tokens) {
				return actions, false
			}
			actions = append(actions, findAction{kind: tokens[i], start: i + 1, end: i + n + 1})
			i += n
		default:
			if findPredicateTakesValue(tokens[i]) {
				if i+1 >= len(tokens) {
					return actions, false
				}
				i++
			}
		}
	}
	return actions, complete
}

func findPredicateTakesValue(token string) bool {
	switch token {
	case "-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename", "-lname", "-ilname",
		"-regex", "-iregex", "-type", "-xtype", "-size", "-user", "-group", "-uid", "-gid",
		"-mtime", "-mmin", "-atime", "-amin", "-ctime", "-cmin", "-newer", "-anewer", "-cnewer",
		"-maxdepth", "-mindepth", "-printf", "-perm", "-samefile", "-inum", "-links", "-fstype",
		"-context", "-used", "-regextype", "-files0-from", "-D":
		return true
	}
	return strings.HasPrefix(token, "-newer") && len(token) == len("-newerXY")
}

func isFindOutput(kind string) bool {
	switch kind {
	case findFprintf, "-fprint", "-fprint0", "-fls":
		return true
	}
	return false
}

func findCommandHas(cmd string, predicate func(findAction, []string) bool) bool {
	args, unbalanced := tokenizeQuoteAware(cmd)
	if unbalanced || len(args) == 0 || args[0] != "find" {
		return false
	}
	actions, _ := findActions(args, 1)
	for _, action := range actions {
		if predicate(action, args) {
			return true
		}
	}
	return false
}

func FindDeletes(cmd string) bool {
	return findCommandHas(cmd, func(a findAction, _ []string) bool { return a.kind == "-delete" })
}

func FindWritesOutput(cmd string) bool {
	return findCommandHas(cmd, func(a findAction, _ []string) bool { return isFindOutput(a.kind) })
}

func FindExecutesRemoval(cmd string) bool {
	return findCommandHas(cmd, func(a findAction, args []string) bool {
		return isFindExec(a.kind) && filepath.Base(args[a.start]) == "rm"
	})
}

func FindExecutesShell(cmd string) bool {
	return findCommandHas(cmd, func(a findAction, args []string) bool {
		return isFindExec(a.kind) && isShellBinaryToken(args[a.start]) && containsDashC(args[a.start+1:a.end])
	})
}

func isFindExec(kind string) bool {
	switch kind {
	case "-exec", findExecDir, "-ok", findOKDir:
		return true
	}
	return false
}

// The normalized command is policy data only. Keep real find child-argv
// terminators as distinct tokens while retaining quote boundaries for data
// operands. Otherwise the policy sanitizer could mask the terminator.
func findCommandForClassification(tokens []string) string {
	actions, _ := findActions(tokens, 1)
	terminators := make(map[int]bool)
	for _, action := range actions {
		if isFindExec(action.kind) {
			terminators[action.end] = true
		}
	}
	parts := make([]string, len(tokens))
	for i, token := range tokens {
		if terminators[i] {
			parts[i] = token
		} else {
			parts[i] = joinLauncherArgs([]string{token})
		}
	}
	return strings.Join(parts, " ")
}

// findOutputContext records a concrete destination, not predicate data.
type findOutputContext struct {
	target  string
	foreign bool
}

func applyFindOutputEvidence(result *ClassifyResult, outputs []findOutputContext, cwd string, unproven bool, evaluator PolicyEvaluator) {
	for _, output := range outputs {
		// The actual argv destination is known even if the filesystem
		// context is not. Preserve the same lexical mandatory write rules.
		if evaluator != nil {
			if decision, reason := evaluator.EvaluateHardcodedOutputTarget(output.target); decision == DecisionBlocked {
				result.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, decision))
				if DecisionSeverity(result.Decision) < DecisionSeverity(decision) {
					result.Decision, result.Reason, result.RuleID = decision, reason, ""
				}
			}
		}
		if output.foreign || unproven {
			result.Evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
			continue
		}
		var sub SubCommandResult
		applyInertTargetRisk(&sub, output.target, cwd)
		result.Evidence.Merge(sub.Evidence)
		if DecisionSeverity(sub.Decision) > DecisionSeverity(result.Decision) {
			result.Decision, result.Reason, result.RuleID = sub.Decision, sub.Reason, sub.RuleID
		}
	}
}
