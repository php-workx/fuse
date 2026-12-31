package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfig_RelaxedProfile(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Profile != ProfileRelaxed {
		t.Fatalf("Profile = %q, want %q", cfg.Profile, ProfileRelaxed)
	}
	if cfg.CautionFallback != "log" {
		t.Fatalf("CautionFallback = %q, want log", cfg.CautionFallback)
	}
	if cfg.MaxEventLogRows != 100000 {
		t.Fatalf("MaxEventLogRows = %d, want 100000", cfg.MaxEventLogRows)
	}
	if cfg.LLMJudge.Mode != "off" {
		t.Fatalf("LLMJudge.Mode = %q, want off", cfg.LLMJudge.Mode)
	}
	if len(cfg.LLMJudge.TriggerDecisions) != 0 {
		t.Fatalf("TriggerDecisions = %#v, want empty", cfg.LLMJudge.TriggerDecisions)
	}
}

func TestLoadConfig_NoFileUsesRelaxedDefaults(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Profile != ProfileRelaxed {
		t.Fatalf("Profile = %q, want %q", cfg.Profile, ProfileRelaxed)
	}
}

func TestLoadConfig_LegacyActiveJudgeMigratesToBalanced(t *testing.T) {
	path := writeConfigFixture(t, `
llm_judge:
  mode: active
`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Profile != ProfileBalanced {
		t.Fatalf("Profile = %q, want %q", cfg.Profile, ProfileBalanced)
	}
	if cfg.LLMJudge.Mode != "active" {
		t.Fatalf("LLMJudge.Mode = %q, want active", cfg.LLMJudge.Mode)
	}
	if got, want := cfg.LLMJudge.DowngradeThreshold, 0.9; got != want {
		t.Fatalf("DowngradeThreshold = %v, want %v", got, want)
	}
	if len(cfg.LLMJudge.TriggerDecisions) != 2 {
		t.Fatalf("TriggerDecisions = %#v, want 2 entries", cfg.LLMJudge.TriggerDecisions)
	}
}

func TestLoadConfig_ProfileDefaultsThenExplicitOverrides(t *testing.T) {
	path := writeConfigFixture(t, `
profile: strict
caution_fallback: approve
llm_judge:
  trigger_decisions:
    - approval
`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Profile != ProfileStrict {
		t.Fatalf("Profile = %q, want %q", cfg.Profile, ProfileStrict)
	}
	if cfg.CautionFallback != "approve" {
		t.Fatalf("CautionFallback = %q, want approve", cfg.CautionFallback)
	}
	if len(cfg.LLMJudge.TriggerDecisions) != 1 || cfg.LLMJudge.TriggerDecisions[0] != "approval" {
		t.Fatalf("TriggerDecisions = %#v, want [approval]", cfg.LLMJudge.TriggerDecisions)
	}
}

func TestLoadConfig_StrictUsesCautionOnlyTriggers(t *testing.T) {
	path := writeConfigFixture(t, `
profile: strict
`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Profile != ProfileStrict {
		t.Fatalf("Profile = %q, want %q", cfg.Profile, ProfileStrict)
	}
	if cfg.LLMJudge.Mode != "active" {
		t.Fatalf("LLMJudge.Mode = %q, want active", cfg.LLMJudge.Mode)
	}
	if len(cfg.LLMJudge.TriggerDecisions) != 1 || cfg.LLMJudge.TriggerDecisions[0] != "caution" {
		t.Fatalf("TriggerDecisions = %#v, want [caution]", cfg.LLMJudge.TriggerDecisions)
	}
}

func TestLoadConfig_InvalidProfileReturnsError(t *testing.T) {
	path := writeConfigFixture(t, `
profile: turbo
`)

	cfg, err := LoadConfig(path)
	if err == nil {
		t.Fatalf("LoadConfig() error = nil, want invalid profile error; cfg=%#v", cfg)
	}
}

func TestLoadConfig_InvalidCautionFallbackReturnsError(t *testing.T) {
	path := writeConfigFixture(t, `
caution_fallback: prompt
`)

	cfg, err := LoadConfig(path)
	if err == nil {
		t.Fatalf("LoadConfig() error = nil, want invalid caution_fallback error; cfg=%#v", cfg)
	}
}

func writeConfigFixture(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	return path
}

func TestPolicyLKGConfigRejectsInvalidExplicitValues(t *testing.T) {
	for _, body := range []string{"policy_lkg: {max_age_days: 0}", "policy_lkg: {max_age_days: -1}", "policy_lkg: {max_age_days: 366}", "policy_lkg: {enabled: null}", "policy_lkg: {enabled: 'false'}", "policy_lkg: null"} {
		t.Run(body, func(t *testing.T) {
			if _, err := LoadConfig(writeConfigFixture(t, body)); err == nil {
				t.Fatal("accepted invalid LKG configuration")
			}
		})
	}
}

func TestConfigRejectsNonMappingAndExtraDocuments(t *testing.T) {
	for _, body := range []string{"null", "[]", "profile: relaxed\n---\nprofile: strict", "unknown_config: true"} {
		t.Run(body, func(t *testing.T) {
			if _, err := LoadConfig(writeConfigFixture(t, body)); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}

func TestJudgeConfigRejectsInvalidSecuritySettings(t *testing.T) {
	for _, body := range []string{
		"llm_judge: {mode: activ}", "llm_judge: {mode: ' ACTIVE '}", "llm_judge: {mode: null}", "llm_judge: {provider: bogus}", "llm_judge: {timeout: 0s}", "llm_judge: {timeout: invalid}", "llm_judge: {upgrade_threshold: -1}", "llm_judge: {downgrade_threshold: 1.1}", "llm_judge: {downgrade_threshold: .nan}", "llm_judge: {trigger_decisions: [caution, typo]}", "llm_judge: {trigger_decisions: [null]}", "llm_judge: {max_calls_per_minute: -1}", "llm_judge: null",
	} {
		t.Run(body, func(t *testing.T) {
			if _, err := LoadConfig(writeConfigFixture(t, body)); err == nil {
				t.Fatal("accepted invalid judge security settings")
			}
		})
	}
}

func TestJudgeConfigPreservesLegacyDefaults(t *testing.T) {
	body := `profile: balanced
llm_judge: {mode: '', provider: '', timeout: '', upgrade_threshold: 0, downgrade_threshold: 0, max_calls_per_minute: 0, trigger_decisions: []}
`
	cfg, err := LoadConfig(writeConfigFixture(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LLMJudge.Mode != "" || cfg.LLMJudge.Provider != "" || cfg.LLMJudge.Timeout != "" || cfg.LLMJudge.MaxCallsPerMinute != 0 {
		t.Fatalf("unexpected legacy config: %+v", cfg.LLMJudge)
	}
}

func TestUnknownCommandPolicyConfig(t *testing.T) {
	for _, tc := range []struct{ config, want string }{
		{"profile: strict", "approve"},
		{"profile: balanced", "allow"},
		{"profile: relaxed", "allow"},
		{"profile: custom", "allow"},
		{"profile: strict\nunknown_command_policy: allow", "allow"},
		{"unknown_command_policy: LOG", "log"},
		{"unknown_command_policy: approve", "approve"},
	} {
		t.Run(tc.config, func(t *testing.T) {
			cfg, err := LoadConfig(writeConfigFixture(t, tc.config))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.UnknownCommandPolicy != tc.want {
				t.Fatalf("got %q want %q", cfg.UnknownCommandPolicy, tc.want)
			}
		})
	}
	for _, invalid := range []string{"unknown_command_policy: prompt", "unknown_command_policy: null", "unknown_command_policy: true"} {
		if _, err := LoadConfig(writeConfigFixture(t, invalid)); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
