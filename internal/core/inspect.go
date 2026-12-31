package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/php-workx/fuse/internal/inspect"
)

// DefaultMaxBytes is the default maximum number of bytes to read from a file
// during inspection (1 MB).
const DefaultMaxBytes int64 = 1048576

// FileInspection holds the result of inspecting a referenced file.
type FileInspection struct {
	Path      string
	Exists    bool
	Size      int64
	Truncated bool
	Hash      string // SHA-256 hex
	Evidence  AnalysisEvidence
	Signals   []inspect.Signal
	Decision  Decision
	Reason    string
}

// InspectFile reads and inspects the file at path, scanning for dangerous
// patterns based on the file extension. If maxBytes <= 0, DefaultMaxBytes is
// used. Symlinks are resolved before reading.
func InspectFile(path string, maxBytes int64) (*FileInspection, error) {
	return inspectFileWithBudget(context.Background(), path, maxBytes, &analysisRun{})
}

func inspectFileWithBudget(ctx context.Context, path string, maxBytes int64, run *analysisRun) (*FileInspection, error) {
	if run.exhausted(ctx) {
		return limitedFileInspection(path, 0, EvidenceBudgetExhausted), nil
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}

	// 1. Resolve symlinks.
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &FileInspection{
				Path:     path,
				Exists:   false,
				Decision: DecisionApproval,
				Reason:   "file not found",
			}, nil
		}
		return nil, err
	}

	// 2. Stat the file.
	info, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return &FileInspection{
				Path:     path,
				Exists:   false,
				Decision: DecisionApproval,
				Reason:   "file not found",
			}, nil
		}
		return nil, err
	}

	result := &FileInspection{
		Path:   resolved,
		Exists: true,
		Size:   info.Size(),
	}
	if !info.Mode().IsRegular() {
		result.Decision = DecisionApproval
		result.Reason = "non-regular file requires approval"
		return result, nil
	}

	// 3. Check size and determine if truncation is needed.
	truncated := info.Size() > maxBytes
	result.Truncated = truncated

	// 4. Require the complete digest, within byte and cancellation limits.
	if !run.canHashSize(ctx, info.Size(), maxReferencedFileHashBytes) {
		return limitedFileInspection(resolved, info.Size(), EvidenceBudgetExhausted), nil
	}
	content, hash, err := hashBoundedFile(ctx, resolved, info, maxBytes, run)
	if errors.Is(err, errAnalysisBudget) {
		return limitedFileInspection(resolved, info.Size(), EvidenceBudgetExhausted), nil
	}
	if errors.Is(err, errAnalysisInputChanged) {
		return limitedFileInspection(resolved, info.Size(), EvidenceInspectionUnavailable), nil
	}
	if err != nil {
		return nil, err
	}
	latest, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !sameObservedFile(info, latest) {
		return limitedFileInspection(resolved, info.Size(), EvidenceInspectionUnavailable), nil
	}
	if run.exhausted(ctx) {
		return limitedFileInspection(resolved, info.Size(), EvidenceBudgetExhausted), nil
	}
	result.Hash = hash

	// 5. Dispatch to scanner and infer decision.
	return dispatchScannerAndInfer(result, resolved, content, truncated)
}

func limitedFileInspection(path string, size int64, code string) *FileInspection {
	return &FileInspection{
		Path: path, Exists: true, Size: size, Decision: DecisionApproval,
		Reason: "complete file inspection unavailable", Evidence: incompleteEvidence(code),
	}
}

// dispatchScannerAndInfer selects the scanner based on file extension, runs it,
// and infers the decision from any detected signals.
func dispatchScannerAndInfer(result *FileInspection, resolved string, content []byte, truncated bool) (*FileInspection, error) {
	ext := strings.ToLower(filepath.Ext(resolved))

	var signals []inspect.Signal

	switch ext {
	case ".py":
		signals = inspect.ScanPython(content)
	case ".sh", ".bash":
		signals = inspect.ScanShell(content)
	case ".ps1":
		signals = inspect.ScanPowerShell(content)
	case ".bat", ".cmd":
		signals = inspect.ScanBatch(content)
	case ".js", ".ts", ".mjs", ".mts":
		signals = inspect.ScanJavaScript(content)
	case ".rb", ".pl", ".go":
		result.Decision = DecisionCaution
		result.Reason = "unsupported file type"
		result.Evidence = incompleteEvidence(EvidenceInspectionUnsupported)
		return result, nil
	default:
		result.Decision = DecisionCaution
		result.Reason = "unknown file type, no scanner available"
		result.Evidence = incompleteEvidence(EvidenceInspectionUnsupported)
		return result, nil
	}

	result.Signals = signals
	inferSignalDecision(result, signals, truncated)
	return result, nil
}

// inferSignalDecision sets the decision and reason on the result based on detected signals.
func inferSignalDecision(result *FileInspection, signals []inspect.Signal, truncated bool) {
	if truncated && len(signals) == 0 {
		result.Decision = DecisionApproval
		result.Reason = "file truncated, partial scan found no signals"
		return
	}
	if len(signals) == 0 {
		result.Decision = DecisionSafe
		result.Reason = "no signals detected"
		return
	}
	result.Decision = inferDecisionFromSignals(signals)
	result.Reason = formatSignalReason(signals)
}

func formatSignalReason(signals []inspect.Signal) string {
	const maxSignals = 3
	parts := make([]string, 0, min(len(signals), maxSignals))
	for i, signal := range signals {
		if i >= maxSignals {
			break
		}
		match := strings.TrimSpace(signal.Match)
		if match == "" {
			parts = append(parts, fmt.Sprintf("%s line %d", signal.Category, signal.Line))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s line %d match %q", signal.Category, signal.Line, match))
	}
	reason := "signals detected: " + strings.Join(parts, "; ")
	if len(signals) > maxSignals {
		reason += fmt.Sprintf("; +%d more", len(signals)-maxSignals)
	}
	return reason
}

// inferDecisionFromSignals returns the decision based on the highest-severity
// signal category found. Windows defender tampering/AMSI bypass and explicit
// blocked-behavior signals are unconditionally BLOCKED. Dynamic execution
// combined with network download is also BLOCKED to prevent download-exec
// downgrade in script inspection. Ordinary subprocess/cloud/destructive-script
// signals stay at CAUTION to avoid approval noise for test and installer scripts.
func inferDecisionFromSignals(signals []inspect.Signal) Decision {
	hasApproval := false
	hasDynamicExec := false
	hasHTTPDownload := false
	for _, s := range signals {
		switch s.Category {
		case "defender_tamper", "amsi_bypass", "blocked_behavior", "destructive_block":
			return DecisionBlocked
		case "dynamic_exec", "dynamic_import":
			hasDynamicExec = true
			hasApproval = true
		case "persistence", "firewall_modify", "user_modify", "lolbin", "process_spawn":
			hasApproval = true
		case "http_download":
			hasHTTPDownload = true
		}
	}
	if hasDynamicExec && hasHTTPDownload {
		return DecisionBlocked
	}
	if hasApproval {
		return DecisionApproval
	}
	return DecisionCaution
}

// DetectReferencedFile extracts the first positional argument that looks like
// a file path with a known extension from a sub-command string. It recognises
// invokers such as python, node, bash, ruby and perl.
//
// If scriptless-mode flags (-c, -e, -m) are present before a positional file
// argument, no file is returned.
func DetectReferencedFile(subCommand string) string {
	subCommand = strings.TrimSpace(subCommand)
	if subCommand == "" {
		return ""
	}

	parts, unbalancedQuotes := tokenizeInspectArgs(subCommand)
	if unbalancedQuotes || len(parts) == 0 {
		return ""
	}

	invoker := strings.ToLower(filepath.Base(strings.ReplaceAll(parts[0], `\`, "/")))
	args := parts[1:]

	switch invoker {
	case "python", "python2", "python3":
		return extractFile(args, []string{".py"}, []string{"-c", "-m"})
	case "node":
		return extractFile(args, []string{".js", ".ts", ".mjs", ".mts"}, []string{"-e", "--eval", "-p", "--print"})
	case "source", ".":
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) > 0 {
			return args[0]
		}
		return ""
	case "bash", "sh":
		return extractFile(args, []string{".sh", ".bash"}, []string{"-c"})
	case "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		return extractFile(args, []string{".ps1"}, []string{"-c", "-command", "-encodedcommand", "-enc"})
	case "cmd", "cmd.exe":
		if len(args) == 0 || !strings.EqualFold(args[0], "/c") {
			return ""
		}
		return extractFile(args[1:], []string{".bat", ".cmd"}, nil)
	case "ruby":
		return extractFile(args, []string{".rb"}, nil)
	case "perl":
		return extractFile(args, []string{".pl"}, []string{"-e"})
	default:
		return detectExecutablePath(parts[0])
	}
}

// tokenizeInspectArgs splits command text into tokens while preserving
// backslashes so Windows paths like C:\Temp\foo.cmd remain intact.
func tokenizeInspectArgs(s string) ([]string, bool) {
	var tokens []string
	var current strings.Builder
	inSingle := false
	inDouble := false

	flush := func() {
		if current.Len() == 0 {
			return
		}
		tokens = append(tokens, current.String())
		current.Reset()
	}

	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
				continue
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
				continue
			}
		case ' ', '\t':
			if !inSingle && !inDouble {
				flush()
				continue
			}
		}
		current.WriteByte(ch)
	}

	flush()
	return tokens, inSingle || inDouble
}

// extractFile walks the argument list looking for the first positional argument
// ending with one of the allowed extensions. If any of the scriptless flags is
// encountered before a positional file, it returns "".
func extractFile(args, exts, scriptlessFlags []string) string {
	scriptlessSet := make(map[string]bool, len(scriptlessFlags))
	for _, f := range scriptlessFlags {
		scriptlessSet[strings.ToLower(f)] = true
	}

	for _, arg := range args {
		// If we encounter a scriptless flag, abort.
		if scriptlessSet[strings.ToLower(arg)] {
			return ""
		}

		// Skip other flags (start with -).
		if strings.HasPrefix(arg, "-") {
			continue
		}

		// Positional argument: check if it has a recognised extension.
		lower := strings.ToLower(arg)
		for _, ext := range exts {
			if strings.HasSuffix(lower, ext) {
				return arg
			}
		}

		// First positional argument doesn't match any known extension.
		// Per the spec, we only look at the first positional argument.
		return ""
	}

	return ""
}

func detectExecutablePath(path string) string {
	if path == "" {
		return ""
	}
	if !strings.Contains(path, "/") && !strings.Contains(path, `\`) {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return ""
	}
	if info.Mode()&0o111 == 0 {
		return ""
	}
	return path
}
