package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// PendingRequest represents a command awaiting approval from the TUI or TTY prompt.
// These are ephemeral — created when a hook needs approval, deleted when resolved or timed out.
type PendingRequest struct {
	ActionKind           string
	AuthorizationVersion int
	ExpiresAt            string
	HMAC                 string
	ID                   string
	DecisionKey          string
	Command              string
	Reason               string
	Source               string // "hook", "codex-shell", "run", "mcp-proxy"
	SessionID            string
	Cwd                  string
	WorkspaceRoot        string
	CreatedAt            string
}

// InsertPendingRequest writes a new pending approval request to the database.
func (d *DB) InsertPendingRequest(req PendingRequest) error {
	return d.InsertPendingRequestContext(context.Background(), req)
}

// InsertPendingRequestContext never publishes a prompt after a canceled insertion.
func (d *DB) InsertPendingRequestContext(ctx context.Context, req PendingRequest) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if req.CreatedAt == "" {
		req.CreatedAt = time.Now().UTC().Format(TimestampMillisFormat)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO pending_requests (id, decision_key, command, reason, source, session_id, cwd, workspace_root,
 created_at, action_kind, authorization_version, expires_at, hmac)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, req.ID, req.DecisionKey, req.Command, req.Reason, req.Source, req.SessionID, req.Cwd, req.WorkspaceRoot,
		req.CreatedAt, req.ActionKind, req.AuthorizationVersion, req.ExpiresAt, req.HMAC)
	if err != nil {
		return fmt.Errorf("insert pending request: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = d.DeletePendingRequest(req.ID)
		return err
	}
	return nil
}

// ListPendingRequests returns all pending requests ordered by creation time (oldest first).
func (d *DB) ListPendingRequests() ([]PendingRequest, error) {
	rows, err := d.db.Query(`
		SELECT id, decision_key, command, reason, source, session_id, cwd, workspace_root, created_at, action_kind, authorization_version, expires_at, hmac
		FROM pending_requests
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list pending requests: %w", err)
	}
	return readPendingRequests(rows)
}

func readPendingRequests(rows *sql.Rows) ([]PendingRequest, error) {
	defer rows.Close()
	var requests []PendingRequest
	for rows.Next() {
		var r PendingRequest
		if err := rows.Scan(&r.ID, &r.DecisionKey, &r.Command, &r.Reason, &r.Source,
			&r.SessionID, &r.Cwd, &r.WorkspaceRoot, &r.CreatedAt, &r.ActionKind, &r.AuthorizationVersion, &r.ExpiresAt, &r.HMAC); err != nil {
			return nil, fmt.Errorf("scan pending request: %w", err)
		}
		requests = append(requests, r)
	}
	return requests, rows.Err()
}

// DeletePendingRequest removes a pending request by ID.
// Returns nil if the request doesn't exist (idempotent delete).
// This is intentional: both the hook and TUI may delete the same request
// concurrently, and the second delete should not be treated as an error.
func (d *DB) DeletePendingRequest(id string) error {
	_, err := d.db.Exec("DELETE FROM pending_requests WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete pending request: %w", err)
	}
	return nil
}

// CleanupStalePendingRequests removes requests older than maxAge.
// Returns the number of deleted rows.
func (d *DB) CleanupStalePendingRequests(maxAge time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-maxAge).Format(TimestampMillisFormat)
	result, err := d.db.Exec("DELETE FROM pending_requests WHERE authorization_version = 0 AND hmac = '' AND created_at < ?", cutoff)
	if err != nil {
		return 0, fmt.Errorf("cleanup stale pending requests: %w", err)
	}
	return result.RowsAffected()
}

// CleanupExpiredPendingRequests verifies signed pending records before deleting
// expired prompts. Invalid records remain available for investigation.
func (d *DB) CleanupExpiredPendingRequests(verifyPending func(PendingRequest) error, verifyApproval func(Approval) error) (int64, error) {
	if verifyPending == nil || verifyApproval == nil {
		return 0, fmt.Errorf("pending and approval verifiers required")
	}
	tx, err := d.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(`SELECT id, decision_key, command, reason, source, session_id, cwd, workspace_root, created_at,
 action_kind, authorization_version, expires_at, hmac
 FROM pending_requests WHERE authorization_version != 0 OR hmac != ''`)
	if err != nil {
		return 0, err
	}
	requests, err := readPendingRequests(rows)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC().Format(TimestampMillisFormat)
	var count int64
	var integrityErr error
	for i := range requests {
		p := &requests[i]
		if err := verifyPending(*p); err != nil {
			integrityErr = errors.Join(integrityErr, err)
			continue
		}
		if p.ExpiresAt > now {
			continue
		}
		if err := retirePendingResponseTx(tx, p.ID, verifyApproval); err != nil {
			return 0, err
		}
		count++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, integrityErr
}

// RetirePendingResponse closes the exact prompt and makes any unclaimed
// staged grant unusable, in the same transaction.
func (d *DB) RetirePendingResponse(id string, verify func(Approval) error) error {
	if verify == nil {
		return fmt.Errorf("approval verifier required")
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := retirePendingResponseTx(tx, id, verify); err != nil {
		return err
	}
	return tx.Commit()
}

func retirePendingResponseTx(tx *sql.Tx, id string, verify func(Approval) error) error {
	rows, err := tx.Query(`SELECT id,decision_key,decision,scope,session_id,hmac,created_at,consumed_at,expires_at,signature_version,pending_id
 FROM approvals WHERE pending_id = ? AND consumed_at IS NULL`, id)
	if err != nil {
		return err
	}
	if _, verifyErr := readVerifiedApprovals(rows, verify); verifyErr != nil {
		return verifyErr
	}
	if _, err := tx.Exec("DELETE FROM pending_requests WHERE id = ?", id); err != nil {
		return err
	}
	now := time.Now().UTC().Format(TimestampMillisFormat)
	if _, err := tx.Exec("UPDATE approvals SET consumed_at = ? WHERE pending_id = ? AND consumed_at IS NULL", now, id); err != nil {
		return err
	}
	return nil
}
