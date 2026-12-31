package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	optionHelp        = "--help"
	optionVersion     = "--version"
	gitDirOption      = "--git-dir"
	gitWorkTreeOption = "--work-tree"
)

// IsBroadProcessTermination identifies selectors that may signal multiple processes.
// A signal query or help is not termination. Group selectors, job specs and
// name/pattern selectors may affect multiple processes; a positive literal
// PID is not assumed to be a particular running process.
func IsBroadProcessTermination(cmd string) bool {
	args, unbalanced := tokenizeQuoteAware(cmd)
	if unbalanced || len(args) < 2 {
		return false
	}
	switch args[0] {
	case "pkill", "killall":
		return !processQuery(args[0], args[1:])
	case "kill":
		return broadKillSelector(args[1:])
	}
	return false
}

func isProcessQuerySafe(fields []string) bool {
	return len(fields) > 1 && processQuery(fields[0], fields[1:])
}

func processQuery(command string, args []string) bool {
	if command == "kill" && len(args) == 2 && (args[0] == "-l" || args[0] == "--list") {
		return true
	}
	if len(args) == 1 {
		switch args[0] {
		case "-l", "-L", "--list", "--table", optionHelp, optionVersion, "-V":
			return true
		}
	}
	start, zero := signalPrefix(args)
	if !zero {
		return false
	}
	// The zero-signal probe is read-only only if no later option can
	// replace the selected signal. An explicit -- ends option parsing.
	for _, arg := range args[start:] {
		if arg == "--" {
			return true
		}
		if strings.HasPrefix(arg, "-") {
			return false
		}
	}
	return true
}

func signalPrefix(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "-s", "--signal":
		if len(args) >= 2 {
			return 2, args[1] == "0"
		}
		return 1, false
	case "--":
		return 1, false
	}
	if name, ok := strings.CutPrefix(args[0], "--signal="); ok {
		return 1, name == "0"
	}
	if name, ok := strings.CutPrefix(args[0], "-"); ok && name != "" {
		if _, err := strconv.Atoi(name); err == nil || name == strings.ToUpper(name) {
			return 1, name == "0"
		}
	}
	return 0, false
}

func broadKillSelector(args []string) bool {
	if processQuery("kill", args) {
		return false
	}
	start, _ := signalPrefix(args)
	if start < len(args) && args[start] == "--" {
		start++
	}
	for _, arg := range args[start:] {
		pid, err := strconv.ParseInt(arg, 10, 64)
		if err != nil || pid <= 0 {
			return true
		}
	}
	return false
}

// Only explicitly provided startup environment entries and actual receiving
// shells are considered. No host environment is read or expanded.
func (c *ClassifiedCommand) recordStartupAssignment(assignment string) {
	name, value, ok := strings.Cut(assignment, "=")
	if !ok || (name != "BASH_ENV" && name != "ENV") {
		return
	}
	if c.startupEnv == nil {
		c.startupEnv = make(map[string]string)
	}
	c.startupEnv[name] = value
}

func startupAssignment(name, value, receiver string, args []string) bool {
	if value == "" {
		return false
	}
	interactive, noninteractive, posix := shellStartupMode(args)
	switch name {
	case "BASH_ENV":
		return receiver == "bash" && !interactive
	case "ENV":
		usesENV := receiver == "sh" || receiver == "dash" || receiver == "ksh" || (receiver == "bash" && posix)
		return usesENV && (interactive || !noninteractive)
	}
	return false
}

// A literal -i is explicit; the first command or script operand is otherwise
// noninteractive. Shells accept further startup options after -c, before that
// operand (GNU Bash Invoking Bash; dash invocation options).
func shellStartupMode(args []string) (interactive, noninteractive, posix bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--posix":
			posix = true
			continue
		case "-o", "+o", "-O", "+O", "--rcfile", "--init-file":
			// These documented shell startup options have a value. Do not
			// confuse that value with the script operand and skip a later -i.
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") || strings.ContainsRune(args[i+1], 0) {
				return interactive, false, posix
			}
			i++
			if args[i] == "posix" && (arg == "-o" || arg == "+o") {
				posix = arg == "-o"
			}
			continue
		case "--":
			return interactive, i+1 < len(args), posix
		}
		if strings.ContainsRune(arg, 0) {
			return interactive, false, posix
		}
		if !strings.HasPrefix(arg, "-") {
			return interactive, true, posix
		}
		if strings.HasPrefix(arg, "--") {
			continue
		}
		interactive = interactive || strings.ContainsRune(arg, 'i')
	}
	return interactive, false, posix
}

// The declared global option subset is sourced from git-scm.com/docs/git,
// AWS CLI v2 command reference, gcloud-wide flags and Azure CLI global
// parameters. Only known arity is used; options with unknown arity do not
// allow a following operand to be mistaken for a command.
type globalOptionSpec struct {
	values map[string]bool
	bools  map[string]bool
}

var gitGlobals = globalOptionSpec{
	values: gitGlobalFlagsWithValue,
	bools:  flagSet("--no-pager", "-P", "--paginate", "-p", "--no-replace-objects", "--no-lazy-fetch", "--no-optional-locks", "--bare", optionVersion, optionHelp),
}

var cloudGlobals = map[string]globalOptionSpec{
	"aws": {
		values: flagSet("--profile", "--region", "--endpoint-url", "--output", "--query", "--ca-bundle",
			"--cli-read-timeout", "--cli-connect-timeout", "--cli-binary-format", "--color"),
		bools: flagSet("--no-cli-pager", "--no-paginate", "--no-sign-request", "--no-verify-ssl",
			"--debug", "--cli-auto-prompt", "--no-cli-auto-prompt", optionVersion),
	},
	"gcloud": {
		values: flagSet("--account", "--billing-project", "--configuration", "--access-token-file", "--flatten",
			"--format", "--impersonate-service-account", "--project", "--trace-token", "--verbosity"),
		bools: flagSet("--quiet", "-q", "--log-http", "--user-output-enabled", "--no-user-output-enabled", optionHelp, optionVersion),
	},
	"az": {
		values: flagSet("--subscription", "--query", "--output", "-o"),
		bools:  flagSet("--only-show-errors", "--verbose", "--debug", optionHelp, "-h", optionVersion),
	},
}

type globalOption struct {
	name  string
	value string
}

func nextGlobalOption(args []string, spec globalOptionSpec) (globalOption, int, bool) {
	token := args[0]
	name, value, attached := strings.Cut(token, "=")
	if spec.bools[name] && !attached {
		return globalOption{name: name}, 1, true
	}
	if !spec.values[name] {
		return globalOption{}, 0, false
	}
	if attached {
		return globalOption{name: name, value: value}, 1, true
	}
	if len(args) < 2 || strings.HasPrefix(args[1], "-") {
		return globalOption{}, 0, false
	}
	return globalOption{name: name, value: args[1]}, 2, true
}

func splitGitGlobals(args []string) ([]globalOption, []string, bool) {
	var options []globalOption
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		option, n, ok := nextGlobalOption(args, gitGlobals)
		if !ok {
			return options, args, false
		}
		options = append(options, option)
		args = args[n:]
	}
	return options, args, true
}

// Normalize only recognized global options prior to the command's own
// options. Command-specific option values remain undisturbed.
func stripCloudGlobals(command string, args []string) ([]string, bool) {
	spec := cloudGlobals[command]
	var result []string
	for i := 0; i < len(args); {
		if strings.HasPrefix(args[i], "-") {
			option, n, ok := nextGlobalOption(args[i:], spec)
			if !ok {
				return append(result, args[i:]...), cloudActionIndex(command, result) >= 0
			}
			if strings.ContainsRune(option.value, 0) {
				return nil, false
			}
			i += n
			continue
		}
		result = append(result, args[i])
		i++
	}
	return result, true
}

// Git's -C chain and repository path arguments have meaning relative to its
// effective directory, not the normalized shell command. Store only digests
// of resolved directory identities in the decision key; no directory
// contents are inspected.
type gitContext struct {
	options []globalOption
	foreign bool
}

func (g gitContext) identity(cwd string) (string, bool) {
	if g.foreign {
		return "", false
	}
	var ok bool
	for _, option := range g.options {
		if option.name != "-C" || option.value == "" {
			continue
		}
		cwd, ok = resolveGitDirectory(option.value, cwd)
		if !ok {
			return "", false
		}
	}
	resolvedCwd, ok := resolveGitDirectory(cwd, "")
	if !ok {
		return "", false
	}
	h := sha256.New()
	writeField(h, "git-context-v1")
	writeField(h, resolvedCwd)
	for _, option := range g.options {
		switch option.name {
		case gitDirOption, gitWorkTreeOption:
			path, proven := resolveGitDirectory(option.value, resolvedCwd)
			if !proven {
				return "", false
			}
			writeField(h, option.name)
			writeField(h, path)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func resolveGitDirectory(path, base string) (string, bool) {
	if path == "" || strings.ContainsRune(path, 0) {
		return "", false
	}
	if !filepath.IsAbs(path) {
		if !filepath.IsAbs(base) || filepath.VolumeName(path) != "" || os.IsPathSeparator(path[0]) {
			return "", false
		}
		path = joinUnresolvedPath(base, path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(resolved)
	return resolved, err == nil && info.IsDir()
}

func gitHasDirectoryOptions(options []globalOption) bool {
	for _, opt := range options {
		switch opt.name {
		case "-C", gitDirOption, gitWorkTreeOption:
			return true
		}
	}
	return false
}

// These are the known command groups already covered by Fuse's cloud risk
// rules, plus common read-only groups. Matching a command requires a verb in
// its real command position, never a later resource name or option value.
var cloudGroups = map[string]map[string]bool{
	"gcloud": flagSet(
		"auth", "config", "config configurations", "projects", "compute instances", "compute disks", "compute snapshots",
		"compute images", "compute networks", "compute firewall-rules", "container clusters", "run services",
		"functions", "app versions", "storage buckets", "artifacts repositories", "sql instances",
		"firestore databases", "spanner instances", "pubsub topics", "pubsub subscriptions",
		"redis instances", "dns managed-zones", "iam service-accounts", "kms keys", "logging logs",
		"secrets", "organizations", "resource-manager folders",
	),
	"az": flagSet(
		"account", "group", "vm", "vmss", "aks", "webapp", "functionapp", "acr", "keyvault", "keyvault secret",
		"storage account", "storage container", "storage blob", "cosmosdb", "cosmosdb database", "cosmosdb collection",
		"sql server", "sql db", "redis", "servicebus namespace", "servicebus queue", "servicebus topic",
		"eventhubs namespace", "eventhubs eventhub", "network vnet", "network nsg", "network dns zone",
		"ad user", "ad group", "role assignment", "resource", "deployment group", "monitor activity-log",
	),
}

func cloudActionIndex(command string, args []string) int {
	if command == "aws" {
		if len(args) >= 2 && !strings.HasPrefix(args[0], "-") && !strings.HasPrefix(args[1], "-") {
			return 1
		}
		return -1
	}
	if command == "gcloud" && len(args) > 0 && args[0] == "info" {
		return 0
	}
	for i := min(len(args)-1, 4); i > 0; i-- {
		if cloudGroups[command][strings.Join(args[:i], " ")] && !strings.HasPrefix(args[i], "-") {
			return i
		}
	}
	return -1
}

// A dynamic word in the command path can change the service/group/verb.
// Once a recognized action has been located, later arguments are its data.
func unknownCloudCommandPosition(command string, args []string) bool {
	limit := cloudActionIndex(command, args) + 1
	if limit == 0 {
		// Without a recognized action, any unresolved positional word before
		// command-specific options could be an action or group component.
		limit = len(args)
	}
	for _, arg := range args[:limit] {
		if strings.HasPrefix(arg, "-") {
			break
		}
		if strings.ContainsRune(arg, 0) {
			return true
		}
	}
	return false
}

func isCloudReadOnly(fields []string, command string) bool {
	if len(fields) < 2 {
		return false
	}
	args, ok := stripCloudGlobals(command, fields[1:])
	if !ok {
		return false
	}
	i := cloudActionIndex(command, args)
	if i < 0 {
		return false
	}
	return args[i] == "list" || (command == "az" && args[i] == "show") ||
		(command == "gcloud" && (args[i] == "describe" || args[i] == "info"))
}

func (b *shellEvidenceBudget) visitContextOptions(command string, args []string, foreign bool) {
	switch command {
	case "git":
		options, _, known := splitGitGlobals(args)
		for _, option := range options {
			if strings.ContainsRune(option.value, 0) || option.name == "--config-env" {
				known = false
			}
			switch option.name {
			case "-C", gitDirOption, gitWorkTreeOption:
				b.referencedInputs++
			}
		}
		if !known {
			b.evidence.Merge(incompleteEvidence(EvidenceDynamicContext))
		}
		if b.rawSource && gitHasDirectoryOptions(options) {
			b.gitContexts = append(b.gitContexts, gitContext{options: options, foreign: foreign})
		}
	case "aws", "az", "gcloud":
		if pos, known := stripCloudGlobals(command, args); !known || unknownCloudCommandPosition(command, pos) {
			b.evidence.Merge(incompleteEvidence(EvidenceWrapperIncomplete))
		}
	}
}
