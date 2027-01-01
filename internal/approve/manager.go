package approve

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

// Manager handles approval lifecycle: creating, consuming, and prompting.
type Manager struct {
	db     *db.DB
	secret []byte
}

// NewManager creates a new approval Manager.
// Secret must be exactly 32 bytes (the HMAC-SHA256 key size).
func NewManager(database *db.DB, secret []byte) (*Manager, error) {
	if len(secret) != 32 {
		return nil, fmt.Errorf("secret must be exactly 32 bytes, got %d", len(secret))
	}
	return &Manager{
		db:     database,
		secret: secret,
	}, nil
}

// scopeExpiry returns the expiration time for a given scope, or nil for
// scopes that do not expire.
func scopeExpiry(scope string) *time.Time {
	switch scope {
	case "command", "session":
		// Command- and session-scoped approvals last 24 hours.
		t := time.Now().Add(24 * time.Hour)
		return &t
	case "forever":
		return nil
	default:
		// "once" and unknown scopes expire after 1 hour as a safety net.
		t := time.Now().Add(1 * time.Hour)
		return &t
	}
}

// ApprovalRequest contains the parameters for requesting approval.
type ApprovalRequest struct {
	DecisionKey    string // context-bound authorization key
	ActionKind     string
	Cwd            string
	WorkspaceRoot  string
	Command        string // the shell command or tool call
	Reason         string // why approval is needed
	SessionID      string // agent session identifier
	Source         string // adapter: "hook", "codex-shell", "run", "mcp-proxy"
	HookMode       bool   // true = short TTY prompt timeout
	NonInteractive bool   // true = skip TTY prompt entirely
}

// approvalResult carries the outcome of a TTY prompt or DB poll goroutine.
type approvalResult struct {
	decision core.Decision
	scope    string
	fromPoll bool
	err      error
}

// RequestApproval checks for an existing valid approval, or resolves via
// parallel TTY prompt + database polling. The TUI (fuse monitor) can create
// approval records that the DB poll picks up, enabling centralized approval.
//
// Flow:
//  1. Check for cached approval (ConsumeApproval)
//  2. Write a pending request so the TUI can see it
//  3. Run TTY prompt and DB poll in parallel — first to resolve wins
//  4. Remove pending request when resolved, canceled, or timed out.
func (m *Manager) RequestApproval(ctx context.Context, req ApprovalRequest) (core.Decision, error) {
	if req.DecisionKey == "" {
		return core.DecisionBlocked, fmt.Errorf("approval requires a verified request context")
	}
	if ctx.Err() != nil {
		return core.DecisionBlocked, fmt.Errorf("approval request canceled: %w", ctx.Err())
	}
	ctx, stop := approvalDeadline(ctx, req)
	defer stop()
	existing, err := m.consumeApproval(ctx, req.DecisionKey, req.SessionID, "")
	if err != nil {
		return core.DecisionBlocked, fmt.Errorf("check existing approval: %w", err)
	}
	if existing != "" {
		return existing, nil
	}
	pending, err := m.QueueApprovalRequest(ctx, req)
	if err != nil {
		return core.DecisionBlocked, err
	}
	defer m.retirePending(pending.ID)
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan approvalResult, 2)
	var workers sync.WaitGroup
	workers.Add(2)
	go m.runTTYPrompt(subCtx, req, ch, &workers)
	go m.runDBPoll(subCtx, req, pending.ID, ch, &workers)
	r, err := waitApprovalResult(ctx, ch)
	cancel()
	workers.Wait()
	if err != nil {
		return core.DecisionBlocked, err
	}
	// Close the prompt before checking competing monitor decisions.
	if err := m.db.DeletePendingRequest(pending.ID); err != nil {
		return core.DecisionBlocked, err
	}
	return m.completeApproval(ctx, req, pending.ID, r, ch)
}

func approvalDeadline(ctx context.Context, req ApprovalRequest) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	timeout := 7 * time.Minute // five-minute TTY prompt plus monitor fallback
	if req.NonInteractive || os.Getenv("FUSE_NON_INTERACTIVE") != "" {
		timeout = 2 * time.Minute
	}
	return context.WithTimeout(ctx, timeout)
}

func waitApprovalResult(ctx context.Context, ch <-chan approvalResult) (approvalResult, error) {
	select {
	case first := <-ch:
		if first.err == nil || first.fromPoll {
			return first, first.err
		}
		// The TTY is unavailable or timed out; the monitor can still respond
		// while the same signed pending deadline is live.
		select {
		case next := <-ch:
			return next, next.err
		case <-ctx.Done():
			return approvalResult{}, fmt.Errorf("prompt user: %w: %w", first.err, ctx.Err())
		}
	case <-ctx.Done():
		return approvalResult{}, fmt.Errorf("%w: %w", errPromptTimeout, ctx.Err())
	}
}

// Complete the arbitration before claiming any response. A losing pending
// reusable approval must remain staged so deferred retirement can discard it.
func (m *Manager) completeApproval(
	ctx context.Context, req ApprovalRequest, pendingID string, first approvalResult, ch <-chan approvalResult,
) (core.Decision, error) {
	winner, err := approvalWinner(first, ch)
	if err != nil {
		return core.DecisionBlocked, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return core.DecisionBlocked, ctxErr
	}
	if winner.decision == core.DecisionBlocked {
		if winner.fromPoll {
			err = m.consumeDenial(ctx, req, pendingID)
		}
		return core.DecisionBlocked, err
	}
	if winner.fromPoll {
		decision, claimErr := m.consumeApproval(ctx, req.DecisionKey, req.SessionID, pendingID)
		if claimErr != nil {
			return core.DecisionBlocked, claimErr
		}
		if decision == "" {
			return core.DecisionBlocked, fmt.Errorf("approval no longer current; request again")
		}
		return decision, nil
	}
	// A monitor denial wins even if it committed before the poll observed it.
	candidate, err := m.db.PeekVerifiedApproval(ctx, req.DecisionKey, req.SessionID, pendingID, m.verifyApproval)
	if err != nil {
		return core.DecisionBlocked, err
	}
	if candidate != nil && core.Decision(candidate.Decision) == core.DecisionBlocked {
		err = m.consumeDenial(ctx, req, pendingID)
		return core.DecisionBlocked, err
	}
	return m.storeTTYDecision(req, winner)
}

func (m *Manager) consumeDenial(ctx context.Context, req ApprovalRequest, pendingID string) error {
	_, err := m.db.ConsumeVerifiedDenial(ctx, req.DecisionKey, req.SessionID, pendingID,
		m.verifyApproval, func(a db.Approval) string { return signRecord(m.secret, a) })
	return err
}

// QueueApprovalRequest stores a signed, bounded pending display record. Only
// a verified current pending response may create a grant through the monitor.
func (m *Manager) QueueApprovalRequest(ctx context.Context, req ApprovalRequest) (db.PendingRequest, error) {
	if err := ctx.Err(); err != nil {
		return db.PendingRequest{}, err
	}
	if req.DecisionKey == "" {
		return db.PendingRequest{}, fmt.Errorf("approval requires a verified request context")
	}
	now := time.Now().UTC()
	expiry := now.Add(2 * time.Minute)
	if deadline, ok := ctx.Deadline(); ok {
		expiry = deadline.UTC()
	}
	p := db.PendingRequest{
		ID: uuid.NewString(), DecisionKey: req.DecisionKey,
		Command: db.ScrubCredentials(req.Command), Reason: approvalReason(req), Source: req.Source, SessionID: req.SessionID,
		Cwd: db.ScrubCredentials(req.Cwd), WorkspaceRoot: db.ScrubCredentials(req.WorkspaceRoot),
		ActionKind: req.ActionKind, AuthorizationVersion: 2,
		CreatedAt: now.Format(db.TimestampMillisFormat), ExpiresAt: expiry.Format(db.TimestampMillisFormat),
	}

	if p.Source == "" {
		p.Source = "hook"
	}
	p.HMAC = signPending(m.secret, p)
	if err := m.db.InsertPendingRequestContext(ctx, p); err != nil {
		m.retirePending(p.ID)
		return db.PendingRequest{}, err
	}
	return p, nil
}

func sendApprovalResult(ctx context.Context, ch chan<- approvalResult, result approvalResult) {
	// Each worker sends at most one result to a two-slot channel.
	// Preserve explicit denials and integrity errors across cancellation.
	if result.fromPoll || (result.err == nil && result.decision == core.DecisionBlocked) {
		ch <- result
		return
	}
	select {
	case <-ctx.Done():
		return
	case ch <- result:
	}
}

// runTTYPrompt runs the interactive TTY approval prompt in a goroutine.
func (m *Manager) runTTYPrompt(ctx context.Context, req ApprovalRequest, ch chan<- approvalResult, workers *sync.WaitGroup) {
	defer workers.Done()
	approved, scope, promptErr := promptUser(ctx, db.ScrubCredentials(req.Command), approvalReason(req),
		req.HookMode, req.NonInteractive, core.IsScopedApprovalKey(req.DecisionKey))
	if promptErr != nil {
		sendApprovalResult(ctx, ch, approvalResult{err: promptErr})
		return
	}
	if !approved {
		sendApprovalResult(ctx, ch, approvalResult{decision: core.DecisionBlocked})
		return
	}
	sendApprovalResult(ctx, ch, approvalResult{decision: core.DecisionApproval, scope: scope})
}

// runDBPoll polls the database for externally-created approvals (from TUI).
func (m *Manager) runDBPoll(ctx context.Context, req ApprovalRequest, pendingID string, ch chan<- approvalResult, workers *sync.WaitGroup) {
	defer workers.Done()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			candidate, pollErr := m.db.PeekVerifiedApproval(ctx, req.DecisionKey, req.SessionID, pendingID, m.verifyApproval)
			if pollErr != nil {
				if errors.Is(pollErr, context.Canceled) || errors.Is(pollErr, context.DeadlineExceeded) {
					return
				}
				sendApprovalResult(ctx, ch, approvalResult{err: pollErr, fromPoll: true})
				return
			}
			if candidate != nil {
				sendApprovalResult(ctx, ch, approvalResult{decision: core.Decision(candidate.Decision), fromPoll: true})
				return
			}
		}
	}
}

// approvalWinner drains completed workers, preserving explicit denial and
// integrity errors regardless of which worker completed first.
func approvalWinner(r approvalResult, ch <-chan approvalResult) (approvalResult, error) {
	for {
		select {
		case other := <-ch:
			if other.err != nil {
				if other.fromPoll {
					return approvalResult{}, other.err
				}
				continue
			}
			if other.decision == core.DecisionBlocked {
				r = other
			}
		default:
			return r, nil
		}
	}
}

// resolveApproval handles a completed prompt result; used by focused tests
// to verify TTY scope storage without terminal or monitor dependencies.
func (m *Manager) resolveApproval(req ApprovalRequest, r approvalResult, ch <-chan approvalResult) (core.Decision, error) {
	winner, err := approvalWinner(r, ch)
	if err != nil {
		return core.DecisionBlocked, err
	}
	return m.storeTTYDecision(req, winner)
}

func (m *Manager) storeTTYDecision(req ApprovalRequest, r approvalResult) (core.Decision, error) {
	if !r.fromPoll && r.decision == core.DecisionApproval && r.scope != "once" {
		if err := m.CreateApproval(req.DecisionKey, string(core.DecisionApproval), r.scope, req.SessionID); err != nil {
			return core.DecisionBlocked, fmt.Errorf("store approval: %w", err)
		}
	}
	return r.decision, nil
}

// CreateApproval stores a signed grant. A TTY once is never persisted.
func (m *Manager) CreateApproval(decisionKey, decision, scope, sessionID string) error {
	return m.createApproval(context.Background(), decisionKey, decision, scope, sessionID, nil)
}

// CreatePendingApproval binds a one-time grant to precisely the selected
// pending request. Duplicate responses cannot create further grants.
func (m *Manager) CreatePendingApproval(req db.PendingRequest, decision, scope string) error {
	return m.createPendingApproval(context.Background(), req, decision, scope)
}

func (m *Manager) createPendingApproval(ctx context.Context, req db.PendingRequest, decision, scope string) error {
	if req.ID == "" || !verifyPending(m.secret, req) {
		return fmt.Errorf("pending approval is stale or failed integrity verification; request again")
	}
	return m.createApproval(ctx, req.DecisionKey, decision, scope, req.SessionID, &req)
}

func (m *Manager) createApproval(ctx context.Context, decisionKey, decision, scope, sessionID string, req *db.PendingRequest) error {
	a := db.Approval{
		ID: uuid.NewString(), DecisionKey: decisionKey, Decision: decision, Scope: scope, SessionID: sessionID,
		SignatureVersion: approvalSignatureVersion, CreatedAt: time.Now().UTC().Format(db.TimestampMillisFormat),
	}
	if req != nil {
		a.PendingID = req.ID
	}
	if expiry := scopeExpiry(scope); expiry != nil {
		v := expiry.UTC().Format(db.TimestampMillisFormat)
		a.ExpiresAt = &v
	}
	if err := validateRecord(a); err != nil {
		return err
	}
	a.HMAC = signRecord(m.secret, a)
	return m.db.CreateApprovalRecordWithDisplay(ctx, a, req, grantDisplay(m.secret, a, req), m.verifyApproval)
}

func validateRecord(a db.Approval) error {
	if a.DecisionKey == "" {
		return fmt.Errorf("approval requires a verified request context")
	}
	if a.Decision != string(core.DecisionApproval) && a.Decision != string(core.DecisionBlocked) {
		return fmt.Errorf("invalid approval decision")
	}
	switch a.Scope {
	case "once", "command", "session", "forever":
	default:
		return fmt.Errorf("invalid approval scope")
	}
	if a.Scope == "session" && strings.TrimSpace(a.SessionID) == "" {
		return fmt.Errorf("session approval requires known session")
	}
	if core.IsScopedApprovalKey(a.DecisionKey) && a.Scope != "once" {
		return fmt.Errorf("unverified analysis can only be approved once")
	}
	if (a.Scope == "forever") != (a.ExpiresAt == nil) {
		return fmt.Errorf("invalid approval expiry")
	}
	if _, err := time.Parse(db.TimestampMillisFormat, a.CreatedAt); err != nil {
		return fmt.Errorf("invalid approval creation time: %w", err)
	}
	if a.ExpiresAt != nil {
		if _, err := time.Parse(db.TimestampMillisFormat, *a.ExpiresAt); err != nil {
			return fmt.Errorf("invalid approval expiry: %w", err)
		}
	}
	return nil
}

// ConsumeApproval checks an existing grant outside a pending request.
func (m *Manager) ConsumeApproval(decisionKey, sessionID string) (core.Decision, error) {
	return m.consumeApproval(context.Background(), decisionKey, sessionID, "")
}

// ConsumePendingApproval authorizes only the given pending request identity.
func (m *Manager) ConsumePendingApproval(ctx context.Context, decisionKey, sessionID, pendingID string) (core.Decision, error) {
	return m.consumeApproval(ctx, decisionKey, sessionID, pendingID)
}

func (m *Manager) consumeApproval(ctx context.Context, decisionKey, sessionID, pendingID string, pendingOnly ...bool) (core.Decision, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	activate := func(a db.Approval) string { return signRecord(m.secret, a) }
	a, err := m.db.ConsumeVerifiedApproval(ctx, decisionKey, sessionID, pendingID, m.verifyApproval, activate, pendingOnly...)
	if err != nil {
		return "", err
	}
	if a == nil {
		return "", nil
	}
	return core.Decision(a.Decision), nil
}

func approvalReason(req ApprovalRequest) string {
	reason := req.Reason
	if req.ActionKind != "" {
		target := req.Cwd
		if target == "" {
			target = "unknown"
		}
		reason += fmt.Sprintf(" [action: %s; target context: %s]", req.ActionKind, target)
	}
	if core.IsScopedApprovalKey(req.DecisionKey) {
		reason += " (approval once only for this exact context)"
	}
	if strings.TrimSpace(req.SessionID) == "" {
		reason += " (session scope unavailable)"
	}
	return db.ScrubCredentials(reason)
}

func (m *Manager) verifyApproval(a db.Approval) error {
	if !verifyRecord(m.secret, a) {
		return fmt.Errorf("approval HMAC verification failed (legacy or tampered approval; reapproval required)")
	}
	return validateRecord(a)
}

// CleanupExpired removes only authenticated expired grants and old consumed records.
func (m *Manager) CleanupExpired() (int64, error) { return m.db.CleanupExpired(m.verifyApproval) }

// CleanupExpiredPendingRequests retires only authenticated expired prompts.
func (m *Manager) CleanupExpiredPendingRequests() (int64, error) {
	return m.db.CleanupExpiredPendingRequests(m.verifyPendingRequest, m.verifyApproval)
}

func (m *Manager) verifyPendingRequest(p db.PendingRequest) error {
	if !verifyPending(m.secret, p) {
		return fmt.Errorf("pending request failed integrity verification; request again")
	}
	return nil
}

// CurrentPendingRequests verifies the signed prompt before considering expiry.
// A malformed or tampered pending item is surfaced as an integrity error.
func (m *Manager) CurrentPendingRequests() ([]db.PendingRequest, error) {
	rows, err := m.db.ListPendingRequests()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(db.TimestampMillisFormat)
	current := make([]db.PendingRequest, 0, len(rows))
	for i := range rows {
		p := &rows[i]
		if err := m.verifyPendingRequest(*p); err != nil {
			return nil, err
		}
		if p.ExpiresAt > now {
			current = append(current, *p)
		}
	}
	return current, nil
}

func (m *Manager) retirePending(id string) {
	if err := m.db.RetirePendingResponse(id, m.verifyApproval); err != nil {
		slog.Warn("could not retire pending approval response", "error", err)
	}
}
