package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// TimestampMillisFormat is the standard timestamp layout with millisecond precision
// used for serializing timestamps in the database (ISO 8601 with trailing Z).
const TimestampMillisFormat = "2006-01-02T15:04:05.000Z"

// Approval represents a stored approval record.
type Approval struct {
	SignatureVersion int
	PendingID        string
	ID               string
	DecisionKey      string
	Decision         string
	Scope            string
	SessionID        string
	HMAC             string
	CreatedAt        string
	ConsumedAt       *string
	ExpiresAt        *string
}

var ErrPendingNotCurrent = errors.New("pending request no longer current")

// CreateApprovalRecord stores a signed envelope. For a pending decision, verify
// the displayed request is still current and remove it in the same transaction.
func (d *DB) CreateApprovalRecord(a Approval, pending *PendingRequest, verifiers ...func(Approval) error) error {
	return d.CreateApprovalRecordContext(context.Background(), a, pending, verifiers...)
}

func (d *DB) CreateApprovalRecordContext(ctx context.Context, a Approval, pending *PendingRequest, verifiers ...func(Approval) error) error {
	return d.CreateApprovalRecordWithDisplay(ctx, a, pending, nil, verifiers...)
}

// CreateApprovalRecordWithDisplay commits a signed display alongside its exact
// verified grant. Direct grant creation and legacy callers retain no display.
func (d *DB) CreateApprovalRecordWithDisplay(
	ctx context.Context, a Approval, pending *PendingRequest, display *GrantDisplay, verifiers ...func(Approval) error,
) error {
	if display != nil && (pending == nil || display.GrantID != a.ID || display.Command != pending.Command ||
		display.Reason != pending.Reason || display.Cwd != pending.Cwd ||
		display.WorkspaceRoot != pending.WorkspaceRoot || display.ActionKind != pending.ActionKind) {
		return ErrPendingNotCurrent
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin approval: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if pending != nil {
		if len(verifiers) != 1 || verifiers[0] == nil {
			return fmt.Errorf("pending grant verifier required")
		}
		if _, verifyErr := readApprovalCandidates(ctx, tx, a.DecisionKey, verifiers[0]); verifyErr != nil {
			return verifyErr
		}
		result, deleteErr := tx.ExecContext(ctx, `
 DELETE FROM pending_requests WHERE id = ? AND decision_key = ? AND session_id = ? AND command = ?
 AND source = ? AND cwd = ? AND workspace_root = ? AND reason = ? AND created_at = ?
 AND action_kind = ? AND authorization_version = ? AND expires_at = ? AND hmac = ? AND expires_at > ?
 `, pending.ID, pending.DecisionKey, pending.SessionID, pending.Command, pending.Source, pending.Cwd,
			pending.WorkspaceRoot, pending.Reason, pending.CreatedAt, pending.ActionKind, pending.AuthorizationVersion,
			pending.ExpiresAt, pending.HMAC, time.Now().UTC().Format(TimestampMillisFormat))
		if deleteErr != nil {
			return fmt.Errorf("resolve pending: %w", deleteErr)
		}

		n, rowsErr := result.RowsAffected()
		if rowsErr != nil {
			return rowsErr
		}
		if n != 1 {
			return ErrPendingNotCurrent
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO approvals (id, decision_key, decision, scope, session_id, hmac, created_at, expires_at, signature_version, pending_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.DecisionKey, a.Decision, a.Scope, a.SessionID, a.HMAC, a.CreatedAt, a.ExpiresAt, a.SignatureVersion, a.PendingID)
	if err != nil {
		return fmt.Errorf("create approval: %w", err)
	}
	if display != nil {
		if _, err = tx.ExecContext(ctx, `INSERT INTO approval_display (grant_id,command,reason,cwd,workspace_root,action_kind,hmac)
      VALUES (?,?,?,?,?,?,?)`, display.GrantID, display.Command, display.Reason,
			display.Cwd, display.WorkspaceRoot, display.ActionKind, display.HMAC); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ConsumeVerifiedApproval verifies every still-unconsumed candidate before
// scope, expiration and priority selection, then claims a once record under
// the same SQLite write lock. Revocation and new grants serialize with this
// transaction. Integrity errors cannot be hidden behind another grant.
func (d *DB) ConsumeVerifiedApproval(
	ctx context.Context, decisionKey, sessionID, pendingID string, verify func(Approval) error, activate func(Approval) string, pendingOnly ...bool,
) (*Approval, error) {
	lookup := approvalLookup{key: decisionKey, session: sessionID, pending: pendingID, claim: true, pendingOnly: len(pendingOnly) > 0 && pendingOnly[0]}
	return d.lookupVerifiedApproval(ctx, lookup, verify, activate)
}

// PeekVerifiedApproval authenticates the eligible candidate without consuming
// it or activating a pending response. Only the winning resolution may claim.
func (d *DB) PeekVerifiedApproval(ctx context.Context, decisionKey, sessionID, pendingID string, verify func(Approval) error) (*Approval, error) {
	return d.lookupVerifiedApproval(ctx, approvalLookup{key: decisionKey, session: sessionID, pending: pendingID}, verify, nil)
}

// ConsumeVerifiedDenial never activates an approval if a previously observed
// denial disappears or expires before the winning resolution claims it.
func (d *DB) ConsumeVerifiedDenial(
	ctx context.Context, decisionKey, sessionID, pendingID string, verify func(Approval) error, activate func(Approval) string,
) (*Approval, error) {
	return d.lookupVerifiedApproval(ctx, approvalLookup{key: decisionKey, session: sessionID, pending: pendingID, claim: true, denialOnly: true}, verify, activate)
}

type approvalLookup struct {
	key         string
	session     string
	pending     string
	claim       bool
	pendingOnly bool
	denialOnly  bool
}

func (d *DB) lookupVerifiedApproval(
	ctx context.Context, lookup approvalLookup, verify func(Approval) error, activate func(Approval) string,
) (*Approval, error) {
	if verify == nil {
		return nil, fmt.Errorf("approval verifier required")
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin approval lookup: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	candidates, err := readApprovalCandidates(ctx, tx, lookup.key, verify)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC().Format(TimestampMillisFormat)
	for i := range candidates {
		a := &candidates[i]
		if !lookup.eligible(a, now) {
			continue
		}
		if !lookup.claim {
			return a, tx.Commit()
		}
		claimed, claimErr := claimApproval(ctx, tx, a, now, verify, activate)
		if claimErr != nil {
			return nil, claimErr
		}
		if !claimed {
			continue
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return a, nil
	}
	return nil, tx.Commit()
}

func claimApproval(ctx context.Context, tx *sql.Tx, a *Approval, now string, verify func(Approval) error, activate func(Approval) string) (bool, error) {
	if a.Scope == "once" {
		return claimOnceApproval(ctx, tx, a, now)
	}
	if a.PendingID != "" {
		if err := activatePendingApproval(ctx, tx, a, verify, activate); err != nil {
			return false, err
		}
	}
	return true, nil
}

func claimOnceApproval(ctx context.Context, tx *sql.Tx, a *Approval, now string) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE approvals SET consumed_at = ? WHERE id = ?
 AND consumed_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`, now, a.ID, now)
	if err != nil {
		return false, fmt.Errorf("claim approval: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	a.ConsumedAt = &now
	return true, nil
}

// A staged monitor response only becomes reusable when the exact pending
// invocation claims it. Re-sign the verified envelope in the same transaction.
func activatePendingApproval(ctx context.Context, tx *sql.Tx, a *Approval, verify func(Approval) error, activate func(Approval) string) error {
	if activate == nil {
		return fmt.Errorf("pending activation signer required")
	}
	a.PendingID = ""
	a.HMAC = activate(*a)
	if err := verify(*a); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE approvals SET pending_id='', hmac=? WHERE id=?", a.HMAC, a.ID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("pending grant changed during activation")
	}
	return nil
}

func (lookup approvalLookup) eligible(a *Approval, now string) bool {
	if a.ExpiresAt != nil && *a.ExpiresAt <= now {
		return false
	}
	if (a.Scope == "once" || a.Scope == "session") && a.SessionID != lookup.session {
		return false
	}
	if lookup.pendingOnly && (lookup.pending == "" || a.PendingID != lookup.pending) {
		return false
	}
	if a.PendingID != "" && a.PendingID != lookup.pending {
		return false
	}
	return !lookup.denialOnly || a.Decision == "BLOCKED"
}

func readApprovalCandidates(ctx context.Context, tx *sql.Tx, decisionKey string, verify func(Approval) error) ([]Approval, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, decision_key, decision, scope, session_id, hmac, created_at, consumed_at, expires_at, signature_version, pending_id
		FROM approvals WHERE decision_key = ? AND consumed_at IS NULL
		ORDER BY CASE decision WHEN 'BLOCKED' THEN 0 ELSE 1 END,
		  CASE scope WHEN 'once' THEN 0 WHEN 'session' THEN 1 WHEN 'command' THEN 2 WHEN 'forever' THEN 3 END,
		  created_at DESC, id
	`, decisionKey)
	if err != nil {
		return nil, fmt.Errorf("query approval: %w", err)
	}
	return readVerifiedApprovals(rows, verify)
}

func readVerifiedApprovals(rows *sql.Rows, verify func(Approval) error) ([]Approval, error) {
	defer rows.Close()
	var candidates []Approval
	for rows.Next() {
		var a Approval
		if err := rows.Scan(&a.ID, &a.DecisionKey, &a.Decision, &a.Scope, &a.SessionID, &a.HMAC, &a.CreatedAt,
			&a.ConsumedAt, &a.ExpiresAt, &a.SignatureVersion, &a.PendingID); err != nil {
			return nil, fmt.Errorf("scan approval: %w", err)
		}
		if err := verify(a); err != nil {
			return nil, err
		}
		candidates = append(candidates, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return candidates, nil
}

// DeleteApproval removes a single approval by ID.
func (d *DB) DeleteApproval(id string) error {
	result, err := d.db.Exec("DELETE FROM approvals WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete approval: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("approval %s not found", id)
	}
	return nil
}

// CleanupConsumed removes old consumed records without inspecting immutable
// grant data. Automatic cleanup must not delete an unauthenticated expiry.
func (d *DB) CleanupConsumed() (int64, error) {
	cutoff := time.Now().UTC().Add(-time.Hour).Format(TimestampMillisFormat)
	result, err := d.db.Exec("DELETE FROM approvals WHERE consumed_at IS NOT NULL AND consumed_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// CleanupExpired verifies signed expiry before removing an unconsumed grant.
// Invalid candidates are preserved and reported rather than silently erased.
func (d *DB) CleanupExpired(verify func(Approval) error) (int64, error) {
	if verify == nil {
		return 0, fmt.Errorf("approval verifier required")
	}
	tx, err := d.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC().Format(TimestampMillisFormat)
	rows, err := tx.Query(`
 SELECT id, decision_key, decision, scope, session_id, hmac, created_at, consumed_at, expires_at, signature_version, pending_id
 FROM approvals WHERE consumed_at IS NULL AND expires_at <= ? AND signature_version = 2
 `, now)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var a Approval
		if scanErr := rows.Scan(&a.ID, &a.DecisionKey, &a.Decision, &a.Scope, &a.SessionID, &a.HMAC, &a.CreatedAt,
			&a.ConsumedAt, &a.ExpiresAt, &a.SignatureVersion, &a.PendingID); scanErr != nil {
			return 0, scanErr
		}
		if verifyErr := verify(a); verifyErr != nil {
			return 0, verifyErr
		}
		ids = append(ids, a.ID)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return 0, rowsErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return 0, closeErr
	}
	var deleted int64
	for _, id := range ids {
		result, deleteErr := tx.Exec("DELETE FROM approvals WHERE id = ?", id)
		if deleteErr != nil {
			return 0, deleteErr
		}
		n, rowsErr := result.RowsAffected()
		if rowsErr != nil {
			return 0, rowsErr
		}
		deleted += n
	}
	cutoff := time.Now().UTC().Add(-time.Hour).Format(TimestampMillisFormat)
	result, err := tx.Exec("DELETE FROM approvals WHERE consumed_at IS NOT NULL AND consumed_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted + n, nil
}
