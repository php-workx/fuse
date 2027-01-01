package db

import (
	"context"
	"database/sql"
)

type (
	EventBounds    struct{ First, Last int64 }
	RevisionBounds struct {
		Events       EventBounds      `json:"-"`
		PendingTotal int64            `json:"-"`
		PendingFirst int64            `json:"-"`
		PendingLast  int64            `json:"-"`
		PendingRows  []ReadPendingRow `json:"-"`
	}
)

// Revision reads inexpensive indexed event bounds and the bounded current pending
// page from one snapshot. Ordinary retention deletes oldest event IDs.
func (d *ReadDB) Revision(ctx context.Context) (RevisionBounds, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RevisionBounds{}, err
	}
	defer tx.Rollback()
	var revision RevisionBounds
	err = tx.QueryRowContext(ctx, `SELECT
 COALESCE((SELECT id FROM events ORDER BY id LIMIT 1),0),
 COALESCE((SELECT id FROM events ORDER BY id DESC LIMIT 1),0),
 (SELECT COUNT(*) FROM pending_requests),
 COALESCE((SELECT rowid FROM pending_requests ORDER BY rowid LIMIT 1),0),
 COALESCE((SELECT rowid FROM pending_requests ORDER BY rowid DESC LIMIT 1),0)`).Scan(
		&revision.Events.First, &revision.Events.Last, &revision.PendingTotal, &revision.PendingFirst, &revision.PendingLast,
	)
	if err != nil {
		return RevisionBounds{}, err
	}
	if revision.PendingTotal > 0 {
		page, err := pendingRows(ctx, tx, 0, 100)
		if err != nil {
			return RevisionBounds{}, err
		}
		revision.PendingRows = page.Rows
	}
	return revision, tx.Commit()
}
