package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
)

const MaxGrantDisplayField = 16384

// GrantDisplay is server-local separately signed review material, never a
// list or export DTO.
type GrantDisplay struct {
	GrantID       string
	Command       string
	Reason        string
	Cwd           string
	WorkspaceRoot string
	ActionKind    string
	HMAC          string
}

func (d *ReadDB) GrantDisplay(ctx context.Context, id string) (GrantDisplay, error) {
	var item GrantDisplay
	var oversized sql.NullBool
	err := d.db.QueryRowContext(ctx, `SELECT grant_id,
 CAST(substr(CAST(command AS BLOB),1,16384) AS TEXT),
 COALESCE(CAST(substr(CAST(reason AS BLOB),1,16384) AS TEXT),''),
 COALESCE(CAST(substr(CAST(cwd AS BLOB),1,16384) AS TEXT),''),
 COALESCE(CAST(substr(CAST(workspace_root AS BLOB),1,16384) AS TEXT),''),
 CAST(substr(CAST(action_kind AS BLOB),1,64) AS TEXT),
 CAST(substr(CAST(hmac AS BLOB),1,128) AS TEXT),
 (length(CAST(command AS BLOB))>16384 OR length(CAST(reason AS BLOB))>16384 OR
 length(CAST(cwd AS BLOB))>16384 OR length(CAST(workspace_root AS BLOB))>16384 OR
 length(CAST(action_kind AS BLOB))>64 OR length(CAST(hmac AS BLOB))>128)
 FROM approval_display WHERE grant_id=?`, id).Scan(&item.GrantID, &item.Command, &item.Reason,
		&item.Cwd, &item.WorkspaceRoot, &item.ActionKind, &item.HMAC, &oversized)
	if err != nil {
		return GrantDisplay{}, err
	}
	if !oversized.Valid || oversized.Bool {
		return GrantDisplay{}, ErrReadQuery
	}
	return item, nil
}

// GrantReference is a stable non-authorizing display identifier. Raw grant IDs
// are never sent to the browser. The same label can be shown by local clients.
func GrantReference(id string) string {
	sum := sha256.Sum256([]byte("fuse:grant-reference:v1:" + id))
	return hex.EncodeToString(sum[:12])
}
