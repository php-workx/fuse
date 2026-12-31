package adapters

import (
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

// Proxy classification is an observation, not proof of forwarding or execution.
// Do not retain tool names or argument bodies in this new logging surface.
func recordProxyClassification(snapshot runtimepolicy.Snapshot, result *core.ClassifyResult, dryRun bool) {
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		return
	}
	defer database.Close()
	outcome := "classified"
	if dryRun {
		outcome = "dry-run"
	}
	event := &db.EventRecord{
		Source: sourceMCPProxy, Profile: resolvedProfile(snapshot.Config), Decision: string(result.Decision),
		StructuralDecision: string(result.Decision), Reason: "MCP tool classification", Metadata: outcome,
		EventAnalysis: db.NewEventAnalysis(result, string(snapshot.Policy.State), result.Decision),
	}
	_ = database.LogEvent(event)
	_, _ = database.PruneEvents(eventLogLimit(snapshot.Config))
}
