package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ReadGrantRow remains server-local verification material.
type ReadGrantRow struct {
	Grant     Approval `json:"-"`
	Oversized bool     `json:"-"`
}

var ErrGrantNotCurrent = errors.New("grant changed, expired, consumed or no longer present")

// Exact lookups use the ID index; only the selected bounded page is projected.
const readGrantSQL = `WITH selected(position) AS (
 SELECT rowid FROM approvals WHERE id=? AND ?<>''
 UNION ALL
 SELECT rowid FROM (SELECT rowid FROM approvals WHERE ?='' ORDER BY created_at DESC,id LIMIT ?)
 ) SELECT CAST(substr(CAST(id AS BLOB),1,128) AS TEXT),
 CAST(substr(CAST(decision_key AS BLOB),1,128) AS TEXT),
 CAST(substr(CAST(decision AS BLOB),1,16) AS TEXT),
 CAST(substr(CAST(scope AS BLOB),1,16) AS TEXT),
 COALESCE(CAST(substr(CAST(session_id AS BLOB),1,1024) AS TEXT),''),
 CAST(substr(CAST(hmac AS BLOB),1,128) AS TEXT),
 CAST(substr(CAST(created_at AS BLOB),1,32) AS TEXT),
 CASE WHEN consumed_at IS NULL THEN NULL ELSE COALESCE(CAST(substr(CAST(consumed_at AS BLOB),1,32) AS TEXT),'') END,
 CASE WHEN expires_at IS NULL THEN NULL ELSE COALESCE(CAST(substr(CAST(expires_at AS BLOB),1,32) AS TEXT),'') END,
 signature_version,COALESCE(CAST(substr(CAST(pending_id AS BLOB),1,128) AS TEXT),''),
 (length(CAST(id AS BLOB))>128 OR length(CAST(decision_key AS BLOB))>128 OR
 length(CAST(decision AS BLOB))>16 OR length(CAST(scope AS BLOB))>16 OR
 length(CAST(COALESCE(session_id,'') AS BLOB))>1024 OR length(CAST(hmac AS BLOB))>128 OR
 length(CAST(created_at AS BLOB))>32 OR length(CAST(COALESCE(consumed_at,'') AS BLOB))>32 OR
 length(CAST(COALESCE(expires_at,'') AS BLOB))>32 OR length(CAST(pending_id AS BLOB))>128)
 FROM approvals WHERE rowid IN (SELECT position FROM selected) ORDER BY created_at DESC,id`

func scanGrant(row interface{ Scan(...any) error }) (ReadGrantRow, error) {
	var item ReadGrantRow
	a := &item.Grant
	var oversized sql.NullBool
	err := row.Scan(&a.ID, &a.DecisionKey, &a.Decision, &a.Scope, &a.SessionID, &a.HMAC,
		&a.CreatedAt, &a.ConsumedAt, &a.ExpiresAt, &a.SignatureVersion, &a.PendingID, &oversized)
	item.Oversized = oversized.Bool || !oversized.Valid
	return item, err
}

// GrantRows lists at most 100 newest signed grant candidates without exposing keys.
func (d *ReadDB) GrantRows(ctx context.Context, limit int) ([]ReadGrantRow, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrReadQuery
	}
	rows, err := d.db.QueryContext(ctx, readGrantSQL, "", "", "", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]ReadGrantRow, 0, limit)
	for rows.Next() {
		item, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (d *ReadDB) GrantRow(ctx context.Context, id string) (ReadGrantRow, error) {
	if id == "" {
		return ReadGrantRow{}, ErrReadQuery
	}
	return scanGrant(d.db.QueryRowContext(ctx, readGrantSQL, id, id, id, 1))
}

func equalGrantExpiry(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameGrantSnapshot(expected, current Approval) bool {
	return expected.ID == current.ID && expected.DecisionKey == current.DecisionKey && expected.Decision == current.Decision &&
		expected.Scope == current.Scope && expected.SessionID == current.SessionID && expected.CreatedAt == current.CreatedAt &&
		expected.SignatureVersion == current.SignatureVersion && expected.PendingID == current.PendingID &&
		equalGrantExpiry(expected.ExpiresAt, current.ExpiresAt) && (expected.HMAC == "" || expected.HMAC == current.HMAC)
}

// readExactGrant reads the full authenticated row under an existing local write
// transaction. Browser-safe projections remain separately bounded; local
// revocation and repair must compare every originally signed field.
func readExactGrant(ctx context.Context, tx *sql.Tx, id string) (Approval, error) {
	var a Approval
	err := tx.QueryRowContext(ctx, `
 SELECT id,decision_key,decision,scope,COALESCE(session_id,''),hmac,created_at,consumed_at,expires_at,signature_version,pending_id
 FROM approvals WHERE id=?`, id).Scan(&a.ID, &a.DecisionKey, &a.Decision, &a.Scope, &a.SessionID,
		&a.HMAC, &a.CreatedAt, &a.ConsumedAt, &a.ExpiresAt, &a.SignatureVersion, &a.PendingID)
	return a, err
}

// RevokeVerifiedGrant arbitrates against consume/activation under the existing
// immediate write transaction. An unsigned history snapshot may omit HMAC, but
// every signed field must match and the current envelope must authenticate.
func (d *DB) RevokeVerifiedGrant(ctx context.Context, expected Approval, verify func(Approval) error) error {
	if verify == nil || expected.ConsumedAt != nil || expected.ID == "" {
		return ErrGrantNotCurrent
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	a, err := readExactGrant(ctx, tx, expected.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGrantNotCurrent
	}
	if err != nil {
		return err
	}
	if a.ConsumedAt != nil || !sameGrantSnapshot(expected, a) {
		return ErrGrantNotCurrent
	}
	if verifyErr := verify(a); verifyErr != nil {
		return verifyErr
	}
	now := time.Now().UTC().Format(TimestampMillisFormat)
	if a.ExpiresAt != nil && *a.ExpiresAt <= now {
		return ErrGrantNotCurrent
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM approvals WHERE id=? AND hmac=?
 AND consumed_at IS NULL AND (expires_at IS NULL OR expires_at>?)`, a.ID, a.HMAC, now)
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
