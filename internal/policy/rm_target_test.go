package policy

import (
	"testing"

	"github.com/php-workx/fuse/internal/core"
)

func TestRmArgsOptions_OperandOrderingAndTerminator(t *testing.T) {
	for _, tc := range []struct {
		name             string
		args             []string
		recursive, force bool
	}{
		{"cluster after operand", []string{"./scratch", "-rFf"}, true, true},
		{"long recursive and force", []string{"./scratch", "--recursive", "--force"}, true, true},
		{"mixed options", []string{"--force", "./scratch", "-R"}, true, true},
		{"terminator first", []string{"--", "./scratch", "-rf"}, false, false},
		{"terminator after recursive", []string{"-r", "--", "-f"}, true, false},
		{"force only", []string{"-f", "./scratch"}, false, true},
		{"unknown long option", []string{"--foo", "./scratch"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, f := rmArgsOptions(tc.args)
			if r != tc.recursive || f != tc.force {
				t.Fatalf("rmArgsOptions(%v) = %t, %t; want %t, %t", tc.args, r, f, tc.recursive, tc.force)
			}
		})
	}
}

// Preserve established rule IDs because policies can disable individual rules.
func TestRmBuiltinRules_PreserveIDsAndHandleReorderedFlags(t *testing.T) {
	e := NewEvaluator(nil)
	for _, tc := range []struct{ command, rule string }{
		{"rm -rf ./scratch", "builtin:fs:rm-rf"},
		{"rm ./scratch -rf", "builtin:fs:rm-rf"},
		{"/bin/rm ./scratch -rf", "builtin:fs:rm-rf"},
		{"rm ./scratch --force -R", "builtin:fs:rm-rf"},
		{"rm -r -f ./scratch", "builtin:fs:rm-split-rf"},
		{"rm --recursive --force ./scratch", "builtin:fs:rm-long-rf"},
		{"eval rm -rf ./scratch", "builtin:fs:rm-rf"},
		{"rm -- ./scratch -rf", ""},
		{"rm -r ./scratch", ""},
		{"rm -f ./scratch", ""},
		{"rm", ""},
		{"echo rm ./scratch -rf", ""},
	} {
		t.Run(tc.command, func(t *testing.T) {
			got := e.EvaluateBuiltins(tc.command)
			if tc.rule == "" {
				if got != nil {
					t.Fatalf("unexpected rule: %+v", got)
				}
				return
			}
			if got == nil || got.RuleID != tc.rule || got.Decision != core.DecisionCaution {
				t.Fatalf("got %+v, want %s CAUTION", got, tc.rule)
			}
		})
	}
	if _, ok := rmCommandArgs(""); ok {
		t.Fatal("empty command must not be treated as rm")
	}
}
