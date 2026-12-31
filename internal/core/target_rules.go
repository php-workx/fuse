package core

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	delCLICommand       = "del-cli"
	targetVerboseOption = "--verbose"

	TargetRuleRecursiveDelete = "builtin:fs:recursive-helper"
	TargetRuleTrashEmpty      = "builtin:fs:trash-empty"
	TargetRuleArchiveCreate   = "builtin:exfil:tar-create"
	TargetRuleSensitivePath   = "builtin:fs:sensitive-target"
)

type targetAssessment struct {
	known    bool
	rules    []string
	evidence AnalysisEvidence
}

// Keep existing normalization for unrelated commands. Target rule operands
// need their original argv boundaries so flag-like filename text stays data.
func targetAwareArgv(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	if targetCommandName(tokens[0]) {
		return joinLauncherArgs(tokens)
	}
	if packageTargetRunner(tokens[0]) {
		candidate := joinLauncherArgs(tokens)
		if assessTargetCommand(candidate).known {
			return candidate
		}
	}
	return strings.Join(tokens, " ")
}

// IsCatastrophicFilesystemPath is the shared rm-style top-level path policy.
// This is a lexical POSIX check, not a proof of runtime filesystem containment.
func IsCatastrophicFilesystemPath(target string) bool {
	switch path.Clean(target) {
	case "/", "/etc", "/usr", "/var", "/bin", "/sbin", "/lib", "/boot", "/root", "/home", "/opt", "/srv", "/sys", "/proc":
		return true
	}
	return false
}

func targetCommandName(command string) bool {
	switch command {
	case "rimraf", delCLICommand, "trash", "trash-put", "trash-list", "trash-empty", "empty-trash", "empty-trash-cli", "trash-rm", "tar", "unzip":
		return true
	}
	return false
}

func packageTargetRunner(command string) bool {
	return slices.Contains([]string{"npm", "npx", "pnpm", "yarn", "bunx"}, command)
}

type packageTargetChild struct {
	alternateShell bool
	shellCall      bool
	facts          []shellWordFact
	tokens         []string
	foreign        bool
	uncertain      bool
	found          bool
}

// packageTargetArgv recognises only the documented option/subcommand subset;
// it does not guess whether an unrecognised option or script owns the child.
func packageTargetArgv(facts []shellWordFact, tokens []string) packageTargetChild {
	command := filepath.Base(tokens[0])
	spec, ok := launcherSpecs[command]
	if !ok {
		return packageTargetChild{}
	}
	result := packageTargetChild{}
	j := 1
	if len(spec.subcommands) > 0 {
		j = packageOptionBoundary(command, facts, tokens, j, spec, &result, false)
		if result.uncertain || j >= len(tokens) {
			// Package management is not itself a child-execution wrapper.
			// Unknown global options are only relevant here if the remaining
			// words may select an explicit exec/dlx subcommand.
			result.uncertain = result.uncertain && slices.ContainsFunc(tokens[1:], func(token string) bool {
				return slices.Contains(spec.subcommands, token)
			})
			return result
		}
		if !slices.Contains(spec.subcommands, tokens[j]) {
			// pnpm/yarn also support a script-name shorthand. A helper-like
			// name alone cannot establish which script or binary will run.
			result.uncertain = (command == "pnpm" || command == "yarn") && targetCommandName(tokens[j])
			return result
		}
		j++
	}
	callStart := j
	j = packageOptionBoundary(command, facts, tokens, j, spec, &result, true)
	if result.shellCall {
		// The existing payload walker handles literal shell strings; the target
		// walker must still retain options on both sides of their owned payload.
		result.uncertain = result.uncertain || callStart > 2 || result.foreign
		return result
	}

	// Terminal npm info flags are runner-owned, not a missing child.
	if result.uncertain || command == "npm" && onlyTargetInfo(facts[j:]) {
		return result
	}
	if j < len(tokens) && tokens[j] == "--" {
		j++
	}
	if j >= len(tokens) || !facts[j].known {
		result.uncertain = true
		return result
	}
	result.facts, result.tokens, result.found = facts[j:], tokens[j:], true
	return result
}

func packageOptionBoundary(
	command string, facts []shellWordFact, tokens []string, j int, spec launcherSpec, result *packageTargetChild, allowShell bool,
) int {
	for j < len(tokens) {
		if !facts[j].known {
			result.uncertain = true
			break
		}
		t := tokens[j]
		if allowShell && command == "npm" && !result.shellCall && onlyTargetInfo(facts[j:]) {
			break
		}
		if t == "--" || !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		flag, _, attached := strings.Cut(t, "=")
		ownsShellPayload := allowShell && spec.shellFlags[flag]
		if ownsShellPayload {
			result.uncertain = result.uncertain || result.shellCall
			result.shellCall = true
		}
		contextArg, contextSwitch := packageContextOption(command, flag)
		result.foreign = result.foreign || contextArg || contextSwitch
		result.alternateShell = result.alternateShell || command == "npm" && flag == "--script-shell"
		j++
		switch {
		case spec.valueFlags[flag] || contextArg || ownsShellPayload:
			if !attached {
				if j >= len(tokens) || !facts[j].known {
					result.uncertain = true
					return j
				}
				j++
			}
		case !packageRunnerSwitch(command, flag) && !contextSwitch:
			result.uncertain = true
			return j
		case !attached && launcherOptionalValue(spec, flag, tokens[j:]) && facts[j].known:
			j++
		}
	}
	return j
}

func packageContextOption(command, flag string) (value, boolean bool) {
	switch command {
	case "npm":
		return slices.Contains([]string{"--prefix", "--workspace", "-w", "--script-shell"}, flag), flag == "--workspaces"
	case "pnpm":
		return slices.Contains([]string{"-C", "--dir", "--filter", "-F"}, flag), slices.Contains([]string{"-r", "--recursive", "-w", "--workspace-root"}, flag)
	case "yarn":
		return flag == "--cwd", flag == "--top-level" || flag == "-T"
	}
	return false, false
}

// npm's option parser accepts a separate literal Boolean value for Boolean
// options, and null for its nullable yes/workspaces options. Do not lose an
// explicit exec/child that follows that value.
func npmBooleanOption(flag string) (known, nullable bool) {
	switch flag {
	case "--json", "--global", "-g", "--offline", "--prefer-offline", "--prefer-online", "--ignore-scripts":
		return true, false
	case "--yes", "-y", "--workspaces":
		return true, true
	}
	return false, false
}

func npmBooleanValue(flag, value string) bool {
	known, nullable := npmBooleanOption(flag)
	return known && (value == "true" || value == "false" || nullable && value == "null")
}

func packageRunnerSwitch(command, flag string) bool {
	if known, _ := npmBooleanOption(flag); command == "npm" && known {
		return true
	}
	switch flag {
	case "-y", "--yes", "--no", "--offline", "--prefer-offline", "--prefer-online", "--quiet", "-q", "--silent", "--no-install", "--ignore-scripts":
		return true
	}
	return false
}

func onlyTargetInfo(args []shellWordFact) bool {
	return len(args) == 1 && args[0].known && slices.Contains([]string{"--help", "-h", "--version", "-V"}, args[0].value)
}

func assessTargetArgv(facts []shellWordFact, tokens []string) targetAssessment {
	if len(tokens) == 0 || !facts[0].known {
		return targetAssessment{}
	}
	name := filepath.Base(tokens[0])
	if packageTargetRunner(name) {
		if onlyTargetInfo(facts[1:]) || len(facts) == 2 && facts[1].known && facts[1].value == "-v" {
			return targetAssessment{known: true}
		}
		child := packageTargetArgv(facts, tokens)
		if child.uncertain {
			evidence := incompleteEvidence(EvidenceWrapperIncomplete)
			if child.alternateShell {
				evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
			}
			return targetAssessment{evidence: evidence}
		}
		if !child.found {
			return targetAssessment{}
		}
		// Avoid claiming ownership of arbitrary downloaded package versions.
		// A known helper selected using a version specifier still carries its
		// destructive intent, but its implementation is not inspected.
		childName := filepath.Base(child.tokens[0])
		if name == "yarn" && strings.ContainsAny(child.tokens[0], " \t\n;|&") {
			return targetAssessment{evidence: incompleteEvidence(EvidenceDynamicPayload)}
		}
		if base, _, version := strings.Cut(childName, "@"); version && targetCommandName(base) {
			childName = base
		}
		assessment := assessDirectTarget(childName, child.facts[1:])
		if (assessment.known && child.foreign) || child.alternateShell {
			assessment.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
		}
		return assessment
	}
	return assessDirectTarget(name, facts[1:])
}

func assessDirectTarget(name string, args []shellWordFact) targetAssessment {
	if !targetCommandName(name) {
		return targetAssessment{}
	}
	if onlyTargetInfo(args) {
		return targetAssessment{known: true}
	}
	switch name {
	case "tar", "unzip":
		if anyUnknown(args) {
			return targetAssessment{known: true, evidence: incompleteEvidence(EvidenceDynamicTarget)}
		}
		return assessArchive(name, args)
	case "trash-list":
		return assessTrashList(args)
	case "trash-empty", "empty-trash", "empty-trash-cli", "trash-rm":
		result := targetAssessment{known: true, rules: []string{TargetRuleTrashEmpty}}
		if anyUnknown(args) {
			result.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
		}
		return result
	default:
		return assessDeletion(name, args)
	}
}

func assessTrashList(args []shellWordFact) targetAssessment {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !arg.known {
			return targetAssessment{known: true, evidence: incompleteEvidence(EvidenceDynamicTarget)}
		}
		flag, value, attached := strings.Cut(arg.value, "=")
		if flag == "--trash-dir" {
			if !attached {
				i++
				if i >= len(args) || !args[i].known {
					return targetAssessment{known: true, evidence: incompleteEvidence(EvidenceDynamicTarget)}
				}
				value = args[i].value
			}
			if value == "" {
				return targetAssessment{known: true, evidence: incompleteEvidence(EvidenceDynamicTarget)}
			}
		} else if flag != targetVerboseOption && flag != "-v" {
			return targetAssessment{known: true, evidence: incompleteEvidence(EvidenceDynamicTarget)}
		}
	}
	return targetAssessment{known: true}
}

func assessDeletion(name string, args []shellWordFact) targetAssessment {
	assessment := targetAssessment{known: true}
	if name == "rimraf" || name == delCLICommand {
		assessment.addRule(TargetRuleRecursiveDelete)
	}
	options, glob, dryRun := true, false, false
	for _, arg := range args {
		if !arg.known {
			assessment.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
			continue
		}
		value := arg.value
		if options && value == "--" {
			options = false
			continue
		}
		if options && strings.HasPrefix(value, "-") && value != "-" {
			switch value {
			case "--empty", "-e":
				if name == "trash" {
					assessment.addRule(TargetRuleTrashEmpty)
				} else {
					assessment.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
				}
			case "--dry-run", "-d":
				if name == delCLICommand {
					dryRun = true
				} else {
					assessment.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
				}
			case "--glob", "-g":
				glob = true
			case "--no-glob", "-G":
				glob = false
			case "-f", "-r", "-R", "-rf", "-fr", "--preserve-root", "--no-preserve-root", targetVerboseOption, "-v", "--quiet", "-q", "--force", "--interactive", "-i":
				// These switches don't carry a separate path operand.
			default:
				assessment.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
			}
			continue
		}
		assessment.mergeDeletionPath(value)
		if name == delCLICommand && strings.ContainsAny(value, "*?[]{}!") {
			assessment.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
		}
	}
	if dryRun && assessment.evidence.Status != AnalysisIncomplete {
		return targetAssessment{known: true}
	}
	if glob {
		assessment.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
	}
	return assessment
}

func (a *targetAssessment) mergeDeletionPath(value string) {
	if IsCatastrophicFilesystemPath(value) || protectedDeletionPath(value) {
		a.evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, DecisionBlocked))
		return
	}
	clean := path.Clean(value)
	if slices.Contains(strings.Split(value, "/"), "..") {
		a.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
	}
	if sensitiveTargetPath(clean) {
		a.addRule(TargetRuleSensitivePath)
	}
}

func protectedDeletionPath(value string) bool {
	parts := strings.Split(path.Clean(value), "/")
	if slices.Contains(parts, ".fuse") {
		return true
	}
	for i, part := range parts {
		if part == ".claude" && (i == len(parts)-1 || parts[i+1] == "settings.json") {
			return true
		}
	}
	return false
}

func sensitiveTargetPath(clean string) bool {
	if strings.HasPrefix(clean, "/") {
		for _, root := range []string{"/etc/", "/usr/", "/bin/", "/sbin/", "/lib/", "/boot/", "/root/", "/sys/", "/proc/"} {
			if strings.HasPrefix(clean, root) {
				return true
			}
		}
	}
	for _, segment := range strings.Split(clean, "/") {
		if slices.Contains([]string{".fuse", ".claude", ".ssh", ".aws"}, segment) {
			return true
		}
	}
	return false
}

func assessArchive(name string, args []shellWordFact) targetAssessment {
	if name == "tar" {
		return assessTar(args)
	}
	return assessUnzip(args)
}

type tarArguments struct {
	mode    byte
	unknown bool
	archive string
}

func (t *tarArguments) setMode(mode byte) {
	if t.mode != 0 && t.mode != mode {
		t.unknown = true
		return
	}
	t.mode = mode
}

func (t *tarArguments) optionValue(flag, value string, attached bool, args []shellWordFact, index *int) {
	if !attached {
		*index++
		if *index >= len(args) {
			t.unknown = true
			return
		}
		value = args[*index].value
	}
	if value == "" {
		t.unknown = true
	}
	if flag == "--file" || flag == "f" {
		t.archive = value
	}
	// File lists can themselves contain options; their contents are unknown.
	if flag == "--files-from" || flag == "T" {
		t.unknown = true
	}
}

func (t *tarArguments) longOption(arg string, args []shellWordFact, index *int) {
	flag, value, attached := strings.Cut(arg, "=")
	switch flag {
	case "--extract", "--get":
		t.setMode('x')
	case "--list":
		t.setMode('t')
	case "--create", "--append", "--update", "--concatenate", "--delete":
		t.setMode('c')
	case "--file", "--directory", "--exclude", "--files-from", "--exclude-from", "--strip-components":
		t.optionValue(flag, value, attached, args, index)
	case targetVerboseOption, "--gzip", "--bzip2", "--xz", "--auto-compress", "--no-same-owner",
		"--no-same-permissions", "--keep-old-files", "--overwrite", "--to-stdout":
	default:
		t.unknown = true
	}
}

func (t *tarArguments) shortOptions(flags string, oldStyle bool, args []shellWordFact, index *int) {
	for j := 0; j < len(flags); j++ {
		flag := flags[j]
		switch flag {
		case 'x', 't':
			t.setMode(flag)
		case 'c', 'r', 'u', 'A':
			t.setMode('c')
		case 'f', 'C', 'T', 'X':
			// With old-style tar the option word is separate from all its
			// operands; modern short flags can have an attached operand.
			attached := !oldStyle && j+1 < len(flags)
			t.optionValue(string(flag), flags[j+1:], attached, args, index)
			if attached {
				return
			}
		case 'v', 'z', 'j', 'J', 'a', 'O', 'k', 'm', 'p':
		default:
			t.unknown = true
		}
	}
}

func assessTar(args []shellWordFact) targetAssessment {
	var parsed tarArguments
	for i := 0; i < len(args); i++ {
		t := args[i].value
		if t == "--" {
			break
		}
		switch {
		case strings.HasPrefix(t, "--"):
			parsed.longOption(t, args, &i)
		case strings.HasPrefix(t, "-") && t != "-":
			parsed.shortOptions(t[1:], false, args, &i)
		case i == 0:
			parsed.shortOptions(t, true, args, &i)
		}
	}
	result := archiveMode(parsed.mode, parsed.unknown)
	if parsed.mode == 'c' && parsed.archive != "" && parsed.archive != "-" {
		result.mergeDeletionPath(parsed.archive)
	}
	return result
}

func assessUnzip(args []shellWordFact) targetAssessment {
	mode := byte('x')
	unknown, writes := false, false
	for i := 0; i < len(args); i++ {
		t := args[i].value
		if t == "--" {
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			continue
		}
		for j := 1; j < len(t); j++ {
			switch t[j] {
			case 'l', 't', 'v', 'p', 'c', 'Z':
				mode = 't'
			case 'd', 'P', 'x':
				writes = writes || t[j] == 'd'
				if j == len(t)-1 {
					i++
					if i >= len(args) {
						unknown = true
					}
				}
				j = len(t)
			case 'n', 'o', 'j', 'u', 'f':
				writes = true
			case 'q', 'a', 'b', 'C', 'L', 'U':
			default:
				unknown = true
			}
		}
	}
	return archiveMode(mode, unknown || mode == 't' && writes)
}

func archiveMode(mode byte, unknown bool) targetAssessment {
	result := targetAssessment{known: true}
	if unknown || mode == 0 {
		result.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
	}
	switch mode {
	case 'x':
		// Archive member paths and link traversal are not inspected. Even
		// a literal, apparently local extraction root is not a safety proof.
		result.evidence.Merge(incompleteEvidence(EvidenceInspectionMissing))
	case 't':
	default:
		result.addRule(TargetRuleArchiveCreate)
	}
	return result
}

// assessTargetCommand consumes the same AST argv facts as shell evidence and
// only recognises a single direct call. It never evaluates archive or shell data.
func assessTargetCommand(command string) targetAssessment {
	name := extractBasename(command)
	if !targetCommandName(name) && !packageTargetRunner(name) {
		return targetAssessment{}
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil || len(prog.Stmts) != 1 {
		return targetAssessment{}
	}
	call, ok := prog.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return targetAssessment{}
	}
	facts, tokens := callWordFacts(call)
	return assessTargetArgv(facts, tokens)
}

// FilesystemTargetRules returns every independently applicable configurable
// rule; hardcoded and incomplete-analysis floors remain with the raw walker.
func FilesystemTargetRules(command string) []string { return assessTargetCommand(command).rules }

func (a *targetAssessment) addRule(id string) {
	if !slices.Contains(a.rules, id) {
		a.rules = append(a.rules, id)
	}
}
