package monitor

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/policy"
)

// Status describes configured posture, never live host certification.
type Status struct {
	Database     string               `json:"database"`
	Secret       string               `json:"secret"`
	Mode         string               `json:"mode"`
	Profile      string               `json:"profile"`
	Policy       string               `json:"policy"`
	Integrations IntegrationInventory `json:"integrations"`
}

func (r *Reader) Status(ctx context.Context) Status {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	status := Status{Database: "unavailable", Secret: "unknown", Mode: "invalid", Profile: "unknown", Policy: "unknown", Integrations: UnknownInventory()}
	database, err := db.OpenReadDB(ctx, r.databasePath)
	switch {
	case err == nil:
		status.Database = "ready"
		_ = database.Close()
	case errors.Is(err, os.ErrNotExist):
		status.Database = "missing"
	case errors.Is(err, db.ErrReadSchema):
		status.Database = "incompatible"
	}
	if status.Database == "ready" {
		key, err := db.ReadExistingApprovalSecret(r.secretPath)
		if err == nil {
			status.Secret = "available"
			clear(key)
		} else {
			status.Secret = "unavailable"
		}
	}
	status.Mode = configuredMode()
	cfg, cfgErr := config.LoadConfig(config.ConfigPath())
	if cfgErr == nil {
		status.Profile = ExportLabel(cfg.Profile, "relaxed", "balanced", "strict", "custom")
		snap, err := policy.LoadSnapshot(config.PolicyPath(), cfg.PolicyLKG.Enabled, time.Duration(cfg.PolicyLKG.MaxAgeDays)*24*time.Hour, false)
		if err == nil {
			status.Policy = string(snap.State)
		} else {
			status.Policy = "invalid"
		}
	}
	if r.inventory != nil && ctx.Err() == nil {
		status.Integrations = r.inventory(ctx, cfg)
	}
	return status
}

func configuredMode() string {
	mode, err := config.LoadMode()
	if err != nil {
		return "invalid"
	}
	switch mode {
	case config.ModeDisabled:
		return "disabled"
	case config.ModeEnabled:
		return "enabled"
	case config.ModeDryRun:
		return "dry_run"
	default:
		return "invalid"
	}
}
