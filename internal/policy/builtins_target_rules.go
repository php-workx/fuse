package policy

import (
	"regexp"

	"github.com/php-workx/fuse/internal/core"
)

func targetBuiltin(id string, action core.Decision, reason string) BuiltinRule {
	return BuiltinRule{
		ID: id, Pattern: regexp.MustCompile(`^(?:rimraf|del-cli|trash(?:-put|-empty|-rm)?|empty-trash(?:-cli)?|tar|unzip|npm|npx|pnpm|yarn|bunx)\b`),
		Action: action, Reason: reason, TargetRule: true,
	}
}

func init() {
	BuiltinRules = append(BuiltinRules,
		targetBuiltin(core.TargetRuleRecursiveDelete, core.DecisionCaution, "recursive deletion helper"),
		targetBuiltin(core.TargetRuleTrashEmpty, core.DecisionApproval, "permanent Trash removal"),
		targetBuiltin(core.TargetRuleSensitivePath, core.DecisionApproval, "sensitive filesystem target"),
	)
}
