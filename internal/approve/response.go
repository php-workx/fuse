package approve

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

// ResponseOrigin is set by the authenticated local caller, not request JSON.
type ResponseOrigin string

const (
	ResponseTUI ResponseOrigin = "tui"
	ResponseWeb ResponseOrigin = "web"
)

var ErrResponseInvalid = errors.New("invalid pending response")

// ResponseReceipt distinguishes the durable signed grant from its subsequent
// audit observation and does not imply the running operation consumed the grant.
type ResponseReceipt struct {
	Recorded bool `json:"recorded"`
	Audited  bool `json:"audited"`
}

// RespondPending is the shared response authority. It reuses the existing
// signed exact-row transaction, never creates a grant for arbitrary input.
// Browser clients must independently verify a complete, current display.
func (m *Manager) RespondPending(
	ctx context.Context, req db.PendingRequest, decision core.Decision, scope string, origin ResponseOrigin, profile string,
) (ResponseReceipt, error) {
	if origin != ResponseTUI && origin != ResponseWeb {
		return ResponseReceipt{}, ErrResponseInvalid
	}
	if decision != core.DecisionApproval && decision != core.DecisionBlocked {
		return ResponseReceipt{}, ErrResponseInvalid
	}
	if decision == core.DecisionBlocked && scope != "once" {
		return ResponseReceipt{}, ErrResponseInvalid
	}
	if origin == ResponseWeb {
		scopes, err := VerifiedReviewScopes(m.secret, req, time.Now())
		if err != nil {
			return ResponseReceipt{}, err
		}
		if !slices.Contains(scopes, scope) {
			return ResponseReceipt{}, ErrResponseInvalid
		}
	}
	if err := m.createPendingApproval(ctx, req, string(decision), scope); err != nil {
		if errors.Is(err, db.ErrPendingNotCurrent) && origin == ResponseWeb {
			if expiry, parseErr := time.Parse(db.TimestampMillisFormat, req.ExpiresAt); parseErr == nil && !time.Now().Before(expiry) {
				return ResponseReceipt{}, ErrPendingExpired
			}
		}
		return ResponseReceipt{}, err
	}
	response := "denied_via_" + string(origin)
	if decision == core.DecisionApproval {
		response = "approved_via_" + string(origin) + " (scope: " + scope + ")"
	}
	// A failed observation cannot undo a committed signed response. Return
	// the receipt rather than an error that could prompt an unsafe retry.
	err := m.db.LogEvent(&db.EventRecord{
		Command: req.Command, Decision: string(decision), StructuralDecision: string(decision),
		Profile: profile, Reason: req.Reason, Source: string(origin), SessionID: req.SessionID,
		Metadata: db.ApprovalActionMetadata(req.ActionKind), UserResponse: response,
	})
	return ResponseReceipt{Recorded: true, Audited: err == nil}, nil
}
