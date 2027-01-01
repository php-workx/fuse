// Package runtimepolicy supplies a validated, request-scoped enforcement snapshot.
package runtimepolicy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/policy"
)

const (
	ModeInvalid   = "mode_invalid"
	ConfigInvalid = "config_invalid"
	PolicyInvalid = "policy_invalid"
)

// Snapshot is the only settings/evaluator pair used by mediated entry points.
type Snapshot struct {
	Config    *config.Config
	Evaluator core.PolicyEvaluator
	Policy    policy.Snapshot
	URLs      *core.URLPolicy
}

type IntegrityError struct {
	Code   string
	Path   string
	Reason string
}

func (e *IntegrityError) Error() string {
	return fmt.Sprintf("%s: %s; repair %s (run fuse doctor)", e.Code, e.Reason, e.Path)
}

// Load validates both files before exposing any runtime decisions. Diagnostic
// callers may disable LKG refresh to avoid changing the inspected state.
func Load(refresh bool) (Snapshot, error) {
	cfg, err := config.LoadConfig(config.ConfigPath())
	if err != nil {
		return Snapshot{}, &IntegrityError{Code: ConfigInvalid, Path: config.ConfigPath(), Reason: "configuration unavailable or invalid"}
	}
	pol, err := policy.LoadSnapshot(config.PolicyPath(), cfg.PolicyLKG.Enabled, time.Duration(cfg.PolicyLKG.MaxAgeDays)*24*time.Hour, refresh)
	if err != nil {
		return Snapshot{Config: cfg, Policy: pol}, &IntegrityError{Code: PolicyInvalid, Path: config.PolicyPath(), Reason: err.Error()}
	}
	if pol.Warning != "" {
		slog.Warn(pol.Warning, "policy_state", pol.State, "path", config.PolicyPath())
	}
	return Snapshot{
		Config: cfg, Evaluator: policy.NewEvaluator(pol.Policy), Policy: pol,
		URLs: core.NewURLPolicy(cfg.URLTrustPolicy.TrustedDomains, cfg.URLTrustPolicy.BlockSchemes),
	}, nil
}

// LoadMode refuses to interpret inaccessible state as permission to bypass mediation.
func LoadMode() (config.FuseMode, error) {
	mode, err := config.LoadMode()
	if err != nil {
		return mode, &IntegrityError{Code: ModeInvalid, Path: config.StateDir(), Reason: "mode state unavailable or invalid"}
	}
	return mode, nil
}

// Fingerprint describes effective enforcement, ignoring timestamps, LKG source
// and observation-only settings. Bump classifierVersion on rules changes.
func (s Snapshot) Fingerprint() string {
	classifierVersion := "fuse-classifier-v3"
	if info, ok := debug.ReadBuildInfo(); ok {
		classifierVersion += ":" + info.Main.Version
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				classifierVersion += ":" + setting.Value
			}
		}
	}
	cfg := *s.Config
	cfg.LogLevel = ""
	cfg.MaxEventLogRows = 0
	// Server identity is bound separately to the actual process configuration.
	cfg.MCPProxies = nil
	data, _ := json.Marshal(struct {
		Version string
		Policy  *policy.PolicyConfig
		Config  config.Config
	}{classifierVersion, s.Policy.Policy, cfg})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
