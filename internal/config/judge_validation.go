package config

import (
	"fmt"
	"math"
	"strings"
	"time"
)

func validateJudgeConfig(raw map[string]interface{}) error {
	value, exists := raw["llm_judge"]
	if !exists {
		return nil
	}
	options, ok := value.(map[string]interface{})
	if !ok {
		return fmt.Errorf("llm_judge must be a mapping")
	}
	if err := validateJudgeString(options, "mode", "", "off", "shadow", "active"); err != nil {
		return err
	}
	if err := validateJudgeString(options, "provider", "", "auto", "claude", "codex"); err != nil {
		return err
	}
	if value, exists := options["timeout"]; exists {
		timeout, ok := value.(string)
		duration, err := time.ParseDuration(timeout)
		if !ok || (timeout != "" && (err != nil || duration <= 0)) {
			return fmt.Errorf("llm_judge.timeout must be a positive duration or empty for default")
		}
	}
	for _, key := range []string{"upgrade_threshold", "downgrade_threshold"} {
		if value, exists := options[key]; exists && !validThreshold(value) {
			return fmt.Errorf("llm_judge.%s must be a number from 0 to 1", key)
		}
	}
	return validateJudgeTriggersAndRate(options)
}

func validateJudgeString(options map[string]interface{}, key string, allowed ...string) error {
	value, exists := options[key]
	if !exists {
		return nil
	}
	if str, ok := value.(string); ok {
		for _, candidate := range allowed {
			if candidate == str {
				return nil
			}
		}
	}
	return fmt.Errorf("invalid llm_judge.%s", key)
}

func validThreshold(value interface{}) bool {
	var number float64
	switch n := value.(type) {
	case int:
		number = float64(n)
	case float64:
		number = n
	default:
		return false
	}
	return !math.IsNaN(number) && number >= 0 && number <= 1
}

func validateJudgeTriggersAndRate(options map[string]interface{}) error {
	if value, exists := options["max_calls_per_minute"]; exists {
		calls, ok := value.(int)
		if !ok || calls < 0 {
			return fmt.Errorf("llm_judge.max_calls_per_minute must be a nonnegative integer")
		}
	}
	if value, exists := options["trigger_decisions"]; exists {
		decisions, ok := value.([]interface{})
		if !ok {
			return fmt.Errorf("llm_judge.trigger_decisions must be a list")
		}
		for _, raw := range decisions {
			decision, ok := raw.(string)
			if !ok {
				return fmt.Errorf("invalid llm_judge.trigger_decisions item")
			}
			switch strings.ToLower(decision) {
			case "safe", "caution", "approval", "blocked":
			default:
				return fmt.Errorf("invalid llm_judge.trigger_decisions item")
			}
		}
	}
	return nil
}
