package core

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/php-workx/fuse/internal/inspect"
	"mvdan.cc/sh/v3/syntax"
)

// maxInputSize is the maximum allowed raw command length (10 KB). Tightened
// from 64 KB so the ~150 builtin regexes have a bounded worst-case input;
// realistic commands are well below 10 KB (see commands.yaml fixture corpus).
const maxInputSize = 10 * 1024

// Reason strings emitted by the fallback layers. Exported so tests and callers
// can distinguish an explicit safe-rule match (UnconditionallySafeReason /
// ConditionallySafeReason) from the default-safe fallback
// (UnknownCommandFallbackReason).
const (
	UnconditionallySafeReason    = "unconditionally safe command"
	ConditionallySafeReason      = "conditionally safe command"
	UnknownCommandFallbackReason = "unknown command (no matching rule)"
	NonASCIIExecutableReason     = "non-ASCII executable name requires approval"
)

// ClassifyResult holds the full result of command classification.
type ClassifyResult struct {
	Decision             Decision
	Reason               string
	RuleID               string
	DecisionKey          string
	InputDigests         []InputDigest // ordered referenced-input identities; empty entries are unavailable
	ContextDigests       []string      // ordered digests of proven explicit repository contexts
	ApprovalKey          string        // context-specific once-only key when analysis is unverified
	Evidence             AnalysisEvidence
	SubResults           []SubCommandResult
	DryRunMatches        []BuiltinMatch // rules that matched but were not enforced (per-tag dryrun)
	TagOverrideEnforced  bool           // true when the decision was enforced by a tag_override (should block even in dryrun)
	InlineBody           string         // extracted inline script content for judge
	ExtractionIncomplete bool           // true when body truncated or depth exhausted
	FailClosed           bool           // true when APPROVAL is due to incomplete analysis (not risk assessment)
}

// WithDecision returns a deep copy of the result with a new decision and reason.
// Slices are deep-copied to avoid aliasing with the original.
func (r *ClassifyResult) WithDecision(d Decision, reason string) *ClassifyResult {
	result := *r
	result.Decision = MaxDecision(d, r.AnalysisFloor())
	if result.Decision == d {
		result.Reason = reason
	}
	result.Evidence = r.Evidence.Clone()
	result.InputDigests = slices.Clone(r.InputDigests)
	result.ContextDigests = slices.Clone(r.ContextDigests)
	result.SubResults = append([]SubCommandResult(nil), r.SubResults...)
	for i := range result.SubResults {
		result.SubResults[i].Evidence = r.SubResults[i].Evidence.Clone()
		result.SubResults[i].DryRunMatches = append([]BuiltinMatch(nil), r.SubResults[i].DryRunMatches...)
	}
	result.DryRunMatches = append([]BuiltinMatch(nil), r.DryRunMatches...)
	return &result
}

// SubCommandResult holds the classification result for a single sub-command.
type SubCommandResult struct {
	Command              string
	Decision             Decision
	Reason               string
	RuleID               string
	FileHash             string
	Evidence             AnalysisEvidence
	DryRunMatches        []BuiltinMatch
	TagOverrideEnforced  bool   // true when a tag_override explicitly enforced this decision
	InlineBody           string // extracted inline script body
	ExtractionIncomplete bool   // true when extraction was incomplete
	FailClosed           bool   // true when APPROVAL is due to incomplete analysis
}

// PolicyEvaluator abstracts policy evaluation to avoid circular imports
// between core and policy packages. The policy package provides a concrete
// implementation.
type PolicyEvaluator interface {
	// EvaluateHardcoded checks hardcoded BLOCKED rules. Returns decision and reason,
	// or empty decision if no match.
	EvaluateHardcoded(classNorm string) (Decision, string)

	// EvaluateHardcodedOutputTarget checks the existing mandatory write rules
	// against one proven destination, not arbitrary command or payload text.
	EvaluateHardcodedOutputTarget(target string) (Decision, string)

	// EvaluateUserRules checks user-defined policy rules. Returns decision and reason,
	// or empty decision if no match.
	EvaluateUserRules(classNorm string) (Decision, string)

	// EvaluateBuiltins checks built-in preset rules. Returns a BuiltinMatch
	// if a rule matched, or nil if no match. DryRun indicates the match
	// should be logged but not enforced (per-tag override or global dryrun).
	EvaluateBuiltins(classNorm string) *BuiltinMatch

	// IsSafeJustRecipe reports whether policy explicitly marks the exact just
	// recipe token as safe.
	IsSafeJustRecipe(recipe string) bool
}

// Compiled regexes for inline script detection (§5.4).
var (
	reInlineShC           = regexp.MustCompile(`\b(ba)?sh\s+-c\s+`)
	reInlinePythonC       = regexp.MustCompile(`\bpython[23]?\s+-c\s+`)
	reInlineNodeE         = regexp.MustCompile(`\bnode\s+-e\s+`)
	reInlinePerlE         = regexp.MustCompile(`\bperl\s+-e\s+`)
	reInlineRubyE         = regexp.MustCompile(`\bruby\s+-e\s+`)
	reInlineEval          = regexp.MustCompile(`\beval\s+`)
	reInlineHeredoc       = regexp.MustCompile(`<<[-]?\s*['"]?\w+['"]?`)
	reInlinePipeSh        = regexp.MustCompile(`\|\s*(ba)?sh\b`)
	reInlinePipePy        = regexp.MustCompile(`\|\s*python[23]?\b`)
	reInlinePipeNode      = regexp.MustCompile(`\|\s*node\b`)
	reInlinePipeRuby      = regexp.MustCompile(`\|\s*(ruby|perl)\b`)
	reInlineBase64Sh      = regexp.MustCompile(`base64\s+(-d|--decode).*\|\s*(ba)?sh`)
	reInlinePHPR          = regexp.MustCompile(`\bphp\s+-[ra]\s+`)
	reInlineLuaE          = regexp.MustCompile(`\blua\s+-e\s+`)
	reInlineGroovyE       = regexp.MustCompile(`\bgroovy\s+-e\s+`)
	reInlineOsascriptE    = regexp.MustCompile(`\bosascript\s+-e\s+`)
	reInlinePipePHP       = regexp.MustCompile(`\|\s*php\b`)
	reInlinePipeLua       = regexp.MustCompile(`\|\s*lua\b`)
	reInlinePipeOsascript = regexp.MustCompile(`\|\s*osascript\b`)
	reInlineCmdSubst      = regexp.MustCompile(`\$\(`)
	reInlineExportPATH    = regexp.MustCompile(`\bexport\s+PATH=`)
	reInlineShellConfig   = regexp.MustCompile(`(>|>>)\s*.*\.(bashrc|zshrc|profile|bash_profile)\b`)
)

var criticalIncompleteAnalysisPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\brm\s+.*-[^\s]*r[^\s]*f|-[^\s]*f[^\s]*r`),
	regexp.MustCompile(`\b(?:terraform|tofu)\s+(?:apply|destroy|plan\s+-destroy|state\s+rm|workspace\s+delete)\b`),
	regexp.MustCompile(`\bpulumi\s+(?:up|destroy|stack\s+rm|state\s+delete)\b`),
	regexp.MustCompile(`\bcdk\s+(?:deploy|destroy)\b`),
	regexp.MustCompile(`\bkubectl\s+(?:delete|replace\s+--force|drain)\b`),
	regexp.MustCompile(`\b(?:aws|gcloud|az)\b.*\b(?:delete|destroy|remove|purge|terminate)\b`),
	regexp.MustCompile(`\b(?:curl|wget)\b.*\|\s*(?:ba)?sh\b`),
	regexp.MustCompile(`/dev/tcp/|\b(?:nc|ncat|netcat)\b.*\s-e\s+`),
	regexp.MustCompile(`(?i)\b(?:AWS_SECRET_ACCESS_KEY|GITHUB_TOKEN|GH_TOKEN|DATABASE_URL|DB_PASSWORD|API_KEY|SECRET_KEY|PRIVATE_KEY)\b`),
	regexp.MustCompile(`(?i)(?:^|\s)(?:PATH|LD_PRELOAD|LD_LIBRARY_PATH|DYLD_[A-Z0-9_]*|NODE_OPTIONS|GIT_EXEC_PATH|HOME)=`),
	regexp.MustCompile(`(?:^|\s)(?:~?/)?(?:\.env|aws/credentials|ssh/id_rsa)\b|\.ssh/authorized_keys\b`),
	regexp.MustCompile(`(?:~|/Users/[^/\s]+|/home/[^/\s]+)/\.fuse/|(?:~|/Users/[^/\s]+|/home/[^/\s]+)/\.claude/`),
	regexp.MustCompile(`\b(?:fuse|epos|tk)\s+(?:disable|uninstall|close|reopen|edit|new|claim|release)\b`),
}

// reInlineProcSubstSh matches process substitution feeding a shell, the same
// effect as piping to sh: cmd > >(sh), bash <(curl ...), source <(curl ...).
var reInlineProcSubstSh = regexp.MustCompile(`[<>]\(\s*(ba|z|da|k)?sh\b|\b(ba|z|da|k)?sh\s+<\(|(^|[\s;&|(])(source|\.)\s+<\(`)

// inlineScriptPatterns maps compiled regexes to whether they trigger APPROVAL (true) or CAUTION (false).
var inlineScriptPatterns = []struct {
	re       *regexp.Regexp
	approval bool // true = APPROVAL, false = CAUTION
}{
	// All inline patterns produce CAUTION. The inline body extraction pipeline
	// (classifyInlineBodies) analyzes the actual content and escalates to APPROVAL
	// or BLOCKED when the extracted code is dangerous. Pattern detection alone
	// should not interrupt the user — it just flags for logging and judge triage.
	{reInlineShC, false},
	{reInlinePythonC, false},
	{reInlineNodeE, false},
	{reInlinePerlE, false},
	{reInlineRubyE, false},
	{reInlineEval, false},
	{reInlineHeredoc, false},
	{reInlinePipeSh, false},
	{reInlineProcSubstSh, false},
	{reInlinePipePy, false},
	{reInlinePipeNode, false},
	{reInlinePipeRuby, false},
	{reInlineBase64Sh, false},
	{reInlinePHPR, false},
	{reInlineLuaE, false},
	{reInlineGroovyE, false},
	{reInlineOsascriptE, false},
	{reInlinePipePHP, false},
	{reInlinePipeLua, false},
	{reInlinePipeOsascript, false},
	{reInlineCmdSubst, false},
	{reInlineExportPATH, false},
	{reInlineShellConfig, false},
}

// Sensitive env var detection (§5.3 from the issue description).
var reSensitiveEnvVar = regexp.MustCompile(
	`\$\{?(AWS_SECRET_ACCESS_KEY|AWS_SESSION_TOKEN|GITHUB_TOKEN|GH_TOKEN|DATABASE_URL|DB_PASSWORD|API_KEY|SECRET_KEY|PRIVATE_KEY)`,
)

var (
	rePowerShellDownloadPipeIEX    = regexp.MustCompile(`(?i)\b(Invoke-WebRequest|iwr|Invoke-RestMethod|irm)\b.*\|\s*(Invoke-Expression|iex)\b`)
	rePowerShellDownloadContentIEX = regexp.MustCompile(`(?i)\b(Invoke-Expression|iex)\b.*\b(Invoke-WebRequest|iwr)\b.*\.Content\b`)
)

// Security-sensitive environment variable prefixes that trigger APPROVAL
// when used as command-line env assignments (§5.3 from spec).
// Only includes variables that enable binary/library injection or config
// resolution attacks. Routine dev variables (PYTHONPATH, NODE_PATH, etc.)
// are excluded — agents set these constantly for project imports.
var sensitiveEnvPrefixes = []string{
	"PATH=", "LD_PRELOAD=", "LD_LIBRARY_PATH=",
	"DYLD_",
	"NODE_OPTIONS=",  // allows --require injection
	"GIT_EXEC_PATH=", // substitutes git binaries
	"HOME=",          // redirects config resolution
}

// Classify runs the full classification pipeline on a shell request (§5.2).
// The evaluator parameter provides policy rule evaluation; pass nil to skip
// all policy/builtin rule checks (only safe-command heuristics will apply).
func Classify(req ShellRequest, evaluator PolicyEvaluator) (*ClassifyResult, error) {
	return ClassifyContext(context.Background(), req, evaluator)
}

// ClassifyContext runs bounded analysis with request cancellation.
func ClassifyContext(ctx context.Context, req ShellRequest, evaluator PolicyEvaluator) (*ClassifyResult, error) {
	result := &ClassifyResult{Evidence: completedEvidence("")}
	defer result.finalizeEvidence(req)

	// Step 1: Input validation — oversized commands are fail-closed APPROVAL.
	if len(req.RawCommand) > maxInputSize {
		displayNorm := DisplayNormalize(req.RawCommand)
		result.Decision = DecisionApproval
		result.Reason = fmt.Sprintf("command exceeds maximum size of %d bytes", maxInputSize)
		result.Evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
		result.FailClosed = true
		result.DecisionKey = ComputeDecisionKey(displayNorm, "")
		return result, nil
	}

	// Step 2: Display normalize.
	displayNorm := DisplayNormalize(req.RawCommand)

	rawScan := scanShellEvidence(ctx, req.RawCommand, shellEvidenceBudget{rawSource: true})
	rawEvidence := rawScan.evidence
	if slices.Contains(rawEvidence.Codes, EvidenceBudgetExhausted) {
		result.Evidence.Merge(rawEvidence)
		return classifyBudgetLimited(result, displayNorm, evaluator, req.URLPolicy), nil
	}

	// A raw AST proof avoids interpreting quoted output or a static data heredoc
	// as executable shell. Never bypass an incomplete pre-scan or its floor.
	if rawEvidence.Status != AnalysisIncomplete {
		if data, ok := proveInertOutput(req.RawCommand); ok {
			result.Evidence.Merge(rawEvidence)
			classifyInertOutput(result, req, displayNorm, data, evaluator)
			return result, nil
		}
	}

	relativeEvidence := rawScan.relativeRedirectEvidence(req.Cwd)
	rawEvidence.Merge(relativeEvidence)
	hasSensitiveOutput := slices.Contains(rawEvidence.Codes, EvidenceSensitiveRedirect)
	if relativeEvidence.Status != AnalysisIncomplete && !hasSensitiveOutput && len(rawScan.findOutputs) == 0 && strings.Contains(req.RawCommand, "mktemp") &&
		strings.Contains(req.RawCommand, "rm") && IsProvableMktempCleanup(req.RawCommand) {
		result.Decision = DecisionCaution
		result.Reason = "provable mktemp cleanup"
		result.Evidence.Merge(completedEvidence(EvidenceKnownRisk))
		if d, reason := restrictiveMktempPolicy(displayNorm, evaluator); DecisionSeverity(d) > DecisionSeverity(result.Decision) {
			result.Decision, result.Reason = d, reason
			result.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceUserPolicy, d))
		}
		result.DecisionKey = ComputeDecisionKey(displayNorm, "")
		return result, nil
	}

	// Inspect raw AST roles before normalization can erase their meaning.
	result.Evidence.Merge(rawEvidence)
	run := &analysisRun{rawCommand: req.RawCommand, rawEvidence: rawEvidence, roleNodes: rawScan.nodes, textBytes: rawScan.extractedBytes}
	defer func() {
		if run.exhausted(ctx) {
			result.Evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
		}
	}()

	// Step 3: Compound command splitting.
	subCmds, err := SplitCompoundCommand(displayNorm)
	if err != nil {
		if d, reason := inspectCommandURLs(displayNorm, req.URLPolicy); d == DecisionBlocked {
			result.Decision = d
			result.Reason = reason
			result.Evidence.Merge(incompleteEvidence(EvidenceParseError))
			result.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, DecisionBlocked))
			result.DecisionKey = ComputeDecisionKey(displayNorm, "")
			return result, nil
		}
		return classifyCompoundSplitError(result, displayNorm, evaluator, err)
	}
	effectiveCwd, suppressCwdEscalation := simpleLeadingAbsoluteCD(subCmds, req.Cwd)
	contextUnproven := unprovenCompoundCwd(subCmds, suppressCwdEscalation)
	for _, scope := range rawScan.gitContexts {
		if contextUnproven {
			scope.foreign = true
		}
		if digest, known := scope.identity(effectiveCwd); known {
			result.ContextDigests = append(result.ContextDigests, digest)
		} else {
			result.Evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
		}
	}

	// Classify all sub-commands and aggregate results.
	inputs := compoundClassificationInputs{cwd: effectiveCwd, urls: req.URLPolicy, unprovenCwd: contextUnproven}
	classifyAllSubCommands(ctx, result, subCmds, evaluator, inputs, run)

	// Apply compound-level modifiers.
	applyCompoundModifiers(result, subCmds, displayNorm, evaluator, suppressCwdEscalation)
	applyFindOutputEvidence(result, rawScan.findOutputs, effectiveCwd, contextUnproven, evaluator)

	// Step 12: Compute decision key.
	result.InputDigests = slices.Clone(run.inputDigests)
	contextIdentity := combineInputDigests(result.InputDigests)
	if len(result.ContextDigests) > 0 {
		contextIdentity += ":contexts:" + strings.Join(result.ContextDigests, ":")
	}
	result.DecisionKey = ComputeDecisionKey(displayNorm, contextIdentity)

	return result, nil
}

// classifyCompoundSplitError handles the case where compound splitting fails.
// Checks hardcoded rules, then restricting user rules, before falling back to fail-closed APPROVAL.
func classifyCompoundSplitError(result *ClassifyResult, displayNorm string, evaluator PolicyEvaluator, splitErr error) (*ClassifyResult, error) {
	result.Evidence.Merge(incompleteEvidence(EvidenceParseError))
	if evaluator != nil {
		classified := ClassificationNormalize(displayNorm)
		candidates := []string{displayNorm, classified.Outer}
		candidates = append(candidates, classified.Inner...)
		// Hardcoded rules first: no user rule may override them.
		for _, candidate := range candidates {
			if candidate == "" {
				continue
			}
			if d, reason := evaluator.EvaluateHardcoded(candidate); d != "" {
				result.Decision = d
				result.Reason = reason
				result.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, d))
				result.DecisionKey = ComputeDecisionKey(displayNorm, "")
				return result, nil
			}
		}
		// A user rule can restrict an unparseable command but not vouch for it:
		// an allow pattern matching one fragment says nothing about the rest of
		// a string that could not be split into commands.
		var userDecision Decision
		var userReason string
		for _, candidate := range candidates {
			if candidate == "" {
				continue
			}
			basename := extractBasename(candidate)
			sanitized := SanitizeForClassification(candidate, KnownSafeVerbs[basename])
			if d, reason := evaluator.EvaluateUserRules(sanitized); d != "" && d != DecisionSafe {
				if DecisionSeverity(d) > DecisionSeverity(userDecision) {
					userDecision, userReason = d, reason
				}
			}
		}
		if userDecision != "" {
			result.Decision = userDecision
			result.Reason = userReason
			result.Evidence.Merge(completedEvidence(EvidenceUserPolicy))
			result.DecisionKey = ComputeDecisionKey(displayNorm, "")
			return result, nil
		}
	}
	if hasCriticalIncompleteAnalysisIndicator(displayNorm, evaluator) {
		result.Decision = DecisionApproval
		result.Reason = fmt.Sprintf("compound split error with critical indicators (approval required): %v", splitErr)
		result.FailClosed = true
	} else {
		result.Decision = DecisionApproval
		result.Reason = fmt.Sprintf("compound split error without critical indicators (approval required): %v", splitErr)
		result.FailClosed = true
	}
	result.DecisionKey = ComputeDecisionKey(displayNorm, "")
	return result, nil
}

type compoundClassificationInputs struct {
	cwd         string
	urls        *URLPolicy
	unprovenCwd bool
}

// classifyAllSubCommands classifies each sub-command and aggregates results into the overall result.
func classifyAllSubCommands(
	ctx context.Context,
	result *ClassifyResult, subCmds []string, evaluator PolicyEvaluator,
	inputs compoundClassificationInputs, run *analysisRun,
) {
	overallDecision := DecisionSafe
	overallReason := "all sub-commands safe"
	overallRuleID := ""
	singleSubCommand := len(subCmds) == 1

	for _, subCmd := range subCmds {
		subEvaluator := evaluator
		if evaluator != nil && len(subCmds) > 1 && isCompoundConstruct(subCmd) {
			subEvaluator = restrictOnlyEvaluator{evaluator}
		}
		sub := classifySubCommand(ctx, subCmd, subEvaluator, inputs, run)
		result.SubResults = append(result.SubResults, sub)
		result.DryRunMatches = append(result.DryRunMatches, sub.DryRunMatches...)

		newOverall := MaxDecision(overallDecision, sub.Decision)
		// Propagate the sub-command's reason when the decision escalates OR when
		// there is only one sub-command — otherwise a lone explicit SAFE rule is
		// hidden behind the generic "all sub-commands safe" aggregate.
		if newOverall != overallDecision || singleSubCommand {
			overallDecision = newOverall
			overallReason = sub.Reason
			overallRuleID = sub.RuleID
		}

		mergeSubCommandFlags(result, &sub)
	}

	result.Decision = overallDecision
	if overallDecision == DecisionSafe && result.Evidence.Status == AnalysisUnknownSimple {
		overallReason = UnknownCommandFallbackReason
	}
	result.Reason = overallReason
	result.RuleID = overallRuleID
}

// mergeSubCommandFlags merges boolean flags and inline bodies from a sub-command into the overall result.
func mergeSubCommandFlags(result *ClassifyResult, sub *SubCommandResult) {
	result.Evidence.Merge(sub.Evidence)
	if sub.TagOverrideEnforced {
		result.TagOverrideEnforced = true
	}
	if sub.InlineBody != "" {
		if result.InlineBody == "" {
			result.InlineBody = sub.InlineBody
		} else {
			result.InlineBody += "\n---\n" + sub.InlineBody
		}
	}
	if sub.ExtractionIncomplete {
		result.ExtractionIncomplete = true
	}
	if sub.FailClosed {
		result.FailClosed = true
	}
}

// applyCompoundModifiers applies compound-level modifiers: inline pipe-script
// detection and CWD change escalation.
func applyCompoundModifiers(result *ClassifyResult, subCmds []string, displayNorm string, evaluator PolicyEvaluator, suppressCwdEscalation bool) {
	if evaluator != nil {
		basename := extractBasename(displayNorm)
		sanitized := SanitizeForClassification(displayNorm, KnownSafeVerbs[basename])

		// Keep compound Windows IEX/download detections in the normal policy path
		// so dry-run/tag override semantics are honored.
		if rePowerShellDownloadContentIEX.MatchString(displayNorm) {
			pr := evaluatePolicyRules(displayNorm, sanitized, evaluator, nil, result.DryRunMatches)
			applyCompoundPolicyMatch(result, pr)
		}

		if rePowerShellDownloadPipeIEX.MatchString(displayNorm) {
			pr := evaluatePolicyRules(displayNorm, sanitized, evaluator, nil, result.DryRunMatches)
			applyCompoundPolicyMatch(result, pr)
		}
	}

	// Preserve inline pipe-script detection across compound splitting. Process
	// substitution into a shell is split the same way a pipe is.
	if len(subCmds) > 1 && (strings.Contains(displayNorm, "|") || reInlineProcSubstSh.MatchString(displayNorm)) {
		compoundInlineDecision, compoundInlineReason := detectInlineScript(displayNorm)
		if compoundInlineDecision != "" {
			combined := MaxDecision(result.Decision, compoundInlineDecision)
			if combined != result.Decision {
				result.Decision = combined
				result.Reason = compoundInlineReason
				result.RuleID = ""
			}
		}
	}

	// CWD change in compound: escalate to at least CAUTION for logging/judge triage.
	if !suppressCwdEscalation && len(subCmds) > 1 && ContainsCwdChange(subCmds) {
		combined := MaxDecision(result.Decision, DecisionCaution)
		if combined != result.Decision {
			result.Decision = combined
			result.Reason = "compound command contains cwd-changing builtin (cd/pushd/popd)"
			result.RuleID = ""
		}
	}
}

func simpleLeadingAbsoluteCD(subCmds []string, currentCwd string) (string, bool) {
	if len(subCmds) < 2 {
		return currentCwd, false
	}
	target, known := literalLeadingCD(subCmds[0])
	if !known || !filepath.IsAbs(target) || strings.Contains(target, "..") {
		return currentCwd, false
	}

	cleaned := filepath.Clean(target)
	if isSensitiveCDTarget(cleaned) || !isTrustedWorkspace(cleaned) {
		return currentCwd, false
	}
	return cleaned, true
}

// sensitiveCDTargetRoots are absolute path prefixes (and the prefixes
// themselves) considered system-sensitive. A leading `cd <prefix>` into one of
// these locations must retain the cwd-change CAUTION escalation, even when
// followed by an otherwise read-only chain. Subdirectories under these roots
// inherit the sensitivity (e.g. /etc/ssh, /usr/local/bin).
var sensitiveCDTargetRoots = []string{
	// Linux/Unix system roots.
	"/etc",
	"/usr",
	"/bin",
	"/sbin",
	"/boot",
	"/dev",
	"/proc",
	"/sys",
	"/lib",
	"/lib32",
	"/lib64",
	"/root",
	"/opt",
	"/var",
	// macOS system roots.
	"/System",
	"/Library",
	"/Applications",
	"/Volumes",
	"/cores",
	// Resolved firmlinks for the system roots above (macOS).
	"/private/etc",
	"/private/var",
	"/private/usr",
}

// isSensitiveCDTarget reports whether the given absolute, cleaned path is a
// sensitive system location. Sensitive targets must not have their cwd-change
// CAUTION suppressed, regardless of how benign subsequent commands look.
func isSensitiveCDTarget(target string) bool {
	if target == "/" {
		return true
	}
	for _, root := range sensitiveCDTargetRoots {
		if target == root || strings.HasPrefix(target, root+"/") {
			return true
		}
	}
	return false
}

// trustedWorkspaceRoots are the directory roots under which ordinary user
// workspace directories live. CAUTION suppression for a leading absolute cd is
// only allowed when the target is strictly inside one of these roots (the
// roots themselves are not considered trusted workspaces).
var trustedWorkspaceRoots = []string{
	"/home",  // Linux user home directories
	"/Users", // macOS user home directories
}

// isTrustedWorkspace reports whether the given absolute, cleaned path falls
// within a trusted user workspace hierarchy. Only paths strictly under /home/*
// or /Users/* qualify; paths like /tmp, /mnt, /srv, or the roots /home and
// /Users themselves do not.
func isTrustedWorkspace(target string) bool {
	for _, root := range trustedWorkspaceRoots {
		if strings.HasPrefix(target, root+"/") {
			return true
		}
	}
	return false
}

func applyCompoundPolicyMatch(result *ClassifyResult, pr policyResult) {
	result.DryRunMatches = pr.dryRunMatches
	result.Evidence.Merge(pr.evidence)
	if pr.tagOverrideEnforced {
		result.TagOverrideEnforced = true
	}
	if pr.failClosed {
		result.FailClosed = true
	}
	if !pr.matched {
		return
	}

	combined := MaxDecision(result.Decision, pr.decision)
	if combined != result.Decision {
		result.Decision = combined
		result.Reason = pr.reason
		result.RuleID = pr.ruleID
	}
}

// classifySubCommand runs the per-sub-command pipeline (steps 4-11).
func classifySubCommand(
	ctx context.Context, subCmd string, evaluator PolicyEvaluator,
	inputs compoundClassificationInputs, run *analysisRun,
) (sub SubCommandResult) {
	sub = SubCommandResult{Command: subCmd}
	if !run.consumeText(ctx, subCmd) {
		sub.Evidence = incompleteEvidence(EvidenceBudgetExhausted)
		var code string
		sub.Decision, sub.Reason, code = budgetRestriction(subCmd, evaluator, inputs.urls)
		if sub.Decision == DecisionBlocked {
			sub.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, code, DecisionBlocked))
		}
		sub.finalizeEvidence()
		return sub
	}
	sub.Evidence = run.evidenceForSubCommand(ctx, subCmd)
	defer func() { sub.finalizeEvidence() }()
	var rawPolicyMatch *policyResult

	// Pre-normalization rule checks: tokenization can treat backslashes as escape
	// characters, which mangles Windows paths like C:\Windows into C:Windows.
	// Check raw command text before normalization strips those separators.
	if evaluator != nil {
		if d, reason := evaluator.EvaluateHardcoded(subCmd); d != "" {
			sub.Decision = d
			sub.Reason = reason
			sub.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, d))
			return sub
		}

		if DetectShellType(subCmd) != ShellBash || strings.Contains(subCmd, `\`) {
			rawBasename := extractBasename(subCmd)
			rawSanitized := SanitizeForClassification(subCmd, KnownSafeVerbs[rawBasename])
			if pr := evaluatePolicyRules(subCmd, rawSanitized, evaluator, nil, nil); pr.matched || len(pr.dryRunMatches) > 0 {
				rawPolicyMatch = &pr
			}
		}
	}

	if IsFuseTestClassify(subCmd) {
		sub.Decision = DecisionSafe
		sub.Reason = "fuse test classify payload is inert"
		sub.Evidence.Merge(completedEvidence(EvidenceKnownSafe))
		return sub
	}

	// Step 4a: Classification normalize.
	classified := classificationNormalizeRecursive(ctx, subCmd, 0, run, sub.Evidence)
	classified.ForeignContext = classified.ForeignContext || inputs.unprovenCwd
	sub.Evidence.Merge(classified.Evidence)
	var fileInspection *FileInspection
	if !classified.ForeignContext && !unresolvedExecutionReference(classified.Evidence) {
		fileInspection = inspectReferencedFile(ctx, subCmd, inputs.cwd, run)
	}
	if fileInspection != nil {
		sub.FileHash = fileInspection.Hash
		sub.Evidence.Merge(fileInspectionEvidence(fileInspection))
	}

	// Fail-closed: if inner command extraction failed, force APPROVAL.
	// This covers bash -c, powershell -EncodedCommand, powershell -File, etc.
	if classified.ExtractionFailed {
		sub.Decision = DecisionApproval
		sub.Reason = "inner command extraction failed (fail-closed)"
		sub.Evidence.Merge(incompleteEvidence(EvidenceWrapperIncomplete))
		sub.FailClosed = true
		return sub
	}

	// Classify all commands (outer + inner), take most restrictive.
	classifyAllNormalizedCommands(ctx, &sub, classified, evaluator, inputs.cwd, fileInspection, run)

	if rawPolicyMatch != nil {
		sub.DryRunMatches = append(sub.DryRunMatches, rawPolicyMatch.dryRunMatches...)
		sub.Evidence.Merge(rawPolicyMatch.evidence)
		if rawPolicyMatch.tagOverrideEnforced {
			sub.TagOverrideEnforced = true
		}
		if rawPolicyMatch.failClosed {
			sub.FailClosed = true
		}
		if combined := MaxDecision(sub.Decision, rawPolicyMatch.decision); combined != sub.Decision {
			sub.Decision = combined
			sub.Reason = rawPolicyMatch.reason
			sub.RuleID = rawPolicyMatch.ruleID
			sub.TagOverrideEnforced = rawPolicyMatch.tagOverrideEnforced
			sub.FailClosed = sub.FailClosed || rawPolicyMatch.failClosed
		}
	}

	// Apply post-classification modifiers.
	applyEnvVarEscalations(&sub, subCmd, classified)

	// Detect fail-closed APPROVAL from file inspection or TOFU verification.
	detectFailClosedApproval(&sub, fileInspection)

	// Extract and classify inline script bodies (heredocs, $() contents).
	applyInlineClassification(ctx, &sub, subCmd, evaluator, inputs.cwd, run, classified.ForeignContext)

	// URL inspection: scan command and extracted inline bodies for URLs (SEC-006).
	applyURLInspection(&sub, subCmd, sub.InlineBody, inputs.urls)
	if uninspectedExplicitPath(subCmd, classified.Outer, sub.Evidence, fileInspection) {
		sub.Evidence.Merge(incompleteEvidence(EvidenceInspectionUnavailable))
	}

	return sub
}

// classifyAllNormalizedCommands classifies the outer and inner commands from
// normalization and populates the SubCommandResult with the most restrictive decision.
func classifyAllNormalizedCommands(
	ctx context.Context,
	sub *SubCommandResult, classified ClassifiedCommand, evaluator PolicyEvaluator, cwd string,
	fileInspection *FileInspection, run *analysisRun,
) {
	allCmds := []string{classified.Outer}
	allCmds = append(allCmds, classified.Inner...)

	bestDecision := DecisionSafe
	bestReason := "default safe"
	bestRuleID := ""
	var allDryRunMatches []BuiltinMatch
	tagOverrideEnforced := false
	sawClassification := false

	for i, cmd := range allCmds {
		if cmd == "" {
			continue
		}
		currentInspection := (*FileInspection)(nil)
		if i == 0 {
			currentInspection = fileInspection
		}
		classification := classifySingleCommand(ctx,
			cmd, evaluator, cwd, currentInspection, &classified, run,
		)
		if classification.evidence.Status == AnalysisUnknownSimple && isCompoundConstruct(cmd) {
			classification.evidence = completedEvidence("")
		}
		sub.Evidence.Merge(classification.evidence)
		combined := MaxDecision(bestDecision, classification.decision)
		// Propagate the reason when the decision escalates, or when this is the
		// first real classification we've seen — so callers can tell whether an
		// explicit SAFE rule fired vs the default-safe fallback.
		if combined != bestDecision || !sawClassification {
			bestDecision = combined
			bestReason = classification.reason
			bestRuleID = classification.ruleID
			tagOverrideEnforced = classification.tagOverrideEnforced
		}
		sawClassification = true
		if classification.failClosed {
			sub.FailClosed = true
		}
		allDryRunMatches = append(allDryRunMatches, classification.dryRunMatches...)
	}

	// Step 10: Apply sudo/doas escalation modifier.
	if classified.EscalateClassification {
		bestDecision, bestReason = escalateDecision(bestDecision, bestReason)
		bestRuleID = ""
	}

	sub.Decision = bestDecision
	sub.Reason = bestReason
	sub.RuleID = bestRuleID
	sub.DryRunMatches = allDryRunMatches
	sub.TagOverrideEnforced = tagOverrideEnforced
}

// applyEnvVarEscalations applies sensitive environment variable detection and
// assignment escalation modifiers to the sub-command result.
func applyEnvVarEscalations(sub *SubCommandResult, subCmd string, classified ClassifiedCommand) {
	// Sensitive env var detection (§5.3 from issue).
	if reSensitiveEnvVar.MatchString(subCmd) {
		escalated := MaxDecision(sub.Decision, DecisionCaution)
		if escalated != sub.Decision {
			sub.Decision = escalated
			sub.Reason = "references sensitive environment variable"
			sub.RuleID = ""
		}
	}

	// Security-sensitive env var assignment detected during normalization.
	// Applied after the classification loop so it doesn't short-circuit
	// BLOCKED detection (e.g., LD_PRELOAD=/evil rm -rf / should be BLOCKED, not APPROVAL).
	if assessment, ok := assessSensitiveEnvAssignment(subCmd, classified.SensitiveEnvAssignment); ok {
		combined := MaxDecision(sub.Decision, assessment.decision)
		if combined != sub.Decision {
			sub.Decision = combined
			sub.Reason = assessment.reason
			sub.RuleID = ""
		}
	}
}

type envAssignmentAssessment struct {
	decision Decision
	reason   string
}

type envAssignment struct {
	name  string
	value string
}

func assessSensitiveEnvAssignment(cmd string, sensitiveDetected bool) (envAssignmentAssessment, bool) {
	assignments := leadingEnvAssignments(cmd)
	if len(assignments) == 0 && sensitiveDetected {
		assignments = leadingEnvAssignments(stripNonEnvWrappersForEnvAssignment(cmd))
	}
	if !sensitiveDetected && len(assignments) == 0 {
		return envAssignmentAssessment{}, false
	}

	best := envAssignmentAssessment{}
	for _, assignment := range assignments {
		assessment, ok := assessSingleSensitiveEnvAssignment(assignment)
		if !ok {
			continue
		}
		if best.decision == "" || MaxDecision(best.decision, assessment.decision) != best.decision {
			best = assessment
		}
	}
	if best.decision == "" {
		return envAssignmentAssessment{}, false
	}
	return best, true
}

func stripNonEnvWrappersForEnvAssignment(cmd string) string {
	tokens, _ := tokenizeQuoteAware(cmd)
	i := 0
	for i < len(tokens) {
		base := tokens[i]
		if strings.Contains(base, "/") || strings.Contains(base, `\`) {
			base = filepath.Base(strings.ReplaceAll(base, `\`, "/"))
		}
		base = strings.TrimSuffix(strings.ToLower(base), ".exe")
		if !wrapperBinaries[base] || base == "env" {
			break
		}

		i++
		switch base {
		case "sudo":
			i = skipSudoArgs(tokens, i)
		case "doas":
			i = skipDoasArgs(tokens, i)
		case "nice":
			i = skipNiceArgs(tokens, i)
		case "ionice":
			i = skipIoniceArgs(tokens, i)
		case "timeout":
			i = skipTimeoutArgs(tokens, i)
		case "strace", "ltrace":
			i = skipTraceArgs(tokens, i)
		case "taskset":
			i = skipTasksetArgs(tokens, i)
		case "chroot":
			i = skipChrootArgs(tokens, i)
		case "setsid":
			i = skipSetsidArgs(tokens, i)
		case "runas":
			i = skipRunasArgs(tokens, i)
		}
	}
	if i >= len(tokens) {
		return ""
	}
	return strings.Join(tokens[i:], " ")
}

func leadingEnvAssignments(cmd string) []envAssignment {
	tokens, _ := tokenizeQuoteAware(cmd)
	if len(tokens) == 0 {
		return nil
	}

	var assignments []envAssignment
	i := 0
	if commandTokenMatches(tokens[0], "env") {
		i = 1
		for i < len(tokens) {
			tok := tokens[i]
			if tok == "--" {
				break
			}
			if skip, ok := envFlagSkipCount[tok]; ok {
				i += skip
				continue
			}
			if strings.HasPrefix(tok, "-") && len(tok) > 1 {
				i++
				continue
			}
			if assignment, ok := parseEnvAssignment(tok); ok {
				assignments = append(assignments, assignment)
				i++
				continue
			}
			break
		}
		return assignments
	}

	for i < len(tokens) {
		assignment, ok := parseEnvAssignment(tokens[i])
		if !ok {
			break
		}
		assignments = append(assignments, assignment)
		i++
	}
	return assignments
}

func parseEnvAssignment(token string) (envAssignment, bool) {
	if !isEnvAssignment(token) {
		return envAssignment{}, false
	}
	idx := strings.Index(token, "=")
	if idx <= 0 {
		return envAssignment{}, false
	}
	return envAssignment{
		name:  token[:idx],
		value: strings.Trim(token[idx+1:], `"'`),
	}, true
}

func assessSingleSensitiveEnvAssignment(assignment envAssignment) (envAssignmentAssessment, bool) {
	name := assignment.name
	switch {
	case name == "PATH":
		if isScopedDeveloperPATH(assignment.value) {
			return envAssignmentAssessment{decision: DecisionCaution, reason: "scoped developer environment assignment"}, true
		}
		return envAssignmentAssessment{decision: DecisionApproval, reason: "dangerous environment assignment"}, true
	case name == "HOME":
		if isScopedTemporaryHOME(assignment.value) {
			return envAssignmentAssessment{decision: DecisionCaution, reason: "scoped developer environment assignment"}, true
		}
		return envAssignmentAssessment{decision: DecisionApproval, reason: "dangerous environment assignment"}, true
	case name == "LD_PRELOAD", name == "LD_LIBRARY_PATH", name == "NODE_OPTIONS", name == "GIT_EXEC_PATH":
		return envAssignmentAssessment{decision: DecisionApproval, reason: "dangerous environment assignment"}, true
	case strings.HasPrefix(name, "DYLD_"):
		return envAssignmentAssessment{decision: DecisionApproval, reason: "dangerous environment assignment"}, true
	default:
		return envAssignmentAssessment{}, false
	}
}

func isScopedDeveloperPATH(value string) bool {
	if !strings.Contains(value, "$PATH") && !strings.Contains(value, "${PATH}") {
		return false
	}
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return false
	}
	if parts[1] != "$PATH" && parts[1] != "${PATH}" {
		return false
	}
	prepend := filepath.Clean(parts[0])
	if prepend != parts[0] {
		return false
	}
	return isGoogleCloudSDKBinPath(prepend)
}

func isGoogleCloudSDKBinPath(path string) bool {
	if strings.HasPrefix(path, "/Users/") {
		rest := strings.TrimPrefix(path, "/Users/")
		return strings.Count(rest, "/") == 2 && strings.HasSuffix(rest, "/google-cloud-sdk/bin")
	}
	if strings.HasPrefix(path, "/home/") {
		rest := strings.TrimPrefix(path, "/home/")
		return strings.Count(rest, "/") == 2 && strings.HasSuffix(rest, "/google-cloud-sdk/bin")
	}
	return false
}

func isScopedTemporaryHOME(value string) bool {
	switch value {
	case "$(mktemp -d)", "/tmp":
		return true
	}
	clean := filepath.Clean(value)
	if clean != value {
		return false
	}
	return strings.HasPrefix(clean, "/tmp/") ||
		strings.HasPrefix(clean, "/var/folders/") ||
		strings.HasPrefix(clean, "/private/tmp/")
}

// detectFailClosedApproval marks APPROVAL results as fail-closed when the
// referenced file cannot be fully analyzed (missing or truncated with no signals).
// Reuses the inspection already performed by inspectReferencedFile to avoid a
// redundant file open (TOCTOU + wasted I/O).
func detectFailClosedApproval(sub *SubCommandResult, inspection *FileInspection) {
	if sub.Decision != DecisionApproval || inspection == nil {
		return
	}
	if !inspection.Exists || (inspection.Truncated && len(inspection.Signals) == 0) {
		sub.FailClosed = true
	}
}

// applyInlineClassification extracts and classifies inline script bodies
// (heredocs, $() contents) and merges the result into the sub-command result.
func applyInlineClassification(
	ctx context.Context, sub *SubCommandResult, subCmd string, evaluator PolicyEvaluator, cwd string,
	run *analysisRun, foreign bool,
) {
	inlineResult := classifyInlineBodiesRecursive(ctx, subCmd, evaluator, cwd, 0, run, foreign)
	sub.InlineBody = inlineResult.body
	sub.ExtractionIncomplete = !inlineResult.complete
	sub.Evidence.Merge(inlineResult.evidence)
	sub.DryRunMatches = append(sub.DryRunMatches, inlineResult.dryRunMatches...)
	if inlineResult.tagOverrideEnforced {
		sub.TagOverrideEnforced = true
	}
	if inlineResult.failClosed {
		sub.FailClosed = true
	}
	if inlineResult.decision != "" {
		combined := MaxDecision(sub.Decision, inlineResult.decision)
		switch {
		case combined != sub.Decision:
			sub.Decision = combined
			sub.Reason = inlineResult.reason
			sub.RuleID = "" // inline analysis wins — clear stale RuleID
		case inlineResult.reason != "" &&
			DecisionSeverity(inlineResult.decision) == DecisionSeverity(sub.Decision) &&
			isGenericInlineReason(sub.Reason):
			// Same-severity body finding is more actionable than the generic
			// "inline script detected" marker (or an absent reason) that fired
			// earlier — prefer the inline body reason so operators see what
			// actually happened inside the heredoc.
			sub.Reason = inlineResult.reason
			sub.RuleID = ""
		}
	}
	if !inlineResult.complete {
		sub.Evidence.Merge(incompleteEvidence(EvidenceInlineIncomplete))
	}
	if !inlineResult.complete && DecisionSeverity(sub.Decision) < DecisionSeverity(DecisionApproval) {
		if hasCriticalIncompleteAnalysisIndicator(subCmd+"\n"+inlineResult.body, evaluator) {
			sub.Decision = DecisionApproval
			sub.Reason = "inline script extraction incomplete with critical indicators (approval required)"
			sub.FailClosed = true
		} else {
			sub.Decision = DecisionApproval
			sub.Reason = "inline script extraction incomplete without critical indicators (approval required)"
			sub.FailClosed = true
		}
		sub.RuleID = ""
	}
}

func hasCriticalIncompleteAnalysisIndicator(text string, evaluator PolicyEvaluator) bool {
	if evaluator != nil {
		if d, _ := evaluator.EvaluateHardcoded(text); d != "" {
			return true
		}
		if match := evaluator.EvaluateBuiltins(text); match != nil && DecisionSeverity(match.Decision) >= DecisionSeverity(DecisionApproval) {
			return true
		}
	}
	for _, re := range criticalIncompleteAnalysisPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// applyURLInspection scans the command and inline body for URL-based threats.
func applyURLInspection(sub *SubCommandResult, cmd, inlineBody string, p *URLPolicy) {
	escalate := func(d Decision, r string) {
		if d == DecisionBlocked {
			sub.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, DecisionBlocked))
		}
		combined := MaxDecision(sub.Decision, d)
		if combined != sub.Decision {
			sub.Decision = combined
			sub.Reason = r
			sub.RuleID = ""
		}
	}
	cmdForURLInspection := cmd
	if inlineBody != "" {
		cmdForURLInspection = stripHeredocBodiesForURLInspection(cmd)
	}
	if d, r := inspectCommandURLs(cmdForURLInspection, p); d != "" {
		escalate(d, r)
	}
	if inlineBody != "" {
		for _, line := range strings.Split(inlineBody, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if !shouldInspectInlineURLLine(line) {
				continue
			}
			if d, r := inspectCommandURLs(line, p); d != "" {
				escalate(d, r)
			}
		}
	}
}

var inlineActiveNetworkCallPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\burlopen\s*\(`),
	regexp.MustCompile(`\brequests\.(?:request|get|post|put|patch|delete|head|options)\s*\(`),
	regexp.MustCompile(`\bhttpx\.(?:request|get|post|put|patch|delete|head|options|stream)\s*\(`),
}

var heredocDelimiterPattern = regexp.MustCompile(`<<-?\s*(?:"([^"]+)"|'([^']+)'|([A-Za-z_][A-Za-z0-9_]*))`)

func stripHeredocBodiesForURLInspection(cmd string) string {
	lines := strings.Split(cmd, "\n")
	if len(lines) < 2 {
		return cmd
	}

	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		out = append(out, line)
		for _, delimiter := range heredocDelimiters(line) {
			i++
			for i < len(lines) && strings.TrimSpace(lines[i]) != delimiter {
				i++
			}
			if i < len(lines) {
				out = append(out, lines[i])
			}
		}
	}
	return strings.Join(out, "\n")
}

func heredocDelimiters(line string) []string {
	matches := heredocDelimiterPattern.FindAllStringSubmatch(line, -1)
	delimiters := make([]string, 0, len(matches))
	for _, match := range matches {
		for _, group := range match[1:] {
			if group != "" {
				delimiters = append(delimiters, group)
				break
			}
		}
	}
	return delimiters
}

func shouldInspectInlineURLLine(line string) bool {
	if !strings.Contains(line, "://") {
		return false
	}
	if networkCommandBasenames[extractCmdBasename(line)] {
		return true
	}
	for _, pattern := range inlineActiveNetworkCallPatterns {
		if pattern.MatchString(line) {
			return true
		}
	}
	return false
}

type commandClassificationResult struct {
	evidence            AnalysisEvidence
	decision            Decision
	reason              string
	ruleID              string
	dryRunMatches       []BuiltinMatch
	tagOverrideEnforced bool
	failClosed          bool
}

// classifySingleCommand classifies a single (already classification-normalized) command string.
// tagOverrideEnforced is true when the decision was enforced by an explicit tag_override.
func classifySingleCommand(
	ctx context.Context,
	cmd string, evaluator PolicyEvaluator, cwd string, fileInspection *FileInspection,
	classified *ClassifiedCommand, run *analysisRun,
) (result commandClassificationResult) {
	if !run.consumeText(ctx, cmd) {
		d, reason, code := budgetRestriction(cmd, evaluator, nil)
		return budgetCommandResult(d, reason, code)
	}
	var dryRunMatches []BuiltinMatch

	// Step 5: Inline script detection (§5.4).
	inlineDecision, inlineReason := detectInlineScript(cmd)

	// Step 6: Context sanitization.
	basename := extractBasename(cmd)

	// Foreign filesystem/cwd cannot be certified by local binary or file inspection.
	if classified.ForeignContext {
		if syntacticReferencedInput(cmd) || explicitExecutablePath(cmd) != "" {
			run.recordInputDigest("")
			defer func() { result.evidence.Merge(incompleteEvidence(EvidenceDynamicContext)) }()
		}
	} else {
		var identity *commandClassificationResult
		fileInspection, identity = inspectLocalClassificationInputs(ctx, cmd, cwd, fileInspection, unresolvedExecutionReference(classified.Evidence), run)
		if identity != nil {
			return *identity
		}
		if fileInspection == nil && syntacticReferencedInput(cmd) {
			run.recordInputDigest("")
			defer func() { result.evidence.Merge(incompleteEvidence(EvidenceInspectionUnsupported)) }()
		}
	}

	knownSafe := KnownSafeVerbs[basename]
	sanitized := SanitizeForClassification(cmd, knownSafe)

	// Evaluate policy rules (hardcoded, user, builtins).
	if evaluator != nil {
		pr := evaluatePolicyRules(cmd, sanitized, evaluator, fileInspection, dryRunMatches)
		if pr.matched {
			pr.evidence.Merge(fileInspectionEvidence(fileInspection))
			return commandClassificationResult{
				decision:            pr.decision,
				reason:              pr.reason,
				ruleID:              pr.ruleID,
				dryRunMatches:       pr.dryRunMatches,
				tagOverrideEnforced: pr.tagOverrideEnforced,
				failClosed:          pr.failClosed,
				evidence:            pr.evidence,
			}
		}
		dryRunMatches = pr.dryRunMatches
	}

	// Layer 4-6 and inline fallbacks.
	fallback := classifyFallbackLayers(cmd, basename, evaluator, fileInspection, inlineDecision, inlineReason, dryRunMatches)
	fallback.evidence.Merge(fileInspectionEvidence(fileInspection))
	return fallback
}

func resolveCommandPath(cmd, cwd string) (string, bool) {
	tokens, _ := tokenizeQuoteAware(cmd)
	var normalized ClassifiedCommand
	i := stripWrappers(tokens, 0, &normalized)
	i = skipLeadingEnvAssignments(tokens, i, &normalized)
	if i >= len(tokens) {
		return "", false
	}
	command := tokens[i]
	if !IsInterpreter(command) {
		return "", false
	}
	if strings.Contains(command, "/") {
		return resolveExecutablePath(command, cwd)
	}

	resolvedPath, err := exec.LookPath(command)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(resolvedPath) {
		return resolveExecutablePath(resolvedPath, cwd)
	}
	return resolvedPath, true
}

func resolveExecutablePath(path, cwd string) (string, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	resolvedPath, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	return filepath.Clean(resolvedPath), true
}

// inspectReferencedFile detects and inspects a file referenced in the command.
func inspectReferencedFile(ctx context.Context, cmd, cwd string, run *analysisRun) (inspectionResult *FileInspection) {
	defer func() {
		if inspectionResult != nil {
			run.recordInputDigest(inspectionResult.Hash)
		}
	}()
	if run.exhausted(ctx) {
		return nil
	}
	refFile := DetectReferencedFile(cmd)
	if executable := explicitExecutablePath(cmd); executable != "" {
		if refFile == "" && workspaceExecutable(executable, cwd) {
			refFile = executable
		}
		if refFile == executable && !workspaceExecutable(executable, cwd) && filepath.Ext(executable) == "" &&
			knownExecutableCommand(classificationNormalizeWithBudget(ctx, cmd, run).Outer) {
			refFile = ""
		}
	}
	if refFile == "" {
		return nil
	}
	if !run.consumeRead(ctx) {
		return &FileInspection{Decision: DecisionApproval, Reason: "analysis input budget exhausted", Evidence: incompleteEvidence(EvidenceBudgetExhausted)}
	}
	resolvedPath := resolvePath(refFile, cwd)
	inspection, err := inspectFileWithBudget(ctx, resolvedPath, DefaultMaxBytes, run)
	if err != nil {
		return &FileInspection{
			Path: resolvedPath, Exists: true, Decision: DecisionApproval, Reason: "file inspection unavailable",
			Evidence: incompleteEvidence(EvidenceInspectionUnavailable),
		}
	}
	return inspection
}

// evaluatePolicyRules runs hardcoded, user, and builtin rule evaluation.
// Returns matched=true if a terminal decision was reached and the caller should return.
// The dryRunMatches slice may be updated with new matches.
// policyResult holds the outcome of evaluating policy rules against a command.
type policyResult struct {
	evidence            AnalysisEvidence
	decision            Decision
	reason              string
	ruleID              string
	dryRunMatches       []BuiltinMatch
	tagOverrideEnforced bool
	failClosed          bool
	matched             bool // true if a policy rule matched (caller should stop)
}

func evaluatePolicyRules(
	cmd, sanitized string,
	evaluator PolicyEvaluator,
	fileInspection *FileInspection,
	dryRunMatches []BuiltinMatch,
) policyResult {
	// Hardcoded rules must see the unsanitized normalized command.
	if d, reason := evaluator.EvaluateHardcoded(cmd); d != "" {
		return policyResult{decision: d, reason: reason, matched: true, evidence: NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, d)}
	}

	// Layer 2: User policy rules.
	if d, reason := evaluator.EvaluateUserRules(sanitized); d != "" {
		return policyResult{decision: d, reason: reason, matched: true, evidence: completedEvidence(EvidenceUserPolicy)}
	}

	// Layer 2.5: Safe build directory cleanup.
	if IsSafeBuildCleanup(cmd) {
		return policyResult{decision: DecisionSafe, reason: "safe build directory cleanup", matched: true, evidence: completedEvidence(EvidenceKnownSafe)}
	}

	// Layer 3: Built-in preset rules.
	match, dryRun := builtinPolicyMatches(evaluator, sanitized, cmd)
	dryRunMatches = append(dryRunMatches, dryRun...)
	if match != nil {
		if isInspectTriggerRule(match.RuleID) && fileInspection != nil {
			return policyResult{
				decision: fileInspection.Decision, reason: fileInspection.Reason,
				dryRunMatches: dryRunMatches, tagOverrideEnforced: match.TagOverrideEnforced,
				failClosed: inspectionIsFailClosed(fileInspection), matched: true, evidence: fileInspectionEvidence(fileInspection),
			}
		}
		return policyResult{
			decision: match.Decision, reason: match.Reason, ruleID: match.RuleID,
			dryRunMatches: dryRunMatches, tagOverrideEnforced: match.TagOverrideEnforced, matched: true, evidence: completedEvidence(EvidenceBuiltinRule),
		}
	}

	return policyResult{dryRunMatches: dryRunMatches}
}

// Specialized evaluators may provide independent AST target matches without
// changing the legacy evaluator contract used by other callers and tests.
func builtinPolicyMatches(evaluator PolicyEvaluator, sanitized, targetArgv string) (*BuiltinMatch, []BuiltinMatch) {
	if targetEvaluator, ok := evaluator.(interface {
		EvaluateBuiltinMatches(string, string) (*BuiltinMatch, []BuiltinMatch)
	}); ok {
		return targetEvaluator.EvaluateBuiltinMatches(sanitized, targetArgv)
	}
	if match := evaluator.EvaluateBuiltins(sanitized); match != nil {
		if match.DryRun {
			return nil, []BuiltinMatch{*match}
		}
		return match, nil
	}
	return nil, nil
}

// classifyFallbackLayers checks safe commands, file inspection, inline scripts,
// and produces the fallback CAUTION decision.
func classifyFallbackLayers(
	cmd, basename string,
	evaluator PolicyEvaluator,
	fileInspection *FileInspection,
	inlineDecision Decision, inlineReason string,
	dryRunMatches []BuiltinMatch,
) commandClassificationResult {
	if hasNonASCII(basename) {
		return commandClassificationResult{
			decision: DecisionApproval, reason: NonASCIIExecutableReason, dryRunMatches: dryRunMatches,
			evidence: completedEvidence(EvidenceKnownRisk),
		}
	}

	// Layer 4: Unconditional safe commands.
	if IsUnconditionalSafe(basename) || IsUnconditionalSafeCmd(cmd) {
		return commandClassificationResult{
			decision: DecisionSafe, reason: UnconditionallySafeReason, dryRunMatches: dryRunMatches,
			evidence: completedEvidence(EvidenceKnownSafe),
		}
	}

	if isConfiguredJustSafe(strings.Fields(cmd), evaluator) {
		return commandClassificationResult{
			decision: DecisionSafe, reason: ConditionallySafeReason, dryRunMatches: dryRunMatches,
			evidence: completedEvidence(EvidenceKnownSafe),
		}
	}

	// Layer 5: Conditionally safe commands.
	if IsConditionallySafe(basename, cmd) {
		return commandClassificationResult{
			decision: DecisionSafe, reason: ConditionallySafeReason, dryRunMatches: dryRunMatches,
			evidence: completedEvidence(EvidenceKnownSafe),
		}
	}

	if _, cloud := cloudGlobals[basename]; cloud {
		return commandClassificationResult{
			decision: DecisionCaution, reason: "cloud command is not recognized as read-only",
			dryRunMatches: dryRunMatches, evidence: completedEvidence(EvidenceKnownRisk),
		}
	}

	if reason, ok := KnownUnsafeInspectionVariant(basename, cmd); ok {
		return commandClassificationResult{decision: DecisionCaution, reason: reason, dryRunMatches: dryRunMatches, evidence: completedEvidence(EvidenceKnownRisk)}
	}

	// Layer 6: File inspection result (if applicable).
	if fileInspection != nil {
		return commandClassificationResult{
			decision:      fileInspection.Decision,
			reason:        fileInspection.Reason,
			dryRunMatches: dryRunMatches,
			failClosed:    inspectionIsFailClosed(fileInspection),
			evidence:      fileInspectionEvidence(fileInspection),
		}
	}

	// Check inline script detection result (deferred from step 5).
	if inlineDecision != "" {
		return commandClassificationResult{
			decision: inlineDecision, reason: inlineReason, dryRunMatches: dryRunMatches,
			evidence: completedEvidence(EvidenceKnownRisk),
		}
	}

	// Check for explicitly safe inline patterns (e.g., python -c with safe imports).
	if isSafePythonInline(cmd) {
		return commandClassificationResult{
			decision: DecisionSafe, reason: "safe Python inline (read-only modules)", dryRunMatches: dryRunMatches,
			evidence: completedEvidence(EvidenceKnownSafe),
		}
	}

	if assessment := assessTargetCommand(cmd); assessment.known {
		return commandClassificationResult{
			decision: DecisionSafe, reason: "known filesystem target command", dryRunMatches: dryRunMatches,
			evidence: completedEvidence(EvidenceKnownSafe),
		}
	}

	// Fallback: SAFE for unknown commands (preserves the default-safe contract).
	return commandClassificationResult{
		decision: DecisionSafe, reason: UnknownCommandFallbackReason, dryRunMatches: dryRunMatches,
		evidence: NewAnalysisEvidence(AnalysisUnknownSimple, EvidenceUnknownCommand, DecisionSafe),
	}
}

func hasNonASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return true
		}
	}
	return false
}

func inspectionIsFailClosed(fileInspection *FileInspection) bool {
	if fileInspection == nil || fileInspection.Decision != DecisionApproval {
		return false
	}
	return !fileInspection.Exists || (fileInspection.Truncated && len(fileInspection.Signals) == 0)
}

// Patterns that indicate dangerous inline Python code.
var dangerousPythonInline = regexp.MustCompile(
	`(?i)\b(subprocess|os\s*\.\s*(system|exec|popen|remove|unlink|rmdir|rename|makedirs)|` +
		`shutil\s*\.\s*(rmtree|move|copy)|` +
		`pathlib\s*\..*\.\s*(unlink|rmdir|rename|write_text|write_bytes|mkdir)|` +
		`__import__|eval\s*\(|exec\s*\(|compile\s*\(|getattr\s*\(|` +
		`open\s*\([^)]*,\s*['"][wa]|` +
		`requests\s*\.|urllib\s*\.|http\.client|socket\s*\.|` +
		`ctypes|cffi|pty\s*\.\s*spawn|multiprocessing|` +
		`importlib\s*\.\s*import_module|` +
		`code\s*\.\s*interact|codeop|` +
		`pip\s*\.\s*main|setuptools|pkg_resources\s*\.\s*require|` +
		`boto3|google\.cloud|azure\.)`,
)

// Residual regexes that surface patterns not yet covered by the Python scanner.
// They are consulted as a supplement to inspect.ScanPython so heredoc analysis
// still catches packaging, FFI, getattr, and broader dangerous primitives.
var supplementalPythonHeredocPatterns = []struct {
	re       *regexp.Regexp
	category string
}{
	{regexp.MustCompile(`\bgetattr\s*\(`), "dynamic_exec"},
	{regexp.MustCompile(`\b(?:pty\s*\.\s*spawn|multiprocessing)\b`), "subprocess"},
	{regexp.MustCompile(`\bctypes\b|\bcffi\b`), "subprocess"},
	{regexp.MustCompile(`\bpip\s*\.\s*main\s*\(|\bpip\s+install\b|\bsetuptools\b|\bpkg_resources\s*\.\s*require\b`), "package_install"},
}

// Safe Python modules commonly used by agents for read-only introspection.
// Excludes os.path (allows os.remove via import os.path; os.remove),
// pip/setuptools/pkg_resources (can install/remove packages).
var safePythonInline = regexp.MustCompile(
	`\bpython[23]?\s+(-c\s+.*\bimport\s+|-m\s+)(ast|json|sys|pathlib|` +
		`collections|re|math|hashlib|base64|struct|textwrap|inspect|tokenize|` +
		`configparser|tomllib|typing|dataclasses|enum|functools|itertools|operator|string|` +
		`platform|sysconfig|site|pprint|json\.tool)\b`,
)

// reSafePipePython matches piping to read-only Python module invocations.
var reSafePipePython = regexp.MustCompile(
	`\|\s*python[23]?\s+-m\s+(json\.tool|pprint|ast|tokenize)\b`,
)

// isExemptInlinePattern returns true if the matched pattern should be skipped
// for this command (safe python import, cat-heredoc substitution, safe heredoc usage,
// safe pipe-to-python-module).
func isExemptInlinePattern(re *regexp.Regexp, cmd string) bool {
	switch re {
	case reInlinePythonC:
		return isSafePythonInline(cmd)
	case reInlinePipePy:
		return reSafePipePython.MatchString(cmd)
	case reInlineHeredoc:
		return isCatHeredocSubstitution(cmd) || isSafeHeredocUsage(cmd)
	case reInlineCmdSubst:
		return isCatHeredocSubstitution(cmd)
	default:
		return false
	}
}

// genericInlineReasonPrefix is emitted by detectInlineScript when an inline
// script pattern (heredoc, pipe-to-interpreter, command substitution, etc.)
// matches but no more specific body analysis has replaced it. When a
// subsequent inline body classification produces a more actionable reason at
// the same severity, we replace the generic marker — it is less useful to an
// operator than a concrete "Python heredoc reads secret-like file" string.
const genericInlineReasonPrefix = "inline script detected: "

// isGenericInlineReason reports whether the given reason is the generic
// inline-script marker (or empty) and therefore safe to supersede with a more
// specific inline body reason at the same severity.
func isGenericInlineReason(reason string) bool {
	return reason == "" || strings.HasPrefix(reason, genericInlineReasonPrefix)
}

// detectInlineScript checks for inline script/heredoc patterns (§5.4).
// Returns the decision and reason if a pattern matches, or empty strings if none.
func detectInlineScript(cmd string) (Decision, string) {
	bestDecision := Decision("")
	bestReason := ""

	for _, p := range inlineScriptPatterns {
		if !p.re.MatchString(cmd) || isExemptInlinePattern(p.re, cmd) {
			continue
		}

		d := DecisionCaution
		if p.approval {
			d = DecisionApproval
		}
		if bestDecision == "" {
			bestDecision = d
			bestReason = genericInlineReasonPrefix + p.re.String()
		} else {
			combined := MaxDecision(bestDecision, d)
			if combined != bestDecision {
				bestDecision = combined
				bestReason = genericInlineReasonPrefix + p.re.String()
			}
		}
	}

	return bestDecision, bestReason
}

// isSafePythonInline returns true if a python -c command uses only safe,
// read-only modules and contains no dangerous patterns.
// reSafeHeredocCmd matches commands that safely use heredocs for message bodies,
// not for code execution. Covers git commit, gh pr create, and similar.
// Uses \b word boundary (not ^) because classification normalization may strip
// env var prefixes, leaving residual tokens before the actual command.
var reSafeHeredocCmd = regexp.MustCompile(`\b(git\s+commit|git\s+tag|gh\s+pr\s+create|gh\s+issue\s+create)\b`)

func isSafeHeredocUsage(cmd string) bool {
	return reSafeHeredocCmd.MatchString(cmd)
}

// A substitution exemption requires a single proven literal-data cat receiver.
func isCatHeredocSubstitution(cmd string) bool {
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(cmd), "")
	if err != nil {
		return false
	}
	found, valid := false, true
	syntax.Walk(prog, func(n syntax.Node) bool {
		subst, ok := n.(*syntax.CmdSubst)
		if !ok {
			return true
		}
		found = true
		if len(subst.Stmts) != 1 {
			valid = false
			return false
		}
		stmt := subst.Stmts[0]
		receiver, proven := proveOutputCall(stmt)
		if !proven || receiver != "cat" || stmt.Background || stmt.Negated || stmt.Coprocess {
			valid = false
			return false
		}
		_, proven = collectOutputRedirects(cmd, stmt, receiver)
		if !proven {
			valid = false
		}
		return false
	})
	return found && valid
}

func isSafePythonInline(cmd string) bool {
	if !safePythonInline.MatchString(cmd) {
		return false
	}
	return !dangerousPythonInline.MatchString(cmd)
}

// classifyPythonHeredocBody inspects a Python heredoc body using the shared
// Python scanner (inspect.ScanPython) plus supplemental heredoc-only regexes.
// The shared scanner provides alias-aware imports (e.g. "from subprocess
// import run"), pathlib write semantics (e.g. "Path(...).open('w')"), and
// network I/O detection; the supplemental patterns cover packaging, FFI,
// getattr, and other primitives not worth promoting to the general scanner.
// Category is mapped to a short actionable reason so callers can surface
// what specifically fired instead of a generic "side effect" string.
func classifyPythonHeredocBody(body string) extractedSubCommandResult {
	signals := inspect.ScanPython([]byte(body))
	if inspect.HasPythonRecursiveRemoval(body) {
		return extractedSubCommandResult{
			decision: DecisionApproval, reason: "Python heredoc performs destructive filesystem operation (recursive removal)",
			evidence: completedEvidence(EvidenceKnownRisk),
		}
	}

	// The legacy scanner also matches the spelling in literal prose. Only
	// this specific signal has a separate role proof; retain all other risks.
	signals = slices.DeleteFunc(signals, func(sig inspect.Signal) bool {
		return sig.Category == "destructive_fs" && sig.Match == "shutil.rmtree"
	})

	// Secret-like file reads take precedence so the reason stays specific.
	for _, s := range signals {
		if s.Category == "secret_read" {
			return extractedSubCommandResult{
				decision: DecisionCaution,
				reason:   "Python heredoc " + pythonHeredocReasonFor(s.Category),
			}
		}
	}

	// Prefer the highest-priority scanner signal (ordering matches the list in
	// pythonHeredocCategoryPriority — more specific categories before generic
	// side effects).
	if sig := highestPriorityPythonSignal(signals); sig != nil {
		return extractedSubCommandResult{
			decision: DecisionCaution,
			reason:   "Python heredoc " + pythonHeredocReasonFor(sig.Category),
		}
	}

	// Fall back to supplemental heredoc-only patterns (packaging, FFI,
	// getattr, pty.spawn, multiprocessing) for classes of risk the shared
	// scanner deliberately does not flag in arbitrary Python files.
	for _, p := range supplementalPythonHeredocPatterns {
		if p.re.MatchString(body) {
			return extractedSubCommandResult{
				decision: DecisionCaution,
				reason:   "Python heredoc " + pythonHeredocReasonFor(p.category),
			}
		}
	}

	return extractedSubCommandResult{decision: DecisionSafe, reason: "Python heredoc body is read-only"}
}

// pythonHeredocCategoryPriority orders scanner categories so more specific
// risks (secret reads, subprocess, destructive filesystem) are reported
// before broader ones when multiple fire on the same body.
var pythonHeredocCategoryPriority = []string{
	"secret_read",
	"subprocess",
	"destructive_fs",
	"http_control_plane",
	"cloud_sdk",
	"dynamic_exec",
	"dynamic_import",
	"network_io",
	"package_install",
}

// highestPriorityPythonSignal returns the first signal whose category appears
// earliest in pythonHeredocCategoryPriority, or nil if none match.
func highestPriorityPythonSignal(signals []inspect.Signal) *inspect.Signal {
	for _, cat := range pythonHeredocCategoryPriority {
		for i := range signals {
			if signals[i].Category == cat {
				return &signals[i]
			}
		}
	}
	return nil
}

// pythonHeredocReasonFor maps a signal category to a short, actionable reason
// fragment appended to "Python heredoc ". Unknown categories fall back to a
// generic side-effect description so we never emit an empty reason.
func pythonHeredocReasonFor(category string) string {
	switch category {
	case "secret_read":
		return "reads secret-like file"
	case "subprocess":
		return "spawns subprocess or invokes os.system"
	case "destructive_fs":
		return "performs destructive filesystem operation"
	case "http_control_plane":
		return "calls cloud control-plane HTTP API"
	case "cloud_sdk":
		return "invokes cloud SDK destructive operation"
	case "dynamic_exec":
		return "executes dynamic code (eval/exec/getattr/compile)"
	case "dynamic_import":
		return "performs dynamic import"
	case "network_io":
		return "performs network I/O"
	case "package_install":
		return "installs or manipulates Python packages"
	default:
		return "contains side-effect or network operation"
	}
}

// escalateDecision applies the sudo/doas escalation modifier.
// SAFE -> CAUTION, CAUTION -> APPROVAL, APPROVAL/BLOCKED unchanged.
func escalateDecision(d Decision, reason string) (Decision, string) {
	switch d {
	case DecisionSafe:
		return DecisionCaution, reason + " (escalated: sudo/doas)"
	case DecisionCaution:
		return DecisionApproval, reason + " (escalated: sudo/doas)"
	default:
		return d, reason
	}
}

// extractBasename returns the first token of a command (quote-aware),
// with any path components stripped.
func extractBasename(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return ""
	}
	// Extract first token, respecting quotes for paths like "C:\Program Files\...\pwsh.exe".
	var firstToken string
	if cmd[0] == '"' || cmd[0] == '\'' {
		quote := cmd[0]
		if end := strings.IndexByte(cmd[1:], quote); end >= 0 {
			firstToken = cmd[1 : end+1]
		} else {
			firstToken = cmd[1:] // unmatched quote — use rest
		}
	} else {
		firstToken = strings.Fields(cmd)[0]
	}
	// Normalize backslashes to forward slashes for consistent cross-platform parsing.
	normalizedPath := strings.ReplaceAll(firstToken, `\`, "/")
	return filepath.Base(normalizedPath)
}

// resolvePath resolves a file path relative to a working directory.
// If the path is already absolute, it is returned as-is.
func resolvePath(path, cwd string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if cwd == "" {
		return path
	}
	return filepath.Join(cwd, path)
}

// inlineBodiesResult holds the full result from inline body classification.
type inlineBodiesResult struct {
	evidence            AnalysisEvidence
	decision            Decision
	reason              string
	body                string
	complete            bool
	failClosed          bool
	dryRunMatches       []BuiltinMatch
	tagOverrideEnforced bool
}

// classifyInlineBodies extracts inline script content (heredocs, command substitutions)
// and classifies each extracted body through the classification pipeline.

func classifyInlineBodiesRecursive(
	ctx context.Context, cmd string, evaluator PolicyEvaluator, cwd string, depth int,
	run *analysisRun, foreign bool,
) inlineBodiesResult {
	if depth >= maxRecursionDepth || !run.consumeText(ctx, cmd) {
		return inlineBodiesResult{complete: false, evidence: incompleteEvidence(EvidenceBudgetExhausted)}
	}

	heredocBody, heredocComplete := extractHeredocBody(cmd)
	cmdForSubstitutionExtraction := cmd
	if heredocBody != "" {
		cmdForSubstitutionExtraction = stripHeredocBodiesForURLInspection(cmd)
	}
	cmdSubsts, cmdSubstComplete := extractCommandSubstitutions(cmdForSubstitutionExtraction)

	if heredocBody == "" && len(cmdSubsts) == 0 {
		return inlineBodiesResult{complete: heredocComplete && cmdSubstComplete}
	}

	acc := &inlineAccumulator{complete: heredocComplete && cmdSubstComplete, run: run, foreign: foreign}

	if heredocBody != "" {
		switch receiver := staticHeredocReceiver(cmd); receiver {
		case "python", "python2", "python3":
			acc.applyResult(classifyPythonHeredocBody(heredocBody), "inline Python heredoc")
		case "", "sh", "bash", "dash":
			acc.classifyHeredocBody(ctx, heredocBody, evaluator, cwd, depth)
		default:
			acc.evidence.Merge(incompleteEvidence(EvidenceShellDialectUnsupported))
			acc.update(DecisionApproval, "interpreter heredoc requires inspection")
			// Node's supported scanner contributes risk without treating JS as Bash.
			if receiver == "node" {
				for _, signal := range inspect.ScanJavaScript([]byte(heredocBody)) {
					acc.update(DecisionApproval, "JavaScript heredoc contains "+signal.Category)
				}
			}
			// Preserve hardcoded restrictions on opaque content; never use a
			// successful Bash parse of another language to certify coverage.
			if evaluator != nil {
				if d, reason := evaluator.EvaluateHardcoded(heredocBody); d != "" {
					acc.evidence.Merge(NewAnalysisEvidence(AnalysisComplete, EvidenceHardcodedBlock, d))
					acc.update(d, reason)
				}
			}
		}
	}
	for _, subst := range cmdSubsts {
		acc.classifyExtractedCmd(ctx, subst, "inline $()", evaluator, cwd, depth)
	}

	var allBodies []string
	if heredocBody != "" {
		allBodies = append(allBodies, heredocBody)
	}
	allBodies = append(allBodies, cmdSubsts...)
	allBodies = append(allBodies, acc.nestedBodies...)

	return inlineBodiesResult{
		evidence:            acc.evidence,
		decision:            acc.bestDecision,
		reason:              acc.bestReason,
		body:                strings.Join(allBodies, "\n---\n"),
		complete:            acc.complete,
		failClosed:          acc.failClosed,
		dryRunMatches:       acc.dryRunMatches,
		tagOverrideEnforced: acc.tagOverrideEnforced,
	}
}

// inlineAccumulator tracks the most restrictive decision across inline body classifications.
type inlineAccumulator struct {
	run                 *analysisRun
	foreign             bool
	evidence            AnalysisEvidence
	bestDecision        Decision
	bestReason          string
	complete            bool
	failClosed          bool
	nestedBodies        []string       // bodies from nested extraction (depth > 0)
	dryRunMatches       []BuiltinMatch // collected from inline rule evaluations
	tagOverrideEnforced bool           // OR across all inline evaluations
}

func (a *inlineAccumulator) update(d Decision, reason string) {
	if d != "" && (a.bestDecision == "" || DecisionSeverity(d) > DecisionSeverity(a.bestDecision)) {
		a.bestDecision = d
		a.bestReason = reason
	}
}

func (a *inlineAccumulator) applyResult(r extractedSubCommandResult, label string) {
	a.update(r.decision, label+": "+r.reason)
	a.evidence.Merge(r.evidence)
	a.dryRunMatches = append(a.dryRunMatches, r.dryRunMatches...)
	if r.tagOverrideEnforced {
		a.tagOverrideEnforced = true
	}
	if r.failClosed {
		a.failClosed = true
	}
}

func (a *inlineAccumulator) classifyHeredocBody(ctx context.Context, body string, evaluator PolicyEvaluator, cwd string, depth int) {
	subCmds, err := SplitCompoundCommand(body)
	if err != nil {
		a.complete = false // parse failure → incomplete extraction
		a.evidence.Merge(incompleteEvidence(EvidenceParseError))
		r := classifyExtractedSubCommand(ctx, body, evaluator, cwd, a.run, a.foreign)
		a.applyResult(r, "inline heredoc")
		return
	}
	for _, sub := range subCmds {
		a.classifyExtractedCmd(ctx, sub, "inline heredoc", evaluator, cwd, depth)
	}
}

func (a *inlineAccumulator) classifyExtractedCmd(ctx context.Context, cmd, label string, evaluator PolicyEvaluator, cwd string, depth int) {
	r := classifyExtractedSubCommand(ctx, cmd, evaluator, cwd, a.run, a.foreign)
	a.applyResult(r, label)

	nested := classifyInlineBodiesRecursive(ctx, cmd, evaluator, cwd, depth+1, a.run, a.foreign)
	a.evidence.Merge(nested.evidence)
	if !nested.complete {
		a.complete = false
	}
	if nested.failClosed {
		a.failClosed = true
	}
	a.update(nested.decision, nested.reason)
	a.dryRunMatches = append(a.dryRunMatches, nested.dryRunMatches...)
	if nested.tagOverrideEnforced {
		a.tagOverrideEnforced = true
	}
	if nested.body != "" {
		a.nestedBodies = append(a.nestedBodies, nested.body)
	}
}

// classifyExtractedSubCommand runs the full classification pipeline on an extracted
// inline command (heredoc body line or $() content). Unlike classifySingleCommand,
// this runs ClassificationNormalize first (wrapper stripping, bash -c extraction,
// sudo/doas escalation) and checks sensitive env vars — matching the full
// classifySubCommand pipeline. Does NOT recurse into inline extraction (that's
// handled by the caller via classifyInlineBodiesRecursive).
// extractedSubCommandResult holds the full result from classifying an extracted inline command.
type extractedSubCommandResult struct {
	evidence            AnalysisEvidence
	decision            Decision
	reason              string
	failClosed          bool
	dryRunMatches       []BuiltinMatch
	tagOverrideEnforced bool
}

func classifyExtractedSubCommand(
	ctx context.Context, subCmd string, evaluator PolicyEvaluator, cwd string,
	run *analysisRun, foreign bool,
) extractedSubCommandResult {
	if !run.consumeText(ctx, subCmd) {
		d, reason, code := budgetRestriction(subCmd, evaluator, nil)
		limited := budgetCommandResult(d, reason, code)
		return extractedSubCommandResult{decision: limited.decision, reason: limited.reason, evidence: limited.evidence, failClosed: true}
	}
	parts, err := SplitCompoundCommand(subCmd)
	if err != nil {
		result := classifyExtractedSingle(ctx, subCmd, evaluator, cwd, run, foreign)
		result.evidence.Merge(incompleteEvidence(EvidenceParseError))
		return result
	}
	if len(parts) == 1 {
		return classifyExtractedSingle(ctx, subCmd, evaluator, cwd, run, foreign)
	}
	result := extractedSubCommandResult{decision: DecisionSafe, reason: "all extracted commands safe", evidence: completedEvidence("")}
	foreign = foreign || ContainsCwdChange(parts)
	for _, part := range parts {
		partEvaluator := evaluator
		if evaluator != nil && isCompoundConstruct(part) {
			partEvaluator = restrictOnlyEvaluator{evaluator}
		}
		child := classifyExtractedSingle(ctx, part, partEvaluator, cwd, run, foreign)
		mergeClassificationInto(&result, commandClassificationResult{
			decision: child.decision, reason: child.reason, evidence: child.evidence, failClosed: child.failClosed,
			dryRunMatches: child.dryRunMatches, tagOverrideEnforced: child.tagOverrideEnforced,
		})
	}
	return result
}

func classifyExtractedSingle(
	ctx context.Context, subCmd string, evaluator PolicyEvaluator, cwd string,
	run *analysisRun, foreign bool,
) extractedSubCommandResult {
	classified := classificationNormalizeWithBudget(ctx, subCmd, run)
	classified.ForeignContext = classified.ForeignContext || foreign

	if classified.ExtractionFailed {
		return extractedSubCommandResult{
			decision:   DecisionApproval,
			reason:     "inline command extraction failed (fail-closed)",
			failClosed: true,
			evidence:   incompleteEvidence(EvidenceWrapperIncomplete),
		}
	}

	allCmds := []string{classified.Outer}
	allCmds = append(allCmds, classified.Inner...)

	result := extractedSubCommandResult{decision: DecisionSafe, reason: "default safe", evidence: classified.Evidence}
	var fileInspection *FileInspection
	if !classified.ForeignContext && !unresolvedExecutionReference(classified.Evidence) {
		fileInspection = inspectReferencedFile(ctx, subCmd, cwd, run)
	}
	result.evidence.Merge(fileInspectionEvidence(fileInspection))
	for i, cmd := range allCmds {
		if cmd == "" {
			continue
		}
		var currentInspection *FileInspection
		if i == 0 {
			currentInspection = fileInspection
		}
		classification := classifySingleCommand(ctx,
			cmd, evaluator, cwd, currentInspection, &classified, run,
		)
		if classification.evidence.Status == AnalysisUnknownSimple && isCompoundConstruct(cmd) {
			classification.evidence = completedEvidence("")
		}
		mergeClassificationInto(&result, classification)
	}

	applyExtractedEscalations(&result, subCmd, classified)
	if uninspectedExplicitPath(subCmd, classified.Outer, result.evidence, fileInspection) {
		result.evidence.Merge(incompleteEvidence(EvidenceInspectionUnavailable))
	}
	return result
}

// mergeClassificationInto folds a single-command classification into an
// accumulated extracted sub-command result, taking the most restrictive decision.
func mergeClassificationInto(result *extractedSubCommandResult, c commandClassificationResult) {
	result.evidence.Merge(c.evidence)
	if combined := MaxDecision(result.decision, c.decision); combined != result.decision {
		result.decision = combined
		result.reason = c.reason
	}
	if c.failClosed {
		result.failClosed = true
	}
	result.dryRunMatches = append(result.dryRunMatches, c.dryRunMatches...)
	if c.tagOverrideEnforced {
		result.tagOverrideEnforced = true
	}
}

// applyExtractedEscalations applies sudo/doas and env-var escalations to an
// extracted sub-command result.
func applyExtractedEscalations(result *extractedSubCommandResult, subCmd string, classified ClassifiedCommand) {
	if classified.EscalateClassification {
		result.decision, result.reason = escalateDecision(result.decision, result.reason)
	}
	if reSensitiveEnvVar.MatchString(subCmd) {
		if escalated := MaxDecision(result.decision, DecisionCaution); escalated != result.decision {
			result.decision = escalated
			result.reason = "references sensitive environment variable"
		}
	}
	if classified.SensitiveEnvAssignment {
		if assessment, ok := assessSensitiveEnvAssignment(subCmd, classified.SensitiveEnvAssignment); ok {
			if combined := MaxDecision(result.decision, assessment.decision); combined != result.decision {
				result.decision = combined
				result.reason = assessment.reason
			}
		} else if combined := MaxDecision(result.decision, DecisionApproval); combined != result.decision {
			result.decision = combined
			result.reason = "security-sensitive environment variable assignment in inline body"
		}
	}
}

func isInspectTriggerRule(ruleID string) bool {
	switch ruleID {
	case "builtin:interp:python-file", "builtin:interp:node-file", "builtin:interp:bash-file":
		return true
	default:
		return false
	}
}

// Budget exhaustion never downgrades a recognized hardcoded restriction.
// The fallback performs only bounded textual checks of the input (10 KiB)
// and command boundaries: no recursive classification or file reads.
func budgetRestriction(command string, evaluator PolicyEvaluator, p *URLPolicy) (Decision, string, string) {
	if evaluator != nil {
		candidates := []string{command}
		tokens, _ := tokenizeQuoteAware(command)
		var wrapper ClassifiedCommand
		i := stripWrappers(tokens, 0, &wrapper)
		i = skipLeadingEnvAssignments(tokens, i, &wrapper)
		if i < len(tokens) {
			tokens[i] = filepath.Base(tokens[i])
			candidates = append(candidates, strings.Join(tokens[i:], " "))
		}
		for _, candidate := range candidates {
			if d, reason := evaluator.EvaluateHardcoded(candidate); d == DecisionBlocked {
				return d, reason, EvidenceHardcodedBlock
			}
		}
		for _, candidate := range candidates {
			sanitized := SanitizeForClassification(candidate, KnownSafeVerbs[extractBasename(candidate)])
			if d, reason := evaluator.EvaluateUserRules(sanitized); d == DecisionBlocked {
				return d, reason, EvidenceUserPolicy
			}
			if match := evaluator.EvaluateBuiltins(sanitized); match != nil && !match.DryRun && match.Decision == DecisionBlocked {
				return DecisionBlocked, match.Reason, EvidenceBuiltinRule
			}
		}
	}
	if d, reason := inspectCommandURLs(command, p); d == DecisionBlocked {
		return d, reason, EvidenceHardcodedBlock
	}
	return DecisionApproval, "analysis budget exhausted (approval required)", EvidenceBudgetExhausted
}

func classifyBudgetLimited(result *ClassifyResult, command string, evaluator PolicyEvaluator, p *URLPolicy) *ClassifyResult {
	for _, candidate := range boundedRestrictionCandidates(command) {
		d, reason, code := budgetRestriction(candidate, evaluator, p)
		result.Decision, result.Reason = d, reason
		if d == DecisionBlocked {
			result.Evidence.Merge(NewAnalysisEvidence(AnalysisComplete, code, d))
			break
		}
	}
	result.DecisionKey = ComputeDecisionKey(command, "")
	return result
}

func budgetCommandResult(d Decision, reason, code string) commandClassificationResult {
	e := incompleteEvidence(EvidenceBudgetExhausted)
	if d == DecisionBlocked {
		e.Merge(NewAnalysisEvidence(AnalysisComplete, code, d))
	}
	return commandClassificationResult{decision: d, reason: reason, evidence: e}
}

func unprovenCompoundCwd(subCmds []string, provenLeadingCD bool) bool {
	if provenLeadingCD && len(subCmds) > 0 {
		subCmds = subCmds[1:]
	}
	return ContainsCwdChange(subCmds)
}

func unresolvedExecutionReference(e AnalysisEvidence) bool {
	return slices.Contains(e.Codes, EvidenceDynamicExecutable) || slices.Contains(e.Codes, EvidenceDynamicPayload)
}

func restrictiveMktempPolicy(command string, evaluator PolicyEvaluator) (Decision, string) {
	if evaluator == nil {
		return "", ""
	}
	candidates := []string{command}
	if parts, err := SplitCompoundCommand(command); err == nil {
		candidates = append(candidates, parts...)
	}
	var decision Decision
	var reason string
	for _, candidate := range candidates {
		sanitized := SanitizeForClassification(candidate, KnownSafeVerbs[extractBasename(candidate)])
		if d, r := evaluator.EvaluateUserRules(sanitized); DecisionSeverity(d) > DecisionSeverity(decision) {
			decision, reason = d, r
		}
	}
	return decision, reason
}

func inspectLocalClassificationInputs(
	ctx context.Context,
	cmd, cwd string, inspection *FileInspection, unresolvedReference bool, run *analysisRun,
) (*FileInspection, *commandClassificationResult) {
	if resolvedPath, ok := resolveCommandPath(cmd, cwd); ok {
		if d, reason := verifyBinaryIdentityWithBudget(ctx, resolvedPath, run); d != "" {
			evidence := incompleteEvidence(EvidenceBinaryIdentity)
			if run.exhausted(ctx) {
				evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
			}
			return inspection, &commandClassificationResult{decision: d, reason: reason, failClosed: d == DecisionApproval, evidence: evidence}
		}
	}
	if inspection == nil && !unresolvedReference {
		inspection = inspectReferencedFile(ctx, cmd, cwd, run)
	}
	return inspection, nil
}
