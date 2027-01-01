package db

import (
	"context"
	"database/sql"
)

// ReadPendingRow is an internal verification input, not a browser DTO.
type ReadPendingRow struct {
	Position  int64          `json:"-"`
	Request   PendingRequest `json:"-"`
	Oversized bool           `json:"-"`
}

type ReadPendingPage struct {
	Rows      []ReadPendingRow `json:"-"`
	NextAfter int64            `json:"-"`
}

// Never verify a truncated row: the size predicate is separate from the
// bounded projection, so malicious extra bytes cannot recreate a valid HMAC.
// Select the requested row through its ID index, or the next bounded page
// through the rowid cursor. Only the selected rows are projected.
const readPendingSQL = `WITH selected(position) AS (
 SELECT rowid FROM pending_requests WHERE id=? AND ?<>''
 UNION ALL
 SELECT rowid FROM (SELECT rowid FROM pending_requests WHERE ?='' AND rowid>? ORDER BY rowid LIMIT ?)
 ) SELECT rowid,
 CAST(substr(CAST(id AS BLOB),1,128) AS TEXT),
 CAST(substr(CAST(decision_key AS BLOB),1,128) AS TEXT),
 CAST(substr(CAST(command AS BLOB),1,65536) AS TEXT),
 CAST(substr(CAST(reason AS BLOB),1,8192) AS TEXT),
 CAST(substr(CAST(source AS BLOB),1,64) AS TEXT),
 CAST(substr(CAST(session_id AS BLOB),1,1024) AS TEXT),
 CAST(substr(CAST(cwd AS BLOB),1,8192) AS TEXT),
 CAST(substr(CAST(workspace_root AS BLOB),1,8192) AS TEXT),
 CAST(substr(CAST(created_at AS BLOB),1,32) AS TEXT),
 CAST(substr(CAST(action_kind AS BLOB),1,64) AS TEXT), authorization_version,
 CAST(substr(CAST(expires_at AS BLOB),1,32) AS TEXT),
 CAST(substr(CAST(hmac AS BLOB),1,128) AS TEXT),
 (length(CAST(id AS BLOB))>128 OR length(CAST(decision_key AS BLOB))>128 OR length(CAST(command AS BLOB))>65536 OR
 length(CAST(reason AS BLOB))>8192 OR length(CAST(source AS BLOB))>64 OR length(CAST(COALESCE(session_id,'') AS BLOB))>1024 OR
 length(CAST(COALESCE(cwd,'') AS BLOB))>8192 OR length(CAST(COALESCE(workspace_root,'') AS BLOB))>8192 OR length(CAST(created_at AS BLOB))>32 OR
 length(CAST(action_kind AS BLOB))>64 OR length(CAST(expires_at AS BLOB))>32 OR length(CAST(hmac AS BLOB))>128)
 FROM pending_requests WHERE rowid IN (SELECT position FROM selected) ORDER BY rowid`

func (d *ReadDB) PendingRows(ctx context.Context, after int64, limit int) (ReadPendingPage, error) {
	return pendingRows(ctx, d.db, after, limit)
}

type pendingQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func pendingRows(ctx context.Context, queryer pendingQueryer, after int64, limit int) (ReadPendingPage, error) {
	if after < 0 || limit < 0 || limit > 100 {
		return ReadPendingPage{}, ErrReadQuery
	}
	if limit == 0 {
		limit = 50
	}
	rows, err := queryer.QueryContext(ctx, readPendingSQL, "", "", "", after, limit+1)
	if err != nil {
		return ReadPendingPage{}, err
	}
	defer rows.Close()
	var page ReadPendingPage
	for rows.Next() {
		var row ReadPendingRow
		if err := scanPendingRead(rows, &row); err != nil {
			return ReadPendingPage{}, err
		}
		if len(page.Rows) == limit {
			page.NextAfter = page.Rows[limit-1].Position
			break
		}
		page.Rows = append(page.Rows, row)
	}
	return page, rows.Err()
}

// PendingRow retrieves a fresh exact-row verification input by server-owned ID.
func (d *ReadDB) PendingRow(ctx context.Context, id string) (ReadPendingRow, error) {
	if len(id) != 36 {
		return ReadPendingRow{}, ErrReadQuery
	}
	row := d.db.QueryRowContext(ctx, readPendingSQL, id, id, id, 0, 1)
	var result ReadPendingRow
	err := scanPendingRead(row, &result)
	return result, err
}

type pendingScanner interface{ Scan(...any) error }

func scanPendingRead(scanner pendingScanner, row *ReadPendingRow) error {
	p := &row.Request
	var session, cwd, workspace sql.NullString
	var oversized sql.NullBool
	err := scanner.Scan(&row.Position, &p.ID, &p.DecisionKey, &p.Command, &p.Reason, &p.Source, &session, &cwd, &workspace,
		&p.CreatedAt, &p.ActionKind, &p.AuthorizationVersion, &p.ExpiresAt, &p.HMAC, &oversized)
	p.SessionID, p.Cwd, p.WorkspaceRoot = session.String, cwd.String, workspace.String
	row.Oversized = oversized.Bool || !oversized.Valid
	return err
}
