package policy

import (
	"testing"

	"github.com/php-workx/fuse/internal/core"
)

func TestTargetBuiltinEvaluatorRetainsSeparateArgumentRolesAndModes(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		cfg       *PolicyConfig
		want, dry string
	}{
		{"quoted filename is data", `rimraf 'aws s3 rm fixture --recursive'`, nil, core.TargetRuleRecursiveDelete, ""},
		{"quoted filename and disabled helper", `rimraf 'aws s3 rm fixture --recursive'`, &PolicyConfig{DisabledBuiltins: []string{core.TargetRuleRecursiveDelete}}, "", ""},
		{"archive sensitive rule disabled", `tar -cf /etc/fixture.tar README.md`, &PolicyConfig{DisabledBuiltins: []string{core.TargetRuleSensitivePath}}, core.TargetRuleArchiveCreate, ""},
		{"archive staging disabled", `tar -cf /etc/fixture.tar README.md`, &PolicyConfig{DisabledTags: []string{"exfiltration"}}, core.TargetRuleSensitivePath, ""},
		{"archive sensitive rule dry run", `tar -cf /etc/fixture.tar README.md`, &PolicyConfig{TagOverrides: map[string]string{"filesystem": "dryrun"}}, core.TargetRuleArchiveCreate, core.TargetRuleSensitivePath},
		{"archive staging dry run", `tar -cf /etc/fixture.tar README.md`, &PolicyConfig{TagOverrides: map[string]string{"exfiltration": "dryrun"}}, core.TargetRuleSensitivePath, core.TargetRuleArchiveCreate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			match, dry := NewEvaluator(tc.cfg).EvaluateBuiltinMatches(core.SanitizeForClassification(tc.raw, false), tc.raw)
			if tc.want == "" {
				if match != nil {
					t.Fatalf("unexpected active match %+v", match)
				}
			} else if match == nil || match.RuleID != tc.want || match.DryRun {
				t.Fatalf("active rule got %+v want %s", match, tc.want)
			}
			if tc.dry == "" {
				if len(dry) != 0 {
					t.Fatalf("unexpected dry run %+v", dry)
				}
			} else if len(dry) != 1 || dry[0].RuleID != tc.dry || !dry[0].DryRun {
				t.Fatalf("dry run got %+v want %s", dry, tc.dry)
			}
		})
	}
}
