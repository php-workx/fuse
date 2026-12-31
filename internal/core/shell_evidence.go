package core

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	maxShellNodes            = 1024
	maxShellExtractedBytes   = 64 * 1024
	maxShellReferencedInputs = 32
)

// shellWordFact retains source provenance independent of display normalization.
// Unknown values are never expanded from environment, filesystem or subprocesses.
type shellWordFact struct {
	value       string
	known       bool
	singleField bool
	start, end  uint
}

type shellEvidenceBudget struct {
	rawSource                               bool
	gitContexts                             []gitContext
	findOutputs                             []findOutputContext
	relativeRedirects                       []string
	unprovenRelativeRedirect                bool
	nodes, extractedBytes, referencedInputs int
	evidence                                AnalysisEvidence
}

func scanShellEvidence(ctx context.Context, command string, budget shellEvidenceBudget) shellEvidenceBudget {
	budget.visitScript(ctx, command, 0)
	if budget.exhausted(ctx) {
		budget.evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
	}
	return budget
}

func (r *analysisRun) evidenceForSubCommand(ctx context.Context, command string) AnalysisEvidence {
	if command == r.rawCommand {
		return r.rawEvidence.Clone()
	}
	return r.roleEvidence(ctx, command)
}

func (r *analysisRun) roleEvidence(ctx context.Context, command string) AnalysisEvidence {
	if r.exhausted(ctx) {
		return incompleteEvidence(EvidenceBudgetExhausted)
	}
	scan := scanShellEvidence(ctx, command, shellEvidenceBudget{nodes: r.roleNodes, extractedBytes: r.textBytes})
	r.roleNodes, r.textBytes = scan.nodes, scan.extractedBytes
	if slices.Contains(scan.evidence.Codes, EvidenceBudgetExhausted) {
		r.limited = true
	}
	return scan.evidence
}

func (b *shellEvidenceBudget) exhausted(ctx context.Context) bool {
	return b.nodes > maxShellNodes || b.extractedBytes > maxShellExtractedBytes ||
		b.referencedInputs > maxShellReferencedInputs || ctx.Err() != nil
}

func (b *shellEvidenceBudget) visitScript(ctx context.Context, command string, depth int) {
	if DetectShellType(command) != ShellBash {
		return
	}
	b.extractedBytes += len(command)
	if depth > maxRecursionDepth || b.exhausted(ctx) {
		b.evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
		return
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		b.evidence.Merge(incompleteEvidence(EvidenceParseError))
		return
	}
	var localRedirects map[*syntax.Redirect]struct{}
	if b.rawSource {
		localRedirects = directLocalRedirects(prog, depth)
	}
	syntax.Walk(prog, func(n syntax.Node) bool {
		if n == nil {
			return true
		}
		b.nodes++
		if b.exhausted(ctx) {
			b.evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
			return false
		}
		switch node := n.(type) {
		case *syntax.Stmt:
			b.visitStdinCode(ctx, node, depth)
		case *syntax.CallExpr:
			b.visitCall(ctx, node, depth)
		case *syntax.Redirect:
			_, local := localRedirects[node]
			b.visitRedirect(node, local)
		}
		return !b.exhausted(ctx)
	})
}

// Redirections have a separate role from ordinary argv data. Heredoc
// delimiters and here-string data are not paths.
func (b *shellEvidenceBudget) visitRedirect(r *syntax.Redirect, local bool) {
	if _, known := redirectDescriptor(r); !known {
		b.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
	}
	switch r.Op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrInOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll, syntax.DplOut:
		if pureProcessSubstitution(r.Word) {
			b.checkProcessReceiver(r.Word)
		} else {
			target := wordFact(r.Word)
			if !target.known {
				b.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
			} else if b.rawSource {
				b.visitKnownRedirect(r, target.value, local, filepath.IsAbs(target.value))
			}
		}
	}
}

// Only a directly attached redirect on a single outer simple command has a
// proven starting directory. Nested/compound execution cannot inherit it.
func directLocalRedirects(prog *syntax.File, depth int) map[*syntax.Redirect]struct{} {
	if depth != 0 || len(prog.Stmts) != 1 {
		return nil
	}
	stmt := prog.Stmts[0]
	if _, ok := stmt.Cmd.(*syntax.CallExpr); !ok || len(stmt.Redirs) == 0 {
		return nil
	}
	redirects := make(map[*syntax.Redirect]struct{}, len(stmt.Redirs))
	for _, r := range stmt.Redirs {
		redirects[r] = struct{}{}
	}
	return redirects
}

func (b *shellEvidenceBudget) visitKnownRedirect(r *syntax.Redirect, target string, local, absolute bool) {
	// Bash device names are special even on hosts that classify their spelling as relative.
	if standardOutputDevice(target) {
		return
	}
	if absolute {
		// Keep the existing lexical absolute-path floor even for nested execution.
		if sensitiveOutputPath(filepath.Clean(target)) {
			b.evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceSensitiveRedirect, DecisionApproval))
		}
		return
	}
	if r.Op == syntax.DplOut && descriptorWord(target) {
		return
	}
	if !local || target == "" {
		b.unprovenRelativeRedirect = true
		return
	}
	b.relativeRedirects = append(b.relativeRedirects, target)
}

// Bash >&n, >&n- and >&- duplicate, move or close descriptors, not paths.
func descriptorWord(word string) bool {
	return word == "-" || (word != "" && strings.Trim(strings.TrimSuffix(word, "-"), "0123456789") == "")
}

// Inert output already uses its own role-specific destination checks. Apply
// this only to the generic analysis path, before any fast-path classification.
func (b *shellEvidenceBudget) relativeRedirectEvidence(cwd string) AnalysisEvidence {
	evidence := completedEvidence("")
	localDirectory := len(b.relativeRedirects) > 0 && knownOutputDirectory(cwd)
	if b.unprovenRelativeRedirect || (len(b.relativeRedirects) > 0 && !localDirectory) {
		evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
	}
	if localDirectory {
		for _, target := range b.relativeRedirects {
			if sensitiveOutputDestination(target, cwd) {
				evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceSensitiveRedirect, DecisionApproval))
			}
		}
	}
	return evidence
}

func pureProcessSubstitution(w *syntax.Word) bool {
	if w == nil || len(w.Parts) != 1 {
		return false
	}
	_, ok := w.Parts[0].(*syntax.ProcSubst)
	return ok
}

func (b *shellEvidenceBudget) checkProcessReceiver(w *syntax.Word) {
	proc := w.Parts[0].(*syntax.ProcSubst)
	if proc.Op != syntax.CmdOut {
		return
	}
	for _, stmt := range proc.Stmts {
		if stdinReceiver(stmt) != "" {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
		}
	}
}

func wordFact(w *syntax.Word) shellWordFact {
	if w == nil {
		return shellWordFact{}
	}
	value, known := literalWordParts(w.Parts, false)
	braces := actualBraceExpansion(w)
	known = known && !braces
	return shellWordFact{value: value, known: known, singleField: known || (!braces && singleShellField(w.Parts)), start: w.Pos().Offset(), end: w.End().Offset()}
}

func literalWordParts(parts []syntax.WordPart, quoted bool) (string, bool) {
	var value strings.Builder
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			text, known := literalText(p.Value, quoted)
			if !known {
				return "", false
			}
			value.WriteString(text)
		case *syntax.SglQuoted:
			text := p.Value
			if p.Dollar {
				text = decodeAnsiCBody(text)
			}
			value.WriteString(text)
		case *syntax.DblQuoted:
			if p.Dollar {
				return "", false
			}
			text, known := literalWordParts(p.Parts, true)
			if !known {
				return "", false
			}
			value.WriteString(text)
		default:
			return "", false
		}
	}
	return value.String(), true
}

// Unquoted pattern, tilde and brace expansion are unknown; escaped
// metacharacters and quoted literal data are not expansions.
func literalText(s string, quoted bool) (string, bool) {
	var result strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			next := s[i+1]
			if !quoted || strings.ContainsRune("\\$`\"\n", rune(next)) {
				i++
				if next != '\n' {
					result.WriteByte(next)
				}
				continue
			}
		}
		if !quoted && unquotedExpansion(s, i) {
			return "", false
		}
		result.WriteByte(c)
	}
	return result.String(), true
}

func (b *shellEvidenceBudget) visitCall(ctx context.Context, call *syntax.CallExpr, depth int) {
	if len(call.Args) == 0 {
		return
	}
	facts, tokens := callWordFacts(call)
	var assignments []string
	for _, assign := range call.Assigns {
		if assign.Name == nil || (assign.Name.Value != "BASH_ENV" && assign.Name.Value != "ENV") {
			continue
		}
		value := wordFact(assign.Value)
		if assign.Value == nil {
			value = shellWordFact{known: true}
		}
		if !value.known {
			value.value = "\x00"
		}
		assignments = append(assignments, assign.Name.Value+"="+value.value)
	}
	b.visitArgv(ctx, facts, tokens, depth, assignments...)
}

func callWordFacts(call *syntax.CallExpr) ([]shellWordFact, []string) {
	facts := make([]shellWordFact, len(call.Args))
	tokens := make([]string, len(call.Args))
	for i, w := range call.Args {
		facts[i] = wordFact(w)
		// Unknown cannot masquerade as an option or an assignment.
		if facts[i].known {
			tokens[i] = facts[i].value
		} else {
			tokens[i] = "\x00"
			if len(w.Parts) > 0 {
				if lit, ok := w.Parts[0].(*syntax.Lit); ok && isEnvAssignment(lit.Value) {
					name, _, _ := strings.Cut(lit.Value, "=")
					tokens[i] = name + "=\x00"
				}
			}
		}
	}
	return facts, tokens
}

func (b *shellEvidenceBudget) visitArgv(ctx context.Context, facts []shellWordFact, tokens []string, depth int, assignments ...string) {
	if len(tokens) == 0 {
		return
	}
	var normalized ClassifiedCommand
	for _, assignment := range assignments {
		normalized.recordStartupAssignment(assignment)
	}
	i := stripWrappers(tokens, 0, &normalized)
	b.evidence.Merge(normalized.Evidence)
	i = skipLeadingEnvAssignments(tokens, i, &normalized)
	if normalized.ForeignContext {
		b.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
	}
	if i >= len(facts) {
		return
	}
	if !facts[i].known || facts[i].value == "" {
		b.evidence.Merge(incompleteEvidence(EvidenceDynamicExecutable))
		return
	}
	for j, fact := range facts[:i] {
		if !fact.known && (!isEnvAssignment(tokens[j]) || !fact.singleField) {
			b.evidence.Merge(incompleteEvidence(EvidenceWrapperIncomplete))
		}
	}
	command := filepath.Base(facts[i].value)
	for name, value := range normalized.startupEnv {
		if startupAssignment(name, value, command, tokens[i+1:]) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
		}
	}
	b.visitContextOptions(command, tokens[i+1:], normalized.ForeignContext || depth > 0)
	if foreignContainerExecution(command, tokens[i+1:]) {
		b.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
	}
	args := facts[i+1:]
	if possibleReferencedInput(command, args) || strings.Contains(facts[i].value, "/") {
		b.referencedInputs++
	}
	b.evidence.Merge(assessTargetArgv(facts[i:], tokens[i:]).evidence)
	b.visitRoleArguments(command, args)
	b.visitPayload(ctx, command, tokens[i:], depth)
	b.visitLauncher(ctx, command, facts[i:], tokens[i:], depth, normalized.ForeignContext || depth > 0)
}

func anyUnknown(facts []shellWordFact) bool {
	for _, fact := range facts {
		if !fact.known {
			return true
		}
	}
	return false
}

func (b *shellEvidenceBudget) visitRoleArguments(command string, args []shellWordFact) {
	switch command {
	case "rm", "rmdir", "unlink", "shred", "mv", "cp", "chmod", "chown", "chgrp", "kill", "pkill", "killall", "truncate", "dd", "tee", "touch", "mkdir", "ln":
		if anyUnknown(args) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
		}
	case "printf":
		if !nonmutatingPrintfFormat(args) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
		}
	case "find":
		// Even a predicate's data operand is only proven inert when the
		// expansion occupies one argument. Field splitting can add actions.
		for _, arg := range args {
			if !arg.known && !arg.singleField {
				b.evidence.Merge(incompleteEvidence(EvidenceWrapperIncomplete))
				break
			}
		}
	case "ssh":
		if anyUnknown(args) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
		}
	case "cd", "pushd", "popd":
		if len(args) == 0 || anyUnknown(args) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
		}
	case "eval":
		if anyUnknown(args) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
		}
	}
	if interpreterCommand(command) {
		b.visitInterpreterArguments(command, args)
	}
}

func interpreterCommand(command string) bool {
	switch command {
	case "bash", "sh", "zsh", "dash", "ksh", "fish", "python", "python2", "python3", "node", "perl", "ruby", "php", "lua", "groovy", "osascript", "source", ".":
		return true
	}
	return false
}

func (b *shellEvidenceBudget) visitInterpreterArguments(command string, args []shellWordFact) {
	for i, arg := range args {
		if !arg.known {
			// Dynamic options or script operand can change execution semantics.
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
			return
		}
		if arg.value == "-" || (arg.value == "-s" && isShellInterpreter(command)) {
			return
		}
		if !b.rawSource && (strings.HasPrefix(arg.value, "<") || strings.HasPrefix(arg.value, ">")) {
			return
		}
		if arg.value == "--" {
			if i+1 < len(args) {
				b.visitScriptOperand(command, args[i+1])
			}
			return
		}
		if !strings.HasPrefix(arg.value, "-") {
			b.visitScriptOperand(command, arg)
			return
		}
		if payloadFlag(command, arg.value) {
			if i+1 >= len(args) || !args[i+1].known {
				b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
			}
			return
		}
	}
}

func payloadFlag(command, flag string) bool {
	switch command {
	case "bash", "sh", "zsh", "dash", "ksh", "fish":
		return flag == "-c" || (strings.HasPrefix(flag, "-") && !strings.HasPrefix(flag, "--") && strings.HasSuffix(flag, "c"))
	case "python", "python2", "python3":
		return flag == "-c" || flag == "-m"
	case "node":
		return flag == "-e" || flag == "--eval" || flag == "-p" || flag == "--print"
	default:
		return flag == "-e" || flag == "-r" || flag == "-a"
	}
}

func (b *shellEvidenceBudget) visitPayload(ctx context.Context, command string, tokens []string, depth int) {
	switch command {
	case "ssh":
		if payload, ok := extractSSHRemoteCommand(tokens, 0); ok {
			if strings.ContainsRune(payload, 0) {
				b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
				return
			}
			b.visitScript(ctx, payload, depth+1)
		}
	case "zsh", "ksh", "fish":
		if _, ok := extractBashCInner(tokens, 0); ok {
			b.evidence.Merge(incompleteEvidence(EvidenceShellDialectUnsupported))
		}
	case "bash", "sh", "dash":
		if payload, ok := extractBashCInner(tokens, 0); ok && !strings.ContainsRune(payload, 0) {
			b.visitScript(ctx, payload, depth+1)
		}
	case "eval":
		payload := strings.Join(tokens[1:], " ")
		if payload != "" && !strings.ContainsRune(payload, 0) {
			b.visitScript(ctx, payload, depth+1)
		}
	}
}

func (b *shellEvidenceBudget) visitLauncher(ctx context.Context, command string, facts []shellWordFact, tokens []string, depth int, foreign bool) {
	if depth >= maxRecursionDepth {
		return
	}
	if command == "find" {
		b.visitFindLauncher(ctx, facts, tokens, depth, foreign)
		return
	}
	spec, ok := launcherSpecs[command]
	if !ok {
		return
	}
	if command == "runuser" {
		spec = runuserMode(tokens[1:], spec)
	}
	j, matched := launcherArgumentStart(tokens, 0, spec.subcommands)
	if !matched {
		return
	}
	if payload, found := launcherShellCommand(tokens[j:], spec); found {
		if strings.ContainsRune(payload, 0) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
		} else {
			b.visitScript(ctx, payload, depth+1)
		}
		return
	}
	if start, found := launcherArgvStart(tokens, j, spec); found {
		childFacts, childTokens := facts[start:], tokens[start:]
		if command == "xargs" {
			childFacts, childTokens = placeholderArgv(childFacts, childTokens, xargsPlaceholder(tokens[j:start]))
			childFacts = append(childFacts, shellWordFact{})
			childTokens = append(childTokens, "\x00")
		}
		b.visitArgv(ctx, childFacts, childTokens, depth+1)
	}
}

func (b *shellEvidenceBudget) visitFindLauncher(ctx context.Context, facts []shellWordFact, tokens []string, depth int, foreign bool) {
	actions, complete := findActions(tokens, 1)
	for _, action := range actions {
		if isFindOutput(action.kind) {
			target := facts[action.start]
			if !target.known {
				b.evidence.Merge(incompleteEvidence(EvidenceDynamicTarget))
			} else if b.rawSource {
				b.referencedInputs++
				b.findOutputs = append(b.findOutputs, findOutputContext{target.value, foreign})
			}
		}
	}
	if !complete {
		b.evidence.Merge(incompleteEvidence(EvidenceWrapperIncomplete))
	}
	for _, action := range actions {
		if !isFindExec(action.kind) {
			continue
		}
		if action.directoryContext {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
		}
		childFacts, childTokens := placeholderArgv(facts[action.start:action.end], tokens[action.start:action.end], "{}")
		b.visitArgv(ctx, childFacts, childTokens, depth+1)
	}
}

func possibleReferencedInput(command string, args []shellWordFact) bool {
	if !interpreterCommand(command) {
		return false
	}
	for _, arg := range args {
		if !arg.known {
			return false
		}
		if arg.value == "-" || (arg.value == "-s" && isShellInterpreter(command)) || strings.HasPrefix(arg.value, "<") || strings.HasPrefix(arg.value, ">") {
			return false
		}
		if strings.HasPrefix(arg.value, "-") {
			if payloadFlag(command, arg.value) {
				return false
			}
			continue
		}
		return arg.value != ""
	}
	return false
}

func singleShellField(parts []syntax.WordPart) bool {
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if _, known := literalText(p.Value, false); !known {
				return false
			}
		case *syntax.SglQuoted:
		case *syntax.DblQuoted:
			for _, inner := range p.Parts {
				if param, ok := inner.(*syntax.ParamExp); ok && (param.Param.Value == "@" || param.Index != nil) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

var containerGlobalValueFlags = flagSet(
	"-n", "--namespace", "--context", "--kubeconfig", "--cluster", "--user", "--server", "--token", "--as", "--as-group",
	"--request-timeout", "-v", "--v", "--certificate-authority", "--client-certificate", "--client-key",
	"-H", "--host", "--config", "--log-level", "-l", "--connection",
)
var composeGlobalValueFlags = flagSet("-f", "--file", "-p", "--project-name", "--profile", "--env-file", "--project-directory")

func foreignContainerExecution(command string, args []string) bool {
	switch command {
	case "docker", "podman", "nerdctl", "kubectl", "oc":
		i := containerSubcommand(args, containerGlobalValueFlags)
		if i >= len(args) {
			return false
		}
		if args[i] == "exec" {
			return true
		}
		if args[i] == "compose" {
			j := containerSubcommand(args[i+1:], composeGlobalValueFlags) + i + 1
			return j < len(args) && args[j] == "exec"
		}
	}
	return false
}

func containerSubcommand(args []string, valueFlags map[string]bool) int {
	i := 0
	for i < len(args) {
		token := args[i]
		if token == "--" {
			return i + 1
		}
		if !strings.HasPrefix(token, "-") {
			return i
		}
		i++
		if valueFlags[token] {
			i++
		}
	}
	return i
}

// The input to a shell/interpreter without a script or inline-code operand
// is executable content, not a normal data argument. Only static heredoc
// bodies currently have a corresponding legacy body classifier.
func (b *shellEvidenceBudget) visitStdinCode(ctx context.Context, stmt *syntax.Stmt, depth int) {
	receiver := stdinReceiver(stmt)
	if receiver == "" {
		b.visitCatHeredocFD(stmt)
		return
	}
	for _, r := range stmt.Redirs {
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc:
			if r.Hdoc == nil {
				return
			}
			body, known := literalWordParts(r.Hdoc.Parts, true)
			if !known {
				b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
				return
			}
			switch receiver {
			case "bash", "sh", "dash":
				b.visitScript(ctx, body, depth+1)
			case "python", "python2", "python3":
				b.extractedBytes += len(body)
			default:
				b.evidence.Merge(incompleteEvidence(EvidenceShellDialectUnsupported))
			}
			return
		case syntax.RdrIn, syntax.RdrInOut, syntax.DplIn, syntax.WordHdoc:
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
			return
		}
	}
	if b.rawSource {
		b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
	}
}

func (b *shellEvidenceBudget) visitCatHeredocFD(stmt *syntax.Stmt) {
	if len(stmt.Redirs) == 0 {
		return
	}
	actual, ok := proveOutputCall(stmt)
	if !ok || actual != "cat" {
		return
	}
	for _, r := range stmt.Redirs {
		fd, known := redirectDescriptor(r)
		if (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && (!known || fd != 0) {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
		}
	}
}

func stdinReceiver(stmt *syntax.Stmt) string {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return ""
	}
	facts, tokens := callWordFacts(call)
	return stdinReceiverArgv(facts, tokens, 0)
}

func stdinReceiverArgv(facts []shellWordFact, tokens []string, depth int) string {
	if depth >= maxRecursionDepth {
		return ""
	}
	var normalized ClassifiedCommand
	i := stripWrappers(tokens, 0, &normalized)
	i = skipLeadingEnvAssignments(tokens, i, &normalized)
	if i >= len(facts) || !facts[i].known {
		return ""
	}
	receiver := filepath.Base(tokens[i])
	if spec, ok := launcherSpecs[receiver]; ok {
		if j, matched := launcherArgumentStart(tokens, i, spec.subcommands); matched {
			if _, isShell := launcherShellCommand(tokens[j:], spec); isShell {
				return ""
			}
			if start, found := launcherArgvStart(tokens, j, spec); found {
				return stdinReceiverArgv(facts[start:], tokens[start:], depth+1)
			}
		}
		return ""
	}
	if !interpreterCommand(receiver) || receiver == "source" || receiver == "." {
		return ""
	}
	for _, arg := range facts[i+1:] {
		if !arg.known || noStdinExecution(receiver, arg.value) {
			return ""
		}
		if arg.value == "-" || (arg.value == "-s" && isShellInterpreter(receiver)) {
			return receiver
		}
		if !strings.HasPrefix(arg.value, "-") {
			return ""
		}
	}
	return receiver
}

func placeholderArgv(facts []shellWordFact, tokens []string, placeholder string) ([]shellWordFact, []string) {
	childFacts := append([]shellWordFact(nil), facts...)
	childTokens := append([]string(nil), tokens...)
	if placeholder != "" {
		for i, t := range childTokens {
			if strings.Contains(t, placeholder) {
				childFacts[i].known = false
				childTokens[i] = "\x00"
			}
		}
	}
	return childFacts, childTokens
}

func xargsPlaceholder(options []string) string {
	for i, t := range options {
		if (t == "-I" || t == "--replace") && i+1 < len(options) {
			return options[i+1]
		}
		if strings.HasPrefix(t, "-I") && len(t) > 2 {
			return t[2:]
		}
		if value, ok := strings.CutPrefix(t, "--replace="); ok {
			return value
		}
	}
	return ""
}

func literalLeadingCD(command string) (string, bool) {
	if DetectShellType(command) != ShellBash {
		return "", false
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil || len(prog.Stmts) != 1 || len(prog.Stmts[0].Redirs) != 0 {
		return "", false
	}
	call, ok := prog.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) != 2 || len(call.Assigns) != 0 {
		return "", false
	}
	executable, target := wordFact(call.Args[0]), wordFact(call.Args[1])
	return target.value, executable.known && executable.value == "cd" && target.known && target.value != ""
}

// Only direct call source spans, not recursively printed compound nodes, are
// considered in the emergency restriction-only scan of the 10 KiB raw input.
func boundedRestrictionCandidates(command string) []string {
	candidates := []string{command}
	if DetectShellType(command) != ShellBash {
		return append(candidates, splitSimpleCompound(command)...)
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return candidates
	}
	syntax.Walk(prog, func(n syntax.Node) bool {
		if call, ok := n.(*syntax.CallExpr); ok {
			start, end := call.Pos().Offset(), call.End().Offset()
			if start < end && end <= uint(len(command)) {
				candidates = append(candidates, command[start:end])
			}
		}
		return true
	})
	return candidates
}

func noStdinExecution(receiver, flag string) bool {
	if payloadFlag(receiver, flag) {
		return true
	}
	switch flag {
	case "--help", "--version", "-V", "-h":
		return true
	case "-n":
		return receiver == "bash" || receiver == "sh" || receiver == "dash"
	}
	return false
}

func isShellInterpreter(receiver string) bool {
	switch receiver {
	case "bash", "sh", "dash", "zsh", "ksh", "fish":
		return true
	}
	return false
}

func unquotedExpansion(s string, i int) bool {
	c := s[i]
	return c == '*' || c == '?' || (c == '[' && strings.Contains(s[i+1:], "]")) || (c == '~' && i == 0)
}

func syntacticReferencedInput(cmd string) bool {
	tokens, _ := tokenizeQuoteAware(cmd)
	var normalized ClassifiedCommand
	i := stripWrappers(tokens, 0, &normalized)
	i = skipLeadingEnvAssignments(tokens, i, &normalized)
	if i >= len(tokens) {
		return false
	}
	command := filepath.Base(tokens[i])
	if !interpreterCommand(command) || len(splitSimpleCompound(cmd)) > 1 {
		return false
	}
	args := make([]shellWordFact, len(tokens)-i-1)
	for j, arg := range tokens[i+1:] {
		args[j] = shellWordFact{value: arg, known: true}
	}
	return possibleReferencedInput(command, args)
}

func actualBraceExpansion(word *syntax.Word) bool {
	copyWord := *word
	copyWord.Parts = append([]syntax.WordPart(nil), word.Parts...)
	for i, part := range copyWord.Parts {
		lit, ok := part.(*syntax.Lit)
		if !ok || !strings.Contains(lit.Value, "\\") {
			continue
		}
		copyLit := *lit
		var masked strings.Builder
		for j := 0; j < len(lit.Value); j++ {
			if lit.Value[j] == '\\' && j+1 < len(lit.Value) {
				j++
				if strings.ContainsRune("{},.\\", rune(lit.Value[j])) {
					masked.WriteByte('x')
				} else {
					masked.WriteByte(lit.Value[j])
				}
			} else {
				masked.WriteByte(lit.Value[j])
			}
		}
		copyLit.Value = masked.String()
		copyWord.Parts[i] = &copyLit
	}
	if !syntax.SplitBraces(&copyWord) {
		return false
	}
	for _, part := range copyWord.Parts {
		if _, ok := part.(*syntax.BraceExp); ok {
			return true
		}
	}
	return false
}

func (b *shellEvidenceBudget) visitScriptOperand(command string, arg shellWordFact) {
	if !arg.known {
		b.evidence.Merge(incompleteEvidence(EvidenceDynamicPayload))
		return
	}
	if arg.value == "-" {
		return
	}
	if !recognizedScriptOperand(command, arg.value) {
		b.evidence.Merge(incompleteEvidence(EvidenceInspectionUnsupported))
	}
}

func recognizedScriptOperand(command, operand string) bool {
	ext := strings.ToLower(filepath.Ext(operand))
	switch command {
	case "bash", "sh":
		return ext == ".sh" || ext == ".bash"
	case "python", "python2", "python3":
		return ext == ".py"
	case "node":
		return ext == ".js" || ext == ".ts" || ext == ".mjs" || ext == ".mts"
	case "ruby":
		return ext == ".rb"
	case "perl":
		return ext == ".pl"
	case "source", ".":
		return true
	}
	return false
}
