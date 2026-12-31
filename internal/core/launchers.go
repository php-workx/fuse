package core

import (
	"context"
	"slices"
	"strings"
)

// Launchers run another command passed as trailing arguments (mise exec --
// cmd, stdbuf -oL cmd, uv run cmd). Rules anchored at command start never see
// that command unless normalization extracts it, so it is added as an inner
// command while the launcher itself stays the outer command.

const (
	launcherFlagOutput  = "--output"
	launcherFlagCommand = "--command"
	launcherFlagEnvFile = "--env-file"
	launcherFlagProject = "--project"
	launcherFlagPackage = "--package"
	launcherFlagGroup   = "--group"
	launcherFlagUser    = "--user"
)

// launcherSpec describes how a launcher lays out its arguments.
type launcherSpec struct {
	subcommands        []string                  // required subcommand, e.g. "exec" or "run"; empty when none
	valueFlags         map[string]bool           // options that consume the following token
	optionalValue      func(string, string) bool // option owns next token only for recognized literal values
	positionals        int                       // operands before the command, e.g. flock FILE, chrt PRIORITY
	untilDashDash      bool                      // every token before "--" belongs to the launcher (mise exec TOOLS --)
	requireCommandFlag bool                      // the command only follows a commandFlags option (nix develop -c)
	commandFlags       map[string]bool           // option after which the remaining tokens are the command
	shellFlags         map[string]bool           // option whose value is a shell command string (su -c 'cmd')
	shellOnly          bool                      // only shellFlags carry a command; bare operands do not
	noCommandFlags     map[string]bool           // options meaning no command is launched (chrt -p PID)
	escalate           bool                      // runs the command as another user, like sudo
}

// flagSet creates a set for launcher option lookups.
func flagSet(flags ...string) map[string]bool {
	m := make(map[string]bool, len(flags))
	for _, f := range flags {
		m[f] = true
	}
	return m
}

var condaRunSpec = launcherSpec{
	subcommands: []string{"run"},
	valueFlags:  flagSet("-n", "--name", "-p", "--prefix", "--cwd"),
}

var launcherSpecs = map[string]launcherSpec{
	// Process attribute and scheduling wrappers.
	"stdbuf": {valueFlags: flagSet("-i", "-o", "-e", "--input", launcherFlagOutput, "--error")},
	"chrt": {
		positionals:    1,
		valueFlags:     flagSet("-T", "-P", "-D", "--sched-runtime", "--sched-period", "--sched-deadline"),
		noCommandFlags: flagSet("-p", "--pid", "-m", "--max"),
	},
	"unbuffer":   {},
	"caffeinate": {valueFlags: flagSet("-t", "-w")},
	"flock":      {positionals: 1, valueFlags: flagSet("-w", "--timeout", "-E", "--conflict-exit-code"), shellFlags: flagSet("-c", launcherFlagCommand)},
	"numactl":    {valueFlags: flagSet("-N", "-m", "-C", "-i", "-p", "-P")},
	"cpulimit":   {valueFlags: flagSet("-l", "--limit"), noCommandFlags: flagSet("-p", "--pid", "-e", "--exe")},
	"trickle":    {valueFlags: flagSet("-d", "-u", "-w", "-t", "-l", "-n")},
	"arch":       {valueFlags: flagSet("-arch", "-e")},
	"xargs": {valueFlags: flagSet(
		"-n", "--max-args", "-I", "-L", "--max-lines", "-P", "--max-procs",
		"-d", "--delimiter", "-E", "-s", "--max-chars", "-a", "--arg-file",
	)},

	// Supervisors, sandboxes, and tracers.
	"systemd-run": {valueFlags: flagSet(
		"-u", "--unit", "-p", "--property", "-E", "--setenv", "-M", "--machine", "-H", "--host",
		"--slice", "--uid", "--gid", "--nice", "--description", "--working-directory", "--service-type",
	)},
	"tini":      {valueFlags: flagSet("-p", "-e")},
	"dumb-init": {valueFlags: flagSet("-r", "--rewrite")},
	"fakeroot":  {valueFlags: flagSet("-l", "--lib", "--faked", "-s", "-i", "-b")},
	"firejail":  {},
	"valgrind":  {},
	"perf": {
		subcommands:    []string{"stat", "record", "trace"},
		valueFlags:     flagSet("-e", "--event", "-o", launcherFlagOutput, "-r", "--repeat", "-C", "--cpu", "-G", "--cgroup", "-x", "-F", "-c"),
		noCommandFlags: flagSet("-p", "--pid", "-t", "--tid"),
	},
	"torsocks":     {valueFlags: flagSet("-u", "-p", "-a", "-P")},
	"proxychains":  {valueFlags: flagSet("-f")},
	"proxychains4": {valueFlags: flagSet("-f")},
	"xcrun":        {valueFlags: flagSet("--sdk", "-sdk", "--toolchain", "-toolchain")},

	// Toolchain, environment, and secret injectors.
	"mise":   {subcommands: []string{"exec", "x"}, untilDashDash: true, shellFlags: flagSet("-c", launcherFlagCommand)},
	"asdf":   {subcommands: []string{"exec"}},
	"direnv": {subcommands: []string{"exec"}, positionals: 1},
	"nix":    {subcommands: []string{"develop", "shell"}, requireCommandFlag: true, commandFlags: flagSet("-c", launcherFlagCommand)},
	"devbox": {subcommands: []string{"run"}, valueFlags: flagSet("-c", "--config", "-e", "--env", launcherFlagEnvFile)},
	"uv": {subcommands: []string{"run"}, valueFlags: flagSet(
		"--with", "--with-requirements", "--python", "-p", launcherFlagProject, "--directory", launcherFlagEnvFile,
		launcherFlagGroup, "--extra", launcherFlagPackage, "--index", "--index-url", "--from", "-w",
	)},
	"uvx":        {valueFlags: flagSet("--with", "--python", "-p", "--from")},
	"poetry":     {subcommands: []string{"run"}, valueFlags: flagSet("-C", "--directory", "-P", launcherFlagProject)},
	"pipenv":     {subcommands: []string{"run"}},
	"pixi":       {subcommands: []string{"run", "exec"}, valueFlags: flagSet("-e", "--environment", "--manifest-path", "-s", "--spec")},
	"conda":      condaRunSpec,
	"mamba":      condaRunSpec,
	"micromamba": condaRunSpec,
	"npm": {
		subcommands:   []string{"exec"},
		valueFlags:    flagSet("--package", "-w", "--workspace", "--script-shell", "--prefix", "--cache", "--registry"),
		optionalValue: npmBooleanValue,
		shellFlags:    flagSet("-c", "--call"),
	},
	"npx":     {valueFlags: flagSet("-p", launcherFlagPackage), shellFlags: flagSet("-c", "--call")},
	"bunx":    {valueFlags: flagSet("-p", launcherFlagPackage)},
	"pnpm":    {subcommands: []string{"exec", "dlx"}, valueFlags: flagSet("-C", "--dir", "--filter", "-F")},
	"yarn":    {subcommands: []string{"exec", "dlx"}},
	"dotenv":  {valueFlags: flagSet("-e", "-v", "-c")},
	"dotenvx": {subcommands: []string{"run"}, valueFlags: flagSet("-f", launcherFlagEnvFile, "-e", "--env", "--convention")},
	"doppler": {
		subcommands: []string{"run"},
		valueFlags:  flagSet("-p", launcherFlagProject, "-c", "--config", "--fallback", "--mount", "--mount-format", "--token"),
		shellFlags:  flagSet(launcherFlagCommand),
	},
	"op":        {subcommands: []string{"run"}, valueFlags: flagSet(launcherFlagEnvFile, "--account")},
	"aws-vault": {subcommands: []string{"exec"}, positionals: 1, valueFlags: flagSet("-d", "--duration", "-t", "--mfa-token", "--region", "--backend")},

	// User and group switching.
	"su": {
		shellOnly:  true,
		escalate:   true,
		valueFlags: flagSet("-s", "--shell", "-g", launcherFlagGroup, "-G", "--supp-group", "-w", "--whitelist-environment"),
		shellFlags: flagSet("-c", launcherFlagCommand),
	},
	"runuser": {
		escalate:   true,
		valueFlags: flagSet("-u", launcherFlagUser, "-g", launcherFlagGroup, "-G", "--supp-group", "-s", "--shell", "-w", "--whitelist-environment"),
		shellFlags: flagSet("-c", launcherFlagCommand, "--session-command"),
	},
	"pkexec": {escalate: true, valueFlags: flagSet(launcherFlagUser, "-u")},
	"sg":     {positionals: 1, shellFlags: flagSet("-c")},
}

// handleLauncher extracts the command run by a known launcher, or the git
// subcommand when global options precede it. Returns true if the result was
// fully resolved (caller should return immediately).
func handleLauncher(ctx context.Context, tokens []string, i, depth int, firstToken string, result *ClassifiedCommand) bool {
	var innerCmd string
	var ok bool
	spec, isLauncher := launcherSpecs[firstToken]
	switch {
	case isLauncher:
		if firstToken == "runuser" {
			spec = runuserMode(tokens[i+1:], spec)
			result.EscalateClassification = true
		}
		innerCmd, ok = extractLauncherCommand(tokens, i, spec)
	case firstToken == "git":
		innerCmd, ok = gitCommandWithoutGlobalOptions(tokens, i)
	case firstToken == "aws" || firstToken == "gcloud" || firstToken == "az":
		args, complete := stripCloudGlobals(firstToken, tokens[i+1:])
		if !complete {
			result.Evidence.Merge(incompleteEvidence(EvidenceWrapperIncomplete))
		} else if len(args) > 0 && len(args) != len(tokens[i+1:]) {
			innerCmd = firstToken + " " + joinLauncherArgs(args)
			ok = true
		}
	}
	if !ok {
		return false
	}
	outer := append([]string{firstToken}, tokens[i+1:]...)
	if _, cloud := cloudGlobals[firstToken]; cloud || firstToken == "git" {
		result.Outer = joinLauncherArgs(outer)
	} else {
		result.Outer = targetAwareArgv(outer)
	}
	appendInnerCommand(ctx, result, innerCmd, depth, true)
	if spec.escalate {
		result.EscalateClassification = true
	}
	return true
}

// runuser -u USER launches an argv command; without -u it uses su-style
// shell flags, which may follow the username.
func runuserMode(args []string, spec launcherSpec) launcherSpec {
	for i := 0; i < len(args); i++ {
		t := args[i]
		if t == "--" || !strings.HasPrefix(t, "-") || spec.shellFlags[t] {
			break
		}
		if strings.HasPrefix(t, "-u") || t == launcherFlagUser || strings.HasPrefix(t, launcherFlagUser+"=") {
			spec.shellFlags = nil
			return spec
		}
		if spec.valueFlags[t] {
			i++
		}
	}
	spec.shellOnly = true
	return spec
}

// extractLauncherCommand returns the command the launcher at tokens[i] runs.
func extractLauncherCommand(tokens []string, i int, spec launcherSpec) (string, bool) {
	j, matched := launcherArgumentStart(tokens, i, spec.subcommands)
	if !matched {
		return "", false
	}
	if cmd, ok := launcherShellCommand(tokens[j:], spec); ok || spec.shellOnly {
		return cmd, ok
	}

	start, ok := launcherArgvStart(tokens, j, spec)
	if !ok {
		return "", false
	}
	return joinLauncherArgs(tokens[start:]), true
}

func launcherArgvStart(tokens []string, j int, spec launcherSpec) (int, bool) {
	positionals := spec.positionals
	sawCommandFlag := false
	for j < len(tokens) {
		t := tokens[j]
		if t == "--" {
			j++
			break
		}
		if spec.untilDashDash {
			j++
			continue
		}
		if spec.noCommandFlags[t] {
			return 0, false
		}
		if spec.commandFlags[t] {
			j++
			sawCommandFlag = true
			break
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			j++
			if spec.valueFlags[t] || launcherOptionalValue(spec, t, tokens[j:]) {
				j++
			}
			continue
		}
		if spec.requireCommandFlag {
			j++
			continue
		}
		if positionals > 0 {
			positionals--
			j++
			continue
		}
		break
	}
	if spec.untilDashDash && (j == 0 || tokens[j-1] != "--") {
		return 0, false
	}
	if spec.requireCommandFlag && !sawCommandFlag {
		return 0, false
	}
	if j >= len(tokens) {
		return 0, false
	}
	return j, true
}

// launcherArgumentStart skips a required subcommand or rejects a different
// subcommand that does not launch a child process.
func launcherArgumentStart(tokens []string, i int, subcommands []string) (int, bool) {
	j := i + 1
	if len(subcommands) == 0 {
		return j, true
	}
	if j >= len(tokens) || !slices.Contains(subcommands, tokens[j]) {
		return j, false
	}
	return j + 1, true
}

// launcherShellCommand finds a shell-string option (-c 'cmd', --command=cmd)
// before any "--" terminator.
func launcherShellCommand(args []string, spec launcherSpec) (string, bool) {
	positionals := spec.positionals
	for k := 0; k < len(args); k++ {
		t := args[k]
		if t == "--" || spec.noCommandFlags[t] || spec.commandFlags[t] {
			break
		}
		if spec.shellFlags[t] && k+1 < len(args) {
			return args[k+1], true
		}
		if name, value, found := strings.Cut(t, "="); found && spec.shellFlags[name] {
			return value, true
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			if spec.valueFlags[t] || launcherOptionalValue(spec, t, args[k+1:]) {
				k++
			}
			continue
		}
		if positionals > 0 {
			positionals--
			continue
		}
		if !spec.untilDashDash && !spec.shellOnly && !spec.requireCommandFlag {
			break
		}
	}
	return "", false
}

func launcherOptionalValue(spec launcherSpec, flag string, remaining []string) bool {
	return spec.optionalValue != nil && len(remaining) > 0 && spec.optionalValue(flag, remaining[0])
}

// joinLauncherArgs preserves token boundaries when the nested command is parsed again.
func joinLauncherArgs(tokens []string) string {
	quoted := make([]string, len(tokens))
	for k, t := range tokens {
		if t == "" || strings.ContainsAny(t, " \t\n;|&()<>'\"\\`$*?[]{}~#") {
			t = "'" + strings.ReplaceAll(t, "'", `'\''`) + "'"
		}
		quoted[k] = t
	}
	return strings.Join(quoted, " ")
}

// gitCommandWithoutGlobalOptions rewrites `git -C dir -c k=v push ...` to
// `git push ...` so rules anchored on the subcommand still apply.
func gitCommandWithoutGlobalOptions(tokens []string, i int) (string, bool) {
	options, args, ok := splitGitGlobals(tokens[i+1:])
	if !ok || len(options) == 0 || len(args) == 0 {
		return "", false
	}
	return "git " + joinLauncherArgs(args), true
}

// appendInnerCommand records innerCmd as an inner command and, within the
// recursion limit, the commands it contains: its compound parts (a; b, (a)),
// each part's normalized form, and the commands nested inside each part.
func appendInnerCommand(ctx context.Context, result *ClassifiedCommand, innerCmd string, depth int, propagateFailure bool) {
	result.Inner = append(result.Inner, innerCmd)
	if result.budget == nil {
		result.budget = &analysisRun{}
	}
	if depth >= maxRecursionDepth || !result.budget.consumeText(ctx, innerCmd) {
		result.Evidence.Merge(incompleteEvidence(EvidenceBudgetExhausted))
		return
	}
	parts := []string{innerCmd}
	if split, err := SplitCompoundCommand(innerCmd); err != nil {
		result.Evidence.Merge(incompleteEvidence(EvidenceParseError))
	} else if len(split) > 1 {
		parts = split
		result.Inner = append(result.Inner, split...)
	}
	for _, part := range parts {
		inner := classificationNormalizeRecursive(ctx, part, depth+1, result.budget)
		result.Evidence.Merge(inner.Evidence)
		if inner.ExtractionFailed {
			result.Evidence.Merge(incompleteEvidence(EvidenceWrapperIncomplete))
		}
		// Inner commands are classified as written, so also add the normalized
		// form (wrappers stripped, quotes removed) that a top-level command
		// would be classified as: nice git push -> git push, eval "rm -rf ~" ->
		// eval rm -rf ~.
		if inner.Outer != "" && inner.Outer != part {
			result.Inner = append(result.Inner, inner.Outer)
		}
		result.Inner = append(result.Inner, inner.Inner...)
		if inner.ForeignContext {
			result.ForeignContext = true
		}
		if inner.EscalateClassification {
			result.EscalateClassification = true
		}
		if propagateFailure && inner.ExtractionFailed {
			result.ExtractionFailed = true
		}
	}
}

// --- Flag skipping for prefix wrappers stripped by stripWrappers ---

// skipTimeArgs skips flags of the time wrapper (GNU time and `time -p`).
func skipTimeArgs(tokens []string, i int) int {
	for i < len(tokens) {
		t := tokens[i]
		switch {
		case t == "-p" || t == "-v" || t == "-q" || t == "-a" ||
			t == "--portability" || t == "--verbose" || t == "--quiet" || t == "--append":
			i++
		case t == "-o" || t == "-f" || t == launcherFlagOutput || t == "--format":
			i += 2
		case strings.HasPrefix(t, "--output=") || strings.HasPrefix(t, "--format="):
			i++
		default:
			return i
		}
	}
	return i
}

// skipCommandArgs skips `command -p`. The -v and -V forms only look a name up
// and are left in place.
func skipCommandArgs(tokens []string, i int) int {
	for i < len(tokens) && tokens[i] == "-p" {
		i++
	}
	return i
}

// skipExecArgs skips flags of the exec builtin (-c, -l, -a NAME).
func skipExecArgs(tokens []string, i int) int {
	for i < len(tokens) {
		switch tokens[i] {
		case "-c", "-l", "-cl", "-lc":
			i++
		case "-a":
			i += 2
		default:
			return i
		}
	}
	return i
}
