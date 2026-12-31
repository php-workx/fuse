package adapters

import (
	"errors"
	"log/slog"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

// Only the integrity code is persisted, not malformed settings or request data.
func recordIntegrityFailure(source, agent, session string, err error) {
	code := "runtime_integrity_invalid"
	var integrity *runtimepolicy.IntegrityError
	if errors.As(err, &integrity) {
		code = integrity.Code
	}
	slog.Warn("runtime integrity check failed", "code", code, "source", source)
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		return
	}
	defer func() { _ = database.Close() }()
	_ = database.LogEvent(&db.EventRecord{
		SessionID: session, Source: source, Agent: agent,
		EventAnalysis: db.NewEventAnalysis(nil, integrityPolicyState(code), core.DecisionBlocked),
		Decision:      string(core.DecisionBlocked), StructuralDecision: string(core.DecisionBlocked),
		RuleID: code, Reason: "runtime integrity check failed; run fuse doctor",
	})
}

func integrityPolicyState(code string) string {
	if code == runtimepolicy.PolicyInvalid {
		return "invalid"
	}
	return "unknown"
}
