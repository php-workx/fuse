package approve

import (
	"context"
	"fmt"
	"log/slog"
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
	DecisionKey    string // unique key for this command classification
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
//  4. Clean up pending request on resolution, retain it on timeout for a retry
func (m *Manager) RequestApproval(ctx context.Context, req ApprovalRequest) (core.Decision, error) {
	if req.DecisionKey == "" {
		return core.DecisionBlocked, fmt.Errorf("approval requires a verified request context")
	}
	if core.IsScopedApprovalKey(req.DecisionKey) && ctx.Err() != nil {
		return core.DecisionBlocked, fmt.Errorf("approval request canceled: %w", ctx.Err())
	}
	// Step 1: Check for an existing valid approval.
	existing, err := m.ConsumeApproval(req.DecisionKey, req.SessionID)
	if err != nil {
		return core.DecisionBlocked, fmt.Errorf("check existing approval: %w", err)
	}
	if existing != "" {
		return existing, nil
	}

	// Step 2: Write pending request for TUI visibility.
	pendingID := m.insertPendingRequest(req)
	deletePending := func() { _ = m.db.DeletePendingRequest(pendingID) }

	// Step 3: Run TTY prompt and DB poll in parallel.
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan approvalResult, 2)
	var workers sync.WaitGroup
	workers.Add(2)
	go m.runTTYPrompt(subCtx, req, ch, &workers)
	go m.runDBPoll(subCtx, req, ch, &workers)

	// Step 4: Wait for resolution or cancellation. Deliver a DB decision if
	// the poll already consumed it; otherwise retain the pending request.
	var r approvalResult
	select {
	case r = <-ch:
	case <-ctx.Done():
		cancel()
		workers.Wait()
		if decision, ok := consumedPollResult(ch); ok {
			deletePending()
			return decision, nil
		}
		return core.DecisionBlocked, fmt.Errorf("%w: %w", errPromptTimeout, ctx.Err())
	}

	if r.err != nil {
		return m.handlePromptError(ctx, cancel, ch, deletePending, &workers, r.err)
	}

	cancel()        // stop the poll goroutine
	deletePending() // resolved via TTY prompt
	workers.Wait()

	return m.resolveApproval(req, r, ch)
}

// insertPendingRequest writes a pending request record for TUI visibility
// and returns the pending ID.
func (m *Manager) insertPendingRequest(req ApprovalRequest) string {
	pendingID := uuid.New().String()
	source := req.Source
	if source == "" {
		source = "hook"
	}
	if insertErr := m.db.InsertPendingRequest(db.PendingRequest{
		ID:          pendingID,
		DecisionKey: req.DecisionKey,
		Command:     db.ScrubCredentials(req.Command),
		Reason:      approvalReason(req),
		Source:      source,
		SessionID:   req.SessionID,
	}); insertErr != nil {
		slog.Warn("failed to insert pending request for TUI visibility", "error", insertErr)
	}
	return pendingID
}

func sendApprovalResult(ctx context.Context, ch chan<- approvalResult, result approvalResult) {
	// The DB poll has already consumed its approval. Each worker sends at
	// most one result to a two-slot channel, so this cannot block.
	if result.fromPoll {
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
	approved, scope, promptErr := promptUser(ctx, req.Command, req.Reason, req.HookMode, req.NonInteractive, core.IsScopedApprovalKey(req.DecisionKey))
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
func (m *Manager) runDBPoll(ctx context.Context, req ApprovalRequest, ch chan<- approvalResult, workers *sync.WaitGroup) {
	defer workers.Done()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			decision, pollErr := m.ConsumeApproval(req.DecisionKey, req.SessionID)
			if pollErr != nil {
				continue // transient DB error, retry
			}
			if decision != "" {
				sendApprovalResult(ctx, ch, approvalResult{decision: decision, fromPoll: true})
				return
			}
		}
	}
}

// consumedPollResult drains completed workers after cancellation, preserving
// only a valid DB decision that was already consumed.
func consumedPollResult(ch <-chan approvalResult) (core.Decision, bool) {
	for {
		select {
		case result := <-ch:
			if result.fromPoll && result.err == nil && result.decision != "" {
				return result.decision, true
			}
		default:
			return "", false
		}
	}
}

// handlePromptError handles the case where the TTY prompt failed (e.g.,
// non-interactive terminal). It waits for the DB poll to resolve or times out.
func (m *Manager) handlePromptError(
	ctx context.Context,
	cancel context.CancelFunc,
	ch <-chan approvalResult,
	deletePending func(),
	workers *sync.WaitGroup,
	promptErr error,
) (core.Decision, error) {
	// The TUI (fuse monitor) can still resolve this — keep polling until
	// the context expires. If no deadline, fall back to 2 minutes.
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var deadlineCancel context.CancelFunc
		ctx, deadlineCancel = context.WithTimeout(ctx, 2*time.Minute)
		defer deadlineCancel()
	}
	select {
	case r2 := <-ch:
		cancel()
		workers.Wait()
		if r2.err != nil {
			slog.Warn("DB poll also failed during approval fallback", "db_error", r2.err)
		}
		if r2.err == nil && r2.decision != "" {
			deletePending() // resolved via TUI poll
			return r2.decision, nil
		}
	case <-ctx.Done():
		cancel()
		workers.Wait()
		if decision, ok := consumedPollResult(ch); ok {
			deletePending()
			return decision, nil
		}
	}
	// Timeout — DON'T delete pending request. It persists so the TUI
	// can still show it and the user can pre-approve for the next retry.
	return core.DecisionBlocked, fmt.Errorf("prompt user: %w", promptErr)
}

// resolveApproval handles the final decision after a successful TTY prompt,
// checking for concurrent TUI approvals and storing new approvals.
func (m *Manager) resolveApproval(
	req ApprovalRequest,
	r approvalResult,
	ch <-chan approvalResult,
) (core.Decision, error) {
	for {
		select {
		case r2 := <-ch:
			if r2.err != nil {
				continue
			}
			if r.decision == core.DecisionBlocked && !r.fromPoll && r2.decision == core.DecisionApproval {
				r = r2
			}
		default:
			goto resolved
		}
	}

resolved:
	// If TTY denied but the TUI approved concurrently, prefer the approval.
	if r.decision == core.DecisionBlocked && !r.fromPoll {
		return r.decision, nil
	}

	// If approved via TTY prompt, store the approval.
	if !r.fromPoll && r.decision == core.DecisionApproval {
		// A restricted TTY grant authorizes this invocation only. Storing even a
		// once record here would let a second invocation consume it.
		if core.IsScopedApprovalKey(req.DecisionKey) {
			return r.decision, nil
		}
		if storeErr := m.CreateApproval(req.DecisionKey, string(core.DecisionApproval), r.scope, req.SessionID); storeErr != nil {
			return core.DecisionBlocked, fmt.Errorf("store approval: %w", storeErr)
		}
	}

	return r.decision, nil
}

// CreateApproval stores a new signed approval record.
func (m *Manager) CreateApproval(decisionKey, decision, scope, sessionID string) error {
	if core.IsScopedApprovalKey(decisionKey) && scope != "once" {
		return fmt.Errorf("unverified analysis can only be approved once")
	}
	id := uuid.New().String()
	mac := SignApproval(m.secret, id, decisionKey)
	expiresAt := scopeExpiry(scope)

	return m.db.CreateApproval(id, decisionKey, decision, scope, sessionID, mac, expiresAt)
}

// CreateScopedPendingApproval binds an exact one-use decision to a single
// pending request, preventing stale UI or concurrent monitors from duplicating it.
func (m *Manager) CreateScopedPendingApproval(req db.PendingRequest, decision string) error {
	if !core.IsScopedApprovalKey(req.DecisionKey) {
		return fmt.Errorf("pending request is not scoped")
	}
	id := uuid.New().String()
	expiry := scopeExpiry("once").UTC().Format(db.TimestampMillisFormat)
	grant := db.Approval{
		ID: id, DecisionKey: req.DecisionKey, Decision: decision, Scope: "once", SessionID: req.SessionID,
		HMAC: SignApproval(m.secret, id, req.DecisionKey), ExpiresAt: &expiry,
	}
	return m.db.CreateApprovalForPending(req.ID, grant)
}

// ConsumeApproval checks for and consumes an existing approval.
// Returns the approval decision if valid, or empty Decision if none found.
func (m *Manager) ConsumeApproval(decisionKey, sessionID string) (core.Decision, error) {
	approval, err := m.db.ConsumeApproval(decisionKey, sessionID)
	if err != nil {
		return "", fmt.Errorf("consume approval: %w", err)
	}
	if approval == nil {
		return "", nil
	}
	if core.IsScopedApprovalKey(decisionKey) && approval.Scope != "once" {
		return "", fmt.Errorf("reusable approval for unverified analysis is invalid")
	}

	// Verify HMAC integrity before trusting the record.
	if !VerifyApproval(m.secret, approval.ID, approval.DecisionKey, approval.HMAC) {
		return "", fmt.Errorf("approval HMAC verification failed (possible tampering)")
	}

	switch core.Decision(approval.Decision) {
	case core.DecisionApproval:
		return core.DecisionApproval, nil
	case core.DecisionBlocked:
		return core.DecisionBlocked, nil
	case core.DecisionSafe, core.DecisionCaution:
		return core.Decision(approval.Decision), nil
	default:
		return "", fmt.Errorf("unknown approval decision: %s", approval.Decision)
	}
}

func approvalReason(req ApprovalRequest) string {
	if core.IsScopedApprovalKey(req.DecisionKey) {
		return req.Reason + " (approval once only for this exact context)"
	}
	return req.Reason
}
