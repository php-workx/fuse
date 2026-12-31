package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	ProfileRelaxed  = "relaxed"
	ProfileBalanced = "balanced"
	ProfileStrict   = "strict"
	ProfileCustom   = "custom"
)

// Config represents the fuse configuration from config.yaml.
type Config struct {
	Profile              string               `yaml:"profile"`
	LogLevel             string               `yaml:"log_level"`
	MaxEventLogRows      int                  `yaml:"max_event_log_rows"`
	MCPProxies           []MCPProxy           `yaml:"mcp_proxies"`
	LLMJudge             LLMJudgeConfig       `yaml:"llm_judge"`
	URLTrustPolicy       URLTrustPolicyConfig `yaml:"url_trust_policy"`
	PolicyLKG            PolicyLKGConfig      `yaml:"policy_lkg"`
	CautionFallback      string               `yaml:"caution_fallback"`
	UnknownCommandPolicy string               `yaml:"unknown_command_policy"`
}

// URLTrustPolicyConfig controls URL inspection behavior.
type URLTrustPolicyConfig struct {
	TrustedDomains []string `yaml:"trusted_domains"` // empty = no domain trust enforcement
	BlockSchemes   []string `yaml:"block_schemes"`   // additional blocked schemes
}

// PolicyLKGConfig controls last-known-good policy fallback.
type PolicyLKGConfig struct {
	Enabled    bool `yaml:"enabled"`      // default true
	MaxAgeDays int  `yaml:"max_age_days"` // default 7
}

// LLMJudgeConfig controls the optional LLM judge that provides a second opinion
// on CAUTION and APPROVAL classifications.
type LLMJudgeConfig struct {
	Mode               string   `yaml:"mode"`                 // "off", "shadow", "active"
	Provider           string   `yaml:"provider"`             // "claude", "codex", "auto"
	Model              string   `yaml:"model"`                // provider-specific model name
	Timeout            string   `yaml:"timeout"`              // duration string, default "10s"
	UpgradeThreshold   float64  `yaml:"upgrade_threshold"`    // min confidence for upgrades, default 0.7
	DowngradeThreshold float64  `yaml:"downgrade_threshold"`  // min confidence for downgrades, default 0.95
	TriggerDecisions   []string `yaml:"trigger_decisions"`    // default ["approval", "caution"]
	MaxCallsPerMinute  int      `yaml:"max_calls_per_minute"` // rate limit, default 30
}

// MCPProxy defines an MCP proxy configuration.
type MCPProxy struct {
	Name    string            `yaml:"name"`
	Command string            `yaml:"command"`
	Args    []string          `yaml:"args"`
	Env     map[string]string `yaml:"env"`
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() *Config {
	return ProfileDefaults(ProfileRelaxed)
}

// ProfileDefaults returns a Config seeded with defaults for the given profile.
func ProfileDefaults(profile string) *Config {
	profile = normalizeProfile(profile)
	cfg := &Config{
		Profile:              profile,
		LogLevel:             "warn",
		MaxEventLogRows:      100000,
		CautionFallback:      "log",
		UnknownCommandPolicy: "allow",
		LLMJudge: LLMJudgeConfig{
			Mode:               "off",
			Provider:           "auto",
			Timeout:            "10s",
			UpgradeThreshold:   0.7,
			DowngradeThreshold: 0.95,
			TriggerDecisions:   []string{},
			MaxCallsPerMinute:  30,
		},
		PolicyLKG: PolicyLKGConfig{
			Enabled:    true,
			MaxAgeDays: 7,
		},
	}

	switch profile {
	case ProfileBalanced:
		cfg.LLMJudge.Mode = "active"
		cfg.LLMJudge.DowngradeThreshold = 0.9
		cfg.LLMJudge.TriggerDecisions = []string{"caution", "approval"}
	case ProfileStrict:
		cfg.UnknownCommandPolicy = "approve"
		cfg.LLMJudge.Mode = "active"
		cfg.LLMJudge.TriggerDecisions = []string{"caution"}
	case ProfileCustom:
		cfg.Profile = ProfileCustom
	}

	return cfg
}

func normalizeProfile(profile string) string {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "", ProfileRelaxed:
		return ProfileRelaxed
	case ProfileBalanced:
		return ProfileBalanced
	case ProfileStrict:
		return ProfileStrict
	case ProfileCustom:
		return ProfileCustom
	default:
		return ProfileCustom
	}
}

// LoadConfig reads and parses config.yaml from the given path.
// Returns DefaultConfig if the file does not exist.
func LoadConfig(path string) (*Config, error) {
	data, _, missing, err := ReadBoundedFile(path, MaxYAMLBytes)
	if err != nil {
		if missing {
			return DefaultConfig(), nil
		}
		return nil, err
	}
	var overlay Config
	err = decodeConfig(data, &overlay)
	if err != nil {
		return nil, err
	}

	var raw map[string]interface{}
	err = yaml.Unmarshal(data, &raw)
	if err != nil {
		return nil, err
	}

	if raw == nil {
		var doc yaml.Node
		if parseErr := yaml.Unmarshal(data, &doc); parseErr != nil || len(doc.Content) > 0 {
			return nil, fmt.Errorf("configuration must be a YAML mapping (use {} to reset defaults)")
		}
	}
	profile, err := resolveProfile(raw, &overlay)
	if err != nil {
		return nil, err
	}
	validationErr := validateCautionFallback(raw)
	if validationErr != nil {
		return nil, validationErr
	}
	cfg := ProfileDefaults(profile)
	err = decodeConfig(data, cfg)
	if err != nil {
		return nil, err
	}
	cfg.Profile = profile
	if err := validateUnknownCommandPolicy(raw); err != nil {
		return nil, err
	}
	cfg.UnknownCommandPolicy = strings.ToLower(strings.TrimSpace(cfg.UnknownCommandPolicy))
	if lkgErr := validatePolicyLKG(raw); lkgErr != nil {
		return nil, lkgErr
	}
	if judgeErr := validateJudgeConfig(raw); judgeErr != nil {
		return nil, judgeErr
	}
	return cfg, nil
}

func resolveProfile(raw map[string]interface{}, overlay *Config) (string, error) {
	if raw != nil {
		if value, ok := raw["profile"]; ok {
			profile, ok := value.(string)
			if !ok {
				return "", fmt.Errorf("invalid profile: must be one of %s, %s, %s, %s", ProfileRelaxed, ProfileBalanced, ProfileStrict, ProfileCustom)
			}
			return parseProfile(profile)
		}
	}

	if overlay != nil && strings.EqualFold(strings.TrimSpace(overlay.LLMJudge.Mode), "active") {
		return ProfileBalanced, nil
	}

	return ProfileRelaxed, nil
}

func parseProfile(profile string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case ProfileRelaxed:
		return ProfileRelaxed, nil
	case ProfileBalanced:
		return ProfileBalanced, nil
	case ProfileStrict:
		return ProfileStrict, nil
	case ProfileCustom:
		return ProfileCustom, nil
	default:
		return "", fmt.Errorf("invalid profile %q: must be one of %s, %s, %s, %s", profile, ProfileRelaxed, ProfileBalanced, ProfileStrict, ProfileCustom)
	}
}

func validateCautionFallback(raw map[string]interface{}) error {
	if raw == nil {
		return nil
	}
	value, ok := raw["caution_fallback"]
	if !ok {
		return nil
	}
	fallback, ok := value.(string)
	if !ok {
		return fmt.Errorf("invalid caution_fallback: must be %q or %q", "log", "approve")
	}
	switch strings.ToLower(strings.TrimSpace(fallback)) {
	case "log", "approve":
		return nil
	default:
		return fmt.Errorf("invalid caution_fallback %q: must be %q or %q", fallback, "log", "approve")
	}
}

// Unknown fields and additional YAML documents are rejected rather than ignored.
func decodeConfig(data []byte, cfg *Config) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("configuration must contain one YAML document")
	}
	return nil
}

func validatePolicyLKG(raw map[string]interface{}) error {
	value, exists := raw["policy_lkg"]
	if !exists {
		return nil
	}
	options, ok := value.(map[string]interface{})
	if !ok {
		return fmt.Errorf("policy_lkg must be a mapping")
	}
	if value, exists := options["enabled"]; exists {
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("policy_lkg.enabled must be a boolean")
		}
	}
	if value, exists := options["max_age_days"]; exists {
		days, ok := value.(int)
		if !ok || days < 1 || days > 365 {
			return fmt.Errorf("policy_lkg.max_age_days must be an integer from 1 to 365")
		}
	}
	return nil
}

// Unknown command policy affects only literal unmatched shell commands.
func validateUnknownCommandPolicy(raw map[string]interface{}) error {
	value, exists := raw["unknown_command_policy"]
	if !exists {
		return nil
	}
	policy, ok := value.(string)
	if ok {
		switch strings.ToLower(strings.TrimSpace(policy)) {
		case "allow", "log", "approve":
			return nil
		}
	}
	return fmt.Errorf("invalid unknown_command_policy: must be %q, %q or %q", "allow", "log", "approve")
}
