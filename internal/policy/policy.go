package policy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"

	"gopkg.in/yaml.v3"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
)

// PolicyConfig represents user-defined policy loaded from a YAML file.
type PolicyConfig struct {
	Version          string            `yaml:"version"`
	Rules            []PolicyRule      `yaml:"rules"`
	DisabledBuiltins []string          `yaml:"disabled_builtins"`
	DisabledTags     []string          `yaml:"disabled_tags"`
	TagOverrides     map[string]string `yaml:"tag_overrides"`
	SafeJustRecipes  []string          `yaml:"safe_just_recipes"`
}

// PolicyRule represents a single user-defined rule in policy.yaml.
type PolicyRule struct {
	Pattern  string `yaml:"pattern"`
	Action   string `yaml:"action"` // "allow", "caution", "approval", "block"
	Reason   string `yaml:"reason"`
	compiled *regexp.Regexp
}

// actionToDecision maps user-facing action strings to core.Decision values.
var actionToDecision = map[string]core.Decision{
	"allow":    core.DecisionSafe,
	"safe":     core.DecisionSafe,
	"caution":  core.DecisionCaution,
	"approval": core.DecisionApproval,
	"block":    core.DecisionBlocked,
}

// LoadPolicy reads and parses a policy YAML file, compiling all rule patterns.
// Returns an error if the file cannot be read, parsed, or if any pattern is invalid.
func LoadPolicy(path string) (*PolicyConfig, error) {
	data, _, _, err := config.ReadBoundedFile(path, config.MaxYAMLBytes)
	if err != nil {
		return nil, fmt.Errorf("reading policy file: %w", err)
	}
	return loadPolicyFromBytes(data)
}

// EvaluateUserRules checks the normalized command string against all user-defined
// policy rules. Returns the most restrictive matching decision and corresponding
// reason, or empty strings if no rule matches.
func EvaluateUserRules(classNorm string, policy *PolicyConfig) (core.Decision, string) {
	if policy == nil {
		return "", ""
	}

	var bestDecision core.Decision
	var bestReason string

	for _, r := range policy.Rules {
		if r.compiled == nil {
			continue
		}
		if r.compiled.MatchString(classNorm) {
			decision := actionToDecision[r.Action]
			if bestDecision == "" {
				bestDecision = decision
				bestReason = r.Reason
			} else {
				combined := core.MaxDecision(bestDecision, decision)
				if combined != bestDecision {
					bestDecision = combined
					bestReason = r.Reason
				}
			}
		}
	}

	return bestDecision, bestReason
}

// ParseTagOverrides converts string override values to FuseMode.
// Returns an error if any key is not a known builtin tag or any value is invalid.
func ParseTagOverrides(policy *PolicyConfig) (map[string]TagOverrideMode, error) {
	if policy == nil || len(policy.TagOverrides) == 0 {
		return nil, nil
	}
	m := make(map[string]TagOverrideMode, len(policy.TagOverrides))
	for tag, mode := range policy.TagOverrides {
		if !IsKnownTag(tag) {
			return nil, fmt.Errorf("unknown tag %q in tag_overrides (not used by any builtin rule)", tag)
		}
		switch mode {
		case "enabled":
			m[tag] = TagOverrideEnabled
		case "dryrun":
			m[tag] = TagOverrideDryRun
		case "disabled":
			m[tag] = TagOverrideDisabled
		default:
			return nil, fmt.Errorf("invalid tag_override value %q for tag %q (must be enabled/dryrun/disabled)", mode, tag)
		}
	}
	return m, nil
}

// DisabledTagSet returns a map for quick lookup of disabled tags.
func DisabledTagSet(policy *PolicyConfig) map[string]bool {
	if policy == nil || len(policy.DisabledTags) == 0 {
		return nil
	}
	m := make(map[string]bool, len(policy.DisabledTags))
	for _, tag := range policy.DisabledTags {
		m[tag] = true
	}
	return m
}

// SafeJustRecipeSet returns the exact recipe names policy marks safe.
func SafeJustRecipeSet(policy *PolicyConfig) map[string]bool {
	if policy == nil || len(policy.SafeJustRecipes) == 0 {
		return nil
	}
	m := make(map[string]bool, len(policy.SafeJustRecipes))
	for _, recipe := range policy.SafeJustRecipes {
		m[recipe] = true
	}
	return m
}

// loadPolicyFromBytes parses and validates a policy from already-read bytes.
func loadPolicyFromBytes(data []byte) (*PolicyConfig, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil || raw == nil {
		return nil, fmt.Errorf("policy must be a YAML mapping")
	}
	var cfg PolicyConfig
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parsing policy YAML: %w", err)
	}

	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("policy must contain one YAML document")
	}
	for i := range cfg.Rules {
		r := &cfg.Rules[i]
		compiled, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("compiling rule pattern %q: %w", r.Pattern, err)
		}
		r.compiled = compiled
		if _, ok := actionToDecision[r.Action]; !ok {
			return nil, fmt.Errorf("invalid action %q in rule with pattern %q", r.Action, r.Pattern)
		}
	}

	if _, err := ParseTagOverrides(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// DisabledBuiltinSet returns a map for quick lookup of disabled builtin rule IDs.
func DisabledBuiltinSet(policy *PolicyConfig) map[string]bool {
	if policy == nil {
		return nil
	}
	if len(policy.DisabledBuiltins) == 0 {
		return nil
	}
	m := make(map[string]bool, len(policy.DisabledBuiltins))
	for _, id := range policy.DisabledBuiltins {
		m[id] = true
	}
	return m
}
