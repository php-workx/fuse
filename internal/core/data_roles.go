package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// inertOutput proves a single direct, literal data receiver, not an arbitrary
// producer in a pipeline, wrapper, nested script, or multi-command construct.
type inertOutput struct {
	execution string
	targets   []string
}

func proveInertOutput(raw string) (inertOutput, bool) {
	if !strings.ContainsAny(raw, "'\"<>") || DetectShellType(raw) != ShellBash {
		return inertOutput{}, false
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(raw), "")
	if err != nil || len(prog.Stmts) != 1 {
		return inertOutput{}, false
	}
	stmt := prog.Stmts[0]
	if stmt.Negated || stmt.Background || stmt.Coprocess {
		return inertOutput{}, false
	}
	receiver, ok := proveOutputCall(stmt)
	if !ok {
		return inertOutput{}, false
	}
	return collectOutputRedirects(raw, stmt, receiver)
}

func proveOutputCall(stmt *syntax.Stmt) (string, bool) {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) != 0 || len(call.Args) == 0 {
		return "", false
	}
	first := wordFact(call.Args[0])
	if !first.known {
		return "", false
	}
	switch first.value {
	case "echo", "printf":
		if len(call.Args) < 2 {
			return "", false
		}
		if first.value == "printf" {
			facts, _ := callWordFacts(call)
			if !nonmutatingPrintfFormat(facts[1:]) {
				return "", false
			}
		}
	case "cat":
		if len(call.Args) != 1 {
			return "", false
		}
	default:
		return "", false
	}
	for _, arg := range call.Args[1:] {
		if !wordFact(arg).known {
			return "", false
		}
	}
	return first.value, true
}

func collectOutputRedirects(raw string, stmt *syntax.Stmt, receiver string) (inertOutput, bool) {
	out := inertOutput{execution: receiver}
	if receiver != "cat" {
		out.execution += " fixture-data"
	}
	heredocs := 0
	for _, r := range stmt.Redirs {
		fd, known := redirectDescriptor(r)
		if !known {
			return inertOutput{}, false
		}
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc:
			if receiver != "cat" || !staticDataHeredoc(r) || fd != 0 {
				return inertOutput{}, false
			}
			heredocs++
		case syntax.RdrOut, syntax.AppOut, syntax.RdrClob:
			if (receiver == "cat" && fd == 0) || !out.appendRedirect(raw, r) {
				return inertOutput{}, false
			}
		default:
			return inertOutput{}, false
		}
	}
	return out, receiver != "cat" || heredocs == 1
}

// Bash printf's format is not ordinary data: %n writes to a variable and
// -v selects an assignment destination. Only known output conversions qualify.
var printfOutputConversion = regexp.MustCompile(`^%(?:[0-9]+\$)?[-+# 0']*(?:[0-9]+|\*(?:[0-9]+\$)?)?` +
	`(?:\.(?:[0-9]*|\*(?:[0-9]+\$)?))?(?:hh|ll|[hlLjzt])?[diouxXeEfFgGaAcsbqQ]`)

func nonmutatingPrintfFormat(args []shellWordFact) bool {
	explicitFormat := len(args) > 0 && args[0].known && args[0].value == "--"
	if explicitFormat {
		args = args[1:]
	}
	if len(args) == 0 || !args[0].known || (!explicitFormat && strings.HasPrefix(args[0].value, "-")) {
		return false
	}
	format := args[0].value
	for {
		_, rest, found := strings.Cut(format, "%")
		if !found {
			return true
		}
		if strings.HasPrefix(rest, "%") {
			format = rest[1:]
			continue
		}
		match := printfOutputConversion.FindString("%" + rest)
		if match == "" {
			return false
		}
		format = rest[len(match)-1:]
	}
}

// A numeric redirection descriptor is decimal, including leading zeroes.
// Named Bash descriptors assign a variable and may outlive the command.
func redirectDescriptor(r *syntax.Redirect) (uint64, bool) {
	if r.N != nil {
		fd, err := strconv.ParseUint(r.N.Value, 10, 64)
		return fd, err == nil
	}
	switch r.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc, syntax.RdrIn, syntax.RdrInOut, syntax.DplIn:
		return 0, true
	default:
		return 1, true
	}
}

func staticDataHeredoc(r *syntax.Redirect) bool {
	if !quotedHeredocDelimiter(r.Word) || r.Hdoc == nil {
		return false
	}
	_, known := literalWordParts(r.Hdoc.Parts, true)
	return known
}

// Preserve the real target and file descriptor spelling used by policy.
func (out *inertOutput) appendRedirect(raw string, r *syntax.Redirect) bool {
	dest := wordFact(r.Word)
	if !dest.known || dest.value == "" || r.Word == nil {
		return false
	}
	start, end := int(r.Pos().Offset()), int(r.Word.End().Offset())
	if start < 0 || end > len(raw) || start >= end {
		return false
	}
	out.execution += " " + raw[start:end]
	out.targets = append(out.targets, dest.value)
	return true
}

func quotedHeredocDelimiter(word *syntax.Word) bool {
	if word == nil || len(word.Parts) != 1 {
		return false
	}
	switch q := word.Parts[0].(type) {
	case *syntax.SglQuoted:
		return !q.Dollar
	case *syntax.DblQuoted:
		return !q.Dollar && wordFact(word).known
	}
	return false
}

// Evaluate execution rules against the proven receiver/redirects and retain
// explicit user restrictions and URL protections on the original input.
func classifyInertOutput(result *ClassifyResult, req ShellRequest, normalized string, data inertOutput, evaluator PolicyEvaluator) {
	sub := SubCommandResult{Command: normalized, Decision: DecisionSafe, Reason: "literal data receiver", Evidence: completedEvidence(EvidenceKnownSafe)}
	applyInertOutputRules(&sub, normalized, data, evaluator)

	for _, target := range data.targets {
		applyInertTargetRisk(&sub, target, req.Cwd)
	}
	if d, reason := inspectCommandURLs(req.RawCommand, req.URLPolicy); d != "" {
		if DecisionSeverity(d) > DecisionSeverity(sub.Decision) {
			sub.Decision, sub.Reason, sub.RuleID = d, reason, ""
		}
		if d == DecisionBlocked {
			sub.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, d))
		}
	}
	result.Decision, result.Reason, result.RuleID = sub.Decision, sub.Reason, sub.RuleID
	result.DryRunMatches = append(result.DryRunMatches, sub.DryRunMatches...)
	result.SubResults = []SubCommandResult{sub}
	mergeSubCommandFlags(result, &sub)
	result.DecisionKey = ComputeDecisionKey(normalized, "")
}

func applyInertTargetRisk(sub *SubCommandResult, target, cwd string) {
	if !filepath.IsAbs(target) && !knownOutputDirectory(cwd) {
		if DecisionSeverity(sub.Decision) < DecisionSeverity(DecisionApproval) {
			sub.Decision, sub.Reason, sub.RuleID = DecisionApproval, "relative redirect destination has unknown context", ""
		}
		sub.Evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
		return
	}
	if !sensitiveOutputDestination(target, cwd) {
		return
	}
	if DecisionSeverity(sub.Decision) < DecisionSeverity(DecisionApproval) {
		sub.Decision, sub.Reason, sub.RuleID = DecisionApproval, "redirect writes to a sensitive destination", ""
	}
	sub.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceKnownRisk, DecisionApproval))
}

func knownOutputDirectory(cwd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	info, err := os.Stat(cwd)
	return err == nil && info.IsDir()
}

// Preserve both raw target grammar and explicit restrictions on the original input.
func applyInertOutputRules(sub *SubCommandResult, normalized string, data inertOutput, evaluator PolicyEvaluator) {
	if evaluator == nil {
		return
	}
	for _, command := range []string{data.execution, ClassificationNormalize(data.execution).Outer} {
		if d, reason := evaluator.EvaluateHardcoded(command); d != "" {
			sub.Decision, sub.Reason = d, reason
			sub.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, d))
		}
	}
	// Check explicit user restrictions on the original input as well as
	// its usual sanitized form, not on synthetic placeholder data.
	for _, command := range []string{normalized, SanitizeForClassification(normalized, KnownSafeVerbs[extractBasename(normalized)])} {
		if d, reason := evaluator.EvaluateUserRules(command); d != "" && DecisionSeverity(d) > DecisionSeverity(sub.Decision) {
			sub.Decision, sub.Reason = d, reason
			sub.Evidence.Merge(completedEvidence(EvidenceUserPolicy))
		}
	}
	if m := evaluator.EvaluateBuiltins(data.execution); m != nil {
		if m.DryRun {
			sub.DryRunMatches = append(sub.DryRunMatches, *m)
		} else if DecisionSeverity(m.Decision) > DecisionSeverity(sub.Decision) {
			sub.Decision, sub.Reason, sub.RuleID = m.Decision, m.Reason, m.RuleID
			sub.TagOverrideEnforced = m.TagOverrideEnforced
			sub.Evidence.Merge(completedEvidence(EvidenceBuiltinRule))
		}
	}
}

// Known protected targets are checked independently of the payload. This is
// a conservative lexical check, augmented by resolving existing symlinks.
func sensitiveOutputDestination(target, cwd string) bool {
	if !filepath.IsAbs(target) {
		if cwd == "" {
			return false
		}
		target = joinUnresolvedPath(cwd, target)
	}
	if standardOutputDevice(target) {
		return false
	}
	lexical := filepath.Clean(target)
	if !standardOutputDevice(lexical) && sensitiveOutputPath(lexical) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		return !standardOutputDevice(resolved) && sensitiveOutputPath(resolved)
	}
	return sensitiveNewOutputDestination(target)
}

// A dangling symlink or inaccessible existing target cannot be proven to
// resolve to an ordinary file. Walk bounded raw parents for new files, keeping
// parent components intact until the first existing prefix is resolved.
func sensitiveNewOutputDestination(target string) bool {
	current := target
	suffix := ""
	for range 32 {
		if _, err := os.Lstat(current); err == nil {
			if resolved, resolveErr := filepath.EvalSymlinks(current); resolveErr == nil {
				return sensitiveOutputPath(filepath.Join(resolved, suffix))
			}
			return true
		} else if !os.IsNotExist(err) {
			return true
		}
		parent, base := rawOutputParent(current)
		if parent == "" || base == "" || base == "." || base == ".." {
			return true
		}
		suffix = filepath.Join(base, suffix)
		current = parent
	}
	return true
}

// joinUnresolvedPath combines a base and relative path without cleaning parent
// components before filesystem resolution, unlike filepath.Join.
func joinUnresolvedPath(base, path string) string {
	if base != "" && os.IsPathSeparator(base[len(base)-1]) {
		return base + path
	}
	return base + string(filepath.Separator) + path
}

func rawOutputParent(path string) (dir, base string) {
	// Split does not clean; strip only trailing separators beyond the root.
	rootLen := len(filepath.VolumeName(path)) + 1
	for len(path) > rootLen && os.IsPathSeparator(path[len(path)-1]) {
		path = path[:len(path)-1]
	}
	return filepath.Split(path)
}

func standardOutputDevice(target string) bool {
	switch filepath.ToSlash(target) {
	case "/dev/null", "/dev/stdout", "/dev/stderr":
		return true
	}
	return false
}

func sensitiveOutputPath(path string) bool {
	p := filepath.ToSlash(path)
	for _, part := range strings.Split(p, "/") {
		switch strings.ToLower(part) {
		case ".ssh", ".aws", ".gnupg", ".fuse", ".kube", ".docker", ".git", ".npmrc", ".pypirc", ".env":
			return true
		}
	}
	// Temporary workspaces (including macOS aliases) are not system directories.
	for _, root := range []string{"/tmp", "/private/tmp", "/var/tmp", "/var/folders", "/private/var/folders"} {
		if p == root || strings.HasPrefix(p, root+"/") {
			return false
		}
	}
	return isSensitiveCDTarget(p)
}

// staticHeredocReceiver proves the actual stdin interpreter, rather than a
// textual occurrence of a language name in a wrapper or the heredoc body.
func staticHeredocReceiver(cmd string) string {
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(cmd), "")
	if err != nil || len(prog.Stmts) != 1 {
		return ""
	}
	stmt := prog.Stmts[0]
	count := 0
	for _, r := range stmt.Redirs {
		if r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc {
			count++
		}
	}
	if count != 1 {
		return ""
	}
	receiver := stdinReceiver(stmt)
	if receiver == "python" || receiver == "python2" || receiver == "python3" {
		call, ok := stmt.Cmd.(*syntax.CallExpr)
		if !ok {
			return "opaque-python"
		}
		facts, tokens := callWordFacts(call)
		if !supportedPythonStdin(facts, tokens, 0) {
			return "opaque-python"
		}
	}
	return receiver
}

// Only ordinary Python stdin modes have this scanner contract. Launcher
// argument ownership is resolved by the same conservative parser as B2.
func supportedPythonStdin(facts []shellWordFact, tokens []string, depth int) bool {
	if depth >= maxRecursionDepth {
		return false
	}
	var normalized ClassifiedCommand
	i := stripWrappers(tokens, 0, &normalized)
	i = skipLeadingEnvAssignments(tokens, i, &normalized)
	if i >= len(facts) || !facts[i].known {
		return false
	}
	receiver := filepath.Base(tokens[i])
	if spec, ok := launcherSpecs[receiver]; ok {
		j, matched := launcherArgumentStart(tokens, i, spec.subcommands)
		if !matched {
			return false
		}
		if _, shell := launcherShellCommand(tokens[j:], spec); shell {
			return false
		}
		start, found := launcherArgvStart(tokens, j, spec)
		return found && supportedPythonStdin(facts[start:], tokens[start:], depth+1)
	}
	if receiver != "python" && receiver != "python2" && receiver != "python3" {
		return false
	}
	for _, fact := range facts[i+1:] {
		if !fact.known {
			return false
		}
		switch fact.value {
		case "-", "-u", "-B", "-E", "-I", "-s", "-S", "-q", "-O", "-OO":
		default:
			return false
		}
	}
	return true
}
