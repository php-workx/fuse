package db

import (
	"context"
	"database/sql"
	"errors"
)

var ErrGrantStillValid = errors.New("grant is valid; use ordinary revocation instead")

// RepairInvalidGrant is a local recovery operation, separate from ordinary
// revocation. The operator must explicitly select an invalid unconsumed grant.
// Current immutable fields must match the selected local history snapshot, and
// the current record must fail verification under the same immediate lock.
func (d *DB) RepairInvalidGrant(ctx context.Context, expected Approval, verify func(Approval) error) error {
	if verify == nil || expected.ID == "" || expected.ConsumedAt != nil {
		return ErrGrantNotCurrent
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var a Approval
	err = tx.QueryRowContext(ctx, `
 SELECT id,decision_key,decision,scope,COALESCE(session_id,''),hmac,created_at,consumed_at,expires_at,signature_version,pending_id
 FROM approvals WHERE id=?`, expected.ID).Scan(&a.ID, &a.DecisionKey, &a.Decision, &a.Scope, &a.SessionID,
		&a.HMAC, &a.CreatedAt, &a.ConsumedAt, &a.ExpiresAt, &a.SignatureVersion, &a.PendingID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGrantNotCurrent
	}
	if err != nil {
		return err
	}
	if a.ConsumedAt != nil || !sameGrantSnapshot(expected, a) {
		return ErrGrantNotCurrent
	}
	if verify(a) == nil {
		return ErrGrantStillValid
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM approvals WHERE id=? AND hmac=? AND consumed_at IS NULL`, a.ID, a.HMAC)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrGrantNotCurrent
	}
	return tx.Commit()
}
