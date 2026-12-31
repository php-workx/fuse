package policy

import "strings"

// rmCommandArgs extracts arguments only when rm is the executable.
func rmCommandArgs(cmd string) ([]string, bool) {
	fields := strings.Fields(cmd)
	if len(fields) < 2 {
		return nil, false
	}
	executable := fields[0]
	if idx := strings.LastIndexAny(executable, `/\`); idx >= 0 {
		executable = executable[idx+1:]
	}
	if executable != "rm" {
		return nil, false
	}
	return fields[1:], true
}

// isRecursiveRmOfCatastrophicTarget reports whether cmd starts with rm, asks
// for recursive removal in any spelling, and targets a catastrophic path.
func isRecursiveRmOfCatastrophicTarget(cmd string) bool {
	args, ok := rmCommandArgs(cmd)
	return ok && rmArgsRecursive(args) && isCatastrophicRmTarget(cmd)
}

// rmArgsRecursive reports whether rm arguments request recursive removal.
func rmArgsRecursive(args []string) bool {
	recursive, _ := rmArgsOptions(args)
	return recursive
}

// rmArgsOptions scans options anywhere before the terminator, following GNU
// rm's operand/option order. Only short flags and exact long flags count.
func rmArgsOptions(args []string) (recursive, force bool) {
	for _, arg := range args {
		switch {
		case arg == "--":
			return recursive, force
		case arg == "--recursive":
			recursive = true
		case arg == "--force":
			force = true
		case len(arg) > 1 && arg[0] == '-' && arg[1] != '-':
			recursive = recursive || strings.ContainsAny(arg[1:], "rR")
			force = force || strings.Contains(arg[1:], "f")
		}
	}
	return recursive, force
}

// rmRecursiveForceBuiltin extends the combined-flags rule to reordered and
// mixed arguments, while preserving the original split/long rule IDs and
// legacy detection of immediate combined flags in non-command text.
func rmRecursiveForceBuiltin(cmd string) bool {
	args, ok := rmCommandArgs(cmd)
	if !ok {
		return reRmCombinedForce.MatchString(cmd)
	}
	recursive, force := rmArgsOptions(args)
	return recursive && force && (reRmCombinedForce.MatchString(cmd) ||
		!reRmSplitForce.MatchString(cmd) && !reRmLongForce.MatchString(cmd))
}
